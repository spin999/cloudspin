# B5–B9 Real Deployment Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** `getspin deploy`, `rollback`, `destroy`, `unlock` and `state export`/`import` work against real AWS, by replacing every `unfinished` engine method with a real engine.

**Architecture:**
- **`internal/planner`** is pure. It assembles a `domain.DeploymentPlan` from the facts gathered and computes the cost estimate.
- **`internal/orchestrator`** is the real `engine.Deployments`, `engine.Releases` and `engine.State`, plus the stored approval authority. It runs long work in a background goroutine that holds the project lock and writes every stage, log line and outcome to B1's records. Its dependencies are interfaces wired by `bootstrap`: the source checks, the builder, the AWS adapter, OpenTofu and verification.
- **`awscloud`** gains `Finder`, which finds managed resources (design §6.7), and `ReleaseStore.Delete`.
- **`state`** gains approval lookup by subject hash, a stored branch check, and a backup format.

**Tech Stack:** Go 1.27, modernc SQLite (B1), AWS SDK v2 (`s3`, `cloudfront`, `resourcegroupstaggingapi`), `crypto/aes` + `golang.org/x/crypto/scrypt`.

**Spec:**
- Requirements §4.4, §9.2–§9.6, §10.1, §10.3, §11.2–§11.5, §12 (revision 14).
- Design `docs/superpowers/specs/2026-12-27-state-layout-and-provider-contracts-design.md` §4.3, §4.4, §5, §6.5–§6.7, §7.

## Global Constraints

- **Lock (design §4.4):**
  - `CreatePlan`, `StartDeployment`, `ResolveBranchMove`, `Rollback`, `Destroy`, `ClearStaleLock`, `ImportState` and `ExportState` take the lock for their whole run, including their background part. `PLANNED` holds no lock.
  - Every command that takes the lock first calls `Lock.Interrupted`. A blocking deployment stops it with `OUTCOME_UNKNOWN` and the next step `getspin unlock`.
- **Order (§9.4):** check the source, then the cloud login and permissions, then build, then plan, then provision, upload, check the branch, publish and verify.
- **Approvals (§4.4):**
  - They are stored in `records.db`. A plan approval's subject is `domain.NewDeploySubject(plan)`, and `plan.Hash()` covers the account, region, commit, artifact checksum and OpenTofu plan hash.
  - Using an approval happens in the same transaction as the move to `APPROVED` (`Lock.Approve`), or as `CreateDeployment` for rollback and destroy.
  - Pull request approvals stay in Person A's in-memory store. A composite authority serves both.
- **Fail closed:** every background run ends in a finished state, including after a panic. An unknown outcome is `NEEDS_ATTENTION`, never success.
- **The live release ID** in the records advances only after verification (§9.6).
- **OpenTofu state** is copied to `tofu/history/<UTC time>-<deployment id>.tfstate` before every apply or destroy. The newest 20 copies are kept (§4.3).
- **Retention (§12):** keep the newest 10 successful releases, and never remove the live release or the one before it. Cleanup runs only after a successful deployment, and a cleanup failure does not fail the deployment.
- **Backups (§9.2):**
  - Encrypted with AES-256-GCM, using a key derived with scrypt (N=2^15, r=8, p=1) from the passphrase.
  - A backup inside a Git repository is refused.
  - Import compares the backup with `Finder.Managed` and refuses to replace existing records.
- Project rules: no code comments, enums for fixed sets, YAGNI. Tests are written first, and everything runs with `-race`.

## Review Focus

