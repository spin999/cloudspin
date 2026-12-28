package cli

import (
	"context"
	"fmt"

	"getspin/internal/domain"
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

		method := domain.ApprovedInTerminal
		deploy, isDeploy := request.Subject.(domain.DeploySubject)
		switch {
		case approveRelease && isDeploy && deploy.Routine && answered == "":
			method = domain.ApprovedByFlag
		case !s.interactive:
			return none, err
		default:
			if answered != "" {
				s.info("This changed since you answered, so please check it again.")
			}
			agreed, err := s.askDeveloper(ctx, request)
			if err != nil {
				return none, err
			}
			if !agreed {
				return none, errCancelled
			}
		}
		if _, err := s.approvals.Approve(ctx, s.root, request.RequestID, method); err != nil {
			return none, err
		}
		answered = request.SubjectHash
	}
}

// askDeveloper shows exactly what will happen and returns the developer's answer.
func (s *session) askDeveloper(ctx context.Context, request domain.ApprovalRequest) (bool, error) {
	switch subject := request.Subject.(type) {
	case domain.DeploySubject:
		plan, err := s.engine.Plan(ctx, s.root, subject.PlanID)
		if err != nil {
			return false, err
		}
		if plan.Hash() != subject.PlanHash {
			return false, &domain.Error{
				Code: domain.CodeApprovalMismatch, Message: "The plan no longer matches the approval request.", NextStep: "Create a new plan.",
			}
		}
		s.info(renderPlan(plan))
		return s.Prompt.Confirm(ctx, "Deploy this plan?")
	case domain.DestroySubject:
		s.info(renderSubject(subject))
		answer, err := s.Prompt.Text(ctx, fmt.Sprintf("Type %s to delete everything listed above", subject.Project), "")
		return err == nil && answer == subject.Project, err
	default:
		s.info(renderSubject(subject))
		return s.Prompt.Confirm(ctx, "Continue?")
	}
}
