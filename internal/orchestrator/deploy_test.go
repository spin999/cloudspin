package orchestrator

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"getspin/internal/domain"
	"getspin/internal/engine"
	"getspin/internal/state"
)

func TestFirstDeployProvisionsPublishesAndVerifies(t *testing.T) {
	h := newHarness(t)
	s := h.deploy()
	if s.State != domain.StateSucceeded {
		t.Fatalf("state = %s, failure %+v", s.State, s.Failure)
	}
	if s.URL != testSite.URL || h.tofu.applies != 1 {
		t.Errorf("url %q, applies %d", s.URL, h.tofu.applies)
	}
	live, err := h.pointer.Read(context.Background(), testSite)
	if err != nil || live.ReleaseID != s.ReleaseID {
		t.Errorf("pointer = %+v, %v", live, err)
	}
	releases, _ := h.e.ListReleases(context.Background(), h.root)
	if len(releases) != 1 || !releases[0].Live || releases[0].CommitSHA != commit("a", "").SHA {
		t.Errorf("releases = %+v", releases)
	}
	p, _ := h.e.open(h.root)
	defer p.Close()
	stages, _ := p.Stages(s.DeploymentID)
	var states []domain.State
	for _, st := range stages {
		states = append(states, st.State)
	}
	want := []domain.State{domain.StateCheckingSource, domain.StateBuilding, domain.StatePlanned, domain.StateApproved,
		domain.StateProvisioning, domain.StateUploading, domain.StatePublishing, domain.StateVerifying, domain.StateSucceeded}
	if len(states) != len(want) {
		t.Fatalf("stages = %v", states)
	}
	for i := range want {
		if states[i] != want[i] {
			t.Fatalf("stages = %v", states)
		}
	}
}

func TestSecondDeployIsReleaseOnly(t *testing.T) {
	h := newHarness(t)
	first := h.deploy()
	h.source.setHead(commit("b", "Second"))
	h.source.commits = []domain.Commit{commit("b", "Second")}
	_, planID := h.plan()
	plan, err := h.e.Plan(context.Background(), h.root, planID)
	if err != nil {
		t.Fatal(err)
	}
	if plan.Kind != domain.PlanReleaseOnly || plan.BasedOnReleaseID != first.ReleaseID || len(plan.Source.CommitsSinceLive) != 1 {
		t.Errorf("plan = %+v", plan)
	}
	id := h.start(planID)
	h.e.Wait()
	s := h.status(id)
	if s.State != domain.StateSucceeded || h.tofu.applies != 1 {
		t.Fatalf("state %s, applies %d, failure %+v", s.State, h.tofu.applies, s.Failure)
	}
	releases, _ := h.e.ListReleases(context.Background(), h.root)
	if len(releases) != 2 {
		t.Fatalf("releases = %+v", releases)
	}
}

func TestSameCommitIsNoChange(t *testing.T) {
	h := newHarness(t)
	h.deploy()
	id, _ := h.plan()
	if s := h.status(id); s.State != domain.StateNoChange {
		t.Errorf("state = %s", s.State)
	}
	if h.builder.builds != 1 {
		t.Errorf("builds = %d", h.builder.builds)
	}
}

func TestPlanRefusesLocalChanges(t *testing.T) {
	h := newHarness(t)
	h.source.report.Changes = []domain.LocalChange{{Path: "src/app.ts", Status: domain.ChangeModified}}
	_, err := h.e.CreatePlan(context.Background(), engine.CreatePlanInput{SourceInput: engine.SourceInput{ProjectRoot: h.root}})
	if !domain.HasCode(err, domain.CodeLocalChanges) {
		t.Fatalf("err = %v", err)
	}
	id, err := h.e.CreatePlan(context.Background(), engine.CreatePlanInput{SourceInput: engine.SourceInput{ProjectRoot: h.root}, IgnoreLocalChanges: true})
	if err != nil {
		t.Fatal(err)
	}
	h.e.Wait()
	s := h.status(id)
	plan, _ := h.e.Plan(context.Background(), h.root, s.PlanID)
	if len(plan.Source.ExcludedChanges) != 1 {
		t.Errorf("excluded = %v", plan.Source.ExcludedChanges)
	}
}

