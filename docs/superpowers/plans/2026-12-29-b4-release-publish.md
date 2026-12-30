# B4 Upload, Publish, Verify and Automatic Restore Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** A release's files reach the bucket safely, the release goes live with one conditional switch, the public URL is checked until it serves that release, and a release that fails the check is switched back automatically.

**Architecture:**
- **Shared contracts.** `engine/provider.go` gains `ArtifactFiles`, `ReleaseStore`, `LiveRelease` and `LivePointer` (design §6.5, §6.6). `CloudAdapter` gains `Releases` and `Pointer`.
- **AWS implementations, in `awscloud`:**
  - `Releases` writes to S3 with `If-None-Match: *` and SHA-256 checksums.
  - `Pointer` reads and writes `live_release` in the CloudFront KeyValueStore, with `IfMatch`.
- **`internal/verify`** (provider-neutral, §6.8): polls the public URL until the expected release is served consistently.
- **`internal/publish`** (provider-neutral): one step for B6 to call. It checks the live release, switches it, verifies it, and restores the previous release when verification fails.
- **`internal/providertest`:**
  - Shared contract suites for `ReleaseStore` and `LivePointer`.
  - They run against in-memory fakes in `internal/simulation` on every `make check`, and against AWS in the live test.

**Tech Stack:** Go 1.27; AWS SDK for Go v2 `service/s3` and `service/cloudfrontkeyvaluestore`; `net/http`, `net/http/httptest`.

**Spec:**
- `docs/superpowers/specs/2026-12-27-state-layout-and-provider-contracts-design.md` §6.5, §6.6, §6.8, §7 and §8. It is binding.
- `getspin-product-scope-requirements.md` revision 11: §9.5, §11.2, §11.3, §11.4, §11.5, the §13 row "Partial publish", and task B4 in §16.
- `docs/aws-prototype.md`, and `prototype/aws-release/scripts/publish.sh` and `watch.sh` (the release header `x-amz-meta-getspin-release`).

**Out of scope:**
- `ReleaseStore.Delete` and retention (B7). Ruling: the contract is defined in B7, when it is implemented. A method nothing implements would not compile. Cost if wrong: B7 adds one method to the interface.
- Recording deployments, the lock and stage transitions (B6). `publish` returns what happened, and B6 stores it.
- Choosing the release ID and the "based on" release. B5 and B6 do that from the local record.

## Global Constraints

- **Imports from getSpin:**
  - `awscloud`: `artifact`, `domain`, `engine` (unchanged)
  - `verify`: `domain`, `engine` (design §7)
  - `providertest`: `domain`, `engine` (design §7)
  - `publish`: `domain`, `engine`, `verify`. Ruling: `publish` is new, because design §7 leaves `orchestrator` to B6, and automatic restore must be testable in B4. Cost if wrong: B6 moves the file.
  - `simulation`: stays `domain`, `engine`.
- **S3 keys** (§11.2):
  - Files whose `Immutable` is true go to `shared/<path>`, every other file to `releases/<id>/<path>`, and the manifest to `manifests/<id>.json`.
  - Shared files go first, then the release's own files, and the manifest last.
