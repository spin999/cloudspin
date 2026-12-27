# B1 Local State, Records and Deployment Lock Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** A new `internal/state` package that keeps one project's records, lock and OpenTofu state copies in an owner-only folder under `~/.getspin`, survives interruption at any moment, and refuses a second deployment.

**Architecture:**
- `state.Store` finds and creates the project folder `projects/<account-id>/<project>/production/`.
- `state.Project` reads records from `records.db`, which is SQLite through the pure-Go `modernc.org/sqlite`.
- `state.Lock` is an exclusive `flock` on the folder's `lock` file. Every write that requires the lock is a method of `*Lock`, so code that does not hold the lock cannot call it.
- Nothing outside `internal/state` changes, except the architecture allowlist and `go.mod`.

**Tech Stack:** Go 1.27, `database/sql` with `modernc.org/sqlite`, `syscall.Flock`, `os.Root`, `embed`.

**Spec:**
- `docs/superpowers/specs/2026-12-27-state-layout-and-provider-contracts-design.md`, sections 4 and 5. It is binding. Read it first.
- `getspin-product-scope-requirements.md` revision 11, §9.1, §9.2, §9.3 and §9.6.

**Out of scope:**
- The engine contract changes in the design's section 6.9. They are a shared change, planned separately with Person A.
- Running OpenTofu with umask `077` (B3), export and import (B8), and archiving after destroy (B9).
- Reconciling with the cloud in `unlock` (B6). B1 only finds interrupted records and settles the ones that need no cloud check.

## Global Constraints

- `internal/state` imports only `domain` and `workspace` from getSpin. Ruling: the design's table says `domain` only, but refusing a state root inside a Git work tree needs `workspace.RepositoryRoot`, and copying it would duplicate code.
- Folders are created with mode `0700`, files with `0600`. An existing path under the state root that belongs to another user, or grants anything to group or others, fails with `domain.CodeStateInvalid`, and its `NextStep` gives the `chmod` command. Symbolic links under the state root fail with `domain.CodeStateInvalid`.
- Every error shown to people is a `*domain.Error` with one of the existing codes: `STATE_INVALID`, `LOCKED`, `NOT_FOUND`, `CONFIG_INVALID`, `INVALID_TRANSITION`, `APPROVAL_USED` or `INVALID_INPUT`. No new codes.
- Values from fixed sets are stored as the strings of their `domain` constants. No SQL `CHECK` constraints; use primary keys, `UNIQUE`, `NOT NULL` and indexes.
- Times are stored as UTC RFC 3339 text with nanoseconds (`time.RFC3339Nano`), and read back equal (`time.Time.Equal`).
- No code comments, except one terse line where something cannot be inferred from the code.
- No global state. Times come in as arguments; the package never calls `time.Now`. The state root is passed in.
- Tests use the standard `testing` package, as the rest of the repository does, and run with `-race`.
- Commit only when the developer asks.

## Review Focus

1. **A second lock attempt from the same process**, for example the MCP server running two operations. It must fail with `LOCKED`, just as one from another process does (Task 2, `TestLockSameProcess`).
2. **A lock file whose holder details are empty or corrupt** after a crash mid-write. The second process must still get `LOCKED`, with an unknown holder, not a JSON error (Task 2, `TestLockUnreadableHolder`).
3. **An existing project folder whose `records.db` is missing.** This is lost state. Opening must fail with `STATE_INVALID` and must not create an empty database next to the old OpenTofu state (Task 3, `TestOpenMissingRecords`).
4. **An invalid stage change**, such as advancing a finished deployment. It must fail with `INVALID_TRANSITION` and write nothing, neither the state nor a stage row (Task 4, `TestAdvanceInvalid`).
5. **Times written in one timezone and read in another.** They must round-trip equal, to the nanosecond (Task 4, `TestTimesRoundTrip`).

---

### Task 1: Project key and folder

**Files:**
- Create: `internal/state/store.go`
- Create: `internal/state/private.go`
- Test: `internal/state/store_test.go`
- Modify: `internal/architecture_test.go` (add `"state": {"domain", "workspace"}` to `allowed`)

**Interfaces:**
- Produces:
  ```go
  type Key struct {
  	AccountID   string
  	Project     string
  	Environment string
  }
  func KeyFor(cfg domain.Config) Key
  func (k Key) Validate() error
  type Store struct{ /* root */ }
  func NewStore(root string) (Store, error)
  func (s Store) dir(k Key) string
  func ensurePrivateDir(path string) error
  func checkPrivate(path string) error
  ```
