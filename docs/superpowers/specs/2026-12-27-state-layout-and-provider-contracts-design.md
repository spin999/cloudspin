# Local state layout and provider contracts: design

**Status:** Draft for review by both people. Closes the last two items of phase 0.\
**Owner:** Person B. The provider contracts live in `internal/engine`, so they are shared contracts and Person A reviews them too.\
**Spec:** `getspin-product-scope-requirements.md` revision 11, §5, §9.1 to §9.6, §10, §11, §12, §14.\
**Evidence:** `docs/aws-prototype.md` (the phase 0 AWS prototype).

## 1. Why

B1 (local state, records and lock) cannot start until it is decided where state lives and what it holds. B2 to B4 and B6 cannot start until it is decided what the orchestrator asks of a cloud provider. Phase 0 ends when both are written down and reviewed.

## 2. Goals, non-goals and anti-goals

**Goals**

- One folder on the developer's machine holds everything getSpin needs to manage one project in one cloud account: OpenTofu state, records, the lock, saved plans, logs and built artifacts.
- The folder is found again from the repository's `getspin.yaml` alone, wherever the repository is cloned. That is the basis of B8.
- Losing power at any moment leaves state that is either the old version or the new one, never a mix (§9.2).
- Exactly one deployment, rollback or destroy runs per project on a machine, and a crash never leaves a lock that needs manual cleanup to be released (§9.3).
- The deployment core depends on small, provider-neutral interfaces. AWS names, SDK types and resource names appear only in `awscloud` and its OpenTofu module (§5).
- Each provider interface has a fake that the real adapter must match, checked by one shared contract test suite (§14).

**Non-goals for the MVP**

