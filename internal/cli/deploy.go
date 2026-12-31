package cli

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"getspin/internal/domain"
	"getspin/internal/engine"
	"getspin/internal/present"
	"getspin/internal/terminal"
)

const statusInterval = time.Second

var progress = map[domain.State]string{
	domain.StateCheckingSource: "Checking the source",
	domain.StateBuilding:       "Building in the sandbox",
	domain.StateProvisioning:   "Changing infrastructure",
	domain.StateUploading:      "Uploading files",
	domain.StatePublishing:     "Publishing",
	domain.StateVerifying:      "Verifying",
}

// deployment is one run of getspin deploy or getspin plan.
type deployment struct {
	*session
	source         engine.SourceInput
	localChanges   domain.LocalChangePolicy
	approveRelease bool
}

// run deploys planID, or builds and deploys a new plan when it is empty.
func (d *deployment) run(ctx context.Context, planID domain.PlanID) (result, error) {
	for {
		if planID == "" {
			var done *result
			var err error
			if planID, done, err = d.newPlan(ctx); err != nil {
				return result{}, err
			}
			if done != nil {
				return *done, nil
			}
		}
		status, rebuild, err := d.deployPlan(ctx, planID)
		if err != nil {
			return result{}, err
		}
		if !rebuild {
			return deployed(status), nil
		}
		d.info("Starting again with the latest commit.")
		planID = ""
	}
}

// planOnly builds a plan and shows it without starting it.
func (d *deployment) planOnly(ctx context.Context) (result, error) {
	planID, done, err := d.newPlan(ctx)
	if err != nil {
		return result{}, err
	}
	if done != nil {
		return *done, nil
	}
	plan, err := d.engine.Plan(ctx, d.root, planID)
	return result{
		data: map[string]any{"result": "planned", "plan": plan},
		text: fmt.Sprintf("%s\n\nTo deploy it: getspin deploy --plan %s", present.Plan(plan), plan.PlanID),
	}, err
}

// newPlan settles local changes and builds a plan. It returns a result instead of a plan
// when there is nothing to deploy yet.
func (d *deployment) newPlan(ctx context.Context) (domain.PlanID, *result, error) {
	waiting, err := d.settleLocalChanges(ctx)
	if err != nil {
		return "", nil, err
	}
	if waiting != nil {
		return "", new(awaitingMerge(*waiting)), nil
	}
	planned, err := d.createPlan(ctx)
	if err != nil {
		return "", nil, err
	}
	if planned.State == domain.StateNoChange {
		return "", new(deployed(planned)), nil
	}
	return planned.PlanID, nil, nil
}

func awaitingMerge(pr domain.PullRequest) result {
	return result{
		data: map[string]any{"result": "awaiting_merge", "pullRequest": pr},
		text: fmt.Sprintf("Waiting for pull request #%d to be merged: %s\nThen run the command again.", pr.Number, terminal.Clean(pr.URL)),
	}
}

func deployed(status domain.DeploymentStatus) result {
	if status.State == domain.StateNoChange {
		return result{data: map[string]any{"result": "already_live", "status": status}, text: "Already live. There is nothing to deploy."}
	}
	return result{
		data: map[string]any{"result": "deployed", "status": status},
		text: "Deployed and verified: " + terminal.Clean(status.URL),
	}
}

func (d *deployment) createPlan(ctx context.Context) (domain.DeploymentStatus, error) {
	id, err := d.engine.CreatePlan(ctx, engine.CreatePlanInput{
		SourceInput: d.source, IgnoreLocalChanges: d.localChanges == domain.LocalChangesIgnore,
	})
	if err != nil {
		return domain.DeploymentStatus{}, err
	}
	status, err := d.follow(ctx, id, domain.StatePlanned)
	if err == nil && status.State == domain.StatePlanned && status.PlanID == "" {
		err = domain.Errorf(domain.CodeInternal, "The deployment has no plan.")
	}
	return status, err
}

// deployPlan reports rebuild when the branch moved and the developer wants the new commit.
func (d *deployment) deployPlan(ctx context.Context, planID domain.PlanID) (status domain.DeploymentStatus, rebuild bool, err error) {
	id, err := withApproval(ctx, d.session, d.approveRelease, func() (domain.DeploymentID, error) { return d.engine.StartDeployment(ctx, d.root, planID) })
	if err != nil {
		return status, false, err
	}
	for {
		status, err = d.follow(ctx, id, domain.StateAwaitingDecision)
		if err != nil || status.State != domain.StateAwaitingDecision {
			return status, false, err
		}
		decision, err := d.decideBranchMove(ctx, status)
		if err != nil || decision == engine.Rebuild {
			return status, err == nil, err
		}
	}
}

