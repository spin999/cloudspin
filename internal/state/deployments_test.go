package state

import (
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	"getspin/internal/domain"
)

var t0 = time.Date(2026, 12, 27, 10, 0, 0, 0, time.UTC)

func lockProject(t *testing.T) (*Project, *Lock) {
	t.Helper()
	p, _ := openProject(t)
	l, err := p.Lock(Holder{PID: os.Getpid(), Purpose: PurposeDeploy})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { l.Release() })
	return p, l
}

func newDeployment(t *testing.T, l *Lock, id domain.DeploymentID, op domain.Operation, at time.Time) {
	t.Helper()
	d := Deployment{ID: id, Operation: op, State: op.InitialState(), StartedAt: at}
	if d.State == domain.StateApproved {
		suffix := strings.TrimPrefix(string(id), "dep_")
		r := deployRequest()
		r.RequestID = domain.RequestID("req_" + suffix)
		a := domain.Approval{ApprovalID: domain.ApprovalID("apr_" + suffix), SubjectHash: r.SubjectHash,
			Method: domain.ApprovedInTerminal, ApprovedAt: at, ExpiresAt: at.Add(domain.ApprovalLifetime)}
		if err := errors.Join(l.project.SaveApprovalRequest(r), l.project.RecordApproval(r.RequestID, a)); err != nil {
			t.Fatal(err)
		}
		d.ApprovalID = a.ApprovalID
	}
	if err := l.CreateDeployment(d); err != nil {
		t.Fatal(err)
	}
}

func advance(t *testing.T, l *Lock, id domain.DeploymentID, at time.Time, states ...domain.State) {
	t.Helper()
	for i, s := range states {
		if err := l.Advance(id, s, at.Add(time.Duration(i+1)*time.Second)); err != nil {
			t.Fatal(err)
		}
	}
}

func TestCheckRegion(t *testing.T) {
	p, l := lockProject(t)
	if err := l.CheckRegion("ap-south-1"); err != nil {
		t.Fatal(err)
	}
	if err := l.CheckRegion("ap-south-1"); err != nil {
		t.Fatal(err)
	}
	e := wantCode(t, l.CheckRegion("us-east-1"), domain.CodeConfigInvalid)
	if !strings.Contains(e.NextStep, "getspin destroy") || !strings.Contains(e.Message, "us-east-1") || !strings.Contains(e.Message, "ap-south-1") {
		t.Fatalf("got %q / %q", e.Message, e.NextStep)
	}
	r, err := p.Record()
	if err != nil || r.Region != "ap-south-1" {
		t.Fatalf("record %+v, %v", r, err)
	}
}

func TestRecordRoundTrip(t *testing.T) {
	p, l := lockProject(t)
	if r, err := p.Record(); err != nil || r != (ProjectRecord{}) {
		t.Fatalf("fresh record %+v, %v", r, err)
	}
	want := ProjectRecord{Region: "ap-south-1", LastInfrastructureChangeAt: t0, LastExportAt: t0.Add(time.Hour)}
	if err := l.SaveRecord(want); err != nil {
		t.Fatal(err)
	}
	got, err := p.Record()
	if err != nil || got.Region != want.Region || !got.LastInfrastructureChangeAt.Equal(t0) || !got.LastExportAt.Equal(want.LastExportAt) {
		t.Fatalf("got %+v, %v", got, err)
	}
}

func TestDeploymentLifecycle(t *testing.T) {
	p, l := lockProject(t)
	id := domain.DeploymentID("dep_abc123")
	newDeployment(t, l, id, domain.OperationDeploy, t0)
	advance(t, l, id, t0, domain.StateBuilding, domain.StatePlanned, domain.StateApproved, domain.StateUploading,
		domain.StatePublishing, domain.StateVerifying, domain.StateSucceeded)
	d, err := p.Deployment(id)
	if err != nil {
		t.Fatal(err)
	}
	if d.State != domain.StateSucceeded || !d.FinishedAt.Equal(t0.Add(7*time.Second)) || !d.Settled {
		t.Fatalf("got %+v", d)
	}
	stages, err := p.Stages(id)
	if err != nil {
		t.Fatal(err)
	}
	if len(stages) != 8 || stages[0].State != domain.StateCheckingSource || stages[7].State != domain.StateSucceeded {
		t.Fatalf("stages %+v", stages)
	}
}

