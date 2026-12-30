package orchestrator

import (
	"context"
	"fmt"
	"time"

	"getspin/internal/domain"
	"getspin/internal/engine"
	"getspin/internal/state"
)

type pendingDestroy struct {
	plan engine.InfrastructurePlan
	at   time.Time
}

func (e *Engine) Destroy(ctx context.Context, projectRoot string) (domain.DeploymentID, error) {
	p, err := e.open(projectRoot)
	if err != nil {
		return "", err
	}
	lock, err := e.lock(&p, state.PurposeDestroy)
	if err != nil {
		p.Close()
		return "", err
	}
	r := &run{e: e, p: p, lock: lock, target: engine.NewCloudTarget(p.config), routing: p.config.Target.Routing}
	plan, err := r.startDestroy(ctx)
	if err != nil {
		lock.Release()
		p.Close()
		return "", err
	}
	e.background(func() { r.finish(func(ctx context.Context) error { return r.destroy(ctx, plan) }) })
	return r.d.ID, nil
}

func (r *run) startDestroy(ctx context.Context) (engine.InfrastructurePlan, error) {
	plan, err := r.destroyPlan(ctx)
	if err != nil {
		return plan, err
	}
	releases, err := r.p.Releases()
	if err != nil {
		return plan, err
	}
	cfg := r.p.config
	subject := domain.DestroySubject{
		Project: cfg.Project.Name, InfrastructurePlanHash: plan.Hash, Resources: []string{}, ReleaseIDs: []domain.ReleaseID{},
		Target: domain.PlanTarget{Provider: cfg.Target.Provider, AccountID: cfg.Target.AccountID, Region: cfg.Target.Region},
	}
	for _, c := range plan.Changes {
		subject.Resources = append(subject.Resources, c.Address)
	}
	for _, rel := range releases {
		if rel.Retained {
			subject.ReleaseIDs = append(subject.ReleaseIDs, rel.ReleaseID)
		}
	}
	if len(subject.Resources) == 0 && len(subject.ReleaseIDs) == 0 {
		return plan, domain.Errorf(domain.CodeNotFound, "getSpin has no recorded resources for %s, so there is nothing to delete.", cfg.Project.Name)
	}
	approval, err := r.e.Approvals.require(r.p.Project, subject)
	if err != nil {
		return plan, err
	}
	r.e.mu.Lock()
	delete(r.e.destroys, r.p.Key())
	r.e.mu.Unlock()
	r.d = state.Deployment{
		ID: domain.DeploymentID("dep_" + r.e.NewID()), Operation: domain.OperationDestroy, State: domain.StateApproved,
		ApprovalID: approval, PlanHash: plan.Hash, CLIVersion: r.e.Version, OpenTofuVersion: r.e.OpenTofu, StartedAt: r.e.Now(),
	}
	if err := r.lock.CreateDeployment(r.d); err != nil {
		return plan, err
	}
	r.log(fmt.Sprintf("Deleting %d resources and %d releases.", len(subject.Resources), len(subject.ReleaseIDs)))
	return plan, nil
}

func (r *run) destroyPlan(ctx context.Context) (engine.InfrastructurePlan, error) {
	r.e.mu.Lock()
	defer r.e.mu.Unlock()
	if r.e.destroys == nil {
		r.e.destroys = map[state.Key]pendingDestroy{}
	}
	if pending, ok := r.e.destroys[r.p.Key()]; ok && r.e.Now().Sub(pending.at) < domain.ApprovalLifetime {
		return pending.plan, nil
	}
	plan, err := r.e.Tofu(r.p.TofuDir()).Plan(ctx, r.target, engine.PlanToDestroy)
	if err != nil {
		return plan, err
	}
	r.e.destroys[r.p.Key()] = pendingDestroy{plan: plan, at: r.e.Now()}
	return plan, nil
}

func (r *run) destroy(ctx context.Context, plan engine.InfrastructurePlan) error {
	if err := r.advance(domain.StateProvisioning); err != nil {
		return err
	}
	tofu := r.e.Tofu(r.p.TofuDir())
	if site, err := tofu.Site(ctx, r.target); err == nil {
		ids, err := r.e.Cloud.Releases.Releases(ctx, site)
		if err != nil {
			return err
		}
		for _, id := range ids {
			if err := r.e.Cloud.Releases.Delete(ctx, site, id, nil); err != nil {
				return err
			}
		}
		r.log(fmt.Sprintf("Deleted %d releases from the bucket.", len(ids)))
	} else if !domain.HasCode(err, domain.CodeNotFound) {
		return err
	}
	if err := r.keepHistory(); err != nil {
		return err
	}
	_ = r.lock.Audit(r.d.ID, state.AuditDestroy, map[string]any{"planHash": plan.Hash, "changes": len(plan.Changes)}, r.e.Now())
	if len(plan.Changes) > 0 {
		if _, err := tofu.Apply(ctx, r.target, plan); err != nil {
			return err
		}
	}
	return r.finishDestroy()
}

func (r *run) finishDestroy() error {
	record, err := r.p.Record()
	if err != nil {
		return err
	}
	releases, err := r.p.Releases()
	if err != nil {
		return err
	}
	record.LiveReleaseID = ""
	if err := r.lock.SaveRecord(record); err != nil {
		return err
	}
	for _, rel := range releases {
		if rel.Retained {
			if err := r.lock.MarkRemoved(rel.ReleaseID); err != nil {
				return err
			}
		}
	}
	if err := r.advance(domain.StateSucceeded); err != nil {
		return err
	}
	r.log("Every recorded resource was deleted. The next getSpin command on this project archives these records and starts fresh.")
	return nil
}
