package orchestrator

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"getspin/internal/domain"
	"getspin/internal/engine"
	"getspin/internal/simulation"
	"getspin/internal/state"
)

func TestRollbackSkipsRolledBackRelease(t *testing.T) {
	h := newHarness(t)
	first := h.deployCommit("a")
	h.deployCommit("b")
	if _, err := h.rollback(""); err != nil {
		t.Fatal(err)
	}
	if _, err := h.rollback(""); !domain.HasCode(err, domain.CodeNotFound) {
		t.Errorf("second rollback went back to the rolled-back release: %v", err)
	}
	if live, _ := h.pointer.Read(context.Background(), testSite); live.ReleaseID != first.ReleaseID {
		t.Errorf("live = %s", live.ReleaseID)
	}
}

func (h *harness) runAt(at domain.State, switched bool) (*run, func()) {
	h.t.Helper()
	p, err := h.e.open(h.root)
	if err != nil {
		h.t.Fatal(err)
	}
	lock, err := p.Lock(state.Holder{PID: os.Getpid(), Purpose: state.PurposeDeploy, StartedAt: t0})
	if err != nil {
		h.t.Fatal(err)
	}
	id := seedInterrupted(h.t, p.Project, lock, at)
	d, _ := p.Deployment(id)
	return &run{e: h.e, p: p, lock: lock, d: d, switched: switched}, func() { lock.Release(); p.Close() }
}

func TestStorageErrorAfterSwitchNeedsAttention(t *testing.T) {
	for _, c := range []struct {
		at       domain.State
		switched bool
		want     domain.State
	}{
		{domain.StateVerifying, true, domain.StateNeedsAttention},
		{domain.StatePublishing, true, domain.StateNeedsAttention},
		{domain.StatePublishing, false, domain.StateFailed},
	} {
		h := newHarness(t)
		r, done := h.runAt(c.at, c.switched)
		r.fail(errors.New("database is locked"))
		done()
		if s := h.status(r.d.ID); s.State != c.want {
			t.Errorf("%s switched=%v: %s, want %s", c.at, c.switched, s.State, c.want)
		}
		p, _ := h.e.open(h.root)
		d, _ := p.Deployment(r.d.ID)
		p.Close()
		if c.want == domain.StateNeedsAttention && d.Settled {
			t.Error("left settled, so unlock would not look at it")
		}
	}
}

func TestUnlockLeavesRecordsMatchingThePointer(t *testing.T) {
	h := newHarness(t)
	previous := h.deploy().ReleaseID
	release := h.upload()
	id := h.crash(crash{at: domain.StateVerifying, release: release, previous: previous})
	h.setLive(release)
	h.verifier.failNewReleases()
	h.unlock()
	if s := h.status(id); s.State != domain.StateNeedsAttention {
		t.Fatalf("state = %s", s.State)
	}
	s, err := h.rollback("")
	if err != nil || s.State != domain.StateSucceeded || s.ReleaseID != previous {
		t.Fatalf("rollback after attention = %+v, %v", s, err)
	}
}

func (h *harness) attention(op domain.Operation, stage domain.State, release, previous domain.ReleaseID) domain.DeploymentID {
	h.t.Helper()
	p, _ := h.e.open(h.root)
	defer p.Close()
	lock, err := p.Lock(state.Holder{PID: os.Getpid(), Purpose: state.PurposeDeploy, StartedAt: t0})
	if err != nil {
		h.t.Fatal(err)
	}
	defer lock.Release()
	var id domain.DeploymentID
	if op == domain.OperationDestroy {
		id = "dep_destroy2"
		subject := deploySubject("9")
		request := domain.ApprovalRequest{RequestID: "req_destroy2", Subject: subject, SubjectHash: domain.HashSubject(subject), CreatedAt: t0}
		approved := domain.Approval{ApprovalID: "apr_destroy2", SubjectHash: request.SubjectHash, Method: domain.ApprovedInTerminal, ApprovedAt: t0, ExpiresAt: t0.Add(domain.ApprovalLifetime)}
		p.SaveApprovalRequest(request)
		p.RecordApproval(request.RequestID, approved)
		if err := lock.CreateDeployment(state.Deployment{ID: id, Operation: op, State: domain.StateApproved, ApprovalID: approved.ApprovalID, StartedAt: t0}); err != nil {
			h.t.Fatal(err)
		}
		lock.Advance(id, domain.StateProvisioning, t0.Add(time.Second))
	} else {
		id = seedInterrupted(h.t, p.Project, lock, stage)
	}
	d, _ := p.Deployment(id)
	d.ReleaseID, d.PreviousReleaseID = release, previous
	d.Failure = &domain.Failure{Stage: stage, Error: domain.ErrorPayload{Code: domain.CodeInternal, Message: "panic"}}
	if err := lock.UpdateDeployment(d); err != nil {
		h.t.Fatal(err)
	}
	if err := lock.Advance(id, domain.StateNeedsAttention, t0.Add(time.Minute)); err != nil {
		h.t.Fatal(err)
	}
	return id
}

