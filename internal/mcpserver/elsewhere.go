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

// askElsewhere lets the dashboard answer too, and reports whether it can.
func askElsewhere[Out any](ctx context.Context, s *server, c call, request domain.ApprovalRequest, run func(context.Context) (Out, error)) bool {
	subject, isPlan := request.Subject.(domain.DeploySubject)
	if s.Answers == nil || !isPlan {
		return false
	}
	plan, err := s.Engine.Plan(ctx, c.root, subject.PlanID)
	if err != nil {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if before := s.elsewhere[c.key]; before != nil {
		// The developer may be confirming it right now, and the next call gets an answer.
		if before.question.Open() || before.question.Answered() {
			return true
		}
		before.question.Close()
		delete(s.elsewhere, c.key)
	}
	// The call ends before the developer answers.
	ctx = context.WithoutCancel(ctx)
	e := &elsewhere{}
	question, err := s.Answers.Ask(ctx, plan, s.Simulated, func(d answer.Decision) error {
		if d == answer.Cancel {
			e.err = declined()
			return nil
		}
		if _, e.err = s.Approvals.Approve(ctx, c.root, request.RequestID, domain.ApprovedOnDashboard); e.err != nil {
			return e.err
		}
		var out Out
		out, e.err = run(ctx)
		e.out = out
		return e.err
	})
	if err != nil {
		return false
	}
	e.question = question
	s.elsewhere[c.key] = e
	return true
}

// answeredElsewhere returns the result of a call that the dashboard answered first. With
// end, the dashboard can no longer answer afterwards.
func answeredElsewhere[Out any](s *server, c call, end bool) (out Out, err error, answered bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	e := s.elsewhere[c.key]
	if e == nil || !end && !e.question.Answered() {
		return out, nil, false
	}
	delete(s.elsewhere, c.key)
	if e.question.Close() {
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
