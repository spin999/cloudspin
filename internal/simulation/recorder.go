package simulation

import (
	"context"
	"os"
	"sync"
	"time"

	"getspin/internal/domain"
	"getspin/internal/engine"
	"getspin/internal/state"
)

const recordedPlanLife = 15 * time.Minute

// Recorder writes simulated deployments to a state store of their own, as the real
// engine does with real ones, so that the dashboard has something to show. It does not
// record rollbacks and destroys.
type Recorder struct {
	engine.Engine
	store state.Store
	plan  domain.DeploymentPlan

	mu      sync.Mutex
	project *state.Project
	lock    *state.Lock
	last    map[domain.DeploymentID]domain.State
}

// NewRecorder records what e does. The store must hold nothing but simulations.
func NewRecorder(e *Engine, store state.Store) *Recorder {
	return &Recorder{Engine: e, store: store, plan: e.plan, last: map[domain.DeploymentID]domain.State{}}
}

func (r *Recorder) CreatePlan(ctx context.Context, in engine.CreatePlanInput) (domain.DeploymentID, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if err := r.acquire(state.PurposePlan); err != nil {
		return "", err
	}
	id, err := r.Engine.CreatePlan(ctx, in)
	if err == nil {
		err = r.recordStart(id)
	}
	if err != nil {
		r.release()
		return "", err
	}
	return id, r.log(id, domain.StateCheckingSource)
}

func (r *Recorder) StartDeployment(ctx context.Context, root string, plan domain.PlanID) (domain.DeploymentID, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if err := r.acquire(state.PurposeDeploy); err != nil {
		return "", err
	}
	id, err := r.Engine.StartDeployment(ctx, root, plan)
	if err != nil {
		r.release()
		return "", err
	}
	return id, r.record(ctx, root, domain.DeploymentStatus{DeploymentID: id, State: domain.StateApproved, PlanID: plan})
}

func (r *Recorder) DeploymentStatus(ctx context.Context, root string, id domain.DeploymentID) (domain.DeploymentStatus, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	status, err := r.Engine.DeploymentStatus(ctx, root, id)
	if err != nil {
		return status, err
	}
	return status, r.record(ctx, root, status)
}

func (r *Recorder) ResolveBranchMove(ctx context.Context, root string, id domain.DeploymentID, decision engine.BranchDecision) (domain.DeploymentStatus, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	status, err := r.Engine.ResolveBranchMove(ctx, root, id, decision)
	if err != nil {
		return status, err
	}
	return status, r.record(ctx, root, status)
}

// The methods below require r.mu to be held.

// acquire takes the project's lock, unless this recorder has it already.
func (r *Recorder) acquire(purpose state.Purpose) error {
	if r.lock != nil {
		return nil
	}
	if r.project == nil {
		p, err := r.store.Open(state.Key{AccountID: r.plan.Target.AccountID, Project: r.plan.Project, Environment: r.plan.Environment})
		if err != nil {
			return err
		}
		r.project = p
	}
	lock, err := r.project.Lock(state.Holder{PID: os.Getpid(), Purpose: purpose, StartedAt: time.Now(), Version: "simulation"})
	r.lock = lock
	return err
}

func (r *Recorder) release() {
	if r.lock != nil {
		_ = r.lock.Release()
		r.lock = nil
	}
}

// recordStart closes what an earlier process left behind and adds the new deployment.
func (r *Recorder) recordStart(id domain.DeploymentID) error {
	now := time.Now()
	stopped, err := r.lock.Interrupted(now)
	if err != nil {
		return err
	}
	if err := r.lock.CheckRegion(r.plan.Target.Region); err != nil {
		return err
	}
	for _, d := range stopped {
		if err := r.lock.Advance(d.ID, domain.StateFailed, now); err != nil {
			return err
		}
	}

	source := r.plan.Source
	err = r.lock.CreateDeployment(state.Deployment{
		ID: id, Operation: domain.OperationDeploy, State: domain.StateCheckingSource, StartedAt: now,
		Repository: source.Repository, Branch: source.Branch, CommitSHA: source.Commit.SHA, CLIVersion: "simulation",
	})
	if err != nil {
		return err
	}
	r.last[id] = domain.StateCheckingSource
	return nil
}

