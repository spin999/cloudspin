package state

import (
	"database/sql"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"slices"
	"time"

	"getspin/internal/domain"
)

type ProjectRecord struct {
	Region string

	LiveReleaseID domain.ReleaseID

	LastInfrastructureChangeAt time.Time

	LastExportAt time.Time
}

type Deployment struct {
	ID                domain.DeploymentID
	Operation         domain.Operation
	State             domain.State
	Settled           bool
	PlanID            domain.PlanID
	ReleaseID         domain.ReleaseID
	PreviousReleaseID domain.ReleaseID
	Repository        string
	Branch            string
	CommitSHA         domain.CommitSHA
	BuildFingerprint  string
	ArtifactChecksum  string
	PlanHash          string
	ApprovalID        domain.ApprovalID
	ApprovalMethod    domain.ApprovalMethod
	ApprovedAt        time.Time
	CLIVersion        string
	ModuleVersion     string
	OpenTofuVersion   string
	PullRequestURL    string
	BranchCheck       *domain.BranchCheck
	Failure           *domain.Failure
	Verification      jsontext.Value
	StartedAt         time.Time
	UpdatedAt         time.Time
	FinishedAt        time.Time
}

type Stage struct {
	State domain.State

	EnteredAt time.Time
}

var knownStates = []domain.State{
	domain.StateCheckingSource, domain.StateBuilding, domain.StatePlanned, domain.StateApproved,
	domain.StateProvisioning, domain.StateUploading, domain.StateAwaitingDecision, domain.StatePublishing,
	domain.StateVerifying, domain.StateSucceeded, domain.StateAwaitingMerge, domain.StateNoChange,
	domain.StateCancelled, domain.StateFailed, domain.StateReverted, domain.StateNeedsAttention,
}

var knownOperations = []domain.Operation{domain.OperationDeploy, domain.OperationRollback, domain.OperationDestroy}

var knownMethods = []domain.ApprovalMethod{"", domain.ApprovedInTerminal, domain.ApprovedInClient, domain.ApprovedOnDashboard, domain.ApprovedByFlag}

func (l *Lock) held() error {
	if l.file == nil {
		return domain.Errorf(domain.CodeInvalidInput, "the lock was already released")
	}
	return nil
}

func (p *Project) Record() (ProjectRecord, error) {
	var r ProjectRecord
	var change, export string
	err := p.db.QueryRow(
		`SELECT region, live_release_id, last_infrastructure_change_at, last_export_at FROM project WHERE id = 1`,
	).Scan(&r.Region, &r.LiveReleaseID, &change, &export)
	if err != nil {
		return ProjectRecord{}, stateError("cannot read the project record", err)
	}
	if r.LastInfrastructureChangeAt, err = parseTime(change); err != nil {
		return ProjectRecord{}, err
	}
	if r.LastExportAt, err = parseTime(export); err != nil {
		return ProjectRecord{}, err
	}
	return r, nil
}

func (l *Lock) SaveRecord(r ProjectRecord) error {
	if err := l.held(); err != nil {
		return err
	}
	_, err := l.project.db.Exec(
		`UPDATE project SET region = ?, live_release_id = ?, last_infrastructure_change_at = ?, last_export_at = ? WHERE id = 1`,
		r.Region, r.LiveReleaseID, formatTime(r.LastInfrastructureChangeAt), formatTime(r.LastExportAt),
	)
	if err != nil {
		return stateError("cannot write the project record", err)
	}
	return nil
}

func (l *Lock) CheckRegion(region string) error {
	if err := l.held(); err != nil {
		return err
	}
	r, err := l.project.Record()
	if err != nil {
		return err
	}
	if r.Region == "" {
		r.Region = region
		return l.SaveRecord(r)
	}
	if r.Region != region {
		return &domain.Error{
			Code:     domain.CodeConfigInvalid,
			Message:  "this project is deployed in " + r.Region + ", and target.region is now " + region,
			NextStep: "Run getspin destroy, then deploy to the new region.",
		}
	}
	return nil
}