func TestBuildFailureFailsPlan(t *testing.T) {
	h := newHarness(t)
	h.builder.fail = domain.Errorf(domain.CodeBuildFailed, "npm run build exited 1")
	id, err := h.e.CreatePlan(context.Background(), engine.CreatePlanInput{SourceInput: engine.SourceInput{ProjectRoot: h.root}})
	if err != nil {
		t.Fatal(err)
	}
	h.e.Wait()
	s := h.status(id)
	if s.State != domain.StateFailed || s.Failure == nil || s.Failure.Stage != domain.StateBuilding || s.Failure.Error.Code != domain.CodeBuildFailed {
		t.Errorf("status = %+v", s)
	}
	if _, err := h.e.CreatePlan(context.Background(), engine.CreatePlanInput{SourceInput: engine.SourceInput{ProjectRoot: h.root}}); err != nil {
		t.Errorf("lock not released: %v", err)
	}
}

func TestStartWithoutApprovalAsks(t *testing.T) {
	h := newHarness(t)
	_, planID := h.plan()
	_, err := h.e.StartDeployment(context.Background(), h.root, planID)
	request, ok := domain.PendingApproval(err)
	if !ok || request.Subject.Action() != domain.ApproveDeploy {
		t.Fatalf("err = %v", err)
	}
	if h.tofu.applies != 0 {
		t.Error("applied without approval")
	}
}

func TestApprovedPlanStartsOnce(t *testing.T) {
	h := newHarness(t)
	_, planID := h.plan()
	h.start(planID)
	h.e.Wait()
	if _, err := h.e.StartDeployment(context.Background(), h.root, planID); err == nil {
		t.Error("started the same plan twice")
	}
}

func TestVerificationFailureRestoresPrevious(t *testing.T) {
	h := newHarness(t)
	first := h.deploy()
	h.source.setHead(commit("b", "Broken"))
	_, planID := h.plan()
	h.verifier.failNewReleases()
	id := h.start(planID)
	h.e.Wait()
	s := h.status(id)
	if s.State != domain.StateReverted {
		t.Fatalf("state = %s, %+v", s.State, s.Failure)
	}
	live, _ := h.pointer.Read(context.Background(), testSite)
	if live.ReleaseID != first.ReleaseID {
		t.Errorf("live = %s", live.ReleaseID)
	}
	p, _ := h.e.open(h.root)
	defer p.Close()
	if r, _ := p.Record(); r.LiveReleaseID != first.ReleaseID {
		t.Errorf("record live = %s", r.LiveReleaseID)
	}
}

func TestFirstDeployVerificationFailureKeepsItLive(t *testing.T) {
	h := newHarness(t)
	_, planID := h.plan()
	h.verifier.failNewReleases()
	id := h.start(planID)
	h.e.Wait()
	s := h.status(id)
	if s.State != domain.StateFailed || s.ReleaseID == "" {
		t.Fatalf("status = %+v", s)
	}
	p, _ := h.e.open(h.root)
	defer p.Close()
	if r, _ := p.Record(); r.LiveReleaseID != s.ReleaseID {
		t.Errorf("record live = %q", r.LiveReleaseID)
	}
}

func TestApplyFailureFailsAndUnlocks(t *testing.T) {
	h := newHarness(t)
	h.tofu.applyErr = domain.Errorf(domain.CodeProvisioningFailed, "bucket name taken")
	s := h.deploy()
	if s.State != domain.StateFailed || s.Failure.Stage != domain.StateProvisioning {
		t.Fatalf("status = %+v", s)
	}
	h.tofu.applyErr = nil
	if s := h.deploy(); s.State != domain.StateSucceeded {
		t.Errorf("retry = %s, %+v", s.State, s.Failure)
	}
}

func TestLiveChangedElsewhereStops(t *testing.T) {
	h := newHarness(t)
	h.deploy()
	h.source.setHead(commit("b", "Second"))
	_, planID := h.plan()
	h.pointer.Write(context.Background(), testSite, "rel_elsewhere", mustRead(t, h))
	id := h.start(planID)
	h.e.Wait()
	s := h.status(id)
	if s.State != domain.StateFailed || s.Failure.Error.Code != domain.CodeLiveReleaseChanged {
		t.Errorf("status = %+v", s)
	}
}

func mustRead(t *testing.T, h *harness) string {
	t.Helper()
	live, err := h.pointer.Read(context.Background(), testSite)
	if err != nil {
		t.Fatal(err)
	}
	return live.Version
}

