package cli

import (
	"context"
	"fmt"

	"getspin/internal/answer"
	"getspin/internal/domain"
	"getspin/internal/present"
)

// withApproval runs an operation. If it needs approval, it asks the developer and runs
// the operation again. If the subject changed in the meantime, it asks about the new one.
// A script cannot approve anything except a routine release, and only when approveRelease
// is set.
func withApproval[T any](ctx context.Context, s *session, approveRelease bool, run func() (T, error)) (T, error) {
	var none T
	answered := ""
	for {
		value, err := run()
		request, pending := domain.PendingApproval(err)
		if !pending || request.SubjectHash == answered {
			return value, err
		}
		if invalid := request.Validate().Err(domain.CodeApprovalMismatch, "The approval request"); invalid != nil {
			return none, invalid
		}

		method := domain.ApprovedByFlag
		if !approveRelease || !isRoutineRelease(request) || answered != "" {
			if !s.interactive {
				return none, err
			}
			if method, err = s.mustAgree(ctx, request, answered != ""); err != nil {
				return none, err
			}
		}
		if _, err := s.approvals.Approve(ctx, s.root, request.RequestID, method); err != nil {
			return none, err
		}
		answered = request.SubjectHash
	}
}

// mustAgree returns how the developer agreed to the request, or an error if they did not.
func (s *session) mustAgree(ctx context.Context, request domain.ApprovalRequest, changed bool) (domain.ApprovalMethod, error) {
	if changed {
		s.info("This changed since you answered, so please check it again.")
	}
	agreed, method, err := s.askDeveloper(ctx, request)
	if err == nil && !agreed {
		err = errCancelled
	}
	return method, err
}

func isRoutineRelease(request domain.ApprovalRequest) bool {
	deploy, ok := request.Subject.(domain.DeploySubject)
	return ok && deploy.Routine
}

// askDeveloper shows exactly what will happen and returns the developer's answer, and
// where they gave it.
func (s *session) askDeveloper(ctx context.Context, request domain.ApprovalRequest) (agreed bool, method domain.ApprovalMethod, err error) {
	text, err := present.Request(ctx, s.engine, s.root, request)
	if err != nil {
		return false, "", err
	}
	s.info(text)
	method = domain.ApprovedInTerminal
	switch subject := request.Subject.(type) {
	case domain.DeploySubject:
		return s.askAboutPlan(ctx, subject.PlanID)
	case domain.DestroySubject:
		typed, err := s.Prompt.Text(ctx, fmt.Sprintf("Type %s to delete everything listed above", subject.Project), "")
		return err == nil && typed == subject.Project, method, err
	default:
		agreed, err = s.Prompt.Confirm(ctx, "Continue?")
		return agreed, method, err
	}
}

// askAboutPlan asks in the terminal and on the dashboard at the same time. The first
// answer counts.
func (s *session) askAboutPlan(ctx context.Context, id domain.PlanID) (bool, domain.ApprovalMethod, error) {
	asking, stop := context.WithCancel(ctx)
	defer stop()
	decisions := make(chan answer.Decision, 1)
	var onDashboard *answer.Question
	if s.Answers != nil {
		plan, err := s.engine.Plan(ctx, s.root, id)
		if err != nil {
			return false, "", err
		}
		// Without the dashboard, the terminal still works.
		onDashboard, _ = s.Answers.Ask(ctx, plan, s.Simulated, func(d answer.Decision) error {
			decisions <- d
			stop()
			return nil
		})
	}
	agreed, err := s.Prompt.Confirm(asking, "Deploy this plan?")
	if onDashboard.Close() || ctx.Err() != nil {
		return agreed, domain.ApprovedInTerminal, err
	}
	agreed = <-decisions == answer.Approve
	if agreed {
		s.info("Approved on the dashboard.")
	} else {
		s.info("Cancelled on the dashboard.")
	}
	return agreed, domain.ApprovedOnDashboard, nil
}
