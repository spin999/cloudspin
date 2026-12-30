package state

import (
	"encoding/json/v2"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"getspin/internal/domain"
)

func samplePlan(t *testing.T) domain.DeploymentPlan {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("..", "..", "testdata", "plan.json"))
	if err != nil {
		t.Fatal(err)
	}
	var plan domain.DeploymentPlan
	if err := json.Unmarshal(data, &plan); err != nil {
		t.Fatal(err)
	}
	if issues := plan.Validate(); len(issues) > 0 {
		t.Fatal(issues)
	}
	return plan
}

func plannedDeployment(t *testing.T, l *Lock, id domain.DeploymentID) {
	t.Helper()
	newDeployment(t, l, id, domain.OperationDeploy, t0)
	advance(t, l, id, t0, domain.StatePlanned)
}

func deployRequest() domain.ApprovalRequest {
	subject := domain.DeploySubject{PlanID: "plan_abc123", PlanHash: strings.Repeat("a", 64)}
	return domain.ApprovalRequest{RequestID: "req_abc123", Subject: subject, SubjectHash: domain.HashSubject(subject), CreatedAt: t0}
}

func recordApproval(t *testing.T, p *Project) domain.Approval {
	t.Helper()
	r := deployRequest()
	if err := p.SaveApprovalRequest(r); err != nil {
		t.Fatal(err)
	}
	a := domain.Approval{ApprovalID: "apr_abc123", SubjectHash: r.SubjectHash, Method: domain.ApprovedInTerminal,
		ApprovedAt: t0, ExpiresAt: t0.Add(domain.ApprovalLifetime)}
	if err := p.RecordApproval(r.RequestID, a); err != nil {
		t.Fatal(err)
	}
	return a
}

func TestPlanRoundTrip(t *testing.T) {
	p, l := lockProject(t)
	plannedDeployment(t, l, "dep_abc123")
	saved := SavedPlan{Plan: samplePlan(t), DeploymentID: "dep_abc123", Hash: "h", ExpiresAt: t0.Add(time.Hour)}
	if err := l.SavePlan(saved); err != nil {
		t.Fatal(err)
	}
	got, err := p.Plan(saved.Plan.PlanID)
	if err != nil {
		t.Fatal(err)
	}
	if !got.ExpiresAt.Equal(saved.ExpiresAt) || !got.Plan.CreatedAt.Equal(saved.Plan.CreatedAt) {
		t.Fatal("times differ")
	}
	got.ExpiresAt, got.Plan.CreatedAt = saved.ExpiresAt, saved.Plan.CreatedAt
	if !reflect.DeepEqual(got, saved) {
		t.Fatalf("got %+v\nwant %+v", got, saved)
	}
}

func TestSavePlanInvalid(t *testing.T) {
	_, l := lockProject(t)
	wantCode(t, l.SavePlan(SavedPlan{DeploymentID: "dep_abc123"}), domain.CodeInvalidInput)
}