1. **A crash or Ctrl-C at any stage leaves a record that the next run can settle.** In particular, a background goroutine whose process dies leaves `PROVISIONING`, `PUBLISHING` or `VERIFYING` behind, and `unlock` must settle it as in design §4.4 (Task 6, `TestUnlockSettles*`).
2. **An approval is used for a different plan, used twice, or used after it expires.** Each must be refused, and each refusal must come with a new request (Task 2, `TestStartDeploymentApproval*`).
3. **Another machine deployed in between.** The live pointer no longer matches the local record, so the deployment fails with `LIVE_RELEASE_CHANGED` before anything is published (Task 3, `TestDeployStopsWhenLiveChangedElsewhere`).
4. **No local state, but AWS already has this project's resources.** It must stop with `STATE_MISSING` and the list, and never create a duplicate set (Task 4, `TestFirstDeployRefusesExistingResources`).
5. **Cleanup and destroy must never delete a shared file that a kept release still lists.** Destroy deletes only what the records and the bucket's release records name (Task 7, `TestCleanupKeepsSharedFilesInUse`; Task 8).

---

### Task 1: Planner and cost estimate (B5)

**Files:** create `internal/planner/planner.go` and `internal/planner/planner_test.go`. Allow `planner: {domain, engine}`.

**Produces:** `planner` takes plain values and imports no `state`:
```go
type Facts struct {
	PlanID           domain.PlanID
	Now              time.Time
	Config           domain.Config
	Repository       string
	Commit           domain.Commit
	LiveRelease      domain.ReleaseID
	LiveCommit       domain.CommitSHA
	CommitsSinceLive []domain.Commit
	Excluded         []string
	RolledBack       bool
	Artifact         domain.ArtifactManifest
	Network          domain.NetworkMode
	Infrastructure   engine.InfrastructurePlan
	Required         []string
	Missing          []string
	Warnings         []string
}
func Plan(f Facts) (domain.DeploymentPlan, error)
func Cost(artifactBytes int64) domain.CostEstimate
```
- **The plan's kind** is `PlanInfrastructure` when `Infrastructure.Changes` is not empty, and `PlanReleaseOnly` otherwise. In the release-only case `InfrastructurePlanHash` and `Resources` are empty.
- **Drift** entries become warnings: "Changed outside getSpin: <address> (<action>)".
- **`Cost`:** currency USD. The monthly amount uses public list prices for S3 storage, 1 GB of CloudFront transfer and 1 million requests, plus the KeyValueStore. The assumptions are listed. The plan's `Validate` must pass.
- **Tests:**
  - `TestFirstDeploymentIsInfrastructure`
  - `TestReleaseOnlyHasNoHash`
  - `TestDriftBecomesWarning`
  - `TestCostHasAssumptions`
  - `TestPlanValidates`
  - `TestHashChangesWithCommitAndArtifact`

### Task 2: Stored approvals (B5)

**Files:**
- `internal/state/approvals.go`: add `(p *Project) ApprovalsFor(hash string) ([]domain.Approval, error)`, which returns unused approvals, newest first.
- Create `internal/orchestrator/approvals.go`, `internal/orchestrator/approvals_test.go`.

**Produces:**
- `type Approvals struct{ Store state.Store; Now func() time.Time; NewID func() string; Memory *approval.Memory }`. It implements `engine.ApprovalAuthority`:
  - `Request` and `Approve` look in the project's records first, found through `getspin.yaml` at the root, then in `Memory`.
  - `Approve` records the approval with `ExpiresAt = now + domain.ApprovalLifetime`.
- `func (a Approvals) require(p *state.Project, subject domain.Subject) (domain.ApprovalID, error)`:
  - Returns an unused approval that permits the subject.
  - Otherwise it saves a new request and returns `domain.NewApprovalError(reason, request)`. The reason is the most specific one found: `APPROVAL_EXPIRED`, then `APPROVAL_USED`, then `APPROVAL_METHOD_NOT_ALLOWED`, and otherwise `APPROVAL_REQUIRED`.
- **Tests:**
  - `TestApproveFromAnotherProcessIsSeen`: two `Approvals` values on the same store.
  - `TestApprovalForAnotherPlanIsRefused`
  - `TestApprovalUsedOnce`
  - `TestExpiredApprovalAsksAgain`
  - `TestFlagApprovesOnlyRoutine`
  - `TestPullRequestApprovalsStillWork` (falls back to Memory)

### Task 3: Orchestrator, planning and deploying (B5 + B6)