- `KeyFor` sets `Environment` to `domain.EnvironmentProduction`.
- `Validate` uses `domain.ValidAccountID` and `domain.ValidProjectName`, and requires `Environment == domain.EnvironmentProduction`. It returns `INVALID_INPUT` listing every problem, through `domain.Issues`.
- `NewStore` requires an absolute root. It fails with `STATE_INVALID` when `workspace.RepositoryRoot(root)` finds a repository.
- `dir` returns `<root>/projects/<account>/<project>/<environment>`.
- `ensurePrivateDir` creates every missing folder from the root down with `0700`. It then calls `checkPrivate` on each folder from the root down.
- `checkPrivate` uses `os.Lstat`. A symbolic link, another owner (`syscall.Stat_t.Uid != os.Getuid()`), or any group or other permission bit fails with `STATE_INVALID`.

- [ ] **Step 1: Write the failing tests**

```go
func TestKeyValidate(t *testing.T)
// Key{"123456789012", "blog", "production"}.Validate() == nil
// Key{"12345", "Blog!", "staging"}.Validate() has code INVALID_INPUT, and its message names accountId, project and environment

func TestNewStoreRefusesRepository(t *testing.T)
// dir := t.TempDir(); os.Mkdir(dir+"/.git", 0o700); NewStore(dir+"/state") has code STATE_INVALID
// NewStore("relative/path") has code INVALID_INPUT

func TestEnsurePrivateDirCreatesOwnerOnly(t *testing.T)
// with syscall.Umask(0o022) set in the test and restored after, ensurePrivateDir(root+"/projects/1/b/production")
// gives every created folder Mode().Perm() == 0o700

func TestCheckPrivateRefusesWideMode(t *testing.T)
// a folder with mode 0o755 has code STATE_INVALID, and NextStep contains "chmod 700 " and the path

func TestCheckPrivateRefusesSymlink(t *testing.T)
// os.Symlink(target, link); checkPrivate(link) has code STATE_INVALID
```

- [ ] **Step 2: Run them to see them fail**

Run: `go test -race ./internal/state/`
Expected: FAIL. The build fails with `undefined: Key`, `undefined: NewStore` and so on.

- [ ] **Step 3: Implement `store.go` and `private.go` with the signatures above, and add `state` to the architecture allowlist**

- [ ] **Step 4: Run the tests to see them pass**

Run: `go test -race ./internal/state/ ./internal/`
Expected: `ok` for both packages.

---

### Task 2: The deployment lock

**Files:**
- Create: `internal/state/lock.go`
- Create: `internal/state/files.go`
- Test: `internal/state/lock_test.go`

**Interfaces:**
- Consumes: `ensurePrivateDir` and `checkPrivate` (Task 1).
- Produces:
  ```go
  type Purpose string
  const (
  	PurposePlan        Purpose = "plan"
  	PurposeDeploy      Purpose = "deploy"
  	PurposeRollback    Purpose = "rollback"
  	PurposeDestroy     Purpose = "destroy"
  	PurposeUnlock      Purpose = "unlock"
  	PurposeCleanup     Purpose = "cleanup"
  	PurposeStateExport Purpose = "state export"
  	PurposeStateImport Purpose = "state import"
  )
  type Holder struct {
  	PID          int                 `json:"pid"`
  	DeploymentID domain.DeploymentID `json:"deploymentId,omitzero"`
  	Purpose      Purpose             `json:"purpose"`
  	StartedAt    time.Time           `json:"startedAt"`
  	Version      string              `json:"version"`
  }
  type Lock struct{ /* project, file */ }
  func lockFolder(dir string, h Holder) (*os.File, error)
  func (l *Lock) Release() error
  func writePrivateFile(dir, name string, data []byte) error
  ```
- `Purpose` lists every reason to take the lock (design section 4.4). It is not `domain.Operation`, because `unlock`, `plan`, export, import and cleanup are not operations. `lockFolder` refuses an unknown purpose with `INVALID_INPUT`. A holder read back with an unknown purpose is shown as it is, because it only describes another process.
- `lockFolder`:
  1. Opens `<dir>/lock` with `O_RDWR|O_CREATE` and mode `0600`, and calls `checkPrivate` on it.
  2. Calls `syscall.Flock(fd, LOCK_EX|LOCK_NB)`.
  3. If the file is busy (`EWOULDBLOCK`), it reads the holder JSON and fails with `domain.Error{Code: LOCKED, Details: holder}`. When the JSON cannot be read, `Details` is the zero `Holder`, and the message says the holder is unknown.
  4. Once locked, it truncates the file, writes the holder JSON, and syncs it.