func (l *Lock) CreateDeployment(d Deployment) error {
	if err := l.held(); err != nil {
		return err
	}
	if !d.ID.Valid() {
		return domain.Errorf(domain.CodeInvalidInput, "%q is not a deployment ID", d.ID)
	}
	if !slices.Contains(knownOperations, d.Operation) || d.State != d.Operation.InitialState() {
		return domain.Errorf(domain.CodeInvalidInput, "a %s cannot start in %s", d.Operation, d.State)
	}
	needsApproval := d.State == domain.StateApproved
	if needsApproval && d.ApprovalID == "" {
		return &domain.Error{Code: domain.CodeApprovalRequired, Message: "a " + string(d.Operation) + " needs an approval"}
	}
	if !needsApproval {
		d.ApprovalID, d.ApprovalMethod, d.ApprovedAt = "", "", time.Time{}
	}
	d.Settled = true
	d.UpdatedAt = d.StartedAt
	d.FinishedAt = time.Time{}
	failure, verification, branch, err := encodeResults(d)
	if err != nil {
		return err
	}
	return l.project.transaction(func(tx *sql.Tx) error {
		if needsApproval {
			a, err := useApproval(tx, d.ApprovalID, d.StartedAt)
			if err != nil {
				return err
			}
			d.ApprovalMethod, d.ApprovedAt = a.Method, a.ApprovedAt
		}
		if _, err := tx.Exec(`INSERT INTO deployments (`+deploymentColumns+`) VALUES (`+placeholders(deploymentColumnCount)+`)`,
			deploymentValues(d, failure, verification, branch)...); err != nil {
			return err
		}
		return insertStage(tx, d.ID, d.State, d.StartedAt)
	})
}

func (l *Lock) UpdateDeployment(d Deployment) error {
	if err := l.held(); err != nil {
		return err
	}
	failure, verification, branch, err := encodeResults(d)
	if err != nil {
		return err
	}
	result, err := l.project.db.Exec(`UPDATE deployments SET
		plan_id = ?, release_id = ?, previous_release_id = ?, repository = ?, branch = ?, commit_sha = ?,
		build_fingerprint = ?, artifact_checksum = ?, plan_hash = ?,
		cli_version = ?, module_version = ?, opentofu_version = ?, pull_request_url = ?, failure = ?, verification = ?, branch_check = ?
		WHERE deployment_id = ?`,
		d.PlanID, d.ReleaseID, d.PreviousReleaseID, d.Repository, d.Branch, d.CommitSHA,
		d.BuildFingerprint, d.ArtifactChecksum, d.PlanHash,
		d.CLIVersion, d.ModuleVersion, d.OpenTofuVersion, d.PullRequestURL, failure, verification, branch, d.ID)
	if err != nil {
		return stateError("cannot write deployment "+string(d.ID), err)
	}
	return requireRow(result, d.ID)
}

func (l *Lock) Advance(id domain.DeploymentID, to domain.State, at time.Time) error {
	if err := l.held(); err != nil {
		return err
	}
	return l.project.transaction(func(tx *sql.Tx) error {
		return advanceIn(tx, id, to, at)
	})
}

func advanceIn(tx *sql.Tx, id domain.DeploymentID, to domain.State, at time.Time) error {
	var operation domain.Operation
	var from domain.State
	err := tx.QueryRow(`SELECT operation, state FROM deployments WHERE deployment_id = ?`, id).Scan(&operation, &from)
	if errors.Is(err, sql.ErrNoRows) {
		return notFound(id)
	}
	if err != nil {
		return err
	}
	if err := operation.CheckTransition(from, to); err != nil {
		return err
	}
	finished := ""
	if to.Finished() {
		finished = formatTime(at)
	}
	if _, err := tx.Exec(`UPDATE deployments SET state = ?, settled = ?, updated_at = ?, finished_at = ? WHERE deployment_id = ?`,
		to, to != domain.StateNeedsAttention, formatTime(at), finished, id); err != nil {
		return err
	}
	return insertStage(tx, id, to, at)
}

