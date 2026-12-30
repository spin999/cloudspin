package orchestrator

import (
	"context"
	"slices"

	"getspin/internal/artifact"
	"getspin/internal/build"
	"getspin/internal/domain"
	"getspin/internal/engine"
	"getspin/internal/planner"
	"getspin/internal/sandbox"
	"getspin/internal/source"
	"getspin/internal/state"
)

func (e *Engine) CreatePlan(ctx context.Context, in engine.CreatePlanInput) (domain.DeploymentID, error) {
	if err := in.Validate(); err != nil {
		return "", err
	}
	at, err := source.Locate(in.SourceInput)
	if err != nil {
		return "", err
	}
	p, err := e.open(in.ProjectRoot)
	if err != nil {
		return "", err
	}
	lock, err := e.lock(&p, state.PurposePlan)
	if err != nil {
		p.Close()
		return "", err
	}
	release := func() { lock.Release(); p.Close() }
	report, err := e.Source.Inspect(ctx, at)
	if err != nil {
		release()
		return "", err
	}
	if !in.IgnoreLocalChanges && report.HasLocalChanges() {
		release()
		return "", &domain.Error{
			Code: domain.CodeLocalChanges, Message: "There are local changes that are not on the deployment branch.",
			NextStep: "Open a pull request with the changes, or deploy without them.",
			Details:  map[string]any{"changes": report.Changes, "unpushedCommits": report.UnpushedCommits},
		}
	}
	d := state.Deployment{
		ID: domain.DeploymentID("dep_" + e.NewID()), Operation: domain.OperationDeploy, State: domain.StateCheckingSource,
		Repository: report.Repository, Branch: at.Branch, CommitSHA: report.RemoteHead.SHA, CLIVersion: e.Version,
		OpenTofuVersion: e.OpenTofu, StartedAt: e.Now(),
	}
	if err := lock.CreateDeployment(d); err != nil {
		release()
		return "", err
	}
	r := &run{e: e, p: p, lock: lock, d: d}
	e.background(func() {
		r.finish(func(ctx context.Context) error { return r.plan(ctx, at, report, in.IgnoreLocalChanges) })
	})
	return d.ID, nil
}

