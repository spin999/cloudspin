package simulation

import (
	"context"
	"fmt"

	"getspin/internal/domain"
	"getspin/internal/engine"
)

// Methods in this file require e.mu to be held.

func (e *Engine) begin(operation domain.Operation, releaseID domain.ReleaseID) *domain.DeploymentStatus {
	now := e.now()
	d := &domain.DeploymentStatus{
		DeploymentID: domain.DeploymentID(fmt.Sprintf("dep_%08d", len(e.deployments)+1)),
		Operation:    operation, State: operation.InitialState(), StartedAt: now, UpdatedAt: now, ReleaseID: releaseID,
	}
	if e.newID != nil {
		d.DeploymentID = domain.DeploymentID("dep_" + e.newID())
	}
	e.deployments = append(e.deployments, d)
	return d
}

func (e *Engine) find(id domain.DeploymentID) (*domain.DeploymentStatus, error) {
	for _, d := range e.deployments {
		if d.DeploymentID == id {
			return d, nil
		}
	}
	return nil, domain.Errorf(domain.CodeNotFound, "No deployment %s.", id)
}

func (e *Engine) live() *domain.Release {
	for i := range e.releases {
		if e.releases[i].Live {
			return &e.releases[i]
		}
	}
	return nil
}

func (e *Engine) move(d *domain.DeploymentStatus, to domain.State) error {
	if err := d.Operation.CheckTransition(d.State, to); err != nil {
		return err
	}
	d.State, d.UpdatedAt = to, e.now()
	return nil
}

// advance moves a deployment forward one stage. It does nothing when the deployment is
// finished or waiting for the developer.
func (e *Engine) advance(ctx context.Context, d *domain.DeploymentStatus) error {
	switch d.State {
	case domain.StateCheckingSource:
		return e.move(d, domain.StateBuilding)
	case domain.StateBuilding:
		d.PlanID = e.plan.PlanID
		return e.move(d, domain.StatePlanned)
	case domain.StateApproved:
		return e.move(d, e.afterApproval(d.Operation))
	case domain.StateProvisioning:
		if d.Operation == domain.OperationDestroy {
			e.releases = nil
			return e.move(d, domain.StateSucceeded)
		}
		return e.move(d, domain.StateUploading)
	case domain.StateUploading:
		check, err := e.source.CheckBranch(ctx, engine.SourceLocation{}, e.plan.Source.Commit.SHA)
		if err != nil {
			return err
		}
		if !check.Moved() {
			return e.move(d, domain.StatePublishing)
		}
		d.BranchCheck = &check
		return e.move(d, domain.StateAwaitingDecision)
	case domain.StatePublishing:
		return e.move(d, domain.StateVerifying)
	case domain.StateVerifying:
		return e.verify(d)
	}
	return nil
}

func (e *Engine) afterApproval(operation domain.Operation) domain.State {
	switch {
	case operation == domain.OperationRollback:
		return domain.StatePublishing
	case operation == domain.OperationDestroy || e.plan.Kind == domain.PlanInfrastructure:
		return domain.StateProvisioning
	default:
		return domain.StateUploading
	}
}

func (e *Engine) verify(d *domain.DeploymentStatus) error {
	if e.verificationFails {
		failure := domain.Errorf(domain.CodeVerificationFailed, "The site did not serve the new release.")
		d.Failure = &domain.Failure{Stage: domain.StateVerifying, Error: failure.Payload()}
		if e.live() == nil {
			return e.move(d, domain.StateFailed)
		}
		return e.move(d, domain.StateReverted)
	}
	if d.ReleaseID == "" {
		d.ReleaseID = SampleReleaseID
		if e.newID != nil {
			d.ReleaseID = domain.ReleaseID("rel_" + e.newID())
		}
	}
	d.URL = sampleURL
	e.makeLive(d.ReleaseID, d.Operation == domain.OperationRollback)
	return e.move(d, domain.StateSucceeded)
}

func (e *Engine) makeLive(id domain.ReleaseID, rollback bool) {
	known := false
	for i := range e.releases {
		r := &e.releases[i]
		if r.Live && rollback {
			r.RolledBack = true
		}
		r.Live = r.ReleaseID == id
		known = known || r.Live
	}
	if !known {
		e.releases = append([]domain.Release{e.release(id, e.plan.Source.Commit.SHA, true)}, e.releases...)
	}
}