func insertStage(tx *sql.Tx, id domain.DeploymentID, s domain.State, at time.Time) error {
	_, err := tx.Exec(`INSERT INTO deployment_stages (deployment_id, seq, state, entered_at)
		SELECT ?, coalesce(max(seq), 0) + 1, ?, ? FROM deployment_stages WHERE deployment_id = ?`, id, s, formatTime(at), id)
	return err
}

func (p *Project) Deployment(id domain.DeploymentID) (Deployment, error) {
	d, err := scanDeployment(p.db.QueryRow(`SELECT `+deploymentColumns+` FROM deployments WHERE deployment_id = ?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return Deployment{}, notFound(id)
	}
	return d, err
}

func (p *Project) Deployments(limit int) ([]Deployment, error) {
	return p.queryDeployments(`SELECT `+deploymentColumns+` FROM deployments ORDER BY started_at DESC, deployment_id DESC LIMIT ?`, limit)
}

func (p *Project) queryDeployments(query string, args ...any) ([]Deployment, error) {
	rows, err := p.db.Query(query, args...)
	if err != nil {
		return nil, stateError("cannot read the deployments", err)
	}
	defer rows.Close()
	var list []Deployment
	for rows.Next() {
		d, err := scanDeployment(rows)
		if err != nil {
			return nil, err
		}
		list = append(list, d)
	}
	if err := rows.Err(); err != nil {
		return nil, stateError("cannot read the deployments", err)
	}
	return list, nil
}

func (p *Project) Stages(id domain.DeploymentID) ([]Stage, error) {
	rows, err := p.db.Query(`SELECT state, entered_at FROM deployment_stages WHERE deployment_id = ? ORDER BY seq`, id)
	if err != nil {
		return nil, stateError("cannot read the stages of "+string(id), err)
	}
	defer rows.Close()
	var stages []Stage
	for rows.Next() {
		var s Stage
		var entered string
		if err := rows.Scan(&s.State, &entered); err != nil {
			return nil, stateError("cannot read the stages of "+string(id), err)
		}
		if !slices.Contains(knownStates, s.State) {
			return nil, unknownValue("state", string(s.State))
		}
		if s.EnteredAt, err = parseTime(entered); err != nil {
			return nil, err
		}
		stages = append(stages, s)
	}
	if err := rows.Err(); err != nil {
		return nil, stateError("cannot read the stages of "+string(id), err)
	}
	return stages, nil
}

const deploymentColumns = `deployment_id, operation, state, settled, plan_id, release_id, previous_release_id, repository,
	branch, commit_sha, build_fingerprint, artifact_checksum, plan_hash, approval_id, approval_method, approved_at,
	cli_version, module_version, opentofu_version, pull_request_url, failure, verification, started_at, updated_at, finished_at,
	branch_check`

const deploymentColumnCount = 26

func deploymentValues(d Deployment, failure, verification, branch string) []any {
	return []any{
		d.ID, d.Operation, d.State, d.Settled, d.PlanID, d.ReleaseID, d.PreviousReleaseID, d.Repository,
		d.Branch, d.CommitSHA, d.BuildFingerprint, d.ArtifactChecksum, d.PlanHash, d.ApprovalID, d.ApprovalMethod, formatTime(d.ApprovedAt),
		d.CLIVersion, d.ModuleVersion, d.OpenTofuVersion, d.PullRequestURL, failure, verification,
		formatTime(d.StartedAt), formatTime(d.UpdatedAt), formatTime(d.FinishedAt), branch,
	}
}

type scanner interface {
	Scan(dest ...any) error
}

func scanDeployment(row scanner) (Deployment, error) {
	var d Deployment
	var approved, failure, verification, started, updated, finished, branch string
	err := row.Scan(&d.ID, &d.Operation, &d.State, &d.Settled, &d.PlanID, &d.ReleaseID, &d.PreviousReleaseID, &d.Repository,
		&d.Branch, &d.CommitSHA, &d.BuildFingerprint, &d.ArtifactChecksum, &d.PlanHash, &d.ApprovalID, &d.ApprovalMethod, &approved,
		&d.CLIVersion, &d.ModuleVersion, &d.OpenTofuVersion, &d.PullRequestURL, &failure, &verification, &started, &updated, &finished, &branch)
	if errors.Is(err, sql.ErrNoRows) {
		return Deployment{}, err
	}
	if err != nil {
		return Deployment{}, stateError("cannot read a deployment", err)
	}
	if !slices.Contains(knownOperations, d.Operation) {
		return Deployment{}, unknownValue("operation", string(d.Operation))
	}
	if !slices.Contains(knownStates, d.State) {
		return Deployment{}, unknownValue("state", string(d.State))
	}
	if !slices.Contains(knownMethods, d.ApprovalMethod) {
		return Deployment{}, unknownValue("approval method", string(d.ApprovalMethod))
	}
	for _, field := range []struct {
		text string
		into *time.Time
	}{{approved, &d.ApprovedAt}, {started, &d.StartedAt}, {updated, &d.UpdatedAt}, {finished, &d.FinishedAt}} {
		if *field.into, err = parseTime(field.text); err != nil {
			return Deployment{}, err
		}
	}
	if failure != "" {
		d.Failure = &domain.Failure{}
		if err := json.Unmarshal([]byte(failure), d.Failure); err != nil {
			return Deployment{}, stateError("cannot read the failure of "+string(d.ID), err)
		}
	}
	if verification != "" {
		d.Verification = jsontext.Value(verification)
	}
	if branch != "" {
		d.BranchCheck = &domain.BranchCheck{}
		if err := json.Unmarshal([]byte(branch), d.BranchCheck); err != nil {
			return Deployment{}, stateError("cannot read the branch check of "+string(d.ID), err)
		}
	}
	return d, nil
}

func encodeResults(d Deployment) (failure, verification, branch string, err error) {
	if d.Failure != nil {
		data, err := json.Marshal(d.Failure)
		if err != nil {
			return "", "", "", domain.Errorf(domain.CodeInvalidInput, "cannot encode the failure: %v", err)
		}
		failure = string(data)
	}
	if len(d.Verification) > 0 {
		if !d.Verification.IsValid() {
			return "", "", "", domain.Errorf(domain.CodeInvalidInput, "the verification result is not JSON")
		}
		verification = string(d.Verification)
	}
	if d.BranchCheck != nil {
		data, err := json.Marshal(d.BranchCheck)
		if err != nil {
			return "", "", "", domain.Errorf(domain.CodeInvalidInput, "cannot encode the branch check: %v", err)
		}
		branch = string(data)
	}
	return failure, verification, branch, nil
}

func (p *Project) transaction(fn func(tx *sql.Tx) error) error {
	tx, err := p.db.Begin()
	if err != nil {
		return stateError("cannot write the project records", err)
	}
	defer tx.Rollback()
	if err := fn(tx); err != nil {
		var e *domain.Error
		if errors.As(err, &e) {
			return err
		}
		return stateError("cannot write the project records", err)
	}
	if err := tx.Commit(); err != nil {
		return stateError("cannot write the project records", err)
	}
	return nil
}

func requireRow(result sql.Result, id any) error {
	n, err := result.RowsAffected()
	if err != nil {
		return stateError("cannot write the project records", err)
	}
	if n == 0 {
		return notFound(id)
	}
	return nil
}

func notFound(id any) error {
	return domain.Errorf(domain.CodeNotFound, "%v is not in this project's records", id)
}

func unknownValue(what, value string) error {
	return &domain.Error{
		Code:     domain.CodeStateInvalid,
		Message:  "the project records hold an unknown " + what + " " + value,
		NextStep: "Upgrade getSpin, then try again.",
	}
}

func placeholders(n int) string {
	s := "?"
	for range n - 1 {
		s += ", ?"
	}
	return s
}