- `Release` truncates the file, unlocks it and closes it. Calling it twice returns `INVALID_INPUT`.
- `writePrivateFile`:
  1. Writes to `<dir>/.<name>.tmp` with mode `0600`.
  2. Calls `File.Sync`, then renames the file over `<dir>/<name>`.
  3. Opens `dir` and calls `Sync` on it.
- The public entry point, `(*Project).Lock(h Holder) (*Lock, error)`, is added in Task 3 once `Project` exists. This task tests `lockFolder` directly.

- [ ] **Step 1: Write the failing tests**

```go
func TestLockOtherProcess(t *testing.T)
// It starts os.Args[0] with -test.run=TestHelperLock and GETSPIN_STATE_HELPER=<dir>.
// It waits for the helper to print "locked".
// lockFolder(dir, Holder{PID: os.Getpid(), Purpose: PurposeDeploy}) then has code LOCKED, and Details.(Holder).PID equals the helper's PID.
// After the helper is killed with cmd.Process.Kill() and cmd.Wait() returns, lockFolder succeeds.

func TestHelperLock(t *testing.T)
// When GETSPIN_STATE_HELPER is set: lockFolder(that dir, Holder{PID: os.Getpid(), Purpose: PurposeDeploy}), print "locked", then block until stdin closes.
// Otherwise t.Skip.

func TestLockSameProcess(t *testing.T)
// first lockFolder succeeds. A second lockFolder on the same dir in the same process has code LOCKED.
// After Release, a third succeeds.

func TestLockUnreadableHolder(t *testing.T)
// The helper holds the lock. The test overwrites the lock file's contents with "{not json" through a separate O_WRONLY handle.
// lockFolder has code LOCKED, and Details equals Holder{}.

func TestLockUnknownPurpose(t *testing.T)
// lockFolder(dir, Holder{Purpose: "party"}) has code INVALID_INPUT, and the lock is not held afterwards

func TestReleaseTwice(t *testing.T)
// the second Release has code INVALID_INPUT

func TestWritePrivateFileReplacesAtomically(t *testing.T)
// writePrivateFile(dir, "a", []byte("one")), then "two". Reading "a" gives "two", its mode is 0o600, and no ".a.tmp" is left.

func TestWritePrivateFileLeavesOldOnFailure(t *testing.T)
// "a" contains "one". Making dir read-only (0o500) makes writePrivateFile(dir, "a", "two") fail, and "a" still reads "one".
```

- [ ] **Step 2: Run them to see them fail**

Run: `go test -race ./internal/state/ -run 'Lock|Release|WritePrivate'`
Expected: FAIL, with `undefined: lockFolder` and `undefined: writePrivateFile`.

- [ ] **Step 3: Implement `lock.go` and `files.go`**

- [ ] **Step 4: Run them to see them pass**

Run: `go test -race -count=3 ./internal/state/ -run 'Lock|Release|WritePrivate'`
Expected: `ok`, three times in a row (the helper process timing must be stable).

---

### Task 3: Opening a project and the records database

**Files:**
- Create: `internal/state/project.go`
- Create: `internal/state/records.go`
- Create: `internal/state/migrations/001_initial.sql`
- Modify: `go.mod`, `go.sum` (add `modernc.org/sqlite`, pinned to the version `go get modernc.org/sqlite@latest` resolves)
- Test: `internal/state/project_test.go`

**Interfaces:**
- Consumes: `Store.dir`, `ensurePrivateDir`, `checkPrivate` and `lockFolder` (Tasks 1 and 2).
- Produces:
  ```go
  type Project struct{ /* key, dir, db */ }
  func (s Store) Open(k Key) (*Project, error)
  func (p *Project) Close() error
  func (p *Project) Key() Key
  func (p *Project) ArtifactsDir() string
  func (p *Project) TofuDir() string
  func (p *Project) Lock(h Holder) (*Lock, error)
  const schemaVersion = 1
  ```
- `Open`:
  1. Validates the key and calls `ensurePrivateDir` on the project folder.
  2. If `records.db` is missing, it creates it only when the folder holds no other entries. Otherwise it fails with `STATE_INVALID`: "the records of this project are missing".
  3. It creates the empty file with `0600` before SQLite opens it, so that SQLite gives its `-wal` and `-shm` files the same mode.
  4. It opens the database with the `sqlite` driver and the DSN parameters `_pragma=journal_mode(WAL)`, `_pragma=synchronous(FULL)`, `_pragma=busy_timeout(5000)` and `_pragma=foreign_keys(1)`.
  5. It runs the migrations, then calls `checkPrivate` on every file in the folder.
  6. It creates `tofu/` and `artifacts/` with `ensurePrivateDir`.
