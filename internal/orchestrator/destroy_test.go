package orchestrator

import (
	"context"
	"testing"

	"getspin/internal/domain"
	"getspin/internal/simulation"
	"getspin/internal/state"
)

func (h *harness) destroy() (domain.DeploymentStatus, error) {
	h.t.Helper()
	_, err := h.e.Destroy(context.Background(), h.root)
	if _, ok := domain.PendingApproval(err); !ok {
		return domain.DeploymentStatus{}, err
	}
	h.approve(err, domain.ApprovedInTerminal)
	id, err := h.e.Destroy(context.Background(), h.root)
	if err != nil {
		return domain.DeploymentStatus{}, err
	}
	h.e.Wait()
	return h.status(id), nil
}

func TestDestroyNeedsTypedApproval(t *testing.T) {
	h := newHarness(t)
	h.deployCommit("a")
	_, err := h.e.Destroy(context.Background(), h.root)
	request, ok := domain.PendingApproval(err)
	if !ok || request.Subject.Action() != domain.ApproveDestroy {
		t.Fatalf("err = %v", err)
	}
	subject := request.Subject.(domain.DestroySubject)
	if subject.Project != "shop" || len(subject.Resources) != 1 || len(subject.ReleaseIDs) != 1 {
		t.Errorf("subject = %+v", subject)
	}
	if _, err := h.e.Approvals.Approve(context.Background(), h.root, request.RequestID, domain.ApprovedByFlag); err != nil {
		t.Fatal(err)
	}
	if _, err := h.e.Destroy(context.Background(), h.root); !domain.HasCode(err, domain.CodeApprovalMethodNotAllowed) {
		t.Errorf("flag approval: %v", err)
	}
	if h.tofu.destroyed {
		t.Error("destroyed without approval")
	}
}

func TestDestroyRemovesEverything(t *testing.T) {
	h := newHarness(t)
	h.deployCommit("a")
	h.deployCommit("b")
	s, err := h.destroy()
	if err != nil {
		t.Fatal(err)
	}
	if !h.tofu.destroyed || s.State != domain.StateSucceeded {
		t.Fatalf("not destroyed and archived: %+v", s)
	}
	if ids, _ := h.releases.Releases(context.Background(), testSite); len(ids) != 0 {
		t.Errorf("bucket still has %v", ids)
	}
	h.pointer = simulation.NewPointer()
	h.e.Cloud.Pointer = h.pointer
	if s := h.deploy(); s.State != domain.StateSucceeded {
		t.Errorf("deploy after destroy = %s, %+v", s.State, s.Failure)
	}
}

func TestDestroyFailureKeepsState(t *testing.T) {
	h := newHarness(t)
	h.deployCommit("a")
	h.tofu.applyErr = domain.Errorf(domain.CodeProvisioningFailed, "bucket not empty")
	s, err := h.destroy()
	if err != nil {
		t.Fatal(err)
	}
	if s.State != domain.StateFailed || s.Operation != domain.OperationDestroy {
		t.Fatalf("status = %+v", s)
	}
	if keys, _ := h.e.Store.Find(); len(keys) != 1 {
		t.Errorf("records = %v", keys)
	}
}

func TestDestroyWithNothingRecorded(t *testing.T) {
	h := newHarness(t)
	if _, err := h.destroy(); !domain.HasCode(err, domain.CodeNotFound) {
		t.Errorf("err = %v", err)
	}
}

func TestUnlockSettlesInterruptedDestroy(t *testing.T) {
	h := newHarness(t)
	h.deployCommit("a")
	p, _ := h.e.open(h.root)
	lock, err := p.Lock(state.Holder{PID: 999999, Purpose: state.PurposeDestroy, StartedAt: t0})
	if err != nil {
		t.Fatal(err)
	}
	subject := deploySubject("f")
	request := domain.ApprovalRequest{RequestID: "req_destroy1", Subject: subject, SubjectHash: domain.HashSubject(subject), CreatedAt: t0}
	approved := domain.Approval{ApprovalID: "apr_destroy1", SubjectHash: request.SubjectHash, Method: domain.ApprovedInTerminal, ApprovedAt: t0, ExpiresAt: t0.Add(domain.ApprovalLifetime)}
	p.SaveApprovalRequest(request)
	p.RecordApproval(request.RequestID, approved)
	if err := lock.CreateDeployment(state.Deployment{ID: "dep_destroy1", Operation: domain.OperationDestroy, State: domain.StateApproved, ApprovalID: approved.ApprovalID, StartedAt: t0}); err != nil {
		t.Fatal(err)
	}
	lock.Advance("dep_destroy1", domain.StateProvisioning, t0)
	lock.Release()
	p.Close()

	h.e.Cloud.Finder = fakeFinder{found: nil}
	h.unlock()
	if s := h.status("dep_destroy1"); s.State != domain.StateSucceeded {
		t.Errorf("state = %s", s.State)
	}
}
