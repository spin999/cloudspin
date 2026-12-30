package orchestrator

import (
	"context"
	"fmt"
	"slices"
	"time"

	"getspin/internal/artifact"
	"getspin/internal/domain"
	"getspin/internal/engine"
	"getspin/internal/publish"
	"getspin/internal/source"
	"getspin/internal/state"
)

func (e *Engine) StartDeployment(ctx context.Context, projectRoot string, id domain.PlanID) (domain.DeploymentID, error) {
	p, err := e.open(projectRoot)
	if err != nil {
		return "", err
	}
	lock, err := e.lock(&p, state.PurposeDeploy)
	if err != nil {
		p.Close()
		return "", err
	}
	r := &run{e: e, p: p, lock: lock}
	saved, err := r.waitingPlan(id)
	if err == nil {
		var approval domain.ApprovalID
		if approval, err = e.Approvals.require(p.Project, domain.NewDeploySubject(saved.Plan)); err == nil {
			err = lock.Approve(r.d.ID, approval, e.Now())
		}
	}
	if err != nil {
		lock.Release()
		p.Close()
		return "", err
	}
	r.d.State = domain.StateApproved
	e.background(func() { r.finish(func(ctx context.Context) error { return r.deploy(ctx, saved.Plan) }) })
	return r.d.ID, nil
}

func (r *run) waitingPlan(id domain.PlanID) (state.SavedPlan, error) {
	saved, err := r.p.Plan(id)
	if err != nil {
		return saved, err
	}
	if saved.Hash != saved.Plan.Hash() {
		return saved, domain.Errorf(domain.CodeStateInvalid, "Plan %s was changed after it was made.", id)
	}
	if r.d, err = r.p.Deployment(saved.DeploymentID); err != nil {
		return saved, err
	}
	if r.d.State != domain.StatePlanned {
		return saved, &domain.Error{
			Code: domain.CodeNotFound, Message: fmt.Sprintf("Plan %s is no longer waiting: its deployment is %s.", id, r.d.State),
			NextStep: "Run getspin deploy to make a new plan.",
		}
	}
	r.target, r.routing = engine.NewCloudTarget(r.p.config), r.p.config.Target.Routing
	return saved, nil
}

func (r *run) deploy(ctx context.Context, plan domain.DeploymentPlan) error {
	record, err := r.p.Record()
	if err != nil {
		return err
	}
	if record.LiveReleaseID != plan.BasedOnReleaseID {
		return changedSincePlan(record.LiveReleaseID, plan.BasedOnReleaseID)
	}
	tofu := r.e.Tofu(r.p.TofuDir())
	var site engine.Site
	if plan.Kind == domain.PlanInfrastructure {
		if err := r.advance(domain.StateProvisioning); err != nil {
			return err
		}
		if err := r.keepHistory(); err != nil {
			return err
		}
		_ = r.lock.Audit(r.d.ID, state.AuditProvision, map[string]any{"planHash": plan.InfrastructurePlanHash, "changes": len(plan.Resources)}, r.e.Now())
		if site, err = tofu.Apply(ctx, r.target, engine.InfrastructurePlan{PlanID: plan.PlanID, Hash: plan.InfrastructurePlanHash}); err != nil {
			return err
		}
		record.LastInfrastructureChangeAt = r.e.Now()
		if err := r.lock.SaveRecord(record); err != nil {
			return err
		}
	} else if site, err = tofu.Site(ctx, r.target); err != nil {
		return err
	}
	live, err := r.e.Cloud.Pointer.Read(ctx, site)
	if err != nil {
		return err
	}
	if live.ReleaseID != plan.BasedOnReleaseID {
		return changedElsewhere(live.ReleaseID, plan.BasedOnReleaseID)
	}

	if err := r.advance(domain.StateUploading); err != nil {
		return err
	}
	stored, err := artifact.NewStore(r.p.ArtifactsDir()).Load(plan.Artifact.BuildFingerprint)
	if err != nil {
		return err
	}
	if stored.Manifest.Checksum != plan.Artifact.Checksum {
		return domain.Errorf(domain.CodeApprovalMismatch, "The stored build no longer matches the approved plan.")
	}
	r.d.ReleaseID, r.d.PreviousReleaseID = domain.ReleaseID("rel_"+r.e.NewID()), plan.BasedOnReleaseID
	if err := r.save(); err != nil {
		return err
	}
	if err := r.e.Cloud.Releases.Upload(ctx, site, r.d.ReleaseID, engine.ArtifactFiles{Dir: stored.Dir, Manifest: stored.Manifest}, r.uploadProgress()); err != nil {
		return err
	}
	_ = r.lock.Audit(r.d.ID, state.AuditUpload, map[string]any{"releaseId": r.d.ReleaseID, "files": len(stored.Manifest.Files)}, r.e.Now())

	at, err := source.Locate(engine.SourceInput{ProjectRoot: r.p.root, Branch: plan.Source.Branch})
	if err != nil {
		return err
	}
	check, err := r.e.Source.CheckBranch(ctx, at, plan.Source.Commit.SHA)
	if err != nil {
		return err
	}
	if check.Moved() {
		chosen, err := r.awaitDecision(check, plan)
		if err != nil || chosen.choice != engine.PublishApproved {
			return err
		}
		if _, err := r.lock.UseApproval(chosen.approval, r.e.Now()); err != nil {
			return err
		}
	}
	return r.publish(ctx, site, stored.Manifest, plan.BasedOnReleaseID)
}

