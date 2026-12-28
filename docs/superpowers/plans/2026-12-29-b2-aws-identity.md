# B2 AWS Login, Account and Permission Checks Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** `getspin connect aws` checks the developer's existing AWS login against the account and region in `getspin.yaml`. A missing login, an expired session and a different account each stop with a clear error, and later tasks get a best-effort check of which AWS actions are denied.

**Architecture:**
- `internal/engine/provider.go` adds the shared provider types from design section 6: `CloudTarget`, `NewCloudTarget`, `CloudIdentity` and a first `CloudAdapter` with only `Provider`, `Services` and `Identity`. Later tasks add the other fields when their interfaces exist.
- The new package `internal/awscloud` implements `CloudIdentity` with the AWS SDK for Go v2. Credentials come only from the SDK's default chain (`AWS_PROFILE`, shared config, environment), with the EC2 instance metadata lookup turned off.
- `internal/bootstrap` answers `Engine.CheckCloudAuth` for real by loading `getspin.yaml` and calling the adapter. It is no longer in `unfinished`.

**Tech Stack:** Go 1.27; `github.com/aws/aws-sdk-go-v2` modules `config`, `feature/ec2/imds`, `service/sts` and `service/iam`; `github.com/aws/smithy-go` for API error codes; `net/http/httptest` for a fake AWS endpoint.

**Spec:**
- `docs/superpowers/specs/2026-12-27-state-layout-and-provider-contracts-design.md`, sections 6.1, 6.2, 6.3 and 7. It is binding.
- `getspin-product-scope-requirements.md` revision 11: §11.6 (permissions), §13 row "Stolen cloud credentials", task B2 in §16.

**Out of scope:**
- The list of actions to check. B3's modules supply `SetupPermissions` and `ReleasePermissions`, and B5 calls `MissingPermissions` with them.
- `providertest` and a simulated `CloudIdentity`. Ruling: the design gives every interface a shared contract suite, but with one interface and one real implementation the suite would only duplicate the `awscloud` tests. It starts in B4, when the release interfaces arrive, and `CloudIdentity` joins it then. Cost if wrong: one extra file to move later.
- `ListCloudProviders` stays unfinished. It needs the full adapter.

## Global Constraints

- `internal/awscloud` imports only `domain` and `engine` from getSpin. The design also allows `artifact`; it is added in B4 when it is first needed.
- `internal/engine` still imports only `domain`.
- Errors shown to people are `*domain.Error` with existing codes only: `AUTH_REQUIRED`, `AUTH_EXPIRED`, `ACCOUNT_MISMATCH`, `REMOTE_UNREACHABLE`, `INVALID_INPUT`. No new codes.
- getSpin never reads, stores, logs or prints access keys or session tokens. Error messages and `Details` hold only the profile name, account IDs and ARNs.
- The EC2 instance metadata lookup is disabled (`config.WithEC2IMDSClientEnableState(imds.ClientDisabled)`), so a machine with no login fails at once instead of waiting on a network timeout.
- No account IDs, distribution domains or IAM user names from the real AWS account go into committed files. Tests use `123456789012` and `210987654321`.
- No code comments, except one terse line where something cannot be inferred from the code.
- Tests use the standard `testing` package and run with `-race`. Tests that set environment variables use `t.Setenv` and therefore do not call `t.Parallel`.
- Commit only when the developer asks.

## Review Focus

