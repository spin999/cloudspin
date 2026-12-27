# AWS release switch prototype: findings

**Status:** Run on 2026-12-27 in a development account, then torn down the same day (9 resources destroyed in 214 s; the distribution took 3 min 23 s). Reviewed by both people.

The prototype is in `prototype/aws-release/`. It proves that a release goes live and rolls back by changing one CloudFront KeyValueStore key, that old browser tabs keep loading their files, and that lost local state can be recovered from a backup without creating duplicates. The plan it followed is `docs/superpowers/plans/2026-12-27-aws-release-switch-prototype.md`.

## 1. Run it again

You need OpenTofu, AWS CLI 2.32 or later, Bash 4 or later (macOS ships 3.2, so install Homebrew's), `jq`, Go 1.27, and an `aws login` profile.

```bash
export AWS_PROFILE=<profile> TF_VAR_account_id=<account id> TF_VAR_region=<region>
I=prototype/aws-release/infra S=prototype/aws-release/scripts

mkdir -p ~/.getspin-prototype && chmod 700 ~/.getspin-prototype
tofu -chdir=$I init -backend-config="path=$HOME/.getspin-prototype/terraform.tfstate"
tofu -chdir=$I apply

prototype/aws-release/test/run.sh prototype/aws-release/test/cases-spa.tsv   # needs live_release set

$S/publish.sh testdata/artifact rel_proto0001
$S/publish.sh prototype/aws-release/fixtures/release-b rel_proto0002
$S/switch.sh rel_proto0001 none && $S/watch.sh rel_proto0001
$S/switch.sh rel_proto0002 rel_proto0001 && $S/watch.sh rel_proto0002
$S/old-tab.sh rel_proto0001 rel_proto0002
(cd prototype/aws-release/kvsprobe && go run . "$(tofu -chdir=../infra output -raw kvs_arn)")

tofu -chdir=$I destroy
```

| Script | Does |
|---|---|
| `test/run.sh <cases>` | Runs routing cases in the real CloudFront Functions runtime (`aws cloudfront test-function`) |
| `scripts/publish.sh <artifact-dir> <release-id>` | Uploads an S2 artifact with SHA-256 checksums and verifies every object against the manifest. Every object is write-once (`If-None-Match: *`), so running it again resumes an interrupted publish, and different content under an existing key stops it |
| `scripts/switch.sh <release-id> <expected-current or none>` | Reads the store's ETag, checks the live release, then makes a conditional write |
| `scripts/watch.sh <release-id>` | Polls the public URL until five responses in a row come from the release |
| `scripts/old-tab.sh <from> <to>` | Loads a page from one release, switches, and fetches that page's hashed files |
| `kvsprobe/` | The same conditional write through AWS SDK for Go v2, as a separate Go module |

## 2. Measurements

| What | Result |
|---|---|
| First `tofu apply` (9 resources) | 277 s: the distribution took 3 min 16 s and the KeyValueStore 1 min 16 s |
| First publish visible | 44 s after the key write |
| Switch visible (time until visitors get the new release) | Publish: 37, 46, 56 s. Rollback: 18, 23, 44, 46 s. Median about 44 s |
| Switch, end to end (scripts included) | 36 to 70 s. The §14 rollback target of under 2 minutes is met, with no cache invalidation |
| A routing change (`spa` to `multi_page`) | Updates the function in place in 6 s: 0 added, 1 changed |
| Versions | OpenTofu 1.13.13, `hashicorp/aws` 6.75.0, AWS CLI 2.34.63 |

Times are measured from one machine. Visibility depends on how fast the KeyValueStore reaches each edge location, so other regions may differ. Verification (§11.5) has to poll, as `watch.sh` does. It can't assume the switch is instant.

## 3. The pointer write

- **The ETag covers the whole store, not one key.** Writing any other key changes it. If the store holds only `live_release`, a conditional write detects any change made since the read, which is what §9.3 needs.
- **Read in this order:** the ETag first, then the value. Compare the value with the local record, then write with `IfMatch`. Any write between the read and the write makes the write fail.
- **A stale ETag fails with `ValidationException`,** message `Pre-Condition failed during update of Key-Value-Store`. The CLI and the Go SDK both report it this way, not with `ConflictException`.
- **After any failed `PutKey`, read the value again before deciding** (§9.5). `ValidationException` is the service's generic validation error, and a put that timed out may still have succeeded. B4 should decide this way:
  - if the value is now the target release, the write succeeded
  - if it is neither the target nor the expected release, someone else changed it: stop (exit 9)
  - otherwise, the error can be retried

  It must never retry without reading first. `switch.sh` exits 9 on any failed put. That fails closed, but it doesn't make this distinction.
- **Changes reach the edge with a delay.** A key write took 18 to 56 s to reach visitors (section 2). `test-function` lags as well: after `delete-key` it still returned the old value, and about 30 s later the new one.
- **OpenTofu never manages the key.** Publishing, rolling back and deleting the key all leave `tofu plan` at "No changes", as §10.2 requires.

## 4. Routing

All 10 `spa` cases and all 5 `multi_page` cases pass in the real runtime (`test-function`). With no `live_release` key, the function answers 503. That was checked with `test-function` only, not on the live site.

On the live site:

- `/some/page` returns the entry page with 200.
- `/assets/missing.js` returns 404. The bucket policy grants `s3:ListBucket` to the distribution, so a missing key is a 404, not a 403.
- `http://` redirects to `https://` with 301.

The routing style is a template variable of the function, so changing it is an infrastructure change and goes through a plan.

## 5. Shared asset path (§11.3 open question)

**Decision to review:** hashed files go to `shared/<path>`, and every other file to `releases/<release-id>/<path>`. The function sends hashed paths to `shared/`, so a page from any retained release finds its hashed files. Checked both ways:

- a tab on A, after deploying B
- a tab on B, after rolling back to A

A hashed name that no release has returns 404.

Consequences:

- **Old tabs get only their hashed files.** A non-hashed file comes from the live release, or is a 404 if the live release lacks it. That covers ordinarily named files in `assets/`, files from `public/`, and runtime fetches such as `/data.json`.
- **One rule, two languages.** The function has to decide "hashed" exactly as `internal/artifact/files.go` sets `immutable`. If the two disagree, real files become unreachable.
  - The prototype copies the Vite rule by hand, and the review found the copy had already drifted: Go never treats `.html` as hashed, but the function did. `/assets/frame-Ab3dE5g7.html` was sent to `shared/` and would have returned 404. The function and its test cases now include the exclusion.
  - The real module must generate the function's rule from the Go source for the project's framework, including the `.html` exclusion. A test must check that the two agree.
- **Every object is write-once.** The publisher writes shared and release files with `If-None-Match: *`. If a key exists with a different SHA-256, it stops with exit 8. Shared files go first, so a hashed-name collision stops the publish before any of the release's own files are written. An existing key with the same checksum is only verified, so running the publish again resumes after an interruption (§9.5).
- **Cleanup (B7)** may delete a shared file only when no retained release's manifest lists it. A publish in progress can reuse a shared file that no retained manifest lists yet, so cleanup and publish must hold the same deployment lock (§9.3). Shared files left behind by a failed publish are harmless, because their names are their content.
- **A release directory alone isn't a complete release.** Its hashed files live in `shared/`. Export, import and destroy all have to handle both prefixes.
- **Missing decision: where manifests live in the cloud.** The prototype keeps no manifest in the bucket, and nothing marks a release as complete. A half-uploaded `releases/<id>/` looks the same as a finished one, and `switch.sh` will switch to any ID. Several things need each release's manifest in the cloud: B7 cleanup, rollback after state loss or from another machine, export and import, and §11.2's "each response comes from a complete release". **Proposal:**
  - Publish writes `manifests/<release-id>.json` last, after every file is verified. The function never serves it, because every request gets a `/releases` or `/shared` prefix.
  - A switch or rollback refuses a release that has no manifest.

## 6. TLS, headers and compression

- **TLS:** with the default `*.cloudfront.net` certificate, the minimum protocol version is `TLSv1`, and a TLS 1.0 handshake succeeds. The "modern TLS policy" in §11.1 is only possible with a custom certificate. **Proposed spec change:** say that the minimum TLS version can only be raised once custom domains arrive (phase 5).
- **Headers:**
  - The managed SecurityHeadersPolicy adds HSTS (`max-age=31536000`), `nosniff`, `SAMEORIGIN` and a referrer policy.
  - Entry pages get `Cache-Control: no-cache`.
  - Hashed files get `public, max-age=31536000, immutable`.
  - Content types come from the manifest.
- **Compression:** not checked. CloudFront compresses only files of 1,000 bytes or more, and the fixture files are smaller.

## 7. Finding resources by tag

After the state file was deleted, `tofu plan` proposed creating all 9 resources again. That's the duplicate §9.2 forbids.

The Resource Groups Tagging API, filtered on `project` and `managed-by=getspin`, found:

- in `us-east-1`: the distribution, the function and the KeyValueStore
- in the bucket's region: the bucket

The **origin access control can't be tagged**, so missing-state detection (B8) must look for it by its deterministic name. The bucket's settings, such as its policy and public access block, are part of the bucket.

After the backup was restored, `tofu plan` reported "No changes".

**For B1:** OpenTofu wrote `terraform.tfstate.backup` with mode `0644`. Only the `0700` directory kept it private. getSpin has to set owner-only permissions on every state file itself.

## 8. Go SDK

`config.LoadDefaultConfig` picked up the `aws login` session from `AWS_PROFILE` with no extra code. The credentials report `Source: LoginProvider` and `CanExpire: true`, which B2 can use to warn about permanent keys. SigV4A signing for the KeyValueStore API needed no setup.

Modules resolved: `aws-sdk-go-v2` v1.51.2, `config` v1.34.3, `service/cloudfrontkeyvaluestore` v1.25.3, `smithy-go` v1.32.1.

## 9. Proposed changes to the spec and contracts

Reviewed by both people and applied in revision 11 of the requirements (2026-12-27).

1. **§11.1:** state that a modern minimum TLS version needs a custom domain (section 6).
2. **§11.3 and §18:** close the open question with the `shared/` layout in section 5. Add to §8.3 or §11.2 that a hashed file is never overwritten with different content.
3. **§11.5:** verification polls until the expected release is served, within a time limit. The measured median is about 44 s.
4. **§9.2 and §10.3:** releases are stored under both `releases/` and `shared/`.
5. **§11.2:** publish writes the release manifest to `manifests/<release-id>.json` last, and the live release may only point to a release whose manifest exists (section 5).
6. **§9.5 and §11.2:** every release object is written once with `If-None-Match: *`. Running an interrupted upload again resumes it.
7. **Contracts:** no change to `internal/domain` is needed. `ArtifactFile.Immutable` already carries what the publisher needs.

## 10. Release permissions (draft)

`prototype/aws-release/release-policy.json` lists only the calls the scripts made:

- `s3:PutObject` and `s3:GetObject` on `releases/*` and `shared/*`
- `s3:ListBucket` limited to those prefixes
- `DescribeKeyValueStore`, `GetKey` and `PutKey` on the store

IAM Access Analyzer reports no findings for it. It has not been tested under a restricted role; that belongs to B2.

## 11. Cost

Not yet in the billing console, which lags by about a day. The resources ran for a few hours with a few hundred requests. The expected cost is a few cents.
