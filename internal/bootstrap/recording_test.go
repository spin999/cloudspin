package bootstrap_test

import (
	"path/filepath"
	"testing"

	"getspin/internal/bootstrap"
	"getspin/internal/domain"
	"getspin/internal/engine"
	"getspin/internal/state"
)

func TestSimulationsAreRecordedLikeDeployments(t *testing.T) {
	folder := filepath.Join(t.TempDir(), "simulations")
	root, ctx := t.TempDir(), t.Context()
	for scenario, want := range map[string]domain.State{"success": domain.StateSucceeded, "release": domain.StateSucceeded, "verification-fails": domain.StateReverted} {
		e, approvals, err := bootstrap.New(bootstrap.Options{Scenario: scenario, Simulations: folder})
		if err != nil {
			t.Fatal(err)
		}
		id, err := e.CreatePlan(ctx, engine.CreatePlanInput{SourceInput: engine.SourceInput{ProjectRoot: root}})
		if err != nil {
			t.Fatal(err)
		}
		var status domain.DeploymentStatus
		for !status.State.Finished() {
			if status, err = e.DeploymentStatus(ctx, root, id); err != nil {
				t.Fatal(err)
			}
			if status.State != domain.StatePlanned {
				continue
			}
			_, err := e.StartDeployment(ctx, root, status.PlanID)
			request, ok := domain.PendingApproval(err)
			if !ok {
				t.Fatalf("no approval was asked: %v", err)
			}
			if _, err := approvals.Approve(ctx, root, request.RequestID, domain.ApprovedInTerminal); err != nil {
				t.Fatal(err)
			}
			if _, err := e.StartDeployment(ctx, root, status.PlanID); err != nil {
				t.Fatal(err)
			}
		}
		store, err := state.NewStore(folder)
		if err != nil {
			t.Fatal(err)
		}
		keys, err := store.Find()
		if err != nil || len(keys) != 1 {
			t.Fatalf("got %v, %v", keys, err)
		}
		p, err := store.Open(keys[0])
		if err != nil {
			t.Fatal(err)
		}
		saved, err := p.Deployment(id)
		if err != nil || saved.State != want {
			t.Errorf("%s: got %s, %v", scenario, saved.State, err)
		}
		if lines, err := p.Logs(id, 0, 100); err != nil || len(lines) < 5 {
			t.Errorf("%s: %d log lines, %v", scenario, len(lines), err)
		}
		if _, held, _ := p.Holder(); held {
			t.Errorf("%s: the lock is still held", scenario)
		}
		p.Close()
	}
}