1. **`AWS_PROFILE` names a profile that does not exist.** `LoadDefaultConfig` itself fails. It must be `AUTH_REQUIRED` and name the profile, not an internal error (Task 2, `TestIdentifyUnknownProfile`).
2. **A profile exists but its login no longer works**, for example an `aws login` session whose refresh has expired. Credential retrieval fails before AWS is called. It must be `AUTH_EXPIRED` with `aws login --profile <name>` as the next step (Task 2, `TestIdentifyBrokenLogin`).
3. **Environment keys with a session token** are temporary even though the SDK reports `CanExpire` false. They must not trigger the permanent-keys warning (Task 2, `TestIdentifyEnvironmentSessionIsTemporary`).
4. **An SSO or `aws login` role session** has an `assumed-role` caller ARN, which the IAM policy simulator does not accept. `MissingPermissions` must look up the role's full ARN, including its path, before simulating (Task 3, `TestMissingPermissionsResolvesRolePath`).
5. **The developer may not call the policy simulator at all.** An `AccessDenied` from IAM must give no answer (nil, nil), not an error and not "every action is denied" (Task 3, `TestMissingPermissionsUncertain`).

---

### Task 1: Provider contracts in `engine`

**Files:**
- Create: `internal/engine/provider.go`
- Test: `internal/engine/provider_test.go`

**Interfaces:**
- Produces:

```go
type CloudTarget struct {
	domain.PlanTarget
	Project     string
	Environment string
	Routing     domain.Routing
	Framework   domain.Framework
}

func NewCloudTarget(cfg domain.Config) CloudTarget

type CloudIdentity interface {
	Identify(ctx context.Context, target CloudTarget) (CloudAuth, error)
	MissingPermissions(ctx context.Context, target CloudTarget, actions []string) ([]string, error)
}

type CloudAdapter struct {
	Provider domain.Provider
	Services []string
	Identity CloudIdentity
}
```

`CloudTarget.Validate()` is the promoted `domain.PlanTarget.Validate`, which returns `domain.Issues`.

- [ ] **Step 1: Write the failing test**

`TestNewCloudTarget` builds a `domain.Config` literal with provider `aws`, account `123456789012`, region `ap-south-1`, project `shop`, framework `vite`, routing `spa`. Assert that the result equals

```go
engine.CloudTarget{
	PlanTarget:  domain.PlanTarget{Provider: domain.ProviderAWS, AccountID: "123456789012", Region: "ap-south-1"},
	Project:     "shop",
	Environment: domain.EnvironmentProduction,
	Routing:     domain.RoutingSPA,
	Framework:   domain.FrameworkVite,
}
```

- [ ] **Step 2: Run it and watch it fail**

Run: `go test ./internal/engine -run TestNewCloudTarget`
Expected: FAIL to compile, `undefined: engine.CloudTarget`.

- [ ] **Step 3: Implement the types and `NewCloudTarget` in `internal/engine/provider.go`**

- [ ] **Step 4: Run it and watch it pass**

Run: `go test ./internal/engine`
Expected: `ok`.

---

### Task 2: `awscloud.Identity.Identify`

**Files:**
- Create: `internal/awscloud/identity.go` (type `Identity`, `Identify`, the SDK config loader)
- Create: `internal/awscloud/errors.go` (turns SDK errors into `*domain.Error`)
- Create: `internal/awscloud/fake_test.go` (the fake AWS endpoint, shared by Task 3)
- Test: `internal/awscloud/identity_test.go`
- Modify: `internal/architecture_test.go` (add `"awscloud": {"domain", "engine"}`)
- Modify: `go.mod`, `go.sum`

**Interfaces:**
- Consumes: `engine.CloudTarget`, `engine.CloudAuth`, `engine.CloudIdentity` (Task 1).
- Produces: `type Identity struct{}` with `func (Identity) Identify(ctx context.Context, target engine.CloudTarget) (engine.CloudAuth, error)`. The `engine.CloudIdentity` assertion is added in Task 3.