func (r *run) plan(ctx context.Context, at engine.SourceLocation, report domain.SourceReport, ignore bool) error {
	head := report.RemoteHead
	cfg, err := r.e.Source.Config(ctx, r.p.root, head.SHA)
	if err != nil {
		return err
	}
	if state.KeyFor(cfg) != state.KeyFor(r.p.config) || cfg.Target.Region != r.p.config.Target.Region {
		return &domain.Error{
			Code:     domain.CodeConfigInvalid,
			Message:  domain.ConfigFile + " on " + at.Branch + " deploys a different project, account or region than the one in this folder.",
			NextStep: "Put the same " + domain.ConfigFile + " on the deployment branch, or deploy from a matching checkout.",
		}
	}
	if err := r.lock.CheckRegion(cfg.Target.Region); err != nil {
		return err
	}
	r.target = engine.NewCloudTarget(cfg)
	if _, err := r.e.Cloud.Identity.Identify(ctx, r.target); err != nil {
		return err
	}
	module, err := r.e.Cloud.Module.Module(r.target)
	if err != nil {
		return err
	}
	r.d.ModuleVersion = module.Version
	missing, err := r.e.Cloud.Identity.MissingPermissions(ctx, r.target, append(slices.Clone(module.SetupPermissions), module.ReleasePermissions...))
	if err != nil {
		return err
	}
	record, err := r.p.Record()
	if err != nil {
		return err
	}
	releases, err := r.p.Releases()
	if err != nil {
		return err
	}
	live := liveRelease(releases, record.LiveReleaseID)
	if live != nil && live.CommitSHA == head.SHA {
		if err := r.save(); err != nil {
			return err
		}
		r.log("Commit " + head.SHA.Short() + " is already live.")
		return r.advance(domain.StateNoChange)
	}

	if err := r.advance(domain.StateBuilding); err != nil {
		return err
	}
	built, err := r.e.Builder.Build(ctx, build.Request{
		Repository: r.p.root, Commit: head.SHA, Config: cfg, Store: artifact.NewStore(r.p.ArtifactsDir()),
		Log: func(_ sandbox.Stage, line string) { r.log(line) },
	})
	if err != nil {
		return err
	}
	r.d.BuildFingerprint, r.d.ArtifactChecksum = built.Manifest.BuildFingerprint, built.Manifest.Checksum
	if err := r.checkMissingState(ctx, record); err != nil {
		return err
	}
	infra, err := r.e.Tofu(r.p.TofuDir()).Plan(ctx, r.target, engine.PlanToApply)
	if err != nil {
		return err
	}

	facts := planner.Facts{
		PlanID: infra.PlanID, Now: r.e.Now(), Config: cfg, Repository: report.Repository, Commit: head,
		Network: built.Inputs.Network, Artifact: built.Manifest, Infrastructure: infra,
		Required: module.ReleasePermissions, Missing: filter(missing, module.ReleasePermissions), Warnings: built.Warnings,
	}
	if len(infra.Changes) > 0 {
		facts.Required = append(slices.Clone(module.SetupPermissions), module.ReleasePermissions...)
		facts.Missing = missing
	}
	if live != nil {
		facts.LiveRelease, facts.LiveCommit = live.ReleaseID, live.CommitSHA
		if facts.CommitsSinceLive, err = r.e.Source.Commits(ctx, r.p.root, live.CommitSHA, head.SHA); err != nil {
			return err
		}
	}
	if ignore {
		for _, c := range report.Changes {
			facts.Excluded = append(facts.Excluded, c.Path)
		}
	}
	facts.RolledBack = slices.ContainsFunc(releases, func(rel state.Release) bool { return rel.RolledBack && rel.CommitSHA == head.SHA })
	plan, err := planner.Plan(facts)
	if err != nil {
		return err
	}
	if err := r.lock.SavePlan(state.SavedPlan{Plan: plan, DeploymentID: r.d.ID, Hash: plan.Hash(), ExpiresAt: plan.CreatedAt.Add(domain.ApprovalLifetime)}); err != nil {
		return err
	}
	r.d.PlanID, r.d.PlanHash = plan.PlanID, plan.Hash()
	if err := r.save(); err != nil {
		return err
	}
	return r.advance(domain.StatePlanned)
}

func (r *run) checkMissingState(ctx context.Context, record state.ProjectRecord) error {
	if r.e.Cloud.Finder == nil || record.LiveReleaseID != "" {
		return nil
	}
	if _, err := r.e.Tofu(r.p.TofuDir()).Site(ctx, r.target); !domain.HasCode(err, domain.CodeNotFound) {
		return err
	}
	found, err := r.e.Cloud.Finder.Managed(ctx, r.target)
	if err != nil || len(found) == 0 {
		return err
	}
	names := make([]string, len(found))
	for i, f := range found {
		names[i] = f.Type + " " + f.ID
	}
	return &domain.Error{
		Code:     domain.CodeStateMissing,
		Message:  "AWS already has resources for " + r.target.Project + ", but this machine has no record of them.",
		NextStep: "Import a backup with getspin state import. getSpin never creates a second set.",
		Details:  map[string]any{"resources": names},
	}
}

func (e *Engine) Plan(_ context.Context, projectRoot string, id domain.PlanID) (domain.DeploymentPlan, error) {
	p, err := e.open(projectRoot)
	if err != nil {
		return domain.DeploymentPlan{}, err
	}
	defer p.Close()
	saved, err := p.Plan(id)
	return saved.Plan, err
}

func liveRelease(releases []state.Release, id domain.ReleaseID) *state.Release {
	for i := range releases {
		if id != "" && releases[i].ReleaseID == id {
			return &releases[i]
		}
	}
	return nil
}

func filter(missing, within []string) []string {
	var kept []string
	for _, m := range missing {
		if slices.Contains(within, m) {
			kept = append(kept, m)
		}
	}
	return kept
}
