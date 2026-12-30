# B3 OpenTofu Runner and AWS Module Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** getSpin can plan, apply and read back the AWS hosting setup (private S3 bucket, CloudFront distribution, router function, KeyValueStore) with a pinned, verified OpenTofu. A second plan right after an apply shows no changes.

**Architecture:**
- `internal/engine/provider.go` gains the B3 contracts from design section 6.4. `CloudAdapter` gains `Module`.
- The new package `internal/infrastructure` is provider-neutral:
  - `Tofu` downloads and verifies the pinned OpenTofu.
  - `parsePlan` turns `tofu show -json` into `domain.ResourceChange` lists.
  - `Runner` implements `engine.Infrastructure`.
- `internal/awscloud` gains the embedded module (taken from `prototype/aws-release/infra/`) and implements `engine.InfrastructureModule`. The router's hashed-file rule comes from `internal/artifact`, passed in as OpenTofu variables.
- Nothing calls `Runner` from a command yet. B5 (plan) and B6 (orchestrator) do that, together with the deployment lock and `state.Lock.SnapshotTofuState`. B3 is proven by unit tests with a fake `tofu` and by a live test against AWS.

**Tech Stack:** Go 1.27, OpenTofu 1.13.13, AWS provider `hashicorp/aws` 6.75.0, `embed`, `archive/zip`, `crypto/sha256`, `net/http`; `node` for the router test, which is skipped when node is missing.

**Spec:**
- `docs/superpowers/specs/2026-12-27-state-layout-and-provider-contracts-design.md`, sections 4.1 (the `tofu/` layout), 4.2 (permissions), 6.2, 6.4 and 7. It is binding.
- `getspin-product-scope-requirements.md` revision 11: §10.2, §11.1, §11.3, §11.4, §11.6, §13 row "Tampered tools", and task B3 in §16 ("Infrastructure is created, and a repeat run changes nothing").
- `docs/aws-prototype.md`, the prototype's findings.

**Out of scope:**
- Uploading, switching the live release and checking drift after a switch. Those are B4. The prototype already showed that a switch causes no drift.
- Saving plans in records, approvals, and taking the deployment lock (B5, B6). After `Apply`, the caller must call `SnapshotTofuState`.
- Proving that the setup permission list is least-privilege by running with a restricted IAM user. Ruling: this needs a second IAM identity and belongs with step 7's security testing. B3 writes the lists and B2's check uses them. Cost if wrong: a missing action shows up only in step 7.
- Two projects with the same name in one account but different regions. CloudFront names are global per account, so the second one fails at apply with OpenTofu's "already exists" error. This is the same known limitation as the state key.

## Global Constraints

