package orchestrator

import (
	"context"
	"time"

	"getspin/internal/approval"
	"getspin/internal/config"
	"getspin/internal/domain"
	"getspin/internal/engine"
	"getspin/internal/state"
	"getspin/internal/workspace"
)

type Approvals struct {
	Store  state.Store
	Memory *approval.Memory
	Now    func() time.Time
	NewID  func() string
}

var _ engine.ApprovalAuthority = Approvals{}

func (a Approvals) open(projectRoot string) (*state.Project, error) {
	cfg, err := config.Load(workspace.ConfigPath(projectRoot))
	if err != nil {
		return nil, err
	}
	return a.Store.Open(state.KeyFor(cfg))
}

func (a Approvals) Request(ctx context.Context, projectRoot string, id domain.RequestID) (domain.ApprovalRequest, error) {
	if err := engine.ValidateRoot(projectRoot); err != nil {
		return domain.ApprovalRequest{}, err
	}
	if p, err := a.open(projectRoot); err == nil {
		defer p.Close()
		request, err := p.ApprovalRequest(id)
		if !domain.HasCode(err, domain.CodeNotFound) {
			return request, err
		}
	}
	return a.Memory.Request(ctx, projectRoot, id)
}

func (a Approvals) Approve(ctx context.Context, projectRoot string, id domain.RequestID, method domain.ApprovalMethod) (domain.Approval, error) {
	if err := engine.ValidateRoot(projectRoot); err != nil {
		return domain.Approval{}, err
	}
	p, err := a.open(projectRoot)
	if err != nil {
		return a.Memory.Approve(ctx, projectRoot, id, method)
	}
	defer p.Close()
	request, err := p.ApprovalRequest(id)
	if domain.HasCode(err, domain.CodeNotFound) {
		return a.Memory.Approve(ctx, projectRoot, id, method)
	}
	if err != nil {
		return domain.Approval{}, err
	}
	now := a.Now()
	approved := domain.Approval{
		ApprovalID: domain.ApprovalID("apr_" + a.NewID()), SubjectHash: request.SubjectHash, Method: method,
		ApprovedAt: now, ExpiresAt: now.Add(domain.ApprovalLifetime),
	}
	return approved, p.RecordApproval(id, approved)
}

// Use uses up an approval for an action that is not a deployment. The request is saved, so
// that getspin approve finds it in another terminal. Before a project has a readable
// configuration there is no place for it, and only this process knows it.
func (a Approvals) Use(projectRoot string, subject domain.Subject) error {
	p, err := a.open(projectRoot)
	if err != nil {
		return a.Memory.Use(subject)
	}
	defer p.Close()
	id, err := a.require(p, subject)
	if err != nil {
		return err
	}
	_, err = p.UseApproval(id, a.Now())
	return err
}

var reasonOrder = []domain.ErrorCode{domain.CodeApprovalRequired, domain.CodeApprovalMethodNotAllowed, domain.CodeApprovalUsed, domain.CodeApprovalExpired}

func (a Approvals) require(p *state.Project, subject domain.Subject) (domain.ApprovalID, error) {
	if err := subject.Validate().Err(domain.CodeInvalidInput, "The action"); err != nil {
		return "", err
	}
	hash, now := domain.HashSubject(subject), a.Now()
	found, err := p.ApprovalsFor(hash)
	if err != nil {
		return "", err
	}
	reason := domain.CodeApprovalRequired
	for _, approved := range found {
		why := approved.Permits(subject, now)
		if why == "" {
			return approved.ApprovalID, nil
		}
		if rank(why) > rank(reason) {
			reason = why
		}
	}
	request := domain.ApprovalRequest{RequestID: domain.RequestID("req_" + a.NewID()), Subject: subject, SubjectHash: hash, CreatedAt: now}
	if err := p.SaveApprovalRequest(request); err != nil {
		return "", err
	}
	return "", domain.NewApprovalError(reason, request)
}

func rank(code domain.ErrorCode) int {
	for i, c := range reasonOrder {
		if c == code {
			return i
		}
	}
	return 0
}