// record saves a deployment's new stage. It gives the lock back when nothing is running.
func (r *Recorder) record(ctx context.Context, root string, status domain.DeploymentStatus) error {
	id := status.DeploymentID
	last, known := r.last[id]
	if !known || last == status.State {
		return nil
	}
	if r.lock == nil {
		return domain.Errorf(domain.CodeInternal, "The simulation lost its lock.")
	}
	d, err := r.project.Deployment(id)
	if err != nil {
		return err
	}
	d.PlanID, d.ReleaseID, d.Failure = status.PlanID, status.ReleaseID, status.Failure
	if err := r.lock.UpdateDeployment(d); err != nil {
		return err
	}
	if err := r.advance(ctx, root, d, status.State); err != nil {
		return err
	}
	r.last[id] = status.State
	err = r.log(id, status.State)
	if status.State.Finished() || status.State == domain.StatePlanned {
		r.release()
	}
	return err
}

// advance moves d to its next stage. A finished plan and a successful release are saved too.
func (r *Recorder) advance(ctx context.Context, root string, d state.Deployment, next domain.State) error {
	now := time.Now()
	switch next {
	case domain.StatePlanned:
		if err := r.savePlan(ctx, root, d, now); err != nil {
			return err
		}
	case domain.StateSucceeded:
		release := domain.Release{ReleaseID: d.ReleaseID, DeploymentID: d.ID, Branch: d.Branch, CommitSHA: d.CommitSHA, PublishedAt: now}
		if err := r.lock.SaveRelease(state.Release{Release: release, VerifiedAt: now}); err != nil {
			return err
		}
		return r.lock.Succeed(d.ID, d.ReleaseID, now)
	}
	return r.lock.Advance(d.ID, next, now)
}

func (r *Recorder) savePlan(ctx context.Context, root string, d state.Deployment, now time.Time) error {
	plan, err := r.Engine.Plan(ctx, root, d.PlanID)
	if err != nil {
		return err
	}
	// Every plan of one simulation has the same ID.
	if err := r.lock.DeletePlan(plan.PlanID); err != nil {
		return err
	}
	return r.lock.SavePlan(state.SavedPlan{Plan: plan, DeploymentID: d.ID, Hash: plan.Hash(), ExpiresAt: now.Add(recordedPlanLife)})
}

func (r *Recorder) log(id domain.DeploymentID, stage domain.State) error {
	for _, line := range sampleLogs[stage] {
		if err := r.lock.AppendLog(id, stage, line, time.Now()); err != nil {
			return err
		}
	}
	return nil
}

var sampleLogs = map[domain.State][]string{
	domain.StateCheckingSource: {"Fetching main from origin", "Newest commit is aaaaaaa Add banner"},
	domain.StateBuilding: {
		"$ pnpm install --frozen-lockfile", "Packages: +214", "Done in 3.1s", "Network access is now off",
		"$ pnpm build", "vite v7.0.0 building for production...", "31 modules transformed.",
		"dist/index.html                  0.46 kB", "dist/assets/index-4f1c2a9b.js   143.20 kB", "built in 812ms",
	},
	domain.StatePlanned:          {"The plan is ready and waits for approval"},
	domain.StateApproved:         {"The developer approved the plan"},
	domain.StateProvisioning:     {"Creating module.site.aws_s3_bucket.site", "Creating module.site.aws_cloudfront_distribution.site", "Infrastructure is ready"},
	domain.StateUploading:        {"Uploading 4 files", "Checksums match"},
	domain.StateAwaitingDecision: {"The branch has a newer commit. Waiting for a decision"},
	domain.StatePublishing:       {"Pointing the site to the new release"},
	domain.StateVerifying:        {"Requesting the site"},
	domain.StateSucceeded:        {"The site serves the new release"},
	domain.StateReverted:         {"The site did not serve the new release", "The previous release was restored"},
	domain.StateFailed:           {"The site did not serve the new release"},
	domain.StateCancelled:        {"Cancelled"},
}