**Behaviour, in order:**
1. If `target.Validate()` has issues, return them as `INVALID_INPUT`, the same way `engine` input validation does elsewhere.
2. Load the SDK configuration with `config.LoadDefaultConfig(ctx, config.WithRegion(target.Region), config.WithEC2IMDSClientEnableState(imds.ClientDisabled))`. The profile is `AWS_PROFILE`, or `default` when it is unset. Any load error is `AUTH_REQUIRED`: "AWS profile <name> is not set up." with the next step `Run aws login --profile <name>, or set AWS_PROFILE to a profile that exists.`
3. `cfg.Credentials.Retrieve(ctx)`. On an error:
   - If no credential source is configured, it is `AUTH_REQUIRED`: "No AWS login found." with the next step `Run aws login --profile <name> and set AWS_PROFILE to that profile.`. That means `AWS_ACCESS_KEY_ID` is unset and `config.LoadSharedConfigProfile(ctx, <name>)` reports the profile does not exist.
   - Otherwise it is `AUTH_EXPIRED`: "The AWS login for profile <name> has expired or no longer works." with the next step `Run aws login --profile <name>.`
   - Keep the SDK error as `Err`. Never put it in `Message`.
4. Call STS `GetCallerIdentity`. On an error:
   - If `ctx.Err() != nil`, return `ctx.Err()`.
   - API error codes `ExpiredToken`, `ExpiredTokenException`, `RequestExpired`: `AUTH_EXPIRED`, as in step 3.
   - `InvalidClientTokenId`, `SignatureDoesNotMatch`, `UnrecognizedClientException`, `AccessDenied`: `AUTH_REQUIRED`: "AWS did not accept the credentials of profile <name>." with the step 3 next step.
   - Any other failure, including no `smithy.APIError`: `REMOTE_UNREACHABLE`: "Could not reach AWS to check the login." with the next step `Check the internet connection and try again.` Ruling: this code lives in the "source" exit group, but it is the only existing retryable "could not reach" code, and adding a code is out of scope. Cost if wrong: exit code 5 instead of 4 for a network failure.
5. If the returned account is not `target.AccountID`, return `ACCOUNT_MISMATCH`: "Profile <name> is signed in to AWS account <actual>, but getspin.yaml deploys to <expected>." with the next step `Set AWS_PROFILE to a profile for account <expected>, or correct target.account_id.` and `Details: map[string]string{"expected": …, "actual": …, "profile": …}`.
6. Return `engine.CloudAuth{Provider: aws, AccountID, Region: target.Region, Identity: <caller ARN>, ExpiresAt: creds.Expires if creds.CanExpire else zero, UsesPermanentKeys: !creds.CanExpire && creds.SessionToken == ""}`.

**The fake AWS endpoint (`fake_test.go`):**
- `func fakeAWS(t *testing.T, handle func(action string, form url.Values) (status int, body string)) *httptest.Server` starts a server that parses the form, calls `handle` with the `Action` field, and writes the XML. It also sets `AWS_ENDPOINT_URL` to its URL, `AWS_MAX_ATTEMPTS=1` and `AWS_EC2_METADATA_DISABLED=true`.
- `func profileFiles(t *testing.T, config, credentials string)` writes both files into `t.TempDir()`, sets `AWS_CONFIG_FILE` and `AWS_SHARED_CREDENTIALS_FILE`, and clears `AWS_PROFILE`, `AWS_ACCESS_KEY_ID`, `AWS_SECRET_ACCESS_KEY` and `AWS_SESSION_TOKEN` with `t.Setenv(name, "")`.
- `func credentialProcess(t *testing.T, output string, exit int) string` writes an executable shell script into `t.TempDir()` that prints `output` and exits with `exit`, and returns its path for a `credential_process =` line.
- `const callerXML` is a `GetCallerIdentityResponse` for account `123456789012`, ARN `arn:aws:iam::123456789012:user/dev`. `func stsError(code string) string` is an STS `ErrorResponse` with that code, served with status 400 (403 for `ExpiredToken`).

- [ ] **Step 1: Write the failing tests**

Use the target `123456789012` / `us-east-1`. Each test sets up the profile files and the fake endpoint first.

