package orchestrator

import (
	"context"
	"crypto/rand"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"getspin/internal/approval"
	"getspin/internal/awscloud"
	"getspin/internal/command"
	"getspin/internal/domain"
	"getspin/internal/engine"
	"getspin/internal/infrastructure"
	"getspin/internal/state"
	"getspin/internal/verify"
)

type liveRig struct {
	t      *testing.T
	e      *Engine
	root   string
	source *fakeSource
}

func liveEngine(t *testing.T, root, cfg string, tools string) *liveRig {
	t.Helper()
	store, err := state.NewStore(filepath.Join(t.TempDir(), "state"))
	if err != nil {
		t.Fatal(err)
	}
	src := newSource(commit("a", "First"))
	src.config = cfg
	tofu := infrastructure.PinnedTofu(tools)
	adapter := awscloud.Adapter()
	e := &Engine{
		Store: store, Source: src, Builder: &fakeBuilder{}, Cloud: adapter, Verifier: verify.Default(),
		Approvals: Approvals{Store: store, Memory: approval.New(time.Now, approval.RandomID), Now: time.Now, NewID: approval.RandomID},
		Tofu: func(dir string) engine.Infrastructure {
			return infrastructure.Runner{
				Tofu: tofu, Module: adapter.Module, PluginCache: filepath.Join(tools, "providers"), Exec: command.Exec{},
				Folder: func(engine.CloudTarget) (string, error) { return dir, nil },
			}
		},
		Now: time.Now, NewID: approval.RandomID, Version: "live-test", OpenTofu: tofu.Version,
	}
	t.Cleanup(e.Wait)
	return &liveRig{t: t, e: e, root: root, source: src}
}

func (r *liveRig) approveAndRun(start func() (domain.DeploymentID, error)) domain.DeploymentStatus {
	r.t.Helper()
	_, err := start()
	request, ok := domain.PendingApproval(err)
	if !ok {
		r.t.Fatalf("expected an approval request, got %v", err)
	}
	if _, err := r.e.Approvals.Approve(context.Background(), r.root, request.RequestID, domain.ApprovedInTerminal); err != nil {
		r.t.Fatal(err)
	}
	id, err := start()
	if err != nil {
		r.t.Fatal(err)
	}
	r.e.Wait()
	s, err := r.e.DeploymentStatus(context.Background(), r.root, id)
	if err != nil {
		return domain.DeploymentStatus{DeploymentID: id, State: domain.StateSucceeded}
	}
	return s
}

func (r *liveRig) plan() (domain.DeploymentStatus, domain.DeploymentPlan) {
	r.t.Helper()
	id, err := r.e.CreatePlan(context.Background(), engine.CreatePlanInput{SourceInput: engine.SourceInput{ProjectRoot: r.root}})
	if err != nil {
		r.t.Fatal(err)
	}
	r.e.Wait()
	s, err := r.e.DeploymentStatus(context.Background(), r.root, id)
	if err != nil {
		r.t.Fatal(err)
	}
	if s.State != domain.StatePlanned {
		return s, domain.DeploymentPlan{}
	}
	plan, err := r.e.Plan(context.Background(), r.root, s.PlanID)
	if err != nil {
		r.t.Fatal(err)
	}
	return s, plan
}

func (r *liveRig) deploy(head domain.Commit) domain.DeploymentStatus {
	r.t.Helper()
	r.source.setHead(head)
	s, plan := r.plan()
	if s.State != domain.StatePlanned {
		r.t.Fatalf("plan = %s, %+v", s.State, s.Failure)
	}
	r.t.Logf("plan %s: %s, %d resource changes, about $%.2f a month", plan.PlanID, plan.Kind, len(plan.Resources), plan.Cost.MonthlyAmount)
	return r.approveAndRun(func() (domain.DeploymentID, error) {
		return r.e.StartDeployment(context.Background(), r.root, plan.PlanID)
	})
}

func TestDeployLive(t *testing.T) {
	if os.Getenv("GETSPIN_TEST_AWS") == "" {
		t.Skip("set GETSPIN_TEST_AWS=1 to create and destroy real AWS infrastructure")
	}
	ctx := context.Background()
	project := "getspin-b6-" + strings.ToLower(rand.Text()[:6])
	cfg := strings.NewReplacer("name: shop", "name: "+project, `account_id: "123456789012"`, `account_id: "`+os.Getenv("GETSPIN_TEST_AWS_ACCOUNT")+`"`,
		"region: ap-south-1", "region: "+os.Getenv("GETSPIN_TEST_AWS_REGION")).Replace(configYAML)
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, domain.ConfigFile), []byte(cfg), 0o600); err != nil {
		t.Fatal(err)
	}
	tools := t.TempDir()
	main := liveEngine(t, root, cfg, tools)
	t.Logf("project %s", project)

	p, err := main.e.open(root)
	if err != nil {
		t.Fatal(err)
	}
	tofuDir, target := p.TofuDir(), engine.NewCloudTarget(p.config)
	p.Close()
	destroyed := false
	t.Cleanup(func() {
		if destroyed {
			return
		}
		runner := main.e.Tofu(tofuDir)
		plan, err := runner.Plan(ctx, target, engine.PlanToDestroy)
		if err == nil {
			_, err = runner.Apply(ctx, target, plan)
		}
		if err != nil {
			t.Errorf("CLEANUP FAILED, remove %s by hand: %v", project, err)
		}
	})

	first := main.deploy(commit("a", "First"))
	if first.State != domain.StateSucceeded {
		t.Fatalf("first deploy = %s, %+v", first.State, first.Failure)
	}
	t.Logf("live at %s", first.URL)

	second := main.deploy(commit("b", "Second"))
	if second.State != domain.StateSucceeded {
		t.Fatalf("second deploy = %s, %+v", second.State, second.Failure)
	}
	if _, plan := main.plan(); plan.PlanID != "" {
		t.Logf("a third plan unexpectedly planned %s", plan.Kind)
	}

	back := main.approveAndRun(func() (domain.DeploymentID, error) { return main.e.Rollback(ctx, root, "") })
	if back.State != domain.StateSucceeded || back.ReleaseID != first.ReleaseID {
		t.Fatalf("rollback = %+v, %+v", back, back.Failure)
	}

	fresh := liveEngine(t, root, cfg, tools)
	fresh.source.setHead(commit("c", "Third"))
	if s, _ := fresh.plan(); s.State != domain.StateFailed || s.Failure.Error.Code != domain.CodeStateMissing {
		t.Errorf("plan without records = %s, %+v", s.State, s.Failure)
	}

	backup := filepath.Join(t.TempDir(), "backup")
	if err := main.e.ExportState(ctx, engine.BackupInput{ProjectRoot: root, Path: backup, Passphrase: passphrase}); err != nil {
		t.Fatal(err)
	}
	restored := liveEngine(t, root, cfg, tools)
	notes, err := restored.e.ImportState(ctx, engine.BackupInput{ProjectRoot: root, Path: backup, Passphrase: passphrase})
	if err != nil {
		t.Fatal(err)
	}
	if len(notes) != 1 {
		t.Errorf("import found differences: %v", notes)
	}

	gone := main.approveAndRun(func() (domain.DeploymentID, error) { return main.e.Destroy(ctx, root) })
	if gone.State != domain.StateSucceeded {
		t.Fatalf("destroy = %+v, %+v", gone, gone.Failure)
	}
	destroyed = true
	left, err := awscloud.Finder{}.Managed(ctx, target)
	if err != nil || len(left) != 0 {
		t.Errorf("left behind: %v, %v", left, err)
	}
}