func TestDeploymentsNewestFirst(t *testing.T) {
	p, l := lockProject(t)
	newDeployment(t, l, "dep_first1", domain.OperationDeploy, t0)
	newDeployment(t, l, "dep_second", domain.OperationDeploy, t0.Add(time.Minute))
	list, err := p.Deployments(10)
	if err != nil || len(list) != 2 || list[0].ID != "dep_second" {
		t.Fatalf("got %+v, %v", list, err)
	}
}

func TestCreateDeploymentWrongInitialState(t *testing.T) {
	_, l := lockProject(t)
	err := l.CreateDeployment(Deployment{ID: "dep_abc123", Operation: domain.OperationRollback, State: domain.StateCheckingSource, StartedAt: t0})
	wantCode(t, err, domain.CodeInvalidInput)
	err = l.CreateDeployment(Deployment{ID: "bad", Operation: domain.OperationDeploy, State: domain.StateCheckingSource, StartedAt: t0})
	wantCode(t, err, domain.CodeInvalidInput)
}

func TestAdvanceInvalid(t *testing.T) {
	p, l := lockProject(t)
	id := domain.DeploymentID("dep_abc123")
	newDeployment(t, l, id, domain.OperationDeploy, t0)
	advance(t, l, id, t0, domain.StateNoChange)
	wantCode(t, l.Advance(id, domain.StateBuilding, t0.Add(time.Hour)), domain.CodeInvalidTransition)
	d, _ := p.Deployment(id)
	stages, _ := p.Stages(id)
	if d.State != domain.StateNoChange || len(stages) != 2 {
		t.Fatalf("state %s, %d stages", d.State, len(stages))
	}
}

func TestAdvanceNeedsAttentionUnsettled(t *testing.T) {
	p, l := lockProject(t)
	id := domain.DeploymentID("dep_abc123")
	newDeployment(t, l, id, domain.OperationRollback, t0)
	advance(t, l, id, t0, domain.StatePublishing, domain.StateNeedsAttention)
	if d, _ := p.Deployment(id); d.Settled {
		t.Fatal("NEEDS_ATTENTION deployment is settled")
	}
	advance(t, l, id, t0.Add(time.Minute), domain.StateFailed)
	if d, _ := p.Deployment(id); !d.Settled {
		t.Fatal("FAILED deployment is not settled")
	}
}

func TestDeploymentNotFound(t *testing.T) {
	p, l := lockProject(t)
	_, err := p.Deployment("dep_missing01")
	wantCode(t, err, domain.CodeNotFound)
	wantCode(t, l.Advance("dep_missing01", domain.StateBuilding, t0), domain.CodeNotFound)
	wantCode(t, l.UpdateDeployment(Deployment{ID: "dep_missing01"}), domain.CodeNotFound)
}

func TestUnknownStoredState(t *testing.T) {
	p, l := lockProject(t)
	newDeployment(t, l, "dep_abc123", domain.OperationDeploy, t0)
	if _, err := p.db.Exec(`UPDATE deployments SET state = 'WAITING'`); err != nil {
		t.Fatal(err)
	}
	_, err := p.Deployment("dep_abc123")
	wantCode(t, err, domain.CodeStateInvalid)
}

func TestTimesRoundTrip(t *testing.T) {
	p, l := lockProject(t)
	started := time.Date(2026, 12, 27, 23, 59, 59, 123456789, time.FixedZone("IST", 19800))
	newDeployment(t, l, "dep_abc123", domain.OperationDeploy, started)
	d, err := p.Deployment("dep_abc123")
	if err != nil || !d.StartedAt.Equal(started) || !d.UpdatedAt.Equal(started) {
		t.Fatalf("got %v, %v", d.StartedAt, err)
	}
}

func TestUpdateDeploymentKeepsState(t *testing.T) {
	p, l := lockProject(t)
	id := domain.DeploymentID("dep_abc123")
	newDeployment(t, l, id, domain.OperationDeploy, t0)
	d, _ := p.Deployment(id)
	d.State = domain.StateSucceeded
	d.PlanID = "plan_abc123"
	d.Failure = &domain.Failure{Stage: domain.StateBuilding, Error: domain.ErrorPayload{Code: domain.CodeBuildFailed, Message: "x"}}
	if err := l.UpdateDeployment(d); err != nil {
		t.Fatal(err)
	}
	got, _ := p.Deployment(id)
	if got.State != domain.StateCheckingSource || got.PlanID != "plan_abc123" || got.Failure == nil || got.Failure.Error.Code != domain.CodeBuildFailed {
		t.Fatalf("got %+v", got)
	}
}