| Test | Setup | Assertion |
|---|---|---|
| `TestIdentifyStaticKeys` | credentials file `[dev]` with static keys; `AWS_PROFILE=dev`; STS answers `callerXML` | `AccountID` `123456789012`, `Region` `us-east-1`, `Identity` the ARN, `UsesPermanentKeys` true, `ExpiresAt` zero |
| `TestIdentifyTemporaryLogin` | config `[profile dev]` with `credential_process` printing `{"Version":1,"AccessKeyId":"AKID","SecretAccessKey":"s","SessionToken":"t","Expiration":"<now+1h, RFC 3339>"}` | `UsesPermanentKeys` false; `ExpiresAt` equal to that time |
| `TestIdentifyEnvironmentSessionIsTemporary` | no profile; `AWS_ACCESS_KEY_ID`, `AWS_SECRET_ACCESS_KEY`, `AWS_SESSION_TOKEN` set | `UsesPermanentKeys` false |
| `TestIdentifyNoLogin` | empty files; nothing set | `domain.HasCode(err, CodeAuthRequired)`; the fake server got no request |
| `TestIdentifyUnknownProfile` | empty files; `AWS_PROFILE=missing` | `AUTH_REQUIRED`; `NextStep` contains `aws login --profile missing` |
| `TestIdentifyBrokenLogin` | `[profile dev]` with a `credential_process` that exits 1 | `AUTH_EXPIRED`; `NextStep` is `Run aws login --profile dev.` |
| `TestIdentifyExpiredSession` | static keys; STS answers `stsError("ExpiredToken")` | `AUTH_EXPIRED` |
| `TestIdentifyRejectedKeys` | static keys; STS answers `stsError("InvalidClientTokenId")` | `AUTH_REQUIRED` |
| `TestIdentifyWrongAccount` | static keys; target account `210987654321` | `ACCOUNT_MISMATCH`; `Details` has expected `210987654321` and actual `123456789012` |
| `TestIdentifyUnreachable` | static keys; `AWS_ENDPOINT_URL` set to a closed server's URL | `REMOTE_UNREACHABLE`, retryable |
| `TestIdentifyInvalidTarget` | target region `""` | `INVALID_INPUT`; the fake server got no request |
| `TestIdentifyNeverShowsSecrets` | static keys with secret `do-not-show`; every failing case above | neither `err.Error()` nor `fmt.Sprint(Details)` contains `do-not-show` or the access key ID |

- [ ] **Step 2: Run them and watch them fail**

Run: `go test ./internal/awscloud`
Expected: FAIL to compile, `undefined: Identity`.

- [ ] **Step 3: Add the dependencies**

Run: `go get github.com/aws/aws-sdk-go-v2/config github.com/aws/aws-sdk-go-v2/feature/ec2/imds github.com/aws/aws-sdk-go-v2/service/sts github.com/aws/smithy-go`
Expected: `go.mod` lists them as direct requirements.

- [ ] **Step 4: Implement `Identify` and the error mapping, and add `awscloud` to the architecture allowlist**

- [ ] **Step 5: Run them and watch them pass**

Run: `go test -race ./internal/awscloud ./internal`
Expected: `ok` for both.

---

### Task 3: `awscloud.Identity.MissingPermissions`

**Files:**
- Create: `internal/awscloud/permissions.go`
- Test: `internal/awscloud/permissions_test.go`
- Modify: `go.mod`, `go.sum` (add `service/iam`)
- Modify: `docs/superpowers/specs/2026-12-27-state-layout-and-provider-contracts-design.md` §7: add `service/iam` to the SDK list, "for the policy simulator in `MissingPermissions`".

**Interfaces:**
- Consumes: `Identify`'s config loading and `GetCallerIdentity` (Task 2). Reuse them; do not load the configuration twice.
- Produces: `func (Identity) MissingPermissions(ctx context.Context, target engine.CloudTarget, actions []string) ([]string, error)` and `var _ engine.CloudIdentity = Identity{}`.