// follow polls until the deployment finishes or reaches one of the given stages. An
// unsuccessful outcome is returned as an error.
func (s *session) follow(ctx context.Context, id domain.DeploymentID, until ...domain.State) (domain.DeploymentStatus, error) {
	s.followed.add(s.root, id)
	s.showDashboard(ctx)
	var shown domain.State
	for {
		status, err := s.engine.DeploymentStatus(ctx, s.root, id)
		if err != nil {
			return status, err
		}
		if text := progress[status.State]; text != "" && status.State != shown {
			s.info(text + "...")
		}
		shown = status.State
		if slices.Contains(until, status.State) {
			return status, nil
		}
		if status.State.Finished() {
			return status, outcomeError(status)
		}
		if err := s.Wait(ctx, statusInterval); err != nil {
			return status, err
		}
	}
}

// outcomeError returns nil for a successful outcome.
func outcomeError(status domain.DeploymentStatus) error {
	var failure domain.ErrorPayload
	details := map[string]any{"deploymentId": status.DeploymentID, "state": status.State}
	if status.Failure != nil {
		failure = status.Failure.Error
		details["stage"] = status.Failure.Stage
	}
	switch status.State {
	case domain.StateSucceeded, domain.StateNoChange:
		return nil
	case domain.StateCancelled:
		return cancelled{"The deployment was cancelled."}
	case domain.StateNeedsAttention:
		return &domain.Error{
			Code: domain.CodeOutcomeUnknown, Message: cmp.Or(failure.Message, "The outcome of the deployment is unknown."),
			NextStep: cmp.Or(failure.NextStep, "Check the site, then run getspin unlock to settle it."), Details: details,
		}
	}
	message := cmp.Or(failure.Message, fmt.Sprintf("The deployment ended as %s.", status.State))
	if status.State == domain.StateReverted {
		message += " The previous release was restored and is live."
	}
	return &domain.Error{
		Code: cmp.Or(failure.Code, domain.CodeInternal), Message: message,
		NextStep: cmp.Or(failure.NextStep, fmt.Sprintf("See getspin logs %s", status.DeploymentID)), Details: details,
	}
}

// decideBranchMove settles a deployment that is waiting because its branch moved. If
// the developer stops instead, the deployment is cancelled so that it does not wait forever.
func (d *deployment) decideBranchMove(ctx context.Context, status domain.DeploymentStatus) (engine.BranchDecision, error) {
	resolve := func(ctx context.Context, decision engine.BranchDecision) error {
		_, err := d.engine.ResolveBranchMove(ctx, d.root, status.DeploymentID, decision)
		return err
	}
	if status.BranchCheck == nil {
		return "", domain.Errorf(domain.CodeInternal, "The deployment does not say how the branch moved.")
	}
	if !d.interactive {
		if err := resolve(ctx, engine.CancelDeployment); err != nil {
			return "", err
		}
		return "", &domain.Error{
			Code:     domain.CodeBranchMoved,
			Message:  fmt.Sprintf("The branch moved to %s during the build. Nothing was published.", status.BranchCheck.Head),
			NextStep: "Run the deployment again.", Details: map[string]any{"head": status.BranchCheck.Head},
		}
	}

	decision, err := d.askBranchMove(ctx, *status.BranchCheck)
	if err == nil && decision == engine.PublishApproved {
		_, err = withApproval(ctx, d.session, false, func() (struct{}, error) { return struct{}{}, resolve(ctx, decision) })
		if err == nil {
			return decision, nil
		}
	}
	if err != nil {
		if _, stopped := cancellation(ctx, err); stopped {
			return "", errors.Join(err, resolve(context.WithoutCancel(ctx), engine.CancelDeployment))
		}
		return "", err
	}
	if err := resolve(ctx, decision); err != nil {
		return "", err
	}
	if decision == engine.CancelDeployment {
		return "", cancelled{"Cancelled. Nothing was published."}
	}
	return decision, nil
}

func (d *deployment) askBranchMove(ctx context.Context, check domain.BranchCheck) (engine.BranchDecision, error) {
	d.info(strings.Join(append([]string{"The branch has moved since this build started:"}, commitLines(check.NewCommits)...), "\n"))
	return choose(ctx, d.Prompt, "What would you like to do?", []option[engine.BranchDecision]{
		{engine.Rebuild, "Rebuild with the latest commit (recommended)"},
		{engine.PublishApproved, "Publish the build I already approved"},
		{engine.CancelDeployment, "Cancel"},
	})
}

type option[T ~string] struct {
	value T
	label string
}

// choose asks a question whose answers are typed.
func choose[T ~string](ctx context.Context, p Prompter, question string, options []option[T]) (T, error) {
	choices := make([]terminal.Choice, len(options))
	for i, o := range options {
		choices[i] = terminal.Choice{Value: string(o.value), Label: o.label}
	}
	answer, err := p.Choose(ctx, question, choices)
	return T(answer), err
}