func TestUnlockSettlesByStageNotState(t *testing.T) {
	t.Run("destroy", func(t *testing.T) {
		h := newHarness(t)
		h.deployCommit("a")
		h.tofu.applied = false
		id := h.attention(domain.OperationDestroy, domain.StateProvisioning, "", "")
		h.unlock()
		if s := h.status(id); s.State != domain.StateSucceeded {
			t.Errorf("state = %s, %+v", s.State, s.Failure)
		}
	})
	t.Run("first deploy in provisioning", func(t *testing.T) {
		h := newHarness(t)
		id := h.attention(domain.OperationDeploy, domain.StateProvisioning, "", "")
		h.unlock()
		if s := h.status(id); s.State != domain.StateFailed {
			t.Errorf("state = %s", s.State)
		}
	})
	t.Run("publishing before the switch", func(t *testing.T) {
		h := newHarness(t)
		previous := h.deploy().ReleaseID
		id := h.attention(domain.OperationDeploy, domain.StatePublishing, h.upload(), previous)
		h.unlock()
		if s := h.status(id); s.State != domain.StateFailed {
			t.Errorf("state = %s", s.State)
		}
	})
}

func TestUnlockAfterCrashBetweenSaveAndSucceed(t *testing.T) {
	h := newHarness(t)
	previous := h.deploy().ReleaseID
	release := h.upload()
	id := h.crash(crash{at: domain.StateVerifying, release: release, previous: previous})
	p, _ := h.e.open(h.root)
	lock, _ := p.Lock(state.Holder{PID: os.Getpid(), Purpose: state.PurposeDeploy, StartedAt: t0})
	if err := lock.SaveRelease(state.Release{Release: domain.Release{ReleaseID: release, DeploymentID: id, PublishedAt: t0}}); err != nil {
		t.Fatal(err)
	}
	lock.Release()
	p.Close()
	h.setLive(release)
	h.unlock()
	if s := h.status(id); s.State != domain.StateSucceeded {
		t.Errorf("state = %s, %+v", s.State, s.Failure)
	}
}

func TestDestroyedProjectIsArchivedByTheNextCommand(t *testing.T) {
	h := newHarness(t)
	h.deployCommit("a")
	_, err := h.e.Destroy(context.Background(), h.root)
	h.approve(err, domain.ApprovedInTerminal)
	id, err := h.e.Destroy(context.Background(), h.root)
	if err != nil {
		t.Fatal(err)
	}
	h.e.Wait()
	s := h.status(id)
	if s.State != domain.StateSucceeded {
		t.Fatalf("destroy = %s", s.State)
	}
	if rels, _ := h.e.ListReleases(context.Background(), h.root); len(rels) != 1 || rels[0].Live || rels[0].Retained {
		t.Errorf("releases after destroy = %+v", rels)
	}
	h.pointer = simulation.NewPointer()
	h.e.Cloud.Pointer = h.pointer
	if s := h.deploy(); s.State != domain.StateSucceeded {
		t.Fatalf("deploy after destroy = %s, %+v", s.State, s.Failure)
	}
	archived, _ := filepath.Glob(filepath.Join(h.e.Store.Root(), "archive", "*", "shop", "production-*", "records.db"))
	if len(archived) != 1 {
		t.Errorf("archives = %v", archived)
	}
	if _, err := h.e.DeploymentStatus(context.Background(), h.root, id); !domain.HasCode(err, domain.CodeNotFound) {
		t.Errorf("the destroy is still in the fresh records: %v", err)
	}
	_ = engine.PlanToApply
}