func (r *run) uploadProgress() func(uploaded, total int64) {
	reported := int64(-1)
	return func(uploaded, total int64) {
		if total <= 0 {
			return
		}
		if tenth := uploaded * 10 / total; tenth > reported {
			reported = tenth
			r.log(fmt.Sprintf("Uploaded %d%%", tenth*10))
		}
	}
}

func (r *run) awaitDecision(check domain.BranchCheck, plan domain.DeploymentPlan) (decision, error) {
	r.d.BranchCheck = &check
	if err := r.save(); err != nil {
		return decision{}, err
	}
	answers := make(chan decision, 1)
	r.e.mu.Lock()
	if r.e.waiting == nil {
		r.e.waiting = map[domain.DeploymentID]chan decision{}
	}
	r.e.waiting[r.d.ID] = answers
	r.e.mu.Unlock()
	defer func() {
		r.e.mu.Lock()
		delete(r.e.waiting, r.d.ID)
		r.e.mu.Unlock()
	}()
	if err := r.advance(domain.StateAwaitingDecision); err != nil {
		return decision{}, err
	}
	r.log(fmt.Sprintf("The branch moved from %s to %s during the build.", check.BuiltCommit.Short(), check.Head.Short()))
	timer := time.NewTimer(domain.ApprovalLifetime)
	defer timer.Stop()
	var chosen decision
	select {
	case chosen = <-answers:
	case <-timer.C:
		chosen = decision{choice: engine.CancelDeployment}
	}
	r.d.BranchCheck = nil
	if err := r.save(); err != nil {
		return decision{}, err
	}
	if chosen.choice != engine.PublishApproved {
		r.log("Cancelled after the branch moved. Nothing was published.")
		return chosen, r.advance(domain.StateCancelled)
	}
	return chosen, nil
}

func (e *Engine) ResolveBranchMove(ctx context.Context, projectRoot string, id domain.DeploymentID, choice engine.BranchDecision) (domain.DeploymentStatus, error) {
	if !slices.Contains([]engine.BranchDecision{engine.Rebuild, engine.PublishApproved, engine.CancelDeployment}, choice) {
		return domain.DeploymentStatus{}, domain.Errorf(domain.CodeInvalidInput, "The decision is not known.")
	}
	p, err := e.open(projectRoot)
	if err != nil {
		return domain.DeploymentStatus{}, err
	}
	defer p.Close()
	d, err := p.Deployment(id)
	if err != nil {
		return domain.DeploymentStatus{}, err
	}
	e.mu.Lock()
	answers := e.waiting[id]
	e.mu.Unlock()
	if d.State != domain.StateAwaitingDecision || answers == nil || d.BranchCheck == nil {
		return domain.DeploymentStatus{}, domain.Errorf(domain.CodeInvalidInput, "Deployment %s is not waiting for a decision.", id)
	}
	answer := decision{choice: choice}
	if choice == engine.PublishApproved {
		subject := domain.BranchMovedSubject{DeploymentID: id, PlanHash: d.PlanHash, BuiltCommit: d.BranchCheck.BuiltCommit, NewHead: d.BranchCheck.Head}
		if answer.approval, err = e.Approvals.require(p.Project, subject); err != nil {
			return domain.DeploymentStatus{}, err
		}
	}
	select {
	case answers <- answer:
	default:
		return domain.DeploymentStatus{}, domain.Errorf(domain.CodeInvalidInput, "Deployment %s already has a decision.", id)
	}
	return e.waitForLeaving(ctx, p, id, domain.StateAwaitingDecision)
}

