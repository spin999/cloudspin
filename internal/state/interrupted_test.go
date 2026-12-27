package state

import (
	"testing"
	"time"

	"getspin/internal/domain"
)

func stateOf(t *testing.T, p *Project, id domain.DeploymentID) domain.State {
	t.Helper()
	d, err := p.Deployment(id)
	if err != nil {
		t.Fatal(err)
	}
	return d.State
}

func insertPlan(t *testing.T, p *Project, plan domain.PlanID, dep domain.DeploymentID, expires time.Time) {
	t.Helper()
	if _, err := p.db.Exec(`INSERT INTO plans (plan_id, deployment_id, kind, plan, plan_hash, created_at, expires_at)
		VALUES (?, ?, 'deploy', '{}', 'h', ?, ?)`, plan, dep, formatTime(t0), formatTime(expires)); err != nil {
		t.Fatal(err)
	}
}

func ids(list []Deployment) []domain.DeploymentID {
	var out []domain.DeploymentID
	for _, d := range list {
		out = append(out, d.ID)
	}
	return out
}

func TestInterruptedCancelsBeforeCloud(t *testing.T) {
	p, l := lockProject(t)
	newDeployment(t, l, "dep_build1", domain.OperationDeploy, t0)
	advance(t, l, "dep_build1", t0, domain.StateBuilding)
	newDeployment(t, l, "dep_upload", domain.OperationDeploy, t0)
	advance(t, l, "dep_upload", t0, domain.StatePlanned, domain.StateApproved, domain.StateUploading)
	newDeployment(t, l, "dep_decide", domain.OperationDeploy, t0)
	advance(t, l, "dep_decide", t0, domain.StatePlanned, domain.StateApproved, domain.StateUploading, domain.StateAwaitingDecision)
	newDeployment(t, l, "dep_rollbk", domain.OperationRollback, t0)
	blocking, err := l.Interrupted(t0.Add(time.Hour))
	if err != nil || len(blocking) != 0 {
		t.Fatalf("blocking %v, %v", ids(blocking), err)
	}
	for _, id := range []domain.DeploymentID{"dep_build1", "dep_upload", "dep_decide", "dep_rollbk"} {
		if s := stateOf(t, p, id); s != domain.StateCancelled {
			t.Errorf("%s is %s", id, s)
		}
	}
}

func TestInterruptedBlocksAfterCloud(t *testing.T) {
	p, l := lockProject(t)
	newDeployment(t, l, "dep_prov01", domain.OperationDestroy, t0)
	advance(t, l, "dep_prov01", t0, domain.StateProvisioning)
	newDeployment(t, l, "dep_publ01", domain.OperationRollback, t0.Add(time.Minute))
	advance(t, l, "dep_publ01", t0, domain.StatePublishing)
	newDeployment(t, l, "dep_veri01", domain.OperationRollback, t0.Add(2*time.Minute))
	advance(t, l, "dep_veri01", t0, domain.StatePublishing, domain.StateVerifying)
	blocking, err := l.Interrupted(t0.Add(time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	got := ids(blocking)
	if len(got) != 3 || got[0] != "dep_prov01" || got[1] != "dep_publ01" || got[2] != "dep_veri01" {
		t.Fatalf("blocking %v", got)
	}
	if stateOf(t, p, "dep_publ01") != domain.StatePublishing {
		t.Fatal("a blocking deployment was changed")
	}
}

func TestInterruptedNeedsAttention(t *testing.T) {
	_, l := lockProject(t)
	newDeployment(t, l, "dep_attn01", domain.OperationRollback, t0)
	advance(t, l, "dep_attn01", t0, domain.StatePublishing, domain.StateNeedsAttention)
	newDeployment(t, l, "dep_good01", domain.OperationRollback, t0)
	advance(t, l, "dep_good01", t0, domain.StatePublishing, domain.StateVerifying, domain.StateSucceeded)
	blocking, err := l.Interrupted(t0.Add(time.Hour))
	if got := ids(blocking); err != nil || len(got) != 1 || got[0] != "dep_attn01" {
		t.Fatalf("blocking %v, %v", got, err)
	}
	if err := l.MarkSettled("dep_attn01"); err != nil {
		t.Fatal(err)
	}
	if blocking, err := l.Interrupted(t0.Add(time.Hour)); err != nil || len(blocking) != 0 {
		t.Fatalf("blocking %v, %v", ids(blocking), err)
	}
}

func TestInterruptedPlanned(t *testing.T) {
	p, l := lockProject(t)
	now := t0.Add(time.Hour)
	newDeployment(t, l, "dep_fresh1", domain.OperationDeploy, t0)
	advance(t, l, "dep_fresh1", t0, domain.StatePlanned)
	insertPlan(t, p, "plan_fresh1", "dep_fresh1", now.Add(time.Minute))
	newDeployment(t, l, "dep_stale1", domain.OperationDeploy, t0)
	advance(t, l, "dep_stale1", t0, domain.StatePlanned)
	insertPlan(t, p, "plan_stale1", "dep_stale1", now.Add(-time.Minute))
	blocking, err := l.Interrupted(now)
	if err != nil || len(blocking) != 0 {
		t.Fatalf("blocking %v, %v", ids(blocking), err)
	}
	if stateOf(t, p, "dep_fresh1") != domain.StatePlanned || stateOf(t, p, "dep_stale1") != domain.StateCancelled {
		t.Fatal("wrong planned handling")
	}
}

func TestMarkSettledWrongState(t *testing.T) {
	_, l := lockProject(t)
	newDeployment(t, l, "dep_done01", domain.OperationDeploy, t0)
	advance(t, l, "dep_done01", t0, domain.StateNoChange)
	wantCode(t, l.MarkSettled("dep_done01"), domain.CodeInvalidInput)
	wantCode(t, l.MarkSettled("dep_none01"), domain.CodeNotFound)
}