- `internal/infrastructure` imports only `command`, `domain` and `engine` from getSpin (design §7). `awscloud` adds `artifact` (design §7). Update `internal/architecture_test.go` accordingly.
- OpenTofu version `1.13.13`. Download URL `https://github.com/opentofu/opentofu/releases/download/v1.13.13/tofu_1.13.13_<os>_<arch>.zip`. Pinned SHA-256 values (from the release's `tofu_1.13.13_SHA256SUMS`):
  - `darwin_amd64`: `29af1ac8edae4e0a2ec9d04a115de371bde4fa03f104d31992547c0507c13e49`
  - `darwin_arm64`: `d39cfabd01ff768439b70e4fe8b69f10ae4dd79f8ef97d4c05f0023a43e93588`
  - `linux_amd64`: `fd5382d25a14f19fd03c6190407bd1e940492b81cbf72c00a6d0743a0eba7068`
  - `linux_arm64`: `166c14e6ac6f13425a17f6167a2871f319ce6064c010d80b20138cc9047da235`
- Providers are verified by the committed lock file and `tofu init -lockfile=readonly`. A provider whose hash is not in the lock file fails.
- Every `tofu` command runs through `/bin/sh -c 'umask 077 && exec "$0" "$@"' <tofu> <args…>`, with `TF_IN_AUTOMATION=1`, `TF_INPUT=0`, `CHECKPOINT_DISABLE=1` and `TF_PLUGIN_CACHE_DIR=<tools>/providers` added to the environment. Folders are `0700`, files `0600`.
- getSpin never adopts or changes a resource it did not create (§10.2). OpenTofu only creates resources that are not in its state, and an existing name fails. That failure must reach the developer as `PROVISIONING_FAILED`, with a message that says so.
- Every managed resource is tagged `project`, `environment = production` and `managed-by = getspin` (§10.2).
- Errors shown to people are `*domain.Error` with existing codes only: `PREREQUISITE_MISSING`, `REMOTE_UNREACHABLE`, `PROVISIONING_FAILED`, `APPROVAL_MISMATCH`, `NOT_FOUND`, `INVALID_INPUT`. The module takes no secret inputs, so OpenTofu's output carries none, and the last 30 lines of it may go into `Details`.
- No code comments, except one terse line where something cannot be inferred from the code.
- Tests use the standard `testing` package and run with `-race`. Commit only when the developer asks.

## Review Focus

1. **A download whose checksum does not match**, from a compromised mirror or a truncated file. It must fail with `PREREQUISITE_MISSING`, leave nothing executable behind, and never run the file (Task 3, `TestTofuRefusesWrongChecksum`).
2. **The saved plan file changed after it was planned**, by a newer plan or by hand. `Apply` must refuse with `APPROVAL_MISMATCH` and must not call `tofu apply` (Task 5, `TestApplyRefusesChangedPlan`).
3. **A plan action OpenTofu adds in a later version**, or one getSpin does not model, such as `forget`. Fail closed with `PROVISIONING_FAILED`, never drop it silently. A plan that looked empty would be approved as "no changes" (Task 4, `TestParsePlanRefusesUnknownAction`).
4. **OpenTofu writes `terraform.tfstate.backup` with mode `0644`** (prototype finding). Under a developer umask of `022`, every file `tofu` writes must still be `0600` (Task 5, `TestRunnerFilesArePrivate`).
5. **The router's hashed-file rule disagreeing with `artifact`** for one framework, for example Angular's root bundles. Old tabs would get 404s or stale files. The rendered function must agree with `artifact` on a shared list of names for every framework (Task 2, `TestRouterAgreesWithArtifact`).

---

### Task 1: Infrastructure contracts in `engine`

**Files:**
- Modify: `internal/engine/provider.go`
- Modify: `internal/engine/provider_test.go`
- Modify: `internal/architecture_test.go` (add `"infrastructure": {"command", "domain", "engine"}`; `awscloud` becomes `{"artifact", "domain", "engine"}`)

**Interfaces:**
- Produces, exactly as design §6.4:

```go
type InfrastructureModule interface {
	Module(target CloudTarget) (Module, error)
}

type Module struct {
	Files              fs.FS
	Version            string
	Variables          map[string]string
	SetupPermissions   []string
	ReleasePermissions []string
}

type Infrastructure interface {
	Plan(ctx context.Context, target CloudTarget, purpose PlanPurpose) (InfrastructurePlan, error)
	Apply(ctx context.Context, target CloudTarget, plan InfrastructurePlan) (Site, error)
	Site(ctx context.Context, target CloudTarget) (Site, error)
}

type PlanPurpose string

const (
	PlanToApply   PlanPurpose = "apply"
	PlanToDestroy PlanPurpose = "destroy"
)

func (p PlanPurpose) Valid() bool

type InfrastructurePlan struct {
	PlanID  domain.PlanID
	Hash    string
	Changes []domain.ResourceChange
	Drift   []domain.ResourceChange
}

type Site struct {
	URL     string
	Outputs map[string]string
}
```

- `CloudAdapter` gains `Module InfrastructureModule`.

- [ ] **Step 1: Write the failing test.** `TestPlanPurposeValid`: `apply` and `destroy` are valid; `""` and `"import"` are not.
- [ ] **Step 2: Run it and watch it fail.** Run `go test ./internal/engine`. Expected: compile error, `undefined: engine.PlanToApply`.
- [ ] **Step 3: Add the types, and update the allowlist.**
- [ ] **Step 4: Run `go test ./internal/engine ./internal`.** Expected: `ok` for both.

---

### Task 2: The AWS module

**Files:**
- Modify: `internal/artifact/files.go` (export the rule)
- Test: `internal/artifact/files_test.go` (or the file that already tests `hasContentHash`)
- Create: `internal/awscloud/module/main.tf`, `variables.tf`, `outputs.tf`, `function.js.tftpl`, `.terraform.lock.hcl`
- Create: `internal/awscloud/module.go`
- Test: `internal/awscloud/module_test.go`
- Modify: `internal/awscloud/adapter.go` (`Module: Module{}`)

**Interfaces:**
- Produces, in `artifact`:
  - `type HashRule struct{ Pattern, Bundle, Ordinary string }`: the regular-expression sources. `Bundle` is empty except for Angular. `Pattern` is empty for `static`.
  - `func ContentHashRule(framework domain.Framework) HashRule`.
  - `func HasContentHash(framework domain.Framework, name string) bool`: the existing `hasContentHash`, exported and built from `ContentHashRule`. Its existing tests must pass unchanged.
- Produces, in `awscloud`:
  - `type Module struct{}` with `func (Module) Module(target engine.CloudTarget) (engine.Module, error)`.
  - `const ModuleVersion = "1"`.

**The module files.** Copy the prototype's `infra/` files and change them as follows:
- The `project` variable has no default. Add `hashed_pattern`, `bundle_pattern` and `ordinary_pattern` variables, all `string`.
- `default_tags` stays as in the prototype. It already sets `project`, `environment = production` and `managed-by = getspin`.
- Keep the bucket name `"${var.project}-${var.account_id}"`. A project name is at most 40 characters, so the bucket name fits 63, and the other names fit 64.
- In `function.js.tftpl`, replace the two hand-copied regular expressions with values from the variables. Each variable holds a JSON-encoded string, or the literal `null`:

```js
const hashed = ${hashed_pattern} === null ? null : new RegExp(${hashed_pattern});
const bundle = ${bundle_pattern} === null ? null : new RegExp(${bundle_pattern});
const ordinary = new RegExp(${ordinary_pattern});
```

  `isHashed(uri)` strips the leading `/` and follows `HasContentHash` exactly: `.html` is never hashed; a `bundle` match is hashed; otherwise a `hashed` match whose first group does not match `ordinary`.
- Copy `.terraform.lock.hcl` unchanged. It already pins `hashicorp/aws` 6.75.0 with hashes for every platform.
- Embed the folder with `//go:embed all:module`, because the lock file's name starts with a dot.

**`Module(target)`:**
- `target.Validate()` issues are `INVALID_INPUT`, and so is an invalid `target.Project` or `target.Routing`.
- `Files` is `fs.Sub(embedded, "module")`. `Version` is `ModuleVersion`.
- `Variables` are `account_id`, `region`, `project`, `routing`, plus the three patterns, JSON-encoded with `json.Marshal`, or `null` when empty.
- `ReleasePermissions`:
  - `s3:PutObject`, `s3:GetObject`, `s3:ListBucket`, `s3:DeleteObject`
  - `cloudfront-keyvaluestore:DescribeKeyValueStore`, `cloudfront-keyvaluestore:GetKey`, `cloudfront-keyvaluestore:PutKey`
- `SetupPermissions`:
  - The S3 bucket actions the AWS provider calls to create, read and delete this bucket and its policy, public access block, ownership controls, encryption and tags. Start from `s3:CreateBucket`, `s3:DeleteBucket`, `s3:ListBucket`, `s3:GetBucket*` (written out as each action the provider reads: `GetBucketAcl`, `GetBucketCORS`, `GetBucketLocation`, `GetBucketLogging`, `GetBucketObjectLockConfiguration`, `GetBucketOwnershipControls`, `GetBucketPolicy`, `GetBucketPublicAccessBlock`, `GetBucketRequestPayment`, `GetBucketTagging`, `GetBucketVersioning`, `GetBucketWebsite`, `GetAccelerateConfiguration`, `GetEncryptionConfiguration`, `GetLifecycleConfiguration`, `GetReplicationConfiguration`), and `s3:PutBucketPolicy`, `s3:DeleteBucketPolicy`, `s3:PutBucketPublicAccessBlock`, `s3:PutBucketOwnershipControls`, `s3:PutEncryptionConfiguration`, `s3:PutBucketTagging`.
  - The CloudFront actions for the origin access control, function, KeyValueStore and distribution: `Create*`, `Get*`, `Update*`, `Delete*`, `Describe*` and `Publish*` for each, `TagResource`, `UntagResource`, `ListTagsForResource`.
  - `iam:SimulatePrincipalPolicy` is not included; B2 treats its absence as uncertainty.
  - Write each action out. No wildcards, because the policy simulator in B2 takes exact names.

- [ ] **Step 1: Write the failing tests.**
  - `artifact`: `TestContentHashRuleMatchesHasContentHash`. For each framework, compiling `ContentHashRule` and applying the documented logic gives the same answer as `HasContentHash` for the names already used in the artifact tests.
  - `awscloud`:
    - `TestModuleVariables` (target project `shop`, routing `spa`, framework `vite`): `Variables["project"] == "shop"`, `Variables["routing"] == "spa"`, `Variables["hashed_pattern"]` unmarshals to `artifact.ContentHashRule(vite).Pattern`, `Variables["bundle_pattern"] == "null"`; for framework `static`, `hashed_pattern == "null"`.
    - `TestModuleFiles`: `Files` contains `main.tf`, `variables.tf`, `outputs.tf`, `function.js.tftpl` and `.terraform.lock.hcl`, and `main.tf` contains `"managed-by" = "getspin"`.
    - `TestModuleRefusesInvalidTarget`: an empty project gives `INVALID_INPUT`.
    - `TestModulePermissionsAreExact`: no entry contains `*`, there are no duplicates, and every entry matches `^[a-z0-9-]+:[A-Za-z0-9]+$`.
    - `TestRouterAgreesWithArtifact`, skipped when `node` is not on `PATH`:
      1. Render `function.js.tftpl` in Go by replacing each `${name}` with the module's variable value (`kvs_id` becomes `test`, `routing` stays as given).
      2. Replace the `import cf from 'cloudfront';` line with a stub whose `kvs().get` returns `rel_test`, and append `export { handler };`.
      3. Write the result to a temporary `.mjs` file, then run node on a small driver script that calls `handler` for each URI on stdin and prints the resulting URIs as JSON.
      4. For every framework, and for names from the artifact tests (hashed and not hashed, including Angular's `main-ABCD1234.js` and `media/x-ABCD1234.png`, Vite's `assets/index-5c8d1e3f.css`, and `assets/logo.png`), the URI must start with `/shared/` exactly when `artifact.HasContentHash` is true, and with `/releases/rel_test/` otherwise.
    - `TestRouterRouting` (the same harness): with `spa`, `/about` goes to `/releases/rel_test/index.html` and `/robots.txt` stays a file. With `multi_page`, `/about` goes to `/releases/rel_test/about/index.html` and `/docs/` goes to `/releases/rel_test/docs/index.html`.
- [ ] **Step 2: Run them and watch them fail.** Run `go test ./internal/artifact ./internal/awscloud`. Expected: compile errors, `undefined: artifact.ContentHashRule` and `undefined: Module`.
- [ ] **Step 3: Export the rule, add the module files and `Module`, and set `Adapter().Module`.**
- [ ] **Step 4: Run `go test -race ./internal/artifact ./internal/awscloud ./internal`.** Expected: `ok` for all three, with `TestRouterAgreesWithArtifact` run, not skipped (`-v` shows PASS).

---

### Task 3: A pinned, verified OpenTofu

**Files:**
- Create: `internal/infrastructure/tofu.go`
- Test: `internal/infrastructure/tofu_test.go`

**Interfaces:**
- Produces:

```go
type Tofu struct {
	Dir       string
	Version   string
	BaseURL   string
	Checksums map[string]string
	Client    *http.Client
}

func PinnedTofu(toolsDir string) Tofu
func (t Tofu) Path(ctx context.Context) (string, error)
```

  `PinnedTofu` fills in the Global Constraints values, `Dir = toolsDir/tofu/<version>` and `http.DefaultClient`. The URL is `BaseURL + "/v<version>/tofu_<version>_<GOOS>_<GOARCH>.zip"`.

**Behaviour of `Path`:**
1. If `Dir/tofu` exists, its folder is `0700` and owned by the user, and the file is a regular file, return it. Otherwise continue.
2. No checksum for `runtime.GOOS + "_" + runtime.GOARCH`: `PREREQUISITE_MISSING`, "OpenTofu <version> is not available for <os>/<arch>." with the next step `Use macOS or Linux on amd64 or arm64, or WSL2 on Windows.`
3. Download into memory, capped at 200 MiB. A network error or a non-200 status is `REMOTE_UNREACHABLE`, retryable.
4. If the SHA-256 differs from the pinned value: `PREREQUISITE_MISSING`, "The downloaded OpenTofu did not match its pinned checksum." with the next step `Try again. If it keeps failing, report it: the download may have been tampered with.` Nothing is written.
5. Extract only the `tofu` entry. Write it to a temporary file in `Dir` with mode `0700`, sync it, and rename it to `Dir/tofu`. Create `Dir` and its parents with `0700`.

- [ ] **Step 1: Write the failing tests.** Each builds a zip in memory that holds a `tofu` shell script printing `fake`, serves it from `httptest`, and uses a `Tofu` with that `BaseURL`, its checksum under the current platform key, and `Dir` in `t.TempDir()`.

| Test | Assertion |
|---|---|
| `TestTofuDownloadsAndVerifies` | `Path` returns `Dir/tofu`; running it prints `fake`; its mode is `0700` |
| `TestTofuReusesTheVerifiedCopy` | a second `Path` makes no request |
| `TestTofuRefusesWrongChecksum` | the checksum is changed by one character: `PREREQUISITE_MISSING`; `Dir/tofu` does not exist, and nothing executable is left in `Dir` |
| `TestTofuUnsupportedPlatform` | `Checksums` is empty: `PREREQUISITE_MISSING`; no request |
| `TestTofuUnreachable` | the server answers 503: `REMOTE_UNREACHABLE`, retryable |
| `TestTofuRefusesSharedFolder` | `Dir` exists with mode `0755` and holds a `tofu` file: `Path` does not return it, and downloads again into a fresh, private copy. Ruling: redownloading is safe and needs no developer action. |
| `TestPinnedTofu` | the URL for `darwin_arm64` is the Global Constraints URL, and the checksum is `d39cfabd…3588` |

- [ ] **Step 2: Run them and watch them fail.** Run `go test ./internal/infrastructure`. Expected: compile error, `undefined: Tofu`.
- [ ] **Step 3: Implement `Tofu` and `PinnedTofu`.**
- [ ] **Step 4: Run `go test -race ./internal/infrastructure`.** Expected: `ok`.

---

### Task 4: Reading a plan

**Files:**
- Create: `internal/infrastructure/plan.go`
- Test: `internal/infrastructure/plan_test.go`, with fixtures in `internal/infrastructure/testdata/`

**Interfaces:**
- Produces: `func parsePlan(data []byte) (changes, drift []domain.ResourceChange, err error)`.

**Behaviour:**
- Reads `resource_changes` and `resource_drift` from `tofu show -json`. Each entry has `address`, `type` and `change.actions`.
- Actions become changes:
  - `["create"]`: `create`
  - `["update"]`: `update`
  - `["delete"]`: `delete`
  - `["delete","create"]` or `["create","delete"]`: `replace`
  - `["no-op"]` and `["read"]`: left out
  - anything else: `PROVISIONING_FAILED`, "OpenTofu planned an action getSpin does not understand: <actions> for <address>."
- Entries with `mode` `data` are left out.
- A file that is not valid JSON, or whose `format_version` major version is not `1`, is `PROVISIONING_FAILED`.
- The output is sorted by address.

- [ ] **Step 1: Write the failing tests.** Use small fixtures, written by hand in the shape of `tofu show -json`.

| Test | Fixture | Assertion |
|---|---|---|
| `TestParsePlanCreate` | `create.json`: the five AWS resources and one data source, all `create` or `read` | five `create` changes, sorted, no data source |
| `TestParsePlanNoChanges` | `noop.json`: every action `no-op` | changes and drift both empty, and nil |
| `TestParsePlanReplaceAndDelete` | both replace orders and one delete | `replace`, `replace`, `delete` |
| `TestParsePlanDrift` | `resource_drift` with one `update` | one drift entry; changes empty |
| `TestParsePlanRefusesUnknownAction` | `["forget"]` | `PROVISIONING_FAILED`; the message names the address |
| `TestParsePlanRefusesOtherFormat` | `format_version` `"2.0"`, and invalid JSON | `PROVISIONING_FAILED` for both |

- [ ] **Step 2: Run them and watch them fail.** Run `go test ./internal/infrastructure -run ParsePlan`. Expected: compile error, `undefined: parsePlan`.
- [ ] **Step 3: Implement `parsePlan`.**
- [ ] **Step 4: Run `go test -race ./internal/infrastructure`.** Expected: `ok`.

---

### Task 5: The runner

**Files:**
- Create: `internal/infrastructure/runner.go`
- Test: `internal/infrastructure/runner_test.go`, with a fake `tofu` written by the test

**Interfaces:**
- Consumes: `engine.Infrastructure`, `engine.InfrastructureModule`, `engine.InfrastructurePlan`, `engine.Site` (Task 1); `parsePlan` (Task 4); `command.Streamer` and `command.Exec`.
- Produces:

```go
type Runner struct {
	Tofu        interface{ Path(ctx context.Context) (string, error) }
	Module      engine.InfrastructureModule
	Folder      func(engine.CloudTarget) (string, error)
	PluginCache string
	Exec        command.Streamer
}

var _ engine.Infrastructure = Runner{}
```

`Folder` returns the project's `tofu/` folder (`state.Project.TofuDir()`). Bootstrap provides it in B5 and B6.

**Behaviour:**
- **Preparing** (all three calls):
  1. Remove `<tofu>/work` and copy `Module.Files` into it (folders `0700`, files `0600`).
  2. Run `init -input=false -lockfile=readonly -backend-config=path=<tofu>/terraform.tfstate` in `work`.
  3. Create `<tofu>/plans` with `0700`.
- **`Plan(ctx, target, purpose)`:**
  1. An invalid purpose is `INVALID_INPUT`.
  2. Create the ID `"plan_" + strings.ToLower(rand.Text())`.
  3. Run `plan -input=false -out=<tofu>/plans/<id>.tfplan -var <k>=<v>…`, with the variables sorted by name, plus `-destroy` for `PlanToDestroy`.
  4. Run `show -json <file>` and capture standard output.
  5. `Hash = domain.HashBytes(<file bytes>)`. `Changes` and `Drift` come from `parsePlan`.
- **`Apply(ctx, target, plan)`:**
  1. If `plan.PlanID` is invalid, or the file `<tofu>/plans/<id>.tfplan` is missing: `NOT_FOUND`.
  2. If the file's hash is not `plan.Hash`: `APPROVAL_MISMATCH`, "The saved infrastructure plan changed after it was approved." with the next step `Run getspin plan again.`, without running `apply`.
  3. Run `apply -input=false <file>`, then return `Site`.
  4. The plan file is left in place; the caller deletes it with `state.Lock.DeletePlan`.
- **`Site(ctx, target)`:**
  1. If `<tofu>/terraform.tfstate` is missing: `NOT_FOUND`, "The infrastructure for this project has not been created yet."
  2. Otherwise prepare, then run `output -json`. Every string output goes into `Outputs`, and `URL = Outputs["url"]`. An empty URL is `PROVISIONING_FAILED`.
- **Running a `tofu` command:**
  - Use `Exec.Stream` with the Global Constraints wrapper and environment, standard output into a buffer, and standard error into a buffer that keeps only the last 30 lines.
  - A `command.ExitError` is `PROVISIONING_FAILED`, "OpenTofu could not <plan|apply|read> the infrastructure.", with `Details: map[string]string{"output": <last lines>}`.
  - If that output contains `BucketAlreadyExists`, `BucketAlreadyOwnedByYou` or `AlreadyExists`, the message is instead "A resource with the same name already exists. getSpin does not take over resources it did not create." with the next step `Remove it or choose another project name.`
  - A cancelled context returns `ctx.Err()`.

**The fake `tofu`.** `fakeTofu(t)` writes a shell script to `t.TempDir()`. The script:
- appends `$PWD` and its arguments to a log file;
- for `init`, does nothing;
- for `plan`, writes `fake plan` to the `-out` path, and also writes `terraform.tfstate.backup` next to the state path;
- for `show`, prints the fixture named by `FAKE_SHOW`;
- for `apply`, writes `{}` to the state path;
- for `output`, prints `{"url":{"value":"https://d123.cloudfront.net","type":"string"},"bucket":{"value":"shop-123456789012","type":"string"}}`;
- exits with `FAKE_EXIT`, when that is set, for the command named in `FAKE_FAIL`.

The test's `Tofu` returns that path.

- [ ] **Step 1: Write the failing tests.**

| Test | Assertion |
|---|---|
| `TestPlanRunsInitThenPlan` | the log shows `init … -lockfile=readonly -backend-config=path=<tofu>/terraform.tfstate`, then `plan … -out=<tofu>/plans/plan_….tfplan` with `-var account_id=123456789012` first among the sorted vars, then `show -json`, all run in `<tofu>/work`; `PlanID` is valid; `Hash == domain.HashBytes([]byte("fake plan\n"))`; `Changes` match `create.json` |
| `TestPlanToDestroy` | the plan arguments include `-destroy` |
| `TestPlanRefusesUnknownPurpose` | `INVALID_INPUT`; no `tofu` call |
| `TestWorkFolderIsReplaced` | a stale file in `work` is gone after `Plan`, and the module files are there with `0600` |
| `TestApplyRunsTheSavedPlan` | after `Plan`, `Apply` runs `apply -input=false <that file>`, then `output -json`; `Site.URL == "https://d123.cloudfront.net"`, and `Outputs["bucket"] == "shop-123456789012"` |
| `TestApplyRefusesChangedPlan` | the plan file is rewritten after `Plan`: `APPROVAL_MISMATCH`; the log has no `apply` |
| `TestApplyUnknownPlan` | a valid but unknown plan ID: `NOT_FOUND` |
| `TestSiteBeforeCreation` | no state file: `NOT_FOUND`; no `tofu` call |
| `TestRunnerFilesArePrivate` | with the process umask set to `022` for the test (`syscall.Umask`, restored after), every file under `<tofu>` is `0600` and every folder `0700` after `Plan` and `Apply`, including `terraform.tfstate.backup` |
| `TestFailureIsProvisioningFailed` | `FAKE_FAIL=apply`, `FAKE_EXIT=1`, with standard error holding 40 lines: `PROVISIONING_FAILED`; `Details["output"]` has the last 30 lines |
| `TestExistingResourceIsNotAdopted` | standard error has `BucketAlreadyOwnedByYou`: the message says getSpin does not take over resources |
| `TestRunnerEnvironment` | the fake writes `env` to the log: `TF_IN_AUTOMATION=1`, `TF_INPUT=0`, `CHECKPOINT_DISABLE=1` and `TF_PLUGIN_CACHE_DIR=<cache>` are present |

- [ ] **Step 2: Run them and watch them fail.** Run `go test ./internal/infrastructure -run 'Plan|Apply|Site|Runner|Work|Failure|Existing'`. Expected: compile error, `undefined: Runner`.
- [ ] **Step 3: Implement `Runner`.**
- [ ] **Step 4: Run `go test -race ./internal/infrastructure`.** Expected: `ok`.

---

### Task 6: Live check against AWS

**Files:**
- Create: `internal/infrastructure/live_test.go`
- Modify: `Makefile`

**Interfaces:**
- Consumes: `PinnedTofu`, `Runner` (Tasks 3 and 5); `awscloud.Module` (Task 2).

- [ ] **Step 1: Write `TestInfrastructureLive`.** It is skipped unless `GETSPIN_TEST_AWS=1`, and reads `GETSPIN_TEST_AWS_ACCOUNT` and `GETSPIN_TEST_AWS_REGION`.
  1. Use the project `getspin-b3-` plus 6 random lowercase letters, with routing `spa` and framework `vite`.
  2. Use `PinnedTofu(t.TempDir())`, so the real download is tested too, and a `tofu` folder in `t.TempDir()`.
  3. Register cleanup first. It plans `PlanToDestroy` and applies it, even when the test fails. If the cleanup fails, it logs the project name.
  4. `Plan` gives 5 `create` changes and no drift. `Apply` gives a `Site` whose URL starts with `https://` and ends with `.cloudfront.net`, and whose `Outputs` have `bucket`, `distribution_id`, `kvs_arn` and `function_name`.
  5. **`Plan` again: no changes and no drift.** This is B3's done-condition.
  6. `Site` returns the same URL.
  7. `PlanToDestroy`, then `Apply`. After that, `Plan` again shows 5 `create` changes.
  8. Every file under the `tofu` folder is `0600`.
- [ ] **Step 2: Extend `check-aws`.**

```make
check-aws:
	GETSPIN_TEST_AWS=1 go test -race -count=1 -run Live -v -timeout 60m ./internal/awscloud ./internal/infrastructure
```

- [ ] **Step 3: Run the whole check.** Run `make check`. Expected: exit 0, with `internal/infrastructure` listed as `ok`.
- [ ] **Step 4: Run against the real account.** Run `AWS_PROFILE=getspin-dev GETSPIN_TEST_AWS_ACCOUNT=<account> GETSPIN_TEST_AWS_REGION=ap-south-1 make check-aws`. It creates and deletes a CloudFront distribution, which takes several minutes each way and costs a few cents at most.
  Expected: `--- PASS: TestIdentifyLive` and `--- PASS: TestInfrastructureLive`.
  Afterwards, confirm that `aws resourcegroupstaggingapi get-resources --tag-filters Key=managed-by,Values=getspin` lists no `getspin-b3-` resources.