func TestDeletePlanRemovesFile(t *testing.T) {
	p, l := lockProject(t)
	plannedDeployment(t, l, "dep_abc123")
	saved := SavedPlan{Plan: samplePlan(t), DeploymentID: "dep_abc123", Hash: "h", ExpiresAt: t0.Add(time.Hour)}
	if err := l.SavePlan(saved); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(p.TofuDir(), "plans", string(saved.Plan.PlanID)+".tfplan")
	if err := ensurePrivateDir(p.TofuDir(), filepath.Dir(file)); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file, []byte("plan"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := l.DeletePlan(saved.Plan.PlanID); err != nil {
		t.Fatal(err)
	}
	_, err := p.Plan(saved.Plan.PlanID)
	wantCode(t, err, domain.CodeNotFound)
	if _, err := os.Stat(file); !os.IsNotExist(err) {
		t.Fatalf("plan file left: %v", err)
	}
	if err := l.DeletePlan(saved.Plan.PlanID); err != nil {
		t.Fatal(err)
	}
}

func TestApprovalRequestRoundTrip(t *testing.T) {
	p, _ := openProject(t)
	r := deployRequest()
	if err := p.SaveApprovalRequest(r); err != nil {
		t.Fatal(err)
	}
	got, err := p.ApprovalRequest(r.RequestID)
	if err != nil {
		t.Fatal(err)
	}
	if got.SubjectHash != r.SubjectHash || got.Subject.Action() != domain.ApproveDeploy || !got.CreatedAt.Equal(t0) {
		t.Fatalf("got %+v", got)
	}
	_, err = p.ApprovalRequest("req_none01")
	wantCode(t, err, domain.CodeNotFound)
}

func TestApproveOnce(t *testing.T) {
	p, l := lockProject(t)
	a := recordApproval(t, p)
	plannedDeployment(t, l, "dep_first1")
	plannedDeployment(t, l, "dep_second")
	at := t0.Add(time.Minute)
	if err := l.Approve("dep_first1", a.ApprovalID, at); err != nil {
		t.Fatal(err)
	}
	d, _ := p.Deployment("dep_first1")
	if d.State != domain.StateApproved || d.ApprovalID != a.ApprovalID || d.ApprovalMethod != domain.ApprovedInTerminal || !d.ApprovedAt.Equal(a.ApprovedAt) {
		t.Fatalf("got %+v", d)
	}
	stored, err := p.Approval(a.ApprovalID)
	if err != nil || !stored.UsedAt.Equal(at) {
		t.Fatalf("approval %+v, %v", stored, err)
	}
	wantCode(t, l.Approve("dep_second", a.ApprovalID, at), domain.CodeApprovalUsed)
	if stateOf(t, p, "dep_second") != domain.StatePlanned {
		t.Fatal("second deployment moved")
	}
	wantCode(t, l.Approve("dep_second", "apr_none01", at), domain.CodeNotFound)
}

func TestApproveRollsBackOnBadTransition(t *testing.T) {
	p, l := lockProject(t)
	a := recordApproval(t, p)
	newDeployment(t, l, "dep_build1", domain.OperationDeploy, t0)
	advance(t, l, "dep_build1", t0, domain.StateBuilding)
	wantCode(t, l.Approve("dep_build1", a.ApprovalID, t0), domain.CodeInvalidTransition)
	stored, _ := p.Approval(a.ApprovalID)
	if !stored.UsedAt.IsZero() {
		t.Fatal("approval was used")
	}
}

func TestApprovalsForListsUnusedNewestFirst(t *testing.T) {
	p, l := lockProject(t)
	first := recordApproval(t, p)
	second := domain.Approval{ApprovalID: "apr_def456", SubjectHash: first.SubjectHash, Method: domain.ApprovedInClient,
		ApprovedAt: t0.Add(time.Minute), ExpiresAt: t0.Add(time.Hour)}
	if err := p.RecordApproval("req_abc123", second); err != nil {
		t.Fatal(err)
	}
	other := domain.Approval{ApprovalID: "apr_ghi789", SubjectHash: strings.Repeat("f", 64), Method: domain.ApprovedInTerminal,
		ApprovedAt: t0, ExpiresAt: t0.Add(time.Hour)}
	if err := p.RecordApproval("req_abc123", other); err != nil {
		t.Fatal(err)
	}
	got, err := p.ApprovalsFor(first.SubjectHash)
	if err != nil || len(got) != 2 || got[0].ApprovalID != "apr_def456" || got[1].ApprovalID != "apr_abc123" {
		t.Fatalf("got %+v, %v", got, err)
	}
	plannedDeployment(t, l, "dep_abc123")
	if err := l.Approve("dep_abc123", "apr_def456", t0.Add(2*time.Minute)); err != nil {
		t.Fatal(err)
	}
	got, err = p.ApprovalsFor(first.SubjectHash)
	if err != nil || len(got) != 1 || got[0].ApprovalID != "apr_abc123" {
		t.Errorf("after use: %+v, %v", got, err)
	}
}