- Managing one project from several machines (§9.3). The live-pointer check only detects it.
- Remote or shared state.
- Encrypting local state at rest. The spec relies on owner-only permissions locally, and on encryption for exports (§9.2).
- Native Windows. Windows works through WSL2 (§3), so Unix file locks and permissions are enough.
- GCP and Azure adapters (phase 6). The contracts must allow them, but nothing else is built for them.
- Moving a project to another region. A changed `target.region` is refused (section 4.1).
- **Known limitation, accepted for now (developer's decision):** two different repositories that use the same `project.name` in the same account share one state folder and one site, so deploying the second replaces the first site without a warning. Recording the repository and asking on a mismatch was considered and deferred.

**Anti-goals: these make the work a failure even if it runs**

- A lock that can stay stuck after a crash, or that two processes can both hold.
- Any state, record, plan or log file readable by another user, even briefly.
- Core packages that branch on `provider == "aws"` or know a bucket from a distribution.
- A provider call that can publish without the conditional write, or overwrite a release file.
- Credentials, session tokens or secret values written into state, records or logs.

## 3. Approaches considered

**Identifying a project's state folder** (chosen by the developer: option 1)

1. **By account and project name.** `projects/<account-id>/<project-name>/<environment>/`. Cloud resources are named from the project and the account (the bucket is `<project>-<account>`), so one folder corresponds to one set of resources. Moving or re-cloning the repository finds the same folder. **Chosen.**
2. By repository path. Breaks when the folder moves, and two clones would each manage the same resources.
3. By a generated ID in `getspin.yaml`. Changes contract S1, and a copied repository carries the same ID anyway.

The region is deliberately not part of the key. Changing `target.region` is an infrastructure change to the same project, and the old resources must still be found in the same state to be replaced or destroyed.

**The deployment lock** (Claude's pick, accepted)

1. **An operating-system file lock on a lock file, plus a "deployment in progress" record.** The OS releases the lock when the process dies, so it is never stuck. The unfinished record tells the next run that a deployment was interrupted. **Chosen.**
2. A lock file whose presence is the lock, with a process-liveness check. Fails when the OS reuses the process ID, and needs manual cleanup after a crash.

**The provider contracts** (Claude's pick, accepted)

1. **Small interfaces, one per capability.** Each part of the orchestrator accepts only what it uses (architecture rule 2), and each fake stays small. **Chosen.**
2. One `Provider` interface with every method. Simpler wiring, but every fake implements everything, and every caller can reach every capability.

**The records database** (Claude's pick, accepted)

1. **One SQLite file per project folder.** Export, import, archive and destroy each act on one folder, and projects never block each other. **Chosen.**
2. One database for all projects. Easier to list across projects, which nothing in the MVP needs.

**Finding a project from an ID** (chosen by the developer: option a). With one database per project, an engine call that carries only a plan, deployment or request ID cannot tell which database to open.

1. **Every such call also takes `projectRoot`,** as the other engine calls already do (section 6.9). The CLI always knows its project, from the current folder or `--project`. This changes a shared contract, and Person A updates the CLI calls. **Chosen.**
2. A global index from each ID to its project. No contract change, but a second record that must stay consistent through destroy, export and import, and that opens the wrong project when it does not.

## 4. Local state layout

### 4.1 Folders

```text
~/.getspin/                                        0700  the state root
├── tools/                                         0700
│   └── opentofu/<version>/tofu                    0700  pinned and checksum-verified (B3)
├── projects/                                      0700
│   └── <account-id>/<project-name>/production/    0700  one project's state folder
│       ├── lock                                   0600  file lock target; holder details
│       ├── records.db                             0600  SQLite records (section 5)
│       ├── tofu/                                  0700
│       │   ├── terraform.tfstate                  0600  the only live OpenTofu state
│       │   ├── history/<time>-<deployment-id>.tfstate  0600  copy taken before every change
│       │   ├── plans/<plan-id>.tfplan             0600  saved plan; deleted after use or expiry
│       │   └── work/                              0700  module copy and .terraform cache
│       └── artifacts/<build-fingerprint>/         0700  internal/artifact store for this project
└── archive/<account-id>/<project-name>/production-<time>/   0700  after a successful destroy
```

- **The root** is `~/.getspin`, from `os.UserHomeDir`. `main` resolves it once and passes it in (architecture rule 3). Tests pass a temporary directory. No environment variable overrides it.
- **The key** is `domain.Config.Target.AccountID`, `domain.Config.Project.Name` and the environment, which is always `domain.EnvironmentProduction` in the MVP. Both names are already validated by contract S1 to characters that are safe in a path. The folder is never derived from text that S1 has not validated.
- **The region is recorded, not keyed** (Claude's call). The `project` table stores the region of the first deployment. If `target.region` later differs, deploy stops with `CONFIG_INVALID`, saying that moving regions means `getspin destroy` and then a new deployment. Supporting a move would replace the bucket, whose name is fixed, take the site down and delete every release.
- **Artifacts move under the project.** The `internal/artifact` store root becomes `<project folder>/artifacts`. Spec §8.2 already keeps projects from sharing a cache, and per-project artifacts make retention and destroy local to one folder. This is a change in what bootstrap passes to `artifact.NewStore`, not in the artifact package.
- **Logs live in `records.db`**, not in files (section 5). `DeploymentLogs` pages with a cursor, and a table with a sequence number gives that directly.
- **Nothing in the state folder is inside the repository.** The state root must not be inside any Git work tree. getSpin refuses to start a deployment if it is (§9.1).

### 4.2 Permissions

The prototype showed that OpenTofu writes `terraform.tfstate.backup` with mode `0644`. getSpin therefore sets permissions itself and never trusts another program to do it.

- getSpin creates every folder with `0700` and every file with `0600`.
- Before running OpenTofu, getSpin sets the process umask to `077`, so files OpenTofu creates are owner-only. It runs OpenTofu with its own backup file turned off, because `tofu/history/` replaces it.
- When a project is opened, getSpin checks that the state root, the project folder and every file in it belong to the current user and grant nothing to group or others. If one does not, it stops with `STATE_INVALID` and names the path, rather than fixing it silently: a wider mode means the state may already have been exposed. The error's next step gives the `chmod` command.
- Symbolic links anywhere under the state root are refused (`STATE_INVALID`), using `os.Root` as `internal/artifact` already does.

### 4.3 Writing safely

- **Files** (state copies, saved plans, the lock's holder details) are written to a temporary file in the same folder, synced, then renamed over the target, then the folder is synced. A crash leaves the old file or the new one.
- **OpenTofu state**: before every `apply` or `destroy`, getSpin copies `terraform.tfstate` to `tofu/history/` (§9.2). History keeps the last 20 copies. OpenTofu's own state lock stays enabled (§9.3).
- **Records** use SQLite transactions in WAL mode, with `synchronous=FULL`. A record changes in the same transaction as anything that depends on it.

### 4.4 The lock

The lock is an exclusive `flock` on `<project folder>/lock`, taken without waiting.

- **Taking it.** Every command that creates or advances a deployment record takes the lock for its whole run: `plan` (and `CreatePlan`), deploy, rollback, destroy, `unlock`, `state import` and release cleanup. `state export` takes it too, so that it copies a consistent snapshot. Only read-only commands (`status`, `history`, `logs`, `approve`) skip it. A plan that is waiting for approval in `PLANNED` holds no lock; `deploy --plan` takes the lock again to continue it.
- **Holder details.** After taking the lock, getSpin writes JSON into the lock file: process ID, deployment ID, operation, start time and getSpin version. A second process that cannot take the lock reads these and fails with `LOCKED`, naming the holder (§9.3).
- **Crashes.** The OS releases the lock when the process exits for any reason. The lock file itself stays, and that is harmless: holding the file lock, not the file's existence, is what counts.
- **Interrupted deployments** (Claude's calls). Once a command holds the lock, any other deployment record that is not finished (`domain.State.Finished` is false) and not waiting in `PLANNED` was interrupted, because its process no longer holds the lock. Every command that takes the lock checks this first:
  - **Cancelled automatically, with a log line:** a record interrupted where the live site cannot have changed. These are `CHECKING_SOURCE`, `BUILDING`, `APPROVED`, `UPLOADING` and `AWAITING_DECISION`. Uploaded objects are write-once and the manifest comes last, so a half-finished upload is never live and is resumed by the next publish. Each move to `CANCELLED` is already allowed in `domain`.
  - **Blocking until `getspin unlock`:** a record interrupted in `PROVISIONING`, `PUBLISHING` or `VERIFYING`, where infrastructure or the live site may have changed. Deploy, rollback and destroy stop with `OUTCOME_UNKNOWN` and tell the developer to run `getspin unlock`. They never start a second operation over an unknown one.
  - **Also blocking:** a deployment that ended in `NEEDS_ATTENTION` and that `unlock` has not settled yet. `Finished` is true for it, so it gets its own check: the `deployments` table marks such a record `settled = false` until `unlock` handles it.
  - A plan in `PLANNED` stays valid until its approval expires (`domain.ApprovalLifetime`), and is then moved to `CANCELLED`.
- **What `getspin unlock` does** (`engine.State.ClearStaleLock`; Claude's call). It settles records and never changes the cloud. It may read anything, and it may run the read-only HTTPS check of section 6.8. It reports `true` when there was something to settle.
  - **`PUBLISHING` or `VERIFYING`:** read the live pointer.
    - If it still shows the previous release, the record becomes `FAILED`, because nothing was published.
    - If it shows the new release, unlock runs the HTTPS check. If that passes, the record becomes `SUCCEEDED` and `project.live_release_id` advances. If it fails, the record becomes `NEEDS_ATTENTION`, with the next step `getspin rollback`. Rolling back changes the cloud, so it needs its own approval.
    - If it shows neither, the record becomes `NEEDS_ATTENTION` with `LIVE_RELEASE_CHANGED`.
  - **`PROVISIONING` of a deploy:** the record becomes `FAILED` (§9.5: keep the state, report what exists, plan again on retry). OpenTofu's local state lock was released by the OS along with the process.
  - **`PROVISIONING` of a destroy:** call `ResourceFinder.Managed`. If nothing is left, the record becomes `SUCCEEDED` and the folder is archived. Otherwise it becomes `FAILED`, listing what is left.
  - **A `NEEDS_ATTENTION` record:** apply the same reading as above, then mark it settled.
- **Other machines.** The local lock cannot see them. Before publishing, the orchestrator compares the live pointer with `project.live_release_id` and publishes with a conditional write (section 6.5).

## 5. Records (`records.db`)

- **Driver:** `modernc.org/sqlite`. It is pure Go, so getSpin stays one program with no C toolchain or runtime (§15). A C-based driver would complicate signed cross-platform releases (phase 4).
- **Schema version:** the `schema` table holds one row with the version. Migrations are embedded, numbered and forward-only, and run in one transaction when a project is opened. A database newer than the running getSpin is refused with `STATE_INVALID` and an upgrade instruction. It is never read by guessing.
- **Values from fixed sets** (states, operations, approval methods, actions) are stored as the strings of their `domain` constants and checked by the Go code when read. There are no SQL `CHECK` constraints; primary keys, `UNIQUE`, `NOT NULL` and indexes are used.
- **Times** are stored as UTC RFC 3339 text with nanoseconds. **Identifiers** use the `domain` ID types.
- **Unknown values are an error.** A row whose enum value or ID the running code does not recognise fails with `STATE_INVALID`.

| Table | Key | Holds | Used by |
|---|---|---|---|
| `schema` | — | Schema version | Migrations |
| `project` | one row | Account ID, project name, environment, region, `live_release_id` (the local record of the last verified release; advances only after verification, §9.6), `last_infrastructure_change_at`, `last_export_at` | B1, B6, B8, `status` |
| `deployments` | `deployment_id` | `settled` (false only for a `NEEDS_ATTENTION` record that `unlock` has not handled, section 4.4), and every field of §9.6: operation, state, plan ID, release ID, previous live release, repository, branch, commit SHA, build fingerprint, artifact checksum, plan hash, approval ID, method and time, CLI, module and OpenTofu versions, pull request URL, failure and verification results as JSON, started, updated and finished times | B1, B6, `history`, `status` |
| `deployment_stages` | `deployment_id`, `seq` | Each stage entered and when, so stage timestamps survive a crash | B6 |
| `releases` | `release_id` | Deployment ID, branch, commit SHA, build fingerprint, artifact checksum, published and verified times, `rolled_back`, `retained` | B4, B7, `history` |
| `plans` | `plan_id` | Deployment ID, kind, the plan as JSON, plan hash, created and expiry times. The saved OpenTofu plan is the file in `tofu/plans/` | B5 |
| `approval_requests` | `request_id` | Action, subject as JSON, subject hash, created time | B5, A7 |
| `approvals` | `approval_id` | Request ID, subject hash, method, approved, expiry and used times | B5 |
| `log_lines` | `deployment_id`, `seq` | Time, stage and text. The cursor of `DeploymentLogs` is `seq` | B6, `logs` |
| `audit` | `seq` | Time, deployment ID, the cloud-changing action and its details as JSON. Rows are only ever inserted | §13 |

**Rules that live in these tables**

- **An approval is used once.** Marking it used is `UPDATE approvals SET used_at = ? WHERE approval_id = ? AND used_at IS NULL`, and only one affected row counts as success, inside the same transaction that moves the deployment to `APPROVED` (threat model row 4).
- **Saved plans are deleted** after use or expiry. The plan row and its `.tfplan` file go together.
- **Log text is redacted before it is stored** (threat model row 18), and each line is limited in length, as `engine.MaxLogLines` already limits a page.
- **The audit table survives destroy.** After a successful destroy the whole project folder moves to `archive/`, so the next deployment of the same project starts with an empty folder while the audit stays readable (§10.3).

## 6. Provider contracts

The contracts go in a new file, `internal/engine/provider.go`, beside `SourceChecks`. They use only `domain` types and the types defined here. `engine` keeps importing only `domain`.

### 6.1 The target

```go
type CloudTarget struct {
	domain.PlanTarget
	Project     string
	Environment string
	Routing     domain.Routing
	Framework   domain.Framework
}
```

Built from `domain.Config` by the orchestrator. `Framework` is here because the function's hashed-file rule depends on it (§11.3).

### 6.2 What one provider supplies

```go
type CloudAdapter struct {
	Provider    domain.Provider
	Services    []string
	Identity    CloudIdentity
	Module      InfrastructureModule
	Releases    ReleaseStore
	Pointer     LivePointer
	Resources   ResourceFinder
}
```

A struct of interfaces, not an interface. Bootstrap builds one `CloudAdapter` per available provider and picks it by `target.provider`. `ListCloudProviders` is answered from these. Code that needs one capability is handed that field only.

### 6.3 Identity and permissions (B2)

```go
type CloudIdentity interface {
	Identify(ctx context.Context, target CloudTarget) (CloudAuth, error)
	MissingPermissions(ctx context.Context, target CloudTarget, actions []string) ([]string, error)
}
```

- `Identify` returns the existing `engine.CloudAuth`. It fails with `AUTH_REQUIRED` when there is no login, `AUTH_EXPIRED` when the session has expired, and `ACCOUNT_MISMATCH` when the account differs from `target.AccountID`. It is called before building (§9.4).
- `CloudAuth.UsesPermanentKeys` comes from the SDK's credential source. The prototype showed that an `aws login` session reports itself as temporary.
- `MissingPermissions` is best effort (§11.6). It returns the actions that appear to be denied, never an error just because the answer is uncertain.

### 6.4 Infrastructure (B3)

The OpenTofu runner is provider-neutral and lives in `internal/infrastructure`. Each provider supplies only its module.

```go
type InfrastructureModule interface {
	Module(target CloudTarget) (Module, error)
}

type Module struct {
	Files               fs.FS
	Version             string
	Variables           map[string]string
	SetupPermissions    []string
	ReleasePermissions  []string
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

- `awscloud` implements `InfrastructureModule` with the module from the prototype (`prototype/aws-release/infra/`), embedded in the binary and versioned. The function's hashed-file rule is generated from `internal/artifact` for `target.Framework` when the module is built, never copied by hand. A test checks that both rules agree on a list of names.
- `infrastructure` implements `Infrastructure`. It copies the module into `tofu/work/`, runs the pinned OpenTofu, saves the plan to `tofu/plans/<plan-id>.tfplan`, and applies exactly that file (§10.2). It finds a project's `tofu/` folder through a function from `CloudTarget` to that folder, which bootstrap gives it when it is built. That way `infrastructure` does not import `state`, and `CloudTarget` carries no local paths.
- `Hash` is the hash of the saved plan file, which `domain.DeploymentPlan.InfrastructurePlanHash` and the approval cover.
- `Site.Outputs` is opaque to the core. Only the adapter that produced it reads it (for AWS: bucket, KeyValueStore ARN, distribution ID). `Site(ctx, target)` reads the outputs from state without changing anything, for release-only deployments and rollback.
- The live pointer's key is never an OpenTofu resource (§10.2). The prototype confirmed that switching releases then shows no drift.

### 6.5 Release files (B4, B7)

```go
type ArtifactFiles struct {
	Dir      string
	Manifest domain.ArtifactManifest
}

type ReleaseStore interface {
	Upload(ctx context.Context, site Site, id domain.ReleaseID, files ArtifactFiles, progress func(uploaded, total int64)) error
	Manifest(ctx context.Context, site Site, id domain.ReleaseID) (domain.ArtifactManifest, error)
	Releases(ctx context.Context, site Site) ([]domain.ReleaseID, error)
	Delete(ctx context.Context, site Site, id domain.ReleaseID, keep []domain.ArtifactManifest) error
}
```

- `Upload` follows §11.2: hashed files to the shared location first, then the release's own files, every object written only if absent and verified by checksum, and the manifest written last. Running it again for the same release resumes. Different content under an existing key fails with `UPLOAD_FAILED`, naming the key.
- `Manifest` returns `NOT_FOUND` for a release without a manifest. The orchestrator never switches to such a release (§11.2, threat model row 20).
- `Delete` removes the release's files and manifest, then every shared file that no manifest in `keep` lists. The caller holds the lock (§12).

### 6.6 The live pointer (B4, B7)

```go
type LiveRelease struct {
	ReleaseID domain.ReleaseID
	Version   string
}

type LivePointer interface {
	Read(ctx context.Context, site Site) (LiveRelease, error)
	Write(ctx context.Context, site Site, to domain.ReleaseID, ifVersion string) error
}
```

- `Read` returns an empty `ReleaseID` when nothing is live. It reads the version before the value, so a write in between makes the next `Write` fail. The prototype showed the version covers the whole KeyValueStore.
- `Write` fails with `LIVE_RELEASE_CHANGED` when the version no longer matches. For AWS that is the `ValidationException` "Pre-Condition failed", recognised by its message as well as its code, because the code alone is generic.
- **After any other failure, the caller reads again before deciding** (§9.5): the target means it succeeded, neither the target nor the expected release means `LIVE_RELEASE_CHANGED`, and otherwise the error may be retried. This rule is the orchestrator's, so every provider gets it the same way.

### 6.7 Finding resources (B8, B9, `unlock`)

```go
type CloudResource struct {
	Type string
	ID   string
}

type ResourceFinder interface {
	Managed(ctx context.Context, target CloudTarget) ([]CloudResource, error)
}
```

- `Managed` returns every resource tagged for this project and environment with `managed-by=getspin`, plus the resources that cannot be tagged, found by their deterministic names. For AWS that is the origin access control.
- Before creating infrastructure with no local state, the orchestrator calls it. Any result stops the deployment with `STATE_MISSING`, the list, and the instruction to import a backup (§9.2).

### 6.8 What is not a provider contract

- **Verification** through the public URL is plain HTTPS and the same for every provider. It lives in a provider-neutral `internal/verify` package that reads the served release ID and checks routing (§11.5).
- **The plan and the cost estimate** are built by `planner` from `InfrastructurePlan` and `CloudAuth`. A per-provider cost source can be added when pricing data is chosen (§18 open question).

### 6.9 Changes to existing engine contracts

Section 3 chose that every call that finds a record by ID also names its project. These existing signatures change:

| Today | Becomes |
|---|---|
| `Deployments.Plan(ctx, id PlanID)` | `Plan(ctx, projectRoot string, id PlanID)` |
| `Deployments.StartDeployment(ctx, id PlanID)` | `StartDeployment(ctx, projectRoot string, id PlanID)` |
| `Deployments.ResolveBranchMove(ctx, id, decision)` | `ResolveBranchMove(ctx, projectRoot string, id DeploymentID, decision BranchDecision)` |
| `Deployments.DeploymentStatus(ctx, id)` | `DeploymentStatus(ctx, projectRoot string, id DeploymentID)` |
| `Deployments.DeploymentLogs(ctx, LogsInput)` | `LogsInput` gains `ProjectRoot string`, JSON `projectRoot`, validated as an absolute path |
| `ApprovalAuthority.Request(ctx, id RequestID)` | `Request(ctx, projectRoot string, id RequestID)` |
| `ApprovalAuthority.Approve(ctx, id, method)` | `Approve(ctx, projectRoot string, id RequestID, method ApprovalMethod)` |

- An ID that is not in that project's records is `NOT_FOUND`. It is never looked for in another project.
- `simulation`, `bootstrap/unfinished.go` and the CLI callers change with the contract. The CLI already resolves `projectRoot` from the current folder or `--project`. Person A owns the CLI part.
- If a sample changes, `make samples` rewrites it, and both people review the change.

## 7. Packages and dependencies

New entries for `internal/architecture_test.go`, which both people review:

| Package | May import | Owner |
|---|---|---|
| `state` | `domain` | B |
| `infrastructure` | `command`, `domain`, `engine` | B |
| `awscloud` | `artifact`, `domain`, `engine` | B |
| `verify` | `domain`, `engine` | B |
| `providertest` | `domain`, `engine` | B |
| `planner`, `orchestrator` | Decided in B5 and B6 | B |
| `bootstrap` | adds `awscloud`, `infrastructure`, `state` | Both |

`awscloud` imports `artifact` only to generate the function's hashed-file rule from the same source.

New module dependencies, each needed because writing them ourselves would be worse:

- `modernc.org/sqlite`
- AWS SDK for Go v2: `config`, `service/sts`, `service/s3`, `service/cloudfront`, `service/cloudfrontkeyvaluestore`, `service/resourcegroupstaggingapi`, and `service/iam` for the policy simulator in `MissingPermissions`. The prototype confirmed `cloudfrontkeyvaluestore` signs with SigV4A and reads `aws login` sessions with no extra code.

## 8. Testing

- **`providertest`** holds one contract test suite per interface in section 6 (§14). It runs against the in-memory fakes in `simulation` on every `make check`, and against AWS with `GETSPIN_TEST_AWS=1` in a dedicated account, in the same way as `GETSPIN_TEST_SANDBOX`. Among others, it checks:
  - a stale `Write` fails with `LIVE_RELEASE_CHANGED`
  - `Upload` resumes
  - different content under an existing key fails
  - `Manifest` reports a release without one as `NOT_FOUND`
- **`state`** tests use temporary folders. Among others, they check:
  - a crash between writing and renaming leaves the old file
  - a second process cannot take the lock; it runs as a helper test process, not a goroutine, because `flock` is per process
  - files are `0600` even with a umask of `022`
  - a folder with mode `0755` stops with `STATE_INVALID`
  - two connections that use one approval at once: exactly one succeeds
  - a database with a newer schema is refused
  - an interrupted deployment in `UPLOADING` is cancelled automatically, and one in `PUBLISHING` blocks the next one with `OUTCOME_UNKNOWN` until `unlock` settles it
  - an unsettled `NEEDS_ATTENTION` deployment blocks the next one
  - a changed `target.region` stops with `CONFIG_INVALID`
  - a plan ID from another project is `NOT_FOUND`, even when it exists there
- The **simulation engine** keeps working against the new fakes, so Person A's CLI and MCP work is never blocked by B's progress.

## 9. Left to the builder

- The exact Go API of `state` (B1 owns it alone; only `engine` types are shared).
- The SQL column types, index choices and migration file names.
- How `infrastructure` reads `Changes` and `Drift` from `tofu show -json`.
- The encryption format of `state export` (B8), within §9.2's rules.
- How many `tofu/history/` copies to keep beyond the default of 20.