**Files:**
- Create `internal/orchestrator/engine.go` (types and wiring), `plan.go` (CreatePlan, Plan), `deploy.go` (StartDeployment, the run, ResolveBranchMove), `status.go` (DeploymentStatus, Logs, ListReleases, CheckSource, ListCloudProviders), `fakes_test.go` and `deploy_test.go`.
- `internal/state`: migration `002_branch_check.sql` adds `deployments.branch_check TEXT NOT NULL DEFAULT ''`, carried by `Deployment.BranchCheck *domain.BranchCheck`.
- `internal/publish/publish.go`: `Request.Switched func()`, called after the pointer shows the new release and before verifying.
- Allow `orchestrator: {approval, artifact, build, domain, engine, planner, publish, sandbox, state, verify, workspace, config}`.

**Dependencies:**
```go
type Source interface {
	engine.SourceChecks
	Config(ctx context.Context, projectRoot string, commit domain.CommitSHA) (domain.Config, error)
	Commits(ctx context.Context, projectRoot string, from, to domain.CommitSHA) ([]domain.Commit, error)
}
type Builder interface {
	Build(ctx context.Context, req build.Request) (build.Result, error)
}
type Engine struct {
	Store     state.Store
	Source    Source
	Builder   Builder
	Cloud     engine.CloudAdapter
	Tofu      func(tofuDir string) engine.Infrastructure
	Verifier  publish.Verifier
	Approvals Approvals
	Now       func() time.Time
	NewID     func() string
	Version   string
	Wait      func()
}
```
`Wait` is nil in production. Tests use the `Engine.idle` wait group, which a test helper waits on until the background runs end.

**`CreatePlan`, synchronous part:**
1. Validate, `source.Locate`, load `getspin.yaml` for the key, open the project, take the lock (purpose plan), check `Interrupted`.
2. `Inspect`. Local changes without `IgnoreLocalChanges` are `LOCAL_CHANGES`. A situation of `OperationInProgress` is not an error here, because the remote branch is deployed.
3. Create the deployment in `CHECKING_SOURCE` and return its ID.

**`CreatePlan`, background part:**
1. Read the config at the remote head. Its project, account and region must match the working tree's, otherwise the outcome is `CONFIG_INVALID`.
2. `CheckRegion`, `Identify`, then `MissingPermissions` for the setup and release permissions.
3. If the head is the live commit, the outcome is `NO_CHANGE`.
4. `BUILDING`: `Builder.Build`, with the log going to `AppendLog`.
5. If there is no OpenTofu state and no live release, the missing-state check runs (Task 4).
6. `Tofu.Plan(PlanToApply)`, then `planner.Plan`. The plan ID is the OpenTofu plan ID.
7. `SavePlan` with `ExpiresAt = now + ApprovalLifetime`, `UpdateDeployment`, then `PLANNED`.
- Any error ends the deployment as `FAILED` with `Failure{Stage, payload}`.

**`StartDeployment`:**
1. Take the lock, check `Interrupted`, load the saved plan. The deployment must be `PLANNED`, otherwise `NOT_FOUND`.
2. `require` a deploy approval, then `Lock.Approve`, then run in the background.

**The background run:**
1. The local live release must equal `plan.BasedOnReleaseID`. Then `Pointer.Read` must show it too, otherwise `FAILED` with `LIVE_RELEASE_CHANGED`.
2. **An infrastructure plan:** `PROVISIONING`, copy the state to history, then `Apply`. Set `LastInfrastructureChangeAt`. Otherwise read `Site`.
3. `UPLOADING`: `Releases.Upload`, logging progress at most once per 10%.
4. `CheckBranch`. If the branch moved, save the branch check and move to `AWAITING_DECISION`, and the run ends there.
5. `PUBLISHING`, then `publish.Publish` with `Switched` moving to `VERIFYING`. The outcome maps like this:
   - Success: `SaveRelease` (verified now), then `Succeed`, then cleanup (Task 7).
   - `VERIFICATION_FAILED` and restored: `REVERTED`.
   - `VERIFICATION_FAILED` on a first deployment: save the release as unverified, and set `live_release_id` through a new `Lock.SetLive`, because the pointer shows it. Then `FAILED`.
   - `OUTCOME_UNKNOWN`: `NEEDS_ATTENTION`.
   - Any other error: `FAILED`.

