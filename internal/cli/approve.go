package cli

import (
	"context"
	"fmt"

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
			if err := s.mustAgree(ctx, request, answered != ""); err != nil {
				return none, err
			}
			method = domain.ApprovedInTerminal
		}
		if _, err := s.approvals.Approve(ctx, s.root, request.RequestID, method); err != nil {
			return none, err
		}
		answered = request.SubjectHash
	}
}

// mustAgree returns an error unless the developer agrees to the request.
func (s *session) mustAgree(ctx context.Context, request domain.ApprovalRequest, changed bool) error {
	if changed {
		s.info("This changed since you answered, so please check it again.")
	}
	agreed, err := s.askDeveloper(ctx, request)
	if err != nil {
		return err
	}
	if !agreed {
		return errCancelled
	}
	return nil
}

func isRoutineRelease(request domain.ApprovalRequest) bool {
	deploy, ok := request.Subject.(domain.DeploySubject)
	return ok && deploy.Routine
}

// askDeveloper shows exactly what will happen and returns the developer's answer.
func (s *session) askDeveloper(ctx context.Context, request domain.ApprovalRequest) (bool, error) {
	text, err := present.Request(ctx, s.engine, s.root, request)
	if err != nil {
		return false, err
	}
	s.info(text)
	switch subject := request.Subject.(type) {
	case domain.DeploySubject:
		return s.Prompt.Confirm(ctx, "Deploy this plan?")
	case domain.DestroySubject:
		answer, err := s.Prompt.Text(ctx, fmt.Sprintf("Type %s to delete everything listed above", subject.Project), "")
		return err == nil && answer == subject.Project, err
	default:
		return s.Prompt.Confirm(ctx, "Continue?")
	}
}
