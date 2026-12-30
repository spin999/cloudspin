package state

import (
	"database/sql"
	"encoding/json/v2"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"time"

	"getspin/internal/domain"
)

type SavedPlan struct {
	Plan domain.DeploymentPlan

	DeploymentID domain.DeploymentID

	Hash string

	ExpiresAt time.Time
}

func (l *Lock) SavePlan(s SavedPlan) error {
	if err := l.held(); err != nil {
		return err
	}
	if err := s.Plan.Validate().Err(domain.CodeInvalidInput, "the plan"); err != nil {
		return err
	}
	data, err := json.Marshal(s.Plan)
	if err != nil {
		return domain.Errorf(domain.CodeInvalidInput, "cannot encode the plan: %v", err)
	}
	_, err = l.project.db.Exec(`INSERT INTO plans (plan_id, deployment_id, kind, plan, plan_hash, created_at, expires_at)
		VALUES (?, ?, ?, ?, ?, ?, ?)`, s.Plan.PlanID, s.DeploymentID, s.Plan.Kind, string(data), s.Hash,
		formatTime(s.Plan.CreatedAt), formatTime(s.ExpiresAt))
	if err != nil {
		return stateError("cannot save plan "+string(s.Plan.PlanID), err)
	}
	return nil
}

func (l *Lock) DeletePlan(id domain.PlanID) error {
	if err := l.held(); err != nil {
		return err
	}
	if _, err := l.project.db.Exec(`DELETE FROM plans WHERE plan_id = ?`, id); err != nil {
		return stateError("cannot delete plan "+string(id), err)
	}
	err := os.Remove(filepath.Join(l.project.TofuDir(), "plans", string(id)+".tfplan"))
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return stateError("cannot delete the saved OpenTofu plan of "+string(id), err)
	}
	return nil
}

func (p *Project) Plan(id domain.PlanID) (SavedPlan, error) {
	var s SavedPlan
	var data, expires string
	err := p.db.QueryRow(`SELECT deployment_id, plan, plan_hash, expires_at FROM plans WHERE plan_id = ?`, id).
		Scan(&s.DeploymentID, &data, &s.Hash, &expires)
	if errors.Is(err, sql.ErrNoRows) {
		return SavedPlan{}, notFound(id)
	}
	if err != nil {
		return SavedPlan{}, stateError("cannot read plan "+string(id), err)
	}
	if err := json.Unmarshal([]byte(data), &s.Plan); err != nil {
		return SavedPlan{}, stateError("cannot read plan "+string(id), err)
	}
	if s.ExpiresAt, err = parseTime(expires); err != nil {
		return SavedPlan{}, err
	}
	return s, nil
}

func (p *Project) SaveApprovalRequest(r domain.ApprovalRequest) error {
	if err := r.Validate().Err(domain.CodeInvalidInput, "the approval request"); err != nil {
		return err
	}
	data, err := json.Marshal(r)
	if err != nil {
		return domain.Errorf(domain.CodeInvalidInput, "cannot encode the approval request: %v", err)
	}
	_, err = p.db.Exec(`INSERT INTO approval_requests (request_id, action, request, subject_hash, created_at) VALUES (?, ?, ?, ?, ?)`,
		r.RequestID, r.Subject.Action(), string(data), r.SubjectHash, formatTime(r.CreatedAt))
	if err != nil {
		return stateError("cannot save approval request "+string(r.RequestID), err)
	}
	return nil
}

func (p *Project) ApprovalRequest(id domain.RequestID) (domain.ApprovalRequest, error) {
	var data string
	err := p.db.QueryRow(`SELECT request FROM approval_requests WHERE request_id = ?`, id).Scan(&data)
	if errors.Is(err, sql.ErrNoRows) {
		return domain.ApprovalRequest{}, notFound(id)
	}
	if err != nil {
		return domain.ApprovalRequest{}, stateError("cannot read approval request "+string(id), err)
	}
	var r domain.ApprovalRequest
	if err := json.Unmarshal([]byte(data), &r); err != nil {
		return domain.ApprovalRequest{}, stateError("cannot read approval request "+string(id), err)
	}
	return r, nil
}

func (p *Project) RecordApproval(request domain.RequestID, a domain.Approval) error {
	if !a.ApprovalID.Valid() || !slices.Contains(knownMethods[1:], a.Method) {
		return domain.Errorf(domain.CodeInvalidInput, "the approval %q is not valid", a.ApprovalID)
	}
	_, err := p.db.Exec(`INSERT INTO approvals (approval_id, request_id, subject_hash, method, approved_at, expires_at)
		VALUES (?, ?, ?, ?, ?, ?)`, a.ApprovalID, request, a.SubjectHash, a.Method, formatTime(a.ApprovedAt), formatTime(a.ExpiresAt))
	if err != nil {
		return stateError("cannot save approval "+string(a.ApprovalID), err)
	}
	return nil
}