func TestBranchMovedPublishApprovedNeedsSecondApproval(t *testing.T) {
	h := newHarness(t)
	_, planID := h.plan()
	moved := commit("c", "Landed during build")
	h.source.moved = &moved
	id := h.start(planID)
	s := h.waitFor(id, domain.StateAwaitingDecision)
	if s.BranchCheck == nil || s.BranchCheck.Head != moved.SHA {
		t.Fatalf("branch check = %+v", s.BranchCheck)
	}
	_, err := h.e.ResolveBranchMove(context.Background(), h.root, id, engine.PublishApproved)
	h.approve(err, domain.ApprovedInTerminal)
	s, err = h.e.ResolveBranchMove(context.Background(), h.root, id, engine.PublishApproved)
	if err != nil {
		t.Fatal(err)
	}
	h.e.Wait()
	if s := h.status(id); s.State != domain.StateSucceeded {
		t.Errorf("state = %s, %+v", s.State, s.Failure)
	}
}

func TestBranchMovedCancel(t *testing.T) {
	h := newHarness(t)
	_, planID := h.plan()
	moved := commit("c", "Landed")
	h.source.moved = &moved
	id := h.start(planID)
	h.waitFor(id, domain.StateAwaitingDecision)
	s, err := h.e.ResolveBranchMove(context.Background(), h.root, id, engine.CancelDeployment)
	if err != nil || s.State != domain.StateCancelled {
		t.Fatalf("status = %+v, %v", s, err)
	}
	h.e.Wait()
	if _, err := h.pointer.Read(context.Background(), testSite); err != nil {
		t.Fatal(err)
	}
	if live, _ := h.pointer.Read(context.Background(), testSite); live.ReleaseID != "" {
		t.Errorf("published %s", live.ReleaseID)
	}
}

func TestStateHistoryKeptBeforeApply(t *testing.T) {
	h := newHarness(t)
	p, _ := h.e.open(h.root)
	tofuDir := p.TofuDir()
	p.Close()
	os.MkdirAll(tofuDir, 0o700)
	os.WriteFile(filepath.Join(tofuDir, "terraform.tfstate"), []byte(`{"version":4}`), 0o600)
	h.deploy()
	entries, err := os.ReadDir(filepath.Join(tofuDir, "history"))
	if err != nil || len(entries) != 1 {
		t.Errorf("history = %v, %v", entries, err)
	}
}

func TestMissingStateStopsBeforePlanning(t *testing.T) {
	h := newHarness(t)
	h.e.Cloud.Finder = fakeFinder{found: []engine.CloudResource{{Type: "aws_s3_bucket", ID: "shop-123456789012"}}}
	id, err := h.e.CreatePlan(context.Background(), engine.CreatePlanInput{SourceInput: engine.SourceInput{ProjectRoot: h.root}})
	if err != nil {
		t.Fatal(err)
	}
	h.e.Wait()
	s := h.status(id)
	if s.State != domain.StateFailed || s.Failure.Error.Code != domain.CodeStateMissing {
		t.Errorf("status = %+v", s)
	}
}

func TestLogsPage(t *testing.T) {
	h := newHarness(t)
	s := h.deploy()
	first, err := h.e.DeploymentLogs(context.Background(), engine.LogsInput{ProjectRoot: h.root, DeploymentID: s.DeploymentID, Limit: 2})
	if err != nil || len(first.Lines) != 2 || first.NextCursor == "" {
		t.Fatalf("logs = %+v, %v", first, err)
	}
	rest, err := h.e.DeploymentLogs(context.Background(), engine.LogsInput{ProjectRoot: h.root, DeploymentID: s.DeploymentID, Cursor: first.NextCursor, Limit: 500})
	if err != nil || len(rest.Lines) == 0 || rest.NextCursor != "" {
		t.Errorf("rest = %+v, %v", rest, err)
	}
}

func TestInterruptedPublishBlocksNextCommand(t *testing.T) {
	h := newHarness(t)
	p, _ := h.e.open(h.root)
	lock, err := p.Lock(state.Holder{PID: 999999, Purpose: state.PurposeDeploy, StartedAt: t0})
	if err != nil {
		t.Fatal(err)
	}
	seedInterrupted(t, p.Project, lock, domain.StatePublishing)
	lock.Release()
	p.Close()
	_, err = h.e.CreatePlan(context.Background(), engine.CreatePlanInput{SourceInput: engine.SourceInput{ProjectRoot: h.root}})
	if !domain.HasCode(err, domain.CodeOutcomeUnknown) {
		t.Errorf("err = %v", err)
	}
}