- Migrations come from `//go:embed migrations/*.sql` and run in file-name order, inside one transaction. A database whose `schema.version` is greater than `schemaVersion` fails with `STATE_INVALID`, and its `NextStep` is "Upgrade getSpin".
- `001_initial.sql` creates every table in section 5 of the design: `schema`, `project`, `deployments` (including `settled`), `deployment_stages`, `releases`, `plans`, `approval_requests`, `approvals`, `log_lines` and `audit`. It uses the columns listed there, `TEXT` for times and IDs, and `INTEGER` for booleans and sequence numbers. It adds an index on `deployments(state)` and `UNIQUE(deployment_id, seq)` on `deployment_stages` and `log_lines`.
- `Project.Lock` calls `lockFolder(p.dir, h)` and returns a `*Lock` bound to `p`.

- [ ] **Step 1: Write the failing tests**

```go
func TestOpenCreatesProject(t *testing.T)
// With umask 022: Open(Key{"123456789012", "blog", "production"}) succeeds.
// records.db, records.db-wal (once a write has happened), tofu/ and artifacts/ exist,
// files have mode 0o600 and folders 0o700, and SELECT version FROM schema returns 1.

func TestOpenTwiceKeepsData(t *testing.T)
// Open, write a project row, Close, Open again: the row is still there and no migration ran twice.

func TestOpenMissingRecords(t *testing.T)
// The folder exists with tofu/terraform.tfstate but no records.db. Open has code STATE_INVALID, and no records.db was created.

func TestOpenNewerSchema(t *testing.T)
// After UPDATE schema SET version = 99, Open has code STATE_INVALID, and NextStep contains "Upgrade getSpin".

func TestOpenRefusesWideFile(t *testing.T)
// After chmod 0o644 records.db, Open has code STATE_INVALID.

func TestProjectLock(t *testing.T)
// p.Lock(h) succeeds. A second p.Lock(h) has code LOCKED.
```

- [ ] **Step 2: Run them to see them fail**

Run: `go test -race ./internal/state/ -run 'Open|ProjectLock'`
Expected: FAIL, with `undefined: (Store).Open`.

- [ ] **Step 3: Add the dependency and implement**

Run: `go get modernc.org/sqlite@latest && go mod tidy`, then implement `project.go`, `records.go` and `001_initial.sql`.

- [ ] **Step 4: Run them to see them pass**

Run: `go test -race ./internal/state/ && go vet ./internal/state/`
Expected: `ok`, and no vet output.

---

### Task 4: The project record and deployment records

**Files:**
- Create: `internal/state/deployments.go`
- Test: `internal/state/deployments_test.go`

**Interfaces:**
- Consumes: `Project`, `Lock` (Task 3).
- Produces:
  ```go
  type ProjectRecord struct {
  	Region                     string
  	LiveReleaseID              domain.ReleaseID
  	LastInfrastructureChangeAt time.Time
  	LastExportAt               time.Time
  }
  type Deployment struct {
  	ID                 domain.DeploymentID
  	Operation          domain.Operation
  	State              domain.State
  	Settled            bool
  	PlanID             domain.PlanID
  	ReleaseID          domain.ReleaseID
  	PreviousReleaseID  domain.ReleaseID
  	Repository         string
  	Branch             string
  	CommitSHA          domain.CommitSHA
  	BuildFingerprint   string
  	ArtifactChecksum   string
  	PlanHash           string
  	ApprovalID         domain.ApprovalID
  	ApprovalMethod     domain.ApprovalMethod
  	ApprovedAt         time.Time
  	CLIVersion         string
  	ModuleVersion      string
  	OpenTofuVersion    string
  	PullRequestURL     string
  	Failure            *domain.Failure
  	Verification       json.RawMessage
  	StartedAt          time.Time
  	UpdatedAt          time.Time
  	FinishedAt         time.Time
  }
  type Stage struct {
  	State     domain.State
  	EnteredAt time.Time
  }
  func (p *Project) Record() (ProjectRecord, error)
  func (l *Lock) SaveRecord(r ProjectRecord) error
  func (l *Lock) CheckRegion(region string) error
  func (l *Lock) CreateDeployment(d Deployment) error
  func (l *Lock) UpdateDeployment(d Deployment) error
  func (l *Lock) Advance(id domain.DeploymentID, to domain.State, at time.Time) error
  func (p *Project) Deployment(id domain.DeploymentID) (Deployment, error)
  func (p *Project) Deployments(limit int) ([]Deployment, error)
  func (p *Project) Stages(id domain.DeploymentID) ([]Stage, error)
  ```