func (e *Engine) waitForLeaving(ctx context.Context, p project, id domain.DeploymentID, from domain.State) (domain.DeploymentStatus, error) {
	for {
		d, err := p.Deployment(id)
		if err != nil {
			return domain.DeploymentStatus{}, err
		}
		if d.State != from {
			return e.status(ctx, p, d), nil
		}
		select {
		case <-ctx.Done():
			return domain.DeploymentStatus{}, ctx.Err()
		case <-time.After(20 * time.Millisecond):
		}
	}
}

func (r *run) publish(ctx context.Context, site engine.Site, manifest domain.ArtifactManifest, based domain.ReleaseID) error {
	if err := r.advance(domain.StatePublishing); err != nil {
		return err
	}
	request := publish.Request{
		Site: site, Routing: r.routing, New: publish.Release{ID: r.d.ReleaseID, Manifest: manifest},
		Switched: func() {
			r.switched = true
			if err := r.advance(domain.StateVerifying); err != nil {
				r.log("Could not record the switch: " + err.Error())
			}
		},
	}
	if based != "" {
		previous, err := r.e.Cloud.Releases.Manifest(ctx, site, based)
		if err != nil {
			return err
		}
		request.Previous = &publish.Release{ID: based, Manifest: previous}
	}
	_ = r.lock.Audit(r.d.ID, state.AuditPublish, map[string]any{"releaseId": r.d.ReleaseID, "previous": based}, r.e.Now())
	outcome, err := publish.Publish(ctx, r.e.Cloud.Pointer, r.e.Verifier, request)
	if verification, encodeErr := encode(outcome.Verification); encodeErr == nil && outcome.Verification.Rounds > 0 {
		r.d.Verification = verification
	}
	switch {
	case err == nil && r.d.Operation == domain.OperationRollback:
		return r.succeedRollback()
	case err == nil:
		if err := r.succeed(manifest); err != nil {
			return err
		}
		r.afterSuccess(ctx, site)
		return nil
	case domain.HasCode(err, domain.CodeOutcomeUnknown):
		r.end(domain.StateNeedsAttention, err)
		return nil
	case domain.HasCode(err, domain.CodeVerificationFailed) && outcome.Restored:
		r.end(domain.StateReverted, err)
		return nil
	case domain.HasCode(err, domain.CodeVerificationFailed) && outcome.Live == r.d.ReleaseID && r.d.Operation == domain.OperationDeploy:
		if saveErr := r.saveRelease(manifest, time.Time{}); saveErr != nil {
			r.end(domain.StateNeedsAttention, saveErr)
			return nil
		}
		if setErr := r.lock.SetLive(r.d.ReleaseID); setErr != nil {
			r.end(domain.StateNeedsAttention, setErr)
			return nil
		}
		r.end(domain.StateFailed, err)
		return nil
	}
	return err
}

func (r *run) succeed(manifest domain.ArtifactManifest) error {
	if err := r.save(); err != nil {
		return err
	}
	if err := r.saveRelease(manifest, r.e.Now()); err != nil {
		return err
	}
	if err := r.lock.Succeed(r.d.ID, r.d.ReleaseID, r.e.Now()); err != nil {
		return err
	}
	r.d.State = domain.StateSucceeded
	r.log("Release " + string(r.d.ReleaseID) + " is live and verified.")
	return nil
}

func (r *run) saveRelease(manifest domain.ArtifactManifest, verified time.Time) error {
	return r.lock.SaveRelease(state.Release{
		Release: domain.Release{
			ReleaseID: r.d.ReleaseID, DeploymentID: r.d.ID, Branch: r.d.Branch, CommitSHA: r.d.CommitSHA, PublishedAt: r.e.Now(),
		},
		BuildFingerprint: manifest.BuildFingerprint, ArtifactChecksum: manifest.Checksum, VerifiedAt: verified,
	})
}

func (r *run) keepHistory() error {
	return r.lock.SnapshotTofuState(r.d.ID, r.e.Now())
}

func changedSincePlan(live, based domain.ReleaseID) error {
	return &domain.Error{
		Code:     domain.CodeLiveReleaseChanged,
		Message:  fmt.Sprintf("The live release changed since this plan was made (now %s, planned on %s).", orNothing(live), orNothing(based)),
		NextStep: "Run getspin deploy again to make a new plan.",
	}
}

func changedElsewhere(live, expected domain.ReleaseID) error {
	return &domain.Error{
		Code:     domain.CodeLiveReleaseChanged,
		Message:  fmt.Sprintf("The live release is %s, but this machine last published %s. Another machine may have deployed.", orNothing(live), orNothing(expected)),
		NextStep: "Run getspin status to see what is live now.",
	}
}

func orNothing(id domain.ReleaseID) string {
	if id == "" {
		return "nothing"
	}
	return string(id)
}