**`ResolveBranchMove`:** take the lock. `PublishApproved` requires `BranchMovedSubject` and continues from step 5. `Rebuild` and `CancelDeployment` move to `CANCELLED`.

**Status:**
- `DeploymentStatus` maps the record, adding the site URL from `Tofu.Site` once the outcome is `SUCCEEDED`, `REVERTED` or `FAILED` with a live release.
- `DeploymentLogs`: the cursor is the decimal `seq` of the last line.
- `ListReleases` reads from the records.
- `CheckSource` adds the live commit from the records.

**Tests**, against fakes for every dependency, with `providertest`-style in-memory releases and pointer (`simulation.Releases` and `simulation.Pointer`):
- `TestFirstDeploymentEndToEnd`: plan, approve, start, `SUCCEEDED`. The release is recorded and the pointer is live.
- `TestReleaseOnlySecondDeployment`
- `TestLocalChangesRefused`
- `TestNoChangeWhenCommitIsLive`
- `TestBuildFailureCreatesNothing`: no `Apply`, no upload.
- `TestStartDeploymentApprovalRequired`, `TestStartDeploymentApprovalForOtherPlan`
- `TestDeployStopsWhenLiveChangedElsewhere`
- `TestBranchMovedWaitsForDecision`, `TestPublishAfterBranchMovedNeedsApproval`, `TestRebuildCancels`
- `TestVerificationFailureReverts`, `TestFirstDeploymentVerificationFailureFails`
- `TestOutcomeUnknownNeedsAttention`
- `TestPanicEndsFailed`
- `TestLogsPage`
- `TestSecondCreatePlanWhileRunningIsLocked`
- `TestInterruptedPublishingBlocks`

### Task 4: Missing-state detection (B8 part)

**Files:** create `internal/awscloud/finder.go`, `internal/awscloud/finder_test.go`, and add a `Finder` field to `engine.CloudAdapter`.

**Produces:** `engine.CloudResource{Type, ID}` and `engine.ResourceFinder` (design §6.7), and `awscloud.Finder{}`.
- It looks for the bucket with `HeadBucket` on `<project>-<account>`.
- It looks for the distributions with the us-east-1 tagging API, filtered on `project`, `environment` and `managed-by=getspin`.
- It looks for the origin access control, function and KeyValueStore by their deterministic names.
- The setup permissions gain `tag:GetResources`, `cloudfront:ListOriginAccessControls`, `cloudfront:ListFunctions` and `cloudfront:ListKeyValueStores`, and `ModuleVersion` becomes "3".

**Orchestrator:** with no state and no live release, any result fails with `STATE_MISSING` and lists the resources.

**Tests:**
- `TestFinderFindsEachKind`: fake AWS endpoints.
- `TestFirstDeployRefusesExistingResources`

### Task 5: Bootstrap wiring

**Files:** `internal/bootstrap/bootstrap.go`, `cmd/getspin/main.go` (passes the state root), plus a `source.Git` adapter with `Commits`, in bootstrap using `git.Repo`.
- `bootstrap.New(scenario, records, simulations string)`. The development engine uses `orchestrator.Engine` for everything that is still `unfinished`, and `unfinished.go` is deleted.
- The CLI test `TestUnfinishedCommandsFailInsteadOfPretending` is updated for the new behaviour.

### Task 6: Recovery, `unlock` (B6)

**Files:** `internal/orchestrator/unlock.go`, `unlock_test.go`.
- `ClearStaleLock` follows design §4.4, "What getspin unlock does". The new `Lock.Settle(id, to, failure)` and `Lock.MarkSettled` record the result.
- **Tests:**
  - `TestUnlockSettlesPublishingNotSwitched`
  - `TestUnlockSettlesPublishingSwitchedAndVerified`
  - `TestUnlockSettlesPublishingSwitchedButBroken`
  - `TestUnlockSettlesProvisioning`
  - `TestUnlockSettlesDestroy`
  - `TestUnlockNothingToDo`