- `Record`: before any `SaveRecord`, it returns the zero record and no error.
- `CheckRegion`: when the saved region is empty, it saves `region`. When the saved region differs, it fails with `CONFIG_INVALID`; the message names both regions, and `NextStep` is "Run getspin destroy, then deploy to the new region."
- `CreateDeployment`:
  - It requires `d.ID.Valid()` and `d.State == d.Operation.InitialState()`. Otherwise it fails with `INVALID_INPUT`.
  - It sets `Settled = true`.
  - It inserts the deployment row and its first stage row in one transaction.
- `UpdateDeployment` writes every field except `State`, `Settled` and the times that `Advance` owns. Use it to record the plan, release and approval fields as they become known.
- `Advance`:
  1. Reads the current state and calls `Operation.CheckTransition(from, to)`.
  2. In one transaction, updates `state`, `updated_at` and, when `to.Finished()`, `finished_at`. It also sets `settled = (to != domain.StateNeedsAttention)` and inserts a stage row.
  3. A failed check returns the `INVALID_TRANSITION` error and writes nothing.
- An unknown ID gives `NOT_FOUND` from `Deployment`, `UpdateDeployment` and `Advance`.
- Reading a row whose operation or state is not a known `domain` constant fails with `STATE_INVALID`.
- `Deployments` returns the newest first.

- [ ] **Step 1: Write the failing tests**

```go
func TestCheckRegion(t *testing.T)
// CheckRegion("ap-south-1") passes and saves it. CheckRegion("ap-south-1") passes again.
// CheckRegion("us-east-1") has code CONFIG_INVALID, and NextStep contains "getspin destroy".

func TestDeploymentLifecycle(t *testing.T)
// CreateDeployment(dep_... deploy CHECKING_SOURCE), then Advance through BUILDING, PLANNED, APPROVED, UPLOADING,
// PUBLISHING, VERIFYING and SUCCEEDED. Deployment(id).State is SUCCEEDED, FinishedAt equals the last time,
// and Stages(id) lists all 8 states in order.

func TestCreateDeploymentWrongInitialState(t *testing.T)
// a rollback created in CHECKING_SOURCE has code INVALID_INPUT

func TestAdvanceInvalid(t *testing.T)
// After SUCCEEDED, Advance(id, BUILDING) has code INVALID_TRANSITION.
// Deployment(id).State is still SUCCEEDED, and len(Stages(id)) is unchanged.

func TestAdvanceNeedsAttentionUnsettled(t *testing.T)
// a deploy advanced to PUBLISHING, then NEEDS_ATTENTION, has Settled == false

func TestDeploymentNotFound(t *testing.T)
// Deployment("dep_missing01") has code NOT_FOUND

func TestUnknownStoredState(t *testing.T)
// After UPDATE deployments SET state = 'WAITING', Deployment(id) has code STATE_INVALID

func TestTimesRoundTrip(t *testing.T)
// StartedAt = time.Date(2026, 12, 27, 23, 59, 59, 123456789, time.FixedZone("IST", 19800)).
// Read back, StartedAt.Equal(original) is true.

func TestUpdateDeploymentKeepsState(t *testing.T)
// UpdateDeployment with State set to SUCCEEDED and PlanID set: the stored state is unchanged, and PlanID is saved.
```

- [ ] **Step 2: Run them to see them fail**

Run: `go test -race ./internal/state/ -run 'Region|Deployment|Advance|Times|Unknown'`
Expected: FAIL, with `undefined: Deployment`.

- [ ] **Step 3: Implement `deployments.go`**

- [ ] **Step 4: Run them to see them pass**

Run: `go test -race ./internal/state/`
Expected: `ok`.

---

### Task 5: Interrupted deployments

**Files:**
- Create: `internal/state/interrupted.go`
- Test: `internal/state/interrupted_test.go`

**Interfaces:**
- Consumes: `Advance`, `Deployment` (Task 4), and `plans.expires_at`, which Task 6 writes. This task's tests insert plan rows with plain SQL.
- Produces:
  ```go
  func (l *Lock) Interrupted(now time.Time) ([]Deployment, error)
  func (l *Lock) MarkSettled(id domain.DeploymentID) error
  ```
