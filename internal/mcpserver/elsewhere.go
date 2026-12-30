package mcpserver

import (
	"context"

	"getspin/internal/answer"
	"getspin/internal/domain"
)

// elsewhere is a plan that the developer can also approve on the dashboard, while the
// client shows its own question. The client cannot be told to close that, so a deployment
// starts at once, and the answer to the client then only returns what became of it.
type elsewhere struct {
	question *answer.Question
	// out and err are set before the question counts as answered.
	out any
	err error
}

func declined() error {
	return &domain.Error{
		Code: domain.CodeApprovalDeclined, Message: "The developer did not approve this. Nothing was done.",
		NextStep: "Ask the developer what they want instead. Do not try again unless they ask for it.",
	}
}

func askElsewhere[Out any](ctx context.Context, s *server, request domain.ApprovalRequest, run func(context.Context) (Out, error)) {
	subject, isPlan := request.Subject.(domain.DeploySubject)
	if s.Answers == nil || !isPlan {
		return
	}
	plan, err := s.Engine.Plan(ctx, s.Root, subject.PlanID)
	if err != nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if before := s.elsewhere[request.SubjectHash]; before != nil {
		before.question.Close() // The client gave up on that question.
		delete(s.elsewhere, request.SubjectHash)
	}
	// The call ends before the developer answers.
	ctx = context.WithoutCancel(ctx)
	e := &elsewhere{}
	question, err := s.Answers.Ask(ctx, plan, s.Simulated, func(d answer.Decision) error {
		if d == answer.Cancel {
			e.err = declined()
			return nil
		}
		if _, e.err = s.Approvals.Approve(ctx, s.Root, request.RequestID, domain.ApprovedOnDashboard); e.err != nil {
			return e.err
		}
		var out Out
		out, e.err = run(ctx)
		e.out = out
		return e.err
	})
	if err != nil {
		return // The client still asks.
	}
	e.question = question
	s.elsewhere[request.SubjectHash] = e
}

// answeredElsewhere returns the result of a request that the dashboard answered before
// the client did. Otherwise, the dashboard can no longer answer it.
func answeredElsewhere[Out any](ctx context.Context, s *server, id domain.RequestID) (out Out, err error, answered bool) {
	request, err := s.Approvals.Request(ctx, s.Root, id)
	if err != nil {
		return out, nil, false // record reports it.
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	e := s.elsewhere[request.SubjectHash]
	delete(s.elsewhere, request.SubjectHash)
	if e == nil || e.question.Close() {
		return out, nil, false
	}
	out, _ = e.out.(Out)
	return out, e.err, true
}

func (s *server) stopAsking() {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, e := range s.elsewhere {
		e.question.Close()
	}
	clear(s.elsewhere)
}