### Task 7: Rollback and cleanup (B7)

**Files:**
- `internal/orchestrator/rollback.go`, `cleanup.go`, and their tests.
- `engine.ReleaseStore.Delete(ctx, site, id, keep []domain.ArtifactManifest)`, in awscloud and simulation, plus the contract suite.

**Rollback:**
- The target is the given release, or the newest successful, retained, verified release that isn't live. It needs a manifest in the bucket.
- The subject is a `RollbackSubject`. It takes the lock, creates the deployment as `APPROVED` with the approval, then `PUBLISHING`. `publish.Publish` runs with `Previous` set to the live release, the replaced release is marked `rolled_back`, and the outcome is `SUCCEEDED`.
- Planning warns when the head commit is the commit of a rolled-back release (`RedeploysRolledBackCommit`), which makes the plan non-routine.

**Cleanup:**
- Keep the newest 10 verified releases, plus the live release and the one before it. Every other release has its files deleted through `Delete` with the kept releases' manifests.
- `Delete` removes the release's own files and its record in the bucket, plus the shared files that no kept release lists.
- Each deleted release is marked removed.

**Tests:**
- `TestRollbackToPrevious`, `TestRollbackNeedsApproval`, `TestRollbackRefusesUnretained`
- `TestCleanupKeepsTenAndLivePair`, `TestCleanupKeepsSharedFilesInUse`, `TestCleanupFailureDoesNotFailDeploy`
- `TestDeleteContract`

### Task 8: Destroy (B9)

**Files:** `internal/orchestrator/destroy.go`, `destroy_test.go`; `state.Store.Archive(k Key, at time.Time)`.

**Flow:**
1. Take the lock, check `Interrupted`.
2. `Tofu.Plan(PlanToDestroy)`. The subject is a `DestroySubject` listing the resource addresses, every release ID and the plan hash.
3. Require the approval and create the deployment as `APPROVED`.
4. In the background: `PROVISIONING`, then delete every release through `Delete` with no kept manifests, copy the state to history, then `Apply` the destroy plan.
5. `SUCCEEDED`, then archive the project folder to `archive/<account>/<project>/production-<time>`.

**Tests:** `TestDestroyNeedsTypedApproval`, `TestDestroyRemovesEverything`, `TestDestroyFailureKeepsState`.

### Task 9: State export and import (B8)

**Files:** `internal/state/backup.go`, `backup_test.go`; `internal/orchestrator/backup.go`, `backup_test.go`.

**Export:**
- Takes the lock, then writes a tar of `records.db` (through `VACUUM INTO` for a consistent copy) and `tofu/terraform.tfstate`.
- Encrypted, with the header magic `GETSPIN-BACKUP-1`, the salt and the nonce.
- Written atomically with mode 0600, and refused inside a repository. Updates `last_export_at`.

**Import:**
- Refuses a wrong passphrase with `INVALID_INPUT`, and refuses when this machine already has records.
- Restores the files and returns the differences between the backup's OpenTofu resources and `Finder.Managed`. It warns that the old machine must stop managing the project.

**Tests:**
- `TestExportImportRoundTrip`
- `TestWrongPassphrase`
- `TestExportRefusedInsideRepository`
- `TestImportRefusesExistingRecords`
- `TestImportReportsDifferences`

### Task 10: Final review, fixes, live AWS run

1. Run `make check`.
2. A fresh opus review of the branch.
3. A fix pass: each fix starts with a test that fails.
4. `TestDeployLive` in `internal/orchestrator`, gated on `GETSPIN_TEST_AWS=1`, uses a real sample Vite artifact built by a fake builder that writes files. It runs:
   1. first deploy
   2. release-only deploy
   3. rollback
   4. export, then import into a fresh store, with no differences
   5. destroy
   6. leftover check