- `Interrupted` is called right after taking the lock, before the holder creates or advances its own deployment.
  1. **Cancelled automatically:** every deployment in `CHECKING_SOURCE`, `BUILDING`, `APPROVED`, `UPLOADING` or `AWAITING_DECISION` moves to `CANCELLED` through `Advance`. So does every deployment in `PLANNED` whose plan's `expires_at` is before `now`. Each gets a log line: `"Cancelled: getSpin stopped before this deployment changed the live site."` Log lines exist from Task 7; until then, this task asserts only the state change. Task 7 adds the log assertion.
  2. **Returned as blocking:** every deployment in `PROVISIONING`, `PUBLISHING` or `VERIFYING`, plus every deployment in `NEEDS_ATTENTION` with `Settled == false`. They come back oldest first. `Interrupted` does not change them.
- `MarkSettled` sets `settled = true` on a `NEEDS_ATTENTION` deployment. On any other state it fails with `INVALID_INPUT`.

- [ ] **Step 1: Write the failing tests**

```go
func TestInterruptedCancelsBeforeCloud(t *testing.T)
// Deployments left in BUILDING, UPLOADING and AWAITING_DECISION (deploy), and APPROVED (rollback).
// Interrupted(now) returns no deployments, and all four are now CANCELLED.

func TestInterruptedBlocksAfterCloud(t *testing.T)
// Deployments left in PROVISIONING, PUBLISHING and VERIFYING. Interrupted returns all three, oldest first,
// and their states are unchanged.

func TestInterruptedNeedsAttention(t *testing.T)
// One deployment ended NEEDS_ATTENTION (unsettled), another SUCCEEDED. Interrupted returns only the first.
// After MarkSettled(first), Interrupted returns none.

func TestInterruptedPlanned(t *testing.T)
// One PLANNED deployment whose plan expires_at is now+1m, and one whose plan expired at now-1m.
// Interrupted cancels only the expired one and returns none.

func TestMarkSettledWrongState(t *testing.T)
// MarkSettled on a SUCCEEDED deployment has code INVALID_INPUT
```

- [ ] **Step 2: Run them to see them fail**

Run: `go test -race ./internal/state/ -run 'Interrupted|MarkSettled'`
Expected: FAIL, with `undefined: (*Lock).Interrupted`.

- [ ] **Step 3: Implement `interrupted.go`**

- [ ] **Step 4: Run them to see them pass**

Run: `go test -race ./internal/state/`
Expected: `ok`.

---

### Task 6: Saved plans and single-use approvals

**Files:**
- Create: `internal/state/approvals.go`
- Test: `internal/state/approvals_test.go`

**Interfaces:**
- Consumes: `Advance`, `UpdateDeployment` (Task 4), and `TofuDir` (Task 3).
- Produces:
  ```go
  type SavedPlan struct {
  	Plan         domain.DeploymentPlan
  	DeploymentID domain.DeploymentID
  	Hash         string
  	ExpiresAt    time.Time
  }
  func (l *Lock) SavePlan(s SavedPlan) error
  func (l *Lock) DeletePlan(id domain.PlanID) error
  func (p *Project) Plan(id domain.PlanID) (SavedPlan, error)
  func (p *Project) SaveApprovalRequest(r domain.ApprovalRequest) error
  func (p *Project) ApprovalRequest(id domain.RequestID) (domain.ApprovalRequest, error)
  func (p *Project) RecordApproval(request domain.RequestID, a domain.Approval) error
  func (p *Project) Approval(id domain.ApprovalID) (domain.Approval, error)
  func (l *Lock) Approve(deployment domain.DeploymentID, approval domain.ApprovalID, at time.Time) error
  ```
- `SavePlan` stores the plan as JSON (`encoding/json`) and requires `Plan.Validate()` to report no issues.
- `DeletePlan` deletes the row and `tofu/plans/<plan-id>.tfplan` if it exists, in that order. A missing file is not an error.
- `Plan` returns `NOT_FOUND` for an unknown ID.
- Approval requests are saved with `json.Marshal(r)`, using `ApprovalRequest`'s own JSON methods, and read back with `json.Unmarshal`.
- Saving or recording approvals does not take the lock: `getspin approve` runs without it.
- `Approve`, in one transaction:
  1. `UPDATE approvals SET used_at = ? WHERE approval_id = ? AND used_at IS NULL`. Zero affected rows fails with `APPROVAL_USED`, or `NOT_FOUND` when the approval does not exist.
  2. Advances the deployment to `APPROVED`, with the transition check.
  3. Writes `approval_id`, `approval_method` and `approved_at` on the deployment.

  If any step fails, the whole transaction rolls back. Checking the subject hash and expiry is the caller's job, through `domain.Approval.Permits` (B5).