- **Object headers:**
  - Shared files: `Cache-Control: public, max-age=31536000, immutable`.
  - Release files: `Cache-Control: no-cache` and the metadata `getspin-release: <id>`, which is sent as `x-amz-meta-getspin-release`.
  - The manifest: `Cache-Control: no-cache`, `Content-Type: application/json`.
  - Every object: `Content-Type` from the manifest, `x-amz-checksum-sha256` (base64 of the manifest's hex SHA-256), and `If-None-Match: *`.
- **The live pointer** is the single key `live_release` in the KeyValueStore whose ARN is `Site.Outputs["kvs_arn"]`. The bucket is `Site.Outputs["bucket"]`, and its region is `Site.Outputs["region"]`. B3's module gains that `region` output, and `ModuleVersion` becomes `"2"`.
- **Errors**, all `*domain.Error` with existing codes:
  - `UPLOAD_FAILED` (retryable) for upload problems, naming the key.
  - `PUBLISH_FAILED` for a pointer write that failed for another reason.
  - `LIVE_RELEASE_CHANGED`, `VERIFICATION_FAILED`, `NOT_FOUND`, `STATE_INVALID`, `PERMISSION_DENIED`, `REMOTE_UNREACHABLE` and `OUTCOME_UNKNOWN`.
  - S3 and KVS `AccessDenied` is `PERMISSION_DENIED`. Network failures are `REMOTE_UNREACHABLE`, using B2's `unreachable`.
- **Verification defaults:**
  - one check round every 2 s
  - 3 rounds in a row must pass
  - 3-minute limit
  - 15 s timeout per request
  - HTTPS only
- No code comments, except one terse line where something cannot be inferred from the code. Tests use `testing` and run with `-race`. Commit only when the developer asks.

## Review Focus

1. **A key that already exists with different content.** For example, a hashed name reused for different bytes, or a release ID reused. Upload must stop with `UPLOAD_FAILED` naming the key, never overwrite it, and never write the manifest (Task 2, `TestUploadRefusesDifferentContent`).
2. **An upload interrupted halfway, then run again.** It must resume: existing equal objects are kept, the missing ones are written, and the manifest is written once at the end (Task 2, `TestUploadResumes`).
3. **Another machine switched the live release between our read and our write.** The write must fail with `LIVE_RELEASE_CHANGED`, and `publish` must not verify or restore anything (Task 3 `TestWriteStaleVersion`; Task 5 `TestPublishStopsWhenLiveChanged`).
4. **A CDN edge still serving the old release for a while.** Verification must keep polling rather than fail on the first mismatch, and must reset its run of passes when an old response appears after a new one (Task 4, `TestVerifyWaitsForPropagation` and `TestVerifyNeedsConsecutivePasses`).
5. **Restoring after a failed verification also fails,** or another machine has already switched again. The site may be broken, so `publish` must return `OUTCOME_UNKNOWN`, naming both releases, never success or a plain `VERIFICATION_FAILED` (Task 5, `TestRestoreFailureIsOutcomeUnknown`).

---

### Task 1: Contracts, module output and allowlist

**Files:**
- Modify: `internal/engine/provider.go`, `internal/engine/provider_test.go`
- Modify: `internal/awscloud/module/outputs.tf` (add `output "region" { value = var.region }`), `internal/awscloud/module.go` (`ModuleVersion = "2"`)
- Modify: `internal/architecture_test.go` (`verify`, `providertest`, `publish` as in Global Constraints)

**Interfaces (produces):**

```go
type ArtifactFiles struct {
	Dir      string
	Manifest domain.ArtifactManifest
}

type ReleaseStore interface {
	Upload(ctx context.Context, site Site, id domain.ReleaseID, files ArtifactFiles, progress func(uploaded, total int64)) error
	Manifest(ctx context.Context, site Site, id domain.ReleaseID) (domain.ArtifactManifest, error)
	Releases(ctx context.Context, site Site) ([]domain.ReleaseID, error)
}

type LiveRelease struct {
	ReleaseID domain.ReleaseID
	Version   string
}

type LivePointer interface {
	Read(ctx context.Context, site Site) (LiveRelease, error)
	Write(ctx context.Context, site Site, to domain.ReleaseID, ifVersion string) error
}
```

`CloudAdapter` gains `Releases ReleaseStore` and `Pointer LivePointer`.

- [ ] **Step 1: Write the failing test.** `TestModuleOutputsRegion` in `awscloud/module_test.go` checks that `outputs.tf` declares `output "region"`, and that `ModuleVersion == "2"`.
- [ ] **Step 2: Run `go test ./internal/awscloud -run ModuleOutputsRegion`.** Expected: FAIL.
- [ ] **Step 3: Add the types, the output, the version and the allowlist entries.**
- [ ] **Step 4: Run `go test ./internal/engine ./internal/awscloud ./internal`.** Expected: `ok`.

---

### Task 2: `awscloud.Releases`, the S3 release store

**Files:**
- Create: `internal/awscloud/releases.go`, `internal/awscloud/s3fake_test.go`, `internal/awscloud/releases_test.go`
- Modify: `internal/awscloud/identity.go` (factor out `loadConfig(ctx, region) (aws.Config, login, error)`, which `signIn` and `Releases` share)
- Modify: `go.mod`, `go.sum` (`service/s3`)

**Interfaces:**
- Consumes: `engine.ReleaseStore`, `engine.ArtifactFiles`, `engine.Site` (Task 1); B2's `loadConfig`, `unreachable`, `cause`.
- Produces: `type Releases struct{}`, and `var _ engine.ReleaseStore = Releases{}`.

**Behaviour:**
- **The S3 client:**
  - built from `loadConfig(ctx, site.Outputs["region"])`, with `RequestChecksumCalculation = aws.RequestChecksumCalculationWhenRequired`, so the explicit `ChecksumSHA256` is sent as a header
  - `UsePathStyle` is taken from an unexported package variable `pathStyle`, false in production and set to true by the fake in tests
  - a missing `bucket` or `region` output is `INVALID_INPUT`
- **`Upload`:**
  1. Refuse an invalid `id`, or `files.Manifest.Validate()` issues, with `INVALID_INPUT`.
  2. Open each file as `files.Dir/<path>` through `os.OpenRoot(files.Dir)`, so a path cannot leave the folder. Its size must match the manifest, otherwise `UPLOAD_FAILED`.
  3. Upload every shared file, then every release file. Run up to 8 uploads at once in each phase. The first error cancels the rest and is returned.
  4. **For each object:**
     - `PutObject` with the Global Constraints headers.
     - On `PreconditionFailed` (HTTP 412), `HeadObject` with `ChecksumMode: ENABLED`. If the checksum, content type and cache control are all equal, keep the object. Otherwise return `UPLOAD_FAILED`, "<key> already exists in the bucket with different content. getSpin never replaces a published file."
     - `ConditionalRequestConflict` (HTTP 409) is `UPLOAD_FAILED` and retryable.
     - After a successful put, `HeadObject` checks the same three values, plus the `getspin-release` metadata for release files. A mismatch is `UPLOAD_FAILED`.
  5. Call `progress` after each object, with the bytes uploaded or kept so far and the total. `progress` may be nil.
  6. Last, put `manifests/<id>.json` (the `json.Marshal` of the manifest) the same way, so a resumed upload with an equal manifest succeeds.
- **`Manifest`:**
  - `GetObject` of `manifests/<id>.json`, limited to 16 MiB. `NoSuchKey` is `NOT_FOUND`, "Release <id> has no manifest in the bucket, so it is not complete."
  - Decode with `json.RejectUnknownMembers(true)`. A decode error or `Validate` issues is `STATE_INVALID`.
- **`Releases`:** list `manifests/` with `ListObjectsV2` (paginated). Return the IDs of keys `manifests/<id>.json` with a valid `id`, sorted. Other keys are ignored.

**The fake S3 (`s3fake_test.go`):**
- `func fakeS3(t *testing.T) *s3Fake` is an `httptest` server for path-style requests to `/<bucket>/<key>`. It sets `pathStyle = true` and `AWS_ENDPOINT_URL`, and uses B2's `staticKeys(t)`.
- It keeps objects in memory: body, checksum, content type, cache control and metadata.
- It handles:
  - `PUT` with `If-None-Match: *`: 412 `PreconditionFailed` if the key exists, 400 `BadDigest` if `x-amz-checksum-sha256` does not match the body
  - `HEAD` and `GET`: 404 `NoSuchKey`. The checksum header is returned when `x-amz-checksum-mode: ENABLED` is sent.
  - `GET ?list-type=2&prefix=` with `max-keys` and continuation tokens
- It counts requests per key, and lets a test make the n-th `PUT` fail with 500 (`failPutAfter`), or plant an object.

- [ ] **Step 1: Write the failing tests.** Use a small artifact in `t.TempDir()`: `index.html`, `assets/index-DiwrgTda.js` (immutable), `robots.txt`, with a manifest built by `artifact.Inspect` for framework `vite`.

| Test | Assertion |
|---|---|
| `TestUploadWritesSharedThenReleaseThenManifest` | the order of PUT keys is `shared/assets/index-DiwrgTda.js`, then the two `releases/rel_test01/…` keys (in any order), then `manifests/rel_test01.json` |
| `TestUploadSetsHeaders` | the shared file has `public, max-age=31536000, immutable` and no release metadata; `releases/rel_test01/index.html` has `no-cache`, `text/html; charset=utf-8` (the manifest's type) and `getspin-release: rel_test01` |
| `TestUploadReportsProgress` | the last progress call is `(total, total)` with `total == manifest.TotalSize` plus the manifest's size, and the values never decrease |
| `TestUploadKeepsSharedFileFromEarlierRelease` | after uploading `rel_test01`, uploading `rel_test02` with the same hashed file succeeds, and the shared key was written once |
| `TestUploadRefusesDifferentContent` | a planted `shared/assets/index-DiwrgTda.js` with other bytes gives `UPLOAD_FAILED` naming that key; no `manifests/` key exists |
| `TestUploadResumes` | `failPutAfter(2)` makes the first upload fail with `UPLOAD_FAILED`; no manifest exists. A second upload succeeds; each key was written successfully exactly once, and the manifest exists |
| `TestUploadRefusesInvalidInput` | invalid release ID, and a manifest whose checksum is wrong: `INVALID_INPUT`, no request |
| `TestUploadRefusesSizeMismatch` | a file on disk differs in size from the manifest: `UPLOAD_FAILED` |
| `TestManifestRoundTrip` | after an upload, `Manifest` returns a manifest equal to the uploaded one |
| `TestManifestMissing` | `NOT_FOUND` |
| `TestManifestCorrupt` | a planted manifest with an unknown field: `STATE_INVALID` |
| `TestReleasesListsCompleteReleases` | after two uploads and one interrupted upload, and with a planted `manifests/notes.txt`, `Releases` returns the two complete IDs, sorted, across two list pages (`max-keys` 1) |
| `TestReleasesAccessDenied` | the fake answers 403 `AccessDenied` to the list: `PERMISSION_DENIED` |

- [ ] **Step 2: Run `go test ./internal/awscloud -run 'Upload|Manifest|Releases'`.** Expected: FAIL to compile (`undefined: Releases`).
- [ ] **Step 3: Run `go get github.com/aws/aws-sdk-go-v2/service/s3`, then implement.**
- [ ] **Step 4: Run `go test -race ./internal/awscloud`.** Expected: `ok`.

---

### Task 3: `awscloud.Pointer`, the KeyValueStore live pointer

**Files:**
- Create: `internal/awscloud/pointer.go`, `internal/awscloud/kvsfake_test.go`, `internal/awscloud/pointer_test.go`
- Modify: `go.mod`, `go.sum` (`service/cloudfrontkeyvaluestore`)

**Interfaces:**
- Produces: `type Pointer struct{}`, `var _ engine.LivePointer = Pointer{}`, `const liveKey = "live_release"`.

**Behaviour:**
- **The client:** built from `loadConfig(ctx, site.Outputs["region"])`. A missing `kvs_arn` is `INVALID_INPUT`. For tests, an unexported package variable `kvsEndpoint` overrides `BaseEndpoint` when it is set.
- **`Read`:**
  1. `DescribeKeyValueStore` gives the ETag. Read it first: that is the `Version`.
  2. Then `GetKey(live_release)`. `ResourceNotFoundException` means nothing is live, so `ReleaseID` is empty.
  3. A value that is not a valid `ReleaseID` is `STATE_INVALID`.
- **`Write`:**
  1. Refuse an invalid `to`, or an empty `ifVersion`, with `INVALID_INPUT`.
  2. `PutKey` with `IfMatch: ifVersion`.
  3. A `ValidationException` or `ConflictException` whose message contains `pre-condition` or `precondition` (any case) is `LIVE_RELEASE_CHANGED`, "The live release was changed by someone else since getSpin read it." with the next step `Run getspin status to see what is live now.`
  4. `AccessDenied` is `PERMISSION_DENIED`. A network failure is `REMOTE_UNREACHABLE`. Anything else is `PUBLISH_FAILED`.

**The fake KVS (`kvsfake_test.go`):**
- An `httptest` server for the REST JSON operations the SDK sends: `GET /key-value-stores/<arn>` (Describe), `GET /key-value-stores/<arn>/keys/<key>`, and `PUT /key-value-stores/<arn>/keys/<key>` with `If-Match`.
- It keeps one ETag that changes on every write, and answers a stale `If-Match` with a 409 `ValidationException` "Pre-Condition failed".
- The implementer checks the exact paths against the SDK's serializers (`go doc` and the package's `serializers.go`).

- [ ] **Step 1: Write the failing tests.**

| Test | Assertion |
|---|---|
| `TestReadNothingLive` | an empty store: `ReleaseID == ""`, `Version` non-empty |
| `TestWriteThenRead` | `Write(rel_test01, version)` then `Read` returns `rel_test01` and a different version |
| `TestWriteStaleVersion` | two writes with the same version: the second is `LIVE_RELEASE_CHANGED`; `Read` still shows the first value |
| `TestReadInvalidValue` | the fake holds `not-a-release`: `STATE_INVALID` |
| `TestWriteRefusesInvalidInput` | invalid ID, empty version: `INVALID_INPUT`, no request |
| `TestReadReadsVersionFirst` | the fake records order: Describe before GetKey |
| `TestWriteAccessDenied` | the fake answers 403 `AccessDeniedException`: `PERMISSION_DENIED` |

- [ ] **Step 2: Run `go test ./internal/awscloud -run 'Read|Write'`.** Expected: FAIL to compile (`undefined: Pointer`).
- [ ] **Step 3: Run `go get github.com/aws/aws-sdk-go-v2/service/cloudfrontkeyvaluestore`, then implement. Set `Adapter()` to add `Releases: Releases{}` and `Pointer: Pointer{}`.**
- [ ] **Step 4: Run `go test -race ./internal/awscloud`.** Expected: `ok`.

---

### Task 4: `internal/verify`

**Files:**
- Create: `internal/verify/verify.go`, `internal/verify/verify_test.go`

**Interfaces (produces):**

```go
type Checker struct {
	Client      *http.Client
	Interval    time.Duration
	Timeout     time.Duration
	Consecutive int
}

func Default() Checker

type Expect struct {
	URL      string
	Release  domain.ReleaseID
	Manifest domain.ArtifactManifest
	Routing  domain.Routing
}

type Result struct {
	Release  domain.ReleaseID `json:"release"`
	URL      string           `json:"url"`
	Rounds   int              `json:"rounds"`
	Duration time.Duration    `json:"duration"`
	Checks   []string         `json:"checks"`
}

func (c Checker) Release(ctx context.Context, e Expect) (Result, error)
```

**One round passes only if every check passes:**
1. `GET <URL>/` answers 200 with header `x-amz-meta-getspin-release == e.Release`, and a `Content-Type` whose media type equals the entry file's.
2. For up to 3 manifest files with `Immutable` true and a JavaScript or CSS content type, in manifest order: `GET <URL>/<path>` answers 200 with that media type.
3. Routing:
   - `spa`: `GET <URL>/getspin-check-<random>` answers 200 with the release header, and `GET <URL>/getspin-check-<random>.txt` answers 404.
   - `multi_page`: `GET <URL>/getspin-check-<random>` answers 404, and if the manifest has a file `<dir>/index.html` other than the entry, `GET <URL>/<dir>` answers 200 with the release header.

**Behaviour:**
- **Inputs:** a URL that is not `https://` is `INVALID_INPUT`. Every request is a `GET` with `Cache-Control: no-cache`, follows no redirects, and is limited to reading 1 MiB.
- **Polling:**
  - Rounds run every `Interval` until `Consecutive` rounds in a row pass. A failing round resets the count.
  - On timeout, return `VERIFICATION_FAILED`, "The site did not serve release <id> within <timeout>." with `Details: {"lastFailure": <text of the last failed check>, "rounds": n}`.
  - A cancelled context returns `ctx.Err()`.
  - `Checks` lists the checks that passed in the last round, in plain words.
- `Default()` uses the Global Constraints values and `&http.Client{Timeout: 15 * time.Second, CheckRedirect: <refuse>}`.

- [ ] **Step 1: Write the failing tests.** Use an `httptest.NewTLSServer` that serves a fake site, with the server's `Client()`, `Interval` 10 ms, `Timeout` 2 s and `Consecutive` 3. The fake site's live release can be switched by the test while it runs.

| Test | Assertion |
|---|---|
| `TestVerifyPasses` | a site serving `rel_new` correctly, SPA: `Result.Rounds == 3`, `Release == rel_new`, `Checks` non-empty |
| `TestVerifyWaitsForPropagation` | the site serves `rel_old` for the first 4 rounds, then `rel_new`: passes, with `Rounds >= 7` |
| `TestVerifyNeedsConsecutivePasses` | it alternates `rel_new` and `rel_old`, then settles on `rel_new` after 10 rounds: passes only after 3 new ones in a row |
| `TestVerifyTimesOut` | it always serves `rel_old`: `VERIFICATION_FAILED`; `Details["lastFailure"]` names both IDs |
| `TestVerifyWrongContentType` | the hashed JS is served as `text/plain`: `VERIFICATION_FAILED` mentioning the path |
| `TestVerifySPARouting` | an unknown page path answering 404 fails a SPA check; a missing `.txt` answering 200 also fails |
| `TestVerifyMultiPageRouting` | with `about/index.html` in the manifest, `/about` must be 200 with the header, and an unknown page 404 |
| `TestVerifyRefusesHTTP` | `http://` URL: `INVALID_INPUT`, no request |
| `TestVerifyCancelled` | a cancelled context: `context.Canceled` |

- [ ] **Step 2: Run `go test ./internal/verify`.** Expected: FAIL to compile.
- [ ] **Step 3: Implement.**
- [ ] **Step 4: Run `go test -race ./internal/verify`.** Expected: `ok`.

---

### Task 5: `internal/publish`, switch, verify and restore

**Files:**
- Create: `internal/publish/publish.go`, `internal/publish/publish_test.go`

**Interfaces (produces):**

```go
type Verifier interface {
	Release(ctx context.Context, e verify.Expect) (verify.Result, error)
}

type Release struct {
	ID       domain.ReleaseID
	Manifest domain.ArtifactManifest
}

type Request struct {
	Site     engine.Site
	Routing  domain.Routing
	New      Release
	Previous *Release
}

type Outcome struct {
	Live         domain.ReleaseID
	Verification verify.Result
	Restored     bool
}

func Publish(ctx context.Context, pointer engine.LivePointer, verifier Verifier, r Request) (Outcome, error)
```

`Previous` is the release the local record says is live, or nil for a first deployment.

**Behaviour:**
1. **Check what is live.** `Read`. If the live ID is not `Previous.ID` (or not empty, when `Previous` is nil), return `LIVE_RELEASE_CHANGED`, "The live release is <x>, but this machine last published <y>. Another machine may have deployed." Do not write.
2. **Switch.** `Write(New.ID, version)`.
   - A `LIVE_RELEASE_CHANGED` error is returned unchanged.
   - On any other error, `Read` again (§6.6, §9.5):
     - the live ID is `New.ID`: continue as if the write succeeded
     - it is still the previous one: return the write error
     - anything else: `LIVE_RELEASE_CHANGED`
3. **Verify.** On success, return `Outcome{Live: New.ID, Verification: result}`.
4. **Restore on failure, when `Previous` is not nil:**
   - `Read`. It must show `New.ID`, otherwise return `OUTCOME_UNKNOWN`.
   - `Write(Previous.ID, version)`, then verify the previous release.
   - If both succeed, return `VERIFICATION_FAILED`, "Release <new> did not pass verification, so <previous> was put back.", with `Details: {"restored": previous, "failure": <verification failure>}`, and `Outcome{Live: Previous.ID, Restored: true}`.
   - If the restore write or its verification fails, return `OUTCOME_UNKNOWN`, "Release <new> failed verification and putting back <previous> did not finish. The site may be broken.", with the next step `Run getspin status, then getspin rollback.`, and `Details` naming both releases.
5. **A first deployment that fails verification** (`Previous` is nil): there is nothing to put back. Return `VERIFICATION_FAILED`, "Release <new> did not pass verification. It is live, because there was no earlier release.", with `Outcome{Live: New.ID}`.
   Ruling: removing the key would turn every request into a 503, which is no better, and B6 needs to know what is live. Cost if wrong: one more pointer operation in a later task.

- [ ] **Step 1: Write the failing tests.** Use a fake `LivePointer`: an in-memory value and version, with scripted errors and a log of calls. Use a fake `Verifier` that fails for chosen release IDs.

| Test | Assertion |
|---|---|
| `TestPublishSwitchesAndVerifies` | previous `rel_a` live, new `rel_b`: `Outcome.Live == rel_b`; calls Read, Write(rel_b), Verify(rel_b) |
| `TestPublishFirstDeployment` | nothing live, `Previous` nil: succeeds |
| `TestPublishStopsWhenLiveChanged` | live is `rel_x`, `Previous` is `rel_a`: `LIVE_RELEASE_CHANGED`; no Write, no Verify |
| `TestPublishStaleWrite` | Write returns `LIVE_RELEASE_CHANGED`: returned; no Verify |
| `TestPublishReadsAgainAfterUnclearWrite` | Write returns `PUBLISH_FAILED`, but the value did change to `rel_b`: continues and succeeds. When the value is still `rel_a`: returns `PUBLISH_FAILED`. When it is `rel_x`: `LIVE_RELEASE_CHANGED` |
| `TestFailedVerificationRestores` | Verify fails for `rel_b`: `VERIFICATION_FAILED`, `Outcome{Live: rel_a, Restored: true}`; calls end with Write(rel_a), Verify(rel_a) |
| `TestRestoreFailureIsOutcomeUnknown` | Verify fails for both: `OUTCOME_UNKNOWN`. Then, with the restore Write failing: `OUTCOME_UNKNOWN`. Then, with the value changed to `rel_x` before restoring: `OUTCOME_UNKNOWN`, and no restore Write |
| `TestFirstDeploymentFailureStaysLive` | `Previous` nil, Verify fails: `VERIFICATION_FAILED`, `Outcome.Live == rel_b`, `Restored` false |

- [ ] **Step 2: Run `go test ./internal/publish`.** Expected: FAIL to compile.
- [ ] **Step 3: Implement.**
- [ ] **Step 4: Run `go test -race ./internal/publish ./internal`.** Expected: `ok`.

---

### Task 6: Contract suites and in-memory fakes

**Files:**
- Create: `internal/providertest/releases.go`, `internal/providertest/pointer.go`
- Create: `internal/simulation/cloud.go`, `internal/simulation/cloud_test.go`

**Interfaces (produces):**
- `func providertest.ReleaseStore(t *testing.T, store engine.ReleaseStore, site engine.Site, artifact func(t *testing.T, variant string) engine.ArtifactFiles)`. `artifact` builds a small valid artifact. Two calls with the same variant give the same hashed file; different variants differ in the hashed file's content but not its name.
- `func providertest.LivePointer(t *testing.T, pointer engine.LivePointer, site engine.Site)`.
- `type simulation.Releases struct` (in-memory objects behind a mutex), `func NewReleases() *Releases`.
- `type simulation.Pointer struct` (value and version behind a mutex), `func NewPointer() *Pointer`.

**Suites.** Release IDs carry a random suffix, so suites can run against a real bucket more than once.
- **`ReleaseStore`:**
  - upload, then `Manifest` round-trips
  - uploading again resumes and succeeds
  - a different variant under the same release ID fails with `UPLOAD_FAILED`
  - `Manifest` of an unknown ID is `NOT_FOUND`
  - `Releases` contains the uploaded IDs
- **`LivePointer`:**
  - `Read`, then `Write`, then `Read` shows the new value with another version
  - a stale `Write` is `LIVE_RELEASE_CHANGED`, and the value is unchanged

- [ ] **Step 1: Write `simulation/cloud_test.go`.** It runs both suites against the fakes. Running it fails to compile.
- [ ] **Step 2: Implement the suites and the fakes.** The fakes follow the same rules as AWS: write-once keys, and a version that changes on every write.
- [ ] **Step 3: Run `go test -race ./internal/simulation ./internal/providertest ./internal`.** Expected: `ok`.

---

### Task 7: Live check against AWS

**Files:**
- Create: `internal/awscloud/release_live_test.go` (package `awscloud_test`)
- Modify: `Makefile` (`check-aws` adds `./internal/awscloud` already; no change needed if it is listed)

- [ ] **Step 1: Write `TestReleasesLive`.** It is skipped unless `GETSPIN_TEST_AWS=1`, and uses the same variables as B3's live test.
  1. Create infrastructure with `infrastructure.Runner` and `awscloud.Module` for project `getspin-b4-<6 random letters>`, routing `spa`. Register a destroy cleanup first.
  2. Run `providertest.ReleaseStore` and `providertest.LivePointer` against `awscloud.Releases{}` and `awscloud.Pointer{}` with the real `Site`. The `artifact` function writes a tiny Vite-like site and builds its manifest with `artifact.Inspect`.
  3. Upload release A, then `publish.Publish` with `Previous` nil and `verify.Default()`. It succeeds, and the URL serves A's header.
  4. Upload release B, which shares A's hashed CSS and adds a new hashed JS file, and publish it with `Previous` A. It succeeds.
  5. Publish a release C whose manifest is fine, but whose entry page was uploaded under release C's key with a deliberately wrong content type, by planting it before `Upload`. Expected: `VERIFICATION_FAILED` with `Restored` true, and the URL serves B again.
     Ruling: if planting proves awkward, use a Verifier wrapper that fails for C only. The automatic restore still runs against the real pointer and CloudFront.
  6. A `Write` with A's old version is `LIVE_RELEASE_CHANGED`.
  7. `Plan` with `PlanToApply` again: no changes and no drift. Switching releases causes no infrastructure drift (§10.2).
- [ ] **Step 2: Run `make check`.** Expected: exit 0.
- [ ] **Step 3: Run the live test.** Run `AWS_PROFILE=getspin-dev GETSPIN_TEST_AWS=1 GETSPIN_TEST_AWS_ACCOUNT=<account> GETSPIN_TEST_AWS_REGION=ap-south-1 go test -race -count=1 -run Live -v -timeout 60m ./internal/awscloud`. Expected: `--- PASS: TestReleasesLive`. Then confirm no `getspin-b4-` bucket, distribution, function, KeyValueStore or origin access control is left.
