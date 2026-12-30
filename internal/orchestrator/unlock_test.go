package orchestrator

import (
	"context"
	"os"
	"testing"

	"getspin/internal/domain"
	"getspin/internal/engine"
	"getspin/internal/providertest"
	"getspin/internal/state"
)

type crash struct {
	at       domain.State
	release  domain.ReleaseID
	previous domain.ReleaseID
}

func (h *harness) crash(c crash) domain.DeploymentID {
	h.t.Helper()
	p, err := h.e.open(h.root)
	if err != nil {
		h.t.Fatal(err)
	}
	defer p.Close()
	lock, err := p.Lock(state.Holder{PID: os.Getpid(), Purpose: state.PurposeDeploy, StartedAt: t0})
	if err != nil {
		h.t.Fatal(err)
	}
	defer lock.Release()
	id := seedInterrupted(h.t, p.Project, lock, c.at)
	d, err := p.Deployment(id)
	if err != nil {
		h.t.Fatal(err)
	}
	d.ReleaseID, d.PreviousReleaseID, d.CommitSHA, d.Branch = c.release, c.previous, commit("d", "").SHA, "main"
	if err := lock.UpdateDeployment(d); err != nil {
		h.t.Fatal(err)
	}
	return id
}

func (h *harness) upload() domain.ReleaseID {
	h.t.Helper()
	id := providertest.NewReleaseID()
	if err := h.releases.Upload(context.Background(), testSite, id, providertest.Artifact(h.t, "crashed"), func(int64, int64) {}); err != nil {
		h.t.Fatal(err)
	}
	return id
}

func (h *harness) setLive(id domain.ReleaseID) {
	h.t.Helper()
	live, err := h.pointer.Read(context.Background(), testSite)
	if err != nil {
		h.t.Fatal(err)
	}
	if err := h.pointer.Write(context.Background(), testSite, id, live.Version); err != nil {
		h.t.Fatal(err)
	}
}

func (h *harness) unlock() {
	h.t.Helper()
	cleared, err := h.e.ClearStaleLock(context.Background(), h.root)
	if err != nil || !cleared {
		h.t.Fatalf("unlock = %v, %v", cleared, err)
	}
}

func (h *harness) planWorks() {
	h.t.Helper()
	if _, err := h.e.CreatePlan(context.Background(), engine.CreatePlanInput{SourceInput: engine.SourceInput{ProjectRoot: h.root}}); err != nil {
		h.t.Errorf("still blocked: %v", err)
	}
	h.e.Wait()
}

func TestUnlockWithNothingToSettle(t *testing.T) {
	h := newHarness(t)
	if cleared, err := h.e.ClearStaleLock(context.Background(), h.root); err != nil || cleared {
		t.Errorf("unlock = %v, %v", cleared, err)
	}
}

func TestUnlockPublishingBeforeSwitchFails(t *testing.T) {
	h := newHarness(t)
	previous := h.deploy().ReleaseID
	id := h.crash(crash{at: domain.StatePublishing, release: h.upload(), previous: previous})
	h.unlock()
	if s := h.status(id); s.State != domain.StateFailed {
		t.Errorf("state = %s", s.State)
	}
	h.planWorks()
}

func TestUnlockVerifyingAfterRestoreIsReverted(t *testing.T) {
	h := newHarness(t)
	previous := h.deploy().ReleaseID
	id := h.crash(crash{at: domain.StateVerifying, release: h.upload(), previous: previous})
	h.unlock()
	if s := h.status(id); s.State != domain.StateReverted {
		t.Errorf("state = %s", s.State)
	}
}

func TestUnlockSwitchedAndHealthySucceeds(t *testing.T) {
	h := newHarness(t)
	previous := h.deploy().ReleaseID
	release := h.upload()
	id := h.crash(crash{at: domain.StatePublishing, release: release, previous: previous})
	h.setLive(release)
	h.unlock()
	if s := h.status(id); s.State != domain.StateSucceeded {
		t.Fatalf("state = %s, %+v", s.State, s.Failure)
	}
	p, _ := h.e.open(h.root)
	defer p.Close()
	if r, _ := p.Record(); r.LiveReleaseID != release {
		t.Errorf("live = %s", r.LiveReleaseID)
	}
	h.planWorks()
}

func TestUnlockSwitchedButBrokenNeedsAttentionAndUnblocks(t *testing.T) {
	h := newHarness(t)
	previous := h.deploy().ReleaseID
	release := h.upload()
	id := h.crash(crash{at: domain.StateVerifying, release: release, previous: previous})
	h.setLive(release)
	h.verifier.failNewReleases()
	h.unlock()
	if s := h.status(id); s.State != domain.StateNeedsAttention || s.Failure.Error.Code != domain.CodeVerificationFailed {
		t.Fatalf("status = %+v", s)
	}
	h.planWorks()
}

func TestUnlockSomeoneElsePublished(t *testing.T) {
	h := newHarness(t)
	previous := h.deploy().ReleaseID
	id := h.crash(crash{at: domain.StateVerifying, release: h.upload(), previous: previous})
	h.setLive("rel_elsewhere1")
	h.unlock()
	if s := h.status(id); s.State != domain.StateNeedsAttention || s.Failure.Error.Code != domain.CodeLiveReleaseChanged {
		t.Errorf("status = %+v", s)
	}
}

func TestUnlockProvisioningDeployFails(t *testing.T) {
	h := newHarness(t)
	id := h.crash(crash{at: domain.StateProvisioning})
	h.unlock()
	if s := h.status(id); s.State != domain.StateFailed {
		t.Errorf("state = %s", s.State)
	}
	h.planWorks()
}