- Ruling: two concurrent uses of one approval cannot both reach `Approve`, because `Approve` needs the project's lock. The `used_at IS NULL` guard is kept as a second line of defence (threat model row 4). It is tested by `TestApproveOnce`, not by a concurrency test.

- [ ] **Step 1: Write the failing tests**

```go
func TestPlanRoundTrip(t *testing.T)
// SavePlan(SavedPlan{Plan: samplePlan(), ...}) then Plan(id) is reflect.DeepEqual to what was saved.
// samplePlan is a test helper in approvals_test.go that builds a plan from domain types, for which Validate reports no issues.
// state may not import simulation.

func TestDeletePlanRemovesFile(t *testing.T)
// Write tofu/plans/<id>.tfplan. After DeletePlan(id), Plan(id) has code NOT_FOUND and the file is gone.

func TestApprovalRequestRoundTrip(t *testing.T)
// a DeploySubject request saved and read back has an equal SubjectHash and an equal Subject.Action()

func TestApproveOnce(t *testing.T)
// After RecordApproval, Approve(dep, apr, at) succeeds: the deployment is APPROVED, and Approval(apr).UsedAt equals at.
// A second Approve on another PLANNED deployment with the same approval has code APPROVAL_USED,
// and that deployment is still PLANNED.

func TestApproveRollsBackOnBadTransition(t *testing.T)
// Approve on a deployment in BUILDING has code INVALID_TRANSITION, and the approval's UsedAt is still zero.
```

- [ ] **Step 2: Run them to see them fail**

Run: `go test -race ./internal/state/ -run 'Plan|Approv'`
Expected: FAIL, with `undefined: SavedPlan`.

- [ ] **Step 3: Implement `approvals.go`**

- [ ] **Step 4: Run them to see them pass**

Run: `go test -race ./internal/state/`
Expected: `ok`.

---

### Task 7: Releases, logs and the audit record

**Files:**
- Create: `internal/state/releases.go`
- Create: `internal/state/logs.go`
- Test: `internal/state/releases_test.go`
- Test: `internal/state/logs_test.go`
- Modify: `internal/state/interrupted.go`, `internal/state/interrupted_test.go` (log the automatic cancellation, as Task 5 deferred)

**Interfaces:**
- Consumes: `Lock`, `Project` (Task 3), and `Interrupted` (Task 5).
- Produces:
  ```go
  type Release struct {
  	domain.Release
  	BuildFingerprint string
  	ArtifactChecksum string
  	VerifiedAt       time.Time
  }
  func (l *Lock) SaveRelease(r Release) error
  func (l *Lock) Succeed(id domain.DeploymentID, live domain.ReleaseID, at time.Time) error
  func (l *Lock) MarkRolledBack(id domain.ReleaseID) error
  func (l *Lock) MarkRemoved(id domain.ReleaseID) error
  func (p *Project) Releases() ([]Release, error)

  type LogLine struct {
  	Seq   int64
  	At    time.Time
  	Stage domain.State
  	Text  string
  }
  const maxLogLine = 4096
  func (l *Lock) AppendLog(id domain.DeploymentID, stage domain.State, text string, at time.Time) error
  func (p *Project) Logs(id domain.DeploymentID, after int64, limit int) ([]LogLine, error)

  type AuditAction string
  const (
  	AuditProvision AuditAction = "provision"
  	AuditUpload    AuditAction = "upload"
  	AuditPublish   AuditAction = "publish"
  	AuditRollback  AuditAction = "rollback"
  	AuditCleanup   AuditAction = "cleanup"
  	AuditDestroy   AuditAction = "destroy"
  )
  func (l *Lock) Audit(id domain.DeploymentID, action AuditAction, details any, at time.Time) error
  ```
- `Release.Live` is not stored. `Releases` sets it from `project.live_release_id` and returns the newest first.
- `SaveRelease` requires `ReleaseID.Valid()` and sets `Retained = true`.
- `Succeed` requires an existing release with `VerifiedAt` set, and in one transaction advances the deployment to `SUCCEEDED` and updates `project.live_release_id` (§9.6, design section 4.3).
- `MarkRemoved` sets `retained = false`, and refuses the live release with `INVALID_INPUT`.
- `AppendLog`:
  - It cuts text longer than `maxLogLine` bytes at a UTF-8 boundary and appends `" [cut]"`.
  - `seq` is the next number for that deployment, starting at 1.
  - It does not redact; the caller passes text it has already redacted.