func (p *Project) Approval(id domain.ApprovalID) (domain.Approval, error) {
	return scanApproval(p.db.QueryRow(`SELECT approval_id, subject_hash, method, approved_at, expires_at, coalesce(used_at, '')
		FROM approvals WHERE approval_id = ?`, id), id)
}

func scanApproval(row scanner, id domain.ApprovalID) (domain.Approval, error) {
	var a domain.Approval
	var approved, expires, used string
	err := row.Scan(&a.ApprovalID, &a.SubjectHash, &a.Method, &approved, &expires, &used)
	if errors.Is(err, sql.ErrNoRows) {
		return domain.Approval{}, notFound(id)
	}
	if err != nil {
		return domain.Approval{}, stateError("cannot read approval "+string(id), err)
	}
	if !slices.Contains(knownMethods[1:], a.Method) {
		return domain.Approval{}, unknownValue("approval method", string(a.Method))
	}
	for _, field := range []struct {
		text string
		into *time.Time
	}{{approved, &a.ApprovedAt}, {expires, &a.ExpiresAt}, {used, &a.UsedAt}} {
		if *field.into, err = parseTime(field.text); err != nil {
			return domain.Approval{}, err
		}
	}
	return a, nil
}

func (l *Lock) Approve(deployment domain.DeploymentID, approval domain.ApprovalID, at time.Time) error {
	if err := l.held(); err != nil {
		return err
	}
	return l.project.transaction(func(tx *sql.Tx) error {
		a, err := useApproval(tx, approval, at)
		if err != nil {
			return err
		}
		if err := advanceIn(tx, deployment, domain.StateApproved, at); err != nil {
			return err
		}
		_, err = tx.Exec(`UPDATE deployments SET approval_id = ?, approval_method = ?, approved_at = ? WHERE deployment_id = ?`,
			a.ApprovalID, a.Method, formatTime(a.ApprovedAt), deployment)
		return err
	})
}

func useApproval(tx *sql.Tx, approval domain.ApprovalID, at time.Time) (domain.Approval, error) {
	result, err := tx.Exec(`UPDATE approvals SET used_at = ? WHERE approval_id = ? AND used_at IS NULL`, formatTime(at), approval)
	if err != nil {
		return domain.Approval{}, err
	}
	a, err := scanApproval(tx.QueryRow(`SELECT approval_id, subject_hash, method, approved_at, expires_at, coalesce(used_at, '')
		FROM approvals WHERE approval_id = ?`, approval), approval)
	if err != nil {
		return domain.Approval{}, err
	}
	n, err := result.RowsAffected()
	if err != nil {
		return domain.Approval{}, err
	}
	if n != 1 {
		return domain.Approval{}, domain.Errorf(domain.CodeApprovalUsed, "approval %s was already used", approval)
	}
	return a, nil
}

func (p *Project) ApprovalsFor(hash string) ([]domain.Approval, error) {
	rows, err := p.db.Query(`SELECT approval_id, subject_hash, method, approved_at, expires_at, coalesce(used_at, '')
		FROM approvals WHERE subject_hash = ? AND used_at IS NULL ORDER BY approved_at DESC, approval_id DESC`, hash)
	if err != nil {
		return nil, stateError("cannot read the approvals", err)
	}
	defer rows.Close()
	var list []domain.Approval
	for rows.Next() {
		a, err := scanApproval(rows, "")
		if err != nil {
			return nil, err
		}
		list = append(list, a)
	}
	if err := rows.Err(); err != nil {
		return nil, stateError("cannot read the approvals", err)
	}
	return list, nil
}

func (l *Lock) UseApproval(id domain.ApprovalID, at time.Time) (domain.Approval, error) {
	if err := l.held(); err != nil {
		return domain.Approval{}, err
	}
	return l.project.UseApproval(id, at)
}

// UseApproval needs no lock, because an approval can be used only once in any case. It is
// for actions that are not deployments, such as opening a pull request.
func (p *Project) UseApproval(id domain.ApprovalID, at time.Time) (domain.Approval, error) {
	var used domain.Approval
	err := p.transaction(func(tx *sql.Tx) error {
		var err error
		used, err = useApproval(tx, id, at)
		return err
	})
	return used, err
}
