package orchestrator

import (
	"context"
	"slices"

	"getspin/internal/domain"
	"getspin/internal/engine"
	"getspin/internal/state"
)

func (e *Engine) Rollback(ctx context.Context, projectRoot string, to domain.ReleaseID) (domain.DeploymentID, error) {
	p, err := e.open(projectRoot)
	if err != nil {
		return "", err
	}
	lock, err := e.lock(&p, state.PurposeRollback)
	if err != nil {
		p.Close()
		return "", err
	}
	r := &run{e: e, p: p, lock: lock, target: engine.NewCloudTarget(p.config), routing: p.config.Target.Routing}
	site, manifest, err := r.startRollback(ctx, to)
	if err != nil {
		lock.Release()
		p.Close()
		return "", err
	}
	e.background(func() {
		r.finish(func(ctx context.Context) error { return r.publish(ctx, site, manifest, r.d.PreviousReleaseID) })
	})
	return r.d.ID, nil
}

func (r *run) startRollback(ctx context.Context, to domain.ReleaseID) (engine.Site, domain.ArtifactManifest, error) {
	record, err := r.p.Record()
	if err != nil {
		return engine.Site{}, domain.ArtifactManifest{}, err
	}
	releases, err := r.p.Releases()
	if err != nil {
		return engine.Site{}, domain.ArtifactManifest{}, err
	}
	if record.LiveReleaseID == "" {
		return engine.Site{}, domain.ArtifactManifest{}, domain.Errorf(domain.CodeNotFound, "Nothing is live, so there is nothing to roll back.")
	}
	target, err := rollbackTarget(releases, to)
	if err != nil {
		return engine.Site{}, domain.ArtifactManifest{}, err
	}
	site, err := r.e.Tofu(r.p.TofuDir()).Site(ctx, r.target)
	if err != nil {
		return engine.Site{}, domain.ArtifactManifest{}, err
	}
	manifest, err := r.e.Cloud.Releases.Manifest(ctx, site, target.ReleaseID)
	if err != nil {
		return engine.Site{}, domain.ArtifactManifest{}, err
	}
	cfg := r.p.config
	subject := domain.RollbackSubject{
		Project: cfg.Project.Name, FromReleaseID: record.LiveReleaseID, ToReleaseID: target.ReleaseID,
		Target: domain.PlanTarget{Provider: cfg.Target.Provider, AccountID: cfg.Target.AccountID, Region: cfg.Target.Region},
	}
	approval, err := r.e.Approvals.require(r.p.Project, subject)
	if err != nil {
		return engine.Site{}, domain.ArtifactManifest{}, err
	}
	r.d = state.Deployment{
		ID: domain.DeploymentID("dep_" + r.e.NewID()), Operation: domain.OperationRollback, State: domain.StateApproved, ApprovalID: approval,
		ReleaseID: target.ReleaseID, PreviousReleaseID: record.LiveReleaseID, Branch: target.Branch, CommitSHA: target.CommitSHA,
		BuildFingerprint: target.BuildFingerprint, ArtifactChecksum: target.ArtifactChecksum, CLIVersion: r.e.Version, StartedAt: r.e.Now(),
	}
	if err := r.lock.CreateDeployment(r.d); err != nil {
		return engine.Site{}, domain.ArtifactManifest{}, err
	}
	r.log("Rolling back from " + string(record.LiveReleaseID) + " to " + string(target.ReleaseID) + ".")
	return site, manifest, nil
}

func rollbackTarget(releases []state.Release, to domain.ReleaseID) (state.Release, error) {
	usable := func(rel state.Release) bool { return rel.Retained && !rel.Live && !rel.VerifiedAt.IsZero() }
	if to == "" {
		if i := slices.IndexFunc(releases, func(rel state.Release) bool { return usable(rel) && !rel.RolledBack }); i >= 0 {
			return releases[i], nil
		}
		return state.Release{}, &domain.Error{Code: domain.CodeNotFound, Message: "There is no earlier verified release to roll back to."}
	}
	i := slices.IndexFunc(releases, func(rel state.Release) bool { return rel.ReleaseID == to })
	switch {
	case i < 0:
		return state.Release{}, domain.Errorf(domain.CodeNotFound, "Release %s is not known on this machine.", to)
	case releases[i].Live:
		return state.Release{}, domain.Errorf(domain.CodeInvalidInput, "Release %s is already live.", to)
	case !usable(releases[i]):
		return state.Release{}, &domain.Error{
			Code: domain.CodeNotFound, Message: "Release " + string(to) + " was removed or never passed its checks, so it cannot be restored.",
			NextStep: "Run getspin history to see the releases you can roll back to.",
		}
	}
	return releases[i], nil
}

func (r *run) succeedRollback() error {
	if err := r.save(); err != nil {
		return err
	}
	if err := r.lock.Succeed(r.d.ID, r.d.ReleaseID, r.e.Now()); err != nil {
		return err
	}
	if err := r.lock.MarkRolledBack(r.d.PreviousReleaseID); err != nil {
		return err
	}
	r.d.State = domain.StateSucceeded
	_ = r.lock.Audit(r.d.ID, state.AuditRollback, map[string]any{"from": r.d.PreviousReleaseID, "to": r.d.ReleaseID}, r.e.Now())
	r.log("Rolled back: " + string(r.d.ReleaseID) + " is live and verified.")
	return nil
}