- `Logs` returns lines with `seq > after`, oldest first, at most `limit`, where `limit` is from 1 to `engine.MaxLogLines` (500). Repeat that number as an unexported constant; `state` must not import `engine`.
- `Audit` stores `details` as JSON. Rows are only ever inserted, and the package offers no way to change or delete them.

- [ ] **Step 1: Write the failing tests**

```go
func TestReleasesLiveFlag(t *testing.T)
// Save rel_a and rel_b, then Succeed(dep, rel_b). Releases() lists rel_b first, with Live true, and rel_a with Live false.

func TestSetLiveUnknownRelease(t *testing.T)
// Succeed(dep, "rel_missing01") has code NOT_FOUND

func TestMarkRemovedRefusesLive(t *testing.T)
// MarkRemoved on the live release has code INVALID_INPUT. On another release it sets Retained false.

func TestLogsPaging(t *testing.T)
// Append 5 lines. Logs(id, 0, 2) returns seq 1 and 2. Logs(id, 2, 10) returns 3, 4 and 5. Logs(id, 5, 10) is empty.

func TestLogLineCut(t *testing.T)
// a 5000-byte line of "é" is stored at most maxLogLine+6 bytes long, is valid UTF-8, and ends with " [cut]"

func TestLogsLimit(t *testing.T)
// Logs(id, 0, 0) and Logs(id, 0, 501) both have code INVALID_INPUT

func TestAuditAppends(t *testing.T)
// two Audit calls make two rows, in order, with their JSON details

func TestInterruptedLogsCancellation(t *testing.T)
// after Interrupted cancels a BUILDING deployment, Logs(id, 0, 10) ends with the cancellation line
```

- [ ] **Step 2: Run them to see them fail**

Run: `go test -race ./internal/state/ -run 'Release|Log|Audit|InterruptedLogs'`
Expected: FAIL, with `undefined: Release`.

- [ ] **Step 3: Implement `releases.go` and `logs.go`, and add the cancellation log line to `Interrupted`**

- [ ] **Step 4: Run them to see them pass**

Run: `go test -race ./internal/state/`
Expected: `ok`.

---

### Task 8: OpenTofu state copies, and the whole check

**Files:**
- Create: `internal/state/tofu.go`
- Test: `internal/state/tofu_test.go`

**Interfaces:**
- Consumes: `writePrivateFile` (Task 2), `TofuDir` (Task 3), and `Lock`.
- Produces:
  ```go
  const keptStateCopies = 20
  func (l *Lock) SnapshotTofuState(id domain.DeploymentID, at time.Time) error
  ```
- `SnapshotTofuState` copies `tofu/terraform.tfstate` to `tofu/history/<at in UTC, format 20060102T150405.000000000Z>-<deployment id>.tfstate`, through `writePrivateFile`.
- It then deletes the oldest copies beyond `keptStateCopies`, ordered by file name.
- A missing `terraform.tfstate` (a first deployment) is not an error, and creates no copy.

- [ ] **Step 1: Write the failing tests**

```go
func TestSnapshotTofuState(t *testing.T)
// write tofu/terraform.tfstate "v1". SnapshotTofuState(dep, t1) makes one history file containing "v1", with mode 0o600.

func TestSnapshotKeepsTwenty(t *testing.T)
// 25 snapshots at increasing times leave exactly 20 files, the newest 20 by name

func TestSnapshotWithoutState(t *testing.T)
// with no terraform.tfstate, SnapshotTofuState returns nil, and tofu/history holds no files
```

- [ ] **Step 2: Run them to see them fail**

Run: `go test -race ./internal/state/ -run Snapshot`
Expected: FAIL, with `undefined: (*Lock).SnapshotTofuState`.

- [ ] **Step 3: Implement `tofu.go`**

- [ ] **Step 4: Run the whole repository check**

Run: `make check`
Expected: every package `ok` (including `internal`, where the architecture test lives, and `internal/state`), and no gofmt, vet or staticcheck output.

- [ ] **Step 5: Check the package's surface against the design**

Run: `go doc -all ./internal/state | grep -E '^func|^type|^const'`
Expected: exactly the exported names listed in the Interfaces blocks of Tasks 1 to 8, and no others.
