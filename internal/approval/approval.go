// Package approval records what the developer agreed to, for as long as getSpin runs.
package approval

import (
	"context"
	"crypto/rand"
	"strings"
	"sync"
	"time"

	"getspin/internal/domain"
	"getspin/internal/engine"
)

// Memory implements engine.ApprovalAuthority without saving anything, so another process
// cannot see its requests.
type Memory struct {
	now   func() time.Time
	newID func() string

	mu        sync.Mutex
	requests  map[domain.RequestID]domain.ApprovalRequest
	approvals []domain.Approval
}

var _ engine.ApprovalAuthority = (*Memory)(nil)

// New returns an empty Memory. newID returns the part of an identifier after its prefix.
func New(now func() time.Time, newID func() string) *Memory {
	return &Memory{now: now, newID: newID, requests: map[domain.RequestID]domain.ApprovalRequest{}}
}

func (a *Memory) Request(_ context.Context, projectRoot string, id domain.RequestID) (domain.ApprovalRequest, error) {
	if err := engine.ValidateRoot(projectRoot); err != nil {
		return domain.ApprovalRequest{}, err
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.request(id)
}

func (a *Memory) request(id domain.RequestID) (domain.ApprovalRequest, error) {
	request, ok := a.requests[id]
	if !ok {
		return request, domain.Errorf(domain.CodeNotFound, "No approval request %s.", id)
	}
	return request, nil
}

func (a *Memory) Approve(_ context.Context, projectRoot string, id domain.RequestID, method domain.ApprovalMethod) (domain.Approval, error) {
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
		ApprovalID: domain.ApprovalID("apr_" + a.newID()), SubjectHash: request.SubjectHash, Method: method,
		ApprovedAt: now, ExpiresAt: now.Add(domain.ApprovalLifetime),
	}
	a.approvals = append(a.approvals, approval)
	return approval, nil
}

// Use uses up a valid approval of subject. Without one, it returns an error that
// carries a new request to show the developer.
func (a *Memory) Use(subject domain.Subject) error {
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
		RequestID: domain.RequestID("req_" + a.newID()), Subject: subject, SubjectHash: hash, CreatedAt: now,
	}
	a.requests[request.RequestID] = request
	return domain.NewApprovalError(reason, request)
}

// RandomID returns an identifier that cannot be guessed.
func RandomID() string { return strings.ToLower(rand.Text()) }