**Behaviour:**
1. No actions: return nil, nil without calling AWS.
2. Find the caller exactly as `Identify` does. Every error from that step, including `ACCOUNT_MISMATCH`, is returned unchanged, because those are real problems, not uncertainty.
3. Turn the caller ARN into the principal to simulate:
   - `arn:<partition>:iam::<account>:user/...`: used as it is.
   - `arn:<partition>:iam::<account>:root`: return nil, nil. The root user is never denied by its own account's policies.
   - `arn:<partition>:sts::<account>:assumed-role/<role>/<session>`: IAM `GetRole(<role>)`, then use `Role.Arn`, which includes the path that SSO roles have.
   - Anything else, such as a federated user: nil, nil.
4. `SimulatePrincipalPolicy` with `PolicySourceArn` and `ActionNames: actions`, through the SDK paginator. Every result whose `EvalDecision` is not `allowed` is missing. Return them in the order AWS returned them, each at most once.
5. Any error in steps 3 and 4 is uncertainty: return nil, nil. If `ctx.Err() != nil`, return `ctx.Err()` instead.

The fake needs these XML responses, written in `permissions_test.go`: a `GetRoleResponse` whose `Role.Arn` is `arn:aws:iam::123456789012:role/aws-reserved/sso.amazonaws.com/AWSReservedSSO_Dev_abc`, a `SimulatePrincipalPolicyResponse` with `IsTruncated` and `Marker` for the paginated test, and an IAM `ErrorResponse` with code `AccessDenied`.

- [ ] **Step 1: Write the failing tests**

All use static keys from Task 2's helpers, with the caller ARN varied per test.

| Test | Fake answers | Assertion |
|---|---|---|
| `TestMissingPermissionsNone` | simulator: all `allowed` | nil |
| `TestMissingPermissionsDenied` | `s3:PutObject` allowed; `cloudfront:CreateDistribution` `implicitDeny`; `iam:PassRole` `explicitDeny` | `[cloudfront:CreateDistribution iam:PassRole]` |
| `TestMissingPermissionsPaginates` | the first page is truncated with a marker; the second has one denied action | that action is returned; the second request carried the marker |
| `TestMissingPermissionsResolvesRolePath` | caller `arn:aws:sts::123456789012:assumed-role/AWSReservedSSO_Dev_abc/dev` | `GetRole` got `RoleName=AWSReservedSSO_Dev_abc`; the simulator got `PolicySourceArn` equal to the role ARN with its path |
| `TestMissingPermissionsUncertain` | the simulator answers `AccessDenied` | `nil, nil` |
| `TestMissingPermissionsRoleUnknown` | `GetRole` answers `AccessDenied` | `nil, nil`; the simulator was not called |
| `TestMissingPermissionsRoot` | caller `arn:aws:iam::123456789012:root` | `nil, nil`; IAM was not called |
| `TestMissingPermissionsNoActions` | (none) | `nil, nil`; no request at all |
| `TestMissingPermissionsWrongAccount` | target `210987654321` | `ACCOUNT_MISMATCH` |

- [ ] **Step 2: Run them and watch them fail**

Run: `go test ./internal/awscloud -run MissingPermissions`
Expected: FAIL to compile, `Identity has no field or method MissingPermissions`.

- [ ] **Step 3: Add the dependency**

Run: `go get github.com/aws/aws-sdk-go-v2/service/iam`

- [ ] **Step 4: Implement `MissingPermissions`, add the interface assertion, and update design §7**

- [ ] **Step 5: Run them and watch them pass**

Run: `go test -race ./internal/awscloud`
Expected: `ok`.

---

### Task 4: Real `CheckCloudAuth`, and a check against real AWS

**Files:**
- Create: `internal/awscloud/adapter.go`
- Create: `internal/bootstrap/cloud.go`
- Create: `internal/bootstrap/cloud_test.go`
- Create: `internal/awscloud/live_test.go`
- Modify: `internal/bootstrap/bootstrap.go` (`developmentEngine` embeds `cloudAuth`)
- Modify: `internal/bootstrap/unfinished.go` (remove `CheckCloudAuth`)
- Modify: `internal/architecture_test.go` (bootstrap adds `"awscloud"`)
- Modify: `Makefile` (add `check-aws`)

