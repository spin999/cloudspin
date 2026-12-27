package simulation

import (
	"context"
	"fmt"
	"sync"
	"time"

	"getspin/internal/domain"
	"getspin/internal/engine"
)

// Approvals implements engine.ApprovalAuthority in memory with the real rules.
type Approvals struct {
	now func() time.Time

	mu        sync.Mutex
	next      int
	requests  map[domain.RequestID]domain.ApprovalRequest
	approvals []domain.Approval
}

var _ engine.ApprovalAuthority = (*Approvals)(nil)

func newApprovals(now func() time.Time) *Approvals {
	return &Approvals{now: now, requests: map[domain.RequestID]domain.ApprovalRequest{}}
}

func (a *Approvals) Request(_ context.Context, projectRoot string, id domain.RequestID) (domain.ApprovalRequest, error) {
	if err := engine.ValidateRoot(projectRoot); err != nil {
		return domain.ApprovalRequest{}, err
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.request(id)
}

func (a *Approvals) request(id domain.RequestID) (domain.ApprovalRequest, error) {
	request, ok := a.requests[id]
	if !ok {
		return request, domain.Errorf(domain.CodeNotFound, "No approval request %s.", id)
	}
	return request, nil
}

func (a *Approvals) Approve(_ context.Context, projectRoot string, id domain.RequestID, method domain.ApprovalMethod) (domain.Approval, error) {
	if err := engine.ValidateRoot(projectRoot); err != nil {
		return domain.Approval{}, err
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	request, err := a.request(id)
	if err != nil {
		return domain.Approval{}, err
	}
	now := a.now()
	approval := domain.Approval{
		ApprovalID: domain.ApprovalID("apr_" + a.suffix()), SubjectHash: request.SubjectHash, Method: method,
		ApprovedAt: now, ExpiresAt: now.Add(domain.ApprovalLifetime),
	}
	a.approvals = append(a.approvals, approval)
	return approval, nil
}

// consume uses up a valid approval of subject. Without one, it returns an error that
// carries a new request to show the developer.
func (a *Approvals) consume(subject domain.Subject) error {
	if err := subject.Validate().Err(domain.CodeInvalidInput, "The action"); err != nil {
		return err
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	now, hash := a.now(), domain.HashSubject(subject)
	reason := domain.CodeApprovalRequired
	for i := range a.approvals {
		approval := &a.approvals[i]
		if approval.SubjectHash != hash {
			continue
		}
		if reason = approval.Permits(subject, now); reason == "" {
			approval.UsedAt = now
			return nil
		}
	}
	request := domain.ApprovalRequest{
		RequestID: domain.RequestID("req_" + a.suffix()), Subject: subject, SubjectHash: hash, CreatedAt: now,
	}
	a.requests[request.RequestID] = request
	return domain.NewApprovalError(reason, request)
}

func (a *Approvals) suffix() string {
	a.next++
	return fmt.Sprintf("%08d", a.next)
}