**Interfaces:**
- Consumes: `engine.NewCloudTarget`, `engine.CloudAdapter` (Task 1); `awscloud.Identity` (Tasks 2 and 3).
- Produces:
  - `func awscloud.Adapter() engine.CloudAdapter`, returning `{Provider: domain.ProviderAWS, Services: []string{domain.ServiceS3CloudFront}, Identity: Identity{}}`.
  - `type cloudAuth struct{ adapter engine.CloudAdapter }` in bootstrap, with `CheckCloudAuth(ctx, projectRoot string) (engine.CloudAuth, error)`: `engine.ValidateRoot`, then `config.Load(workspace.ConfigPath(projectRoot))`, then `adapter.Identity.Identify(ctx, engine.NewCloudTarget(cfg))`. `New("")` builds `developmentEngine` with `cloudAuth{awscloud.Adapter()}`. The simulated engine does not change.

- [ ] **Step 1: Write the failing tests**

In `internal/bootstrap/cloud_test.go`:
- `TestCheckCloudAuthNeedsConfig`: an empty temporary folder gives `CONFIG_MISSING`.
- `TestCheckCloudAuthUsesTheAdapter`: a temporary folder containing `testdata/config/valid/static-minimal.yaml`, copied as `getspin.yaml`, and a `cloudAuth` whose adapter has a stub `CloudIdentity` that records the target. The stub's target has account `123456789012`, region `us-east-1`, routing `multi_page`, and its `CloudAuth` is returned unchanged.
- `TestDevelopmentEngineChecksCloudAuth`: `New("")`, then `CheckCloudAuth` on that folder with empty AWS profile files (`AWS_CONFIG_FILE` and `AWS_SHARED_CREDENTIALS_FILE` pointing at empty temp files, the key variables cleared, `AWS_EC2_METADATA_DISABLED=true`). Expected: `AUTH_REQUIRED`, not the "not available in this development version" error.

In `internal/awscloud/live_test.go`, skipped unless `GETSPIN_TEST_AWS=1`, `TestIdentifyLive` reads `GETSPIN_TEST_AWS_ACCOUNT` and `GETSPIN_TEST_AWS_REGION`. It checks that `Identify` returns that account, and that the target account `000000000000` gives `ACCOUNT_MISMATCH`.

- [ ] **Step 2: Run them and watch them fail**

Run: `go test ./internal/bootstrap`
Expected: FAIL to compile, `undefined: cloudAuth`.

- [ ] **Step 3: Implement the adapter and `cloudAuth`, wire them into `New`, remove the stub, and update the allowlist**

Add this target to the `Makefile`:

```make
# Checks the AWS login against a real account. Set AWS_PROFILE, GETSPIN_TEST_AWS_ACCOUNT and GETSPIN_TEST_AWS_REGION.
check-aws:
	GETSPIN_TEST_AWS=1 go test -race -count=1 ./internal/awscloud
```

- [ ] **Step 4: Run the whole check**

Run: `make check`
Expected: exit 0; `ok` for every package, including `internal/awscloud` and `internal/bootstrap`.

- [ ] **Step 5: Check against the real account**

Run, with values that stay out of committed files:
`AWS_PROFILE=getspin-dev GETSPIN_TEST_AWS_ACCOUNT=<account> GETSPIN_TEST_AWS_REGION=<region> make check-aws`
Expected: `ok getspin/internal/awscloud`, with `TestIdentifyLive` run and not skipped (`-v` shows `--- PASS: TestIdentifyLive`).

Then, in a temporary project folder whose `getspin.yaml` names that account, run `AWS_PROFILE=getspin-dev ./bin/getspin connect aws`.
Expected: `Connected to AWS account <account> in <region> as arn:…`, with no permanent-keys warning. Run it again with `AWS_PROFILE=does-not-exist` and expect exit code 4 with `aws login --profile does-not-exist` in the next step.
