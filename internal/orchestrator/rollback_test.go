package orchestrator

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"getspin/internal/domain"
	"getspin/internal/engine"
)

func (h *harness) deployCommit(c string) domain.DeploymentStatus {
	h.t.Helper()
	h.source.setHead(commit(c, "Commit "+c))
	s := h.deploy()
	if s.State != domain.StateSucceeded {
		h.t.Fatalf("deploy %s = %s, %+v", c, s.State, s.Failure)
	}
	return s
}

func (h *harness) rollback(to domain.ReleaseID) (domain.DeploymentStatus, error) {
	h.t.Helper()
	_, err := h.e.Rollback(context.Background(), h.root, to)
	if _, ok := domain.PendingApproval(err); !ok {
		return domain.DeploymentStatus{}, err
	}
	h.approve(err, domain.ApprovedInTerminal)
	id, err := h.e.Rollback(context.Background(), h.root, to)
	if err != nil {
		return domain.DeploymentStatus{}, err
	}
	h.e.Wait()
	return h.status(id), nil
}

func (h *harness) releaseMap() map[domain.ReleaseID]domain.Release {
	h.t.Helper()
	list, err := h.e.ListReleases(context.Background(), h.root)
	if err != nil {
		h.t.Fatal(err)
	}
	by := map[domain.ReleaseID]domain.Release{}
	for _, r := range list {
		by[r.ReleaseID] = r
	}
	return by
}

func TestRollbackToPrevious(t *testing.T) {
	h := newHarness(t)
	first := h.deployCommit("a")
	second := h.deployCommit("b")
	s, err := h.rollback("")
	if err != nil || s.State != domain.StateSucceeded || s.Operation != domain.OperationRollback || s.ReleaseID != first.ReleaseID {
		t.Fatalf("rollback = %+v, %+v, %v", s, s.Failure, err)
	}
	if live, _ := h.pointer.Read(context.Background(), testSite); live.ReleaseID != first.ReleaseID {
		t.Errorf("pointer = %s", live.ReleaseID)
	}
	rels := h.releaseMap()
	if !rels[first.ReleaseID].Live || !rels[second.ReleaseID].RolledBack {
		t.Errorf("releases = %+v", rels)
	}
}

func TestRollbackNeedsApproval(t *testing.T) {
	h := newHarness(t)
	h.deployCommit("a")
	second := h.deployCommit("b")
	_, err := h.e.Rollback(context.Background(), h.root, "")
	request, ok := domain.PendingApproval(err)
	if !ok || request.Subject.Action() != domain.ApproveRollback {
		t.Fatalf("err = %v", err)
	}
	if live, _ := h.pointer.Read(context.Background(), testSite); live.ReleaseID != second.ReleaseID {
		t.Errorf("rolled back without approval")
	}
}

func TestRollbackRefusesUnretained(t *testing.T) {
	h := newHarness(t)
	if _, err := h.rollback(""); !domain.HasCode(err, domain.CodeNotFound) {
		t.Errorf("nothing live: %v", err)
	}
	first := h.deployCommit("a")
	if _, err := h.rollback(""); !domain.HasCode(err, domain.CodeNotFound) {
		t.Errorf("no earlier release: %v", err)
	}
	if _, err := h.rollback(first.ReleaseID); !domain.HasCode(err, domain.CodeInvalidInput) {
		t.Errorf("already live: %v", err)
	}
	if _, err := h.rollback("rel_unknown1"); !domain.HasCode(err, domain.CodeNotFound) {
		t.Errorf("unknown: %v", err)
	}
}

func TestPlanWarnsWhenRedeployingRolledBackCommit(t *testing.T) {
	h := newHarness(t)
	h.deployCommit("a")
	h.deployCommit("b")
	if _, err := h.rollback(""); err != nil {
		t.Fatal(err)
	}
	h.source.setHead(commit("b", "Commit b"))
	_, planID := h.plan()
	plan, _ := h.e.Plan(context.Background(), h.root, planID)
	if !plan.Source.RedeploysRolledBackCommit || plan.Routine() {
		t.Errorf("plan = %+v", plan.Source)
	}
}

func TestCleanupKeepsTenAndLivePair(t *testing.T) {
	h := newHarness(t)
	var ids []domain.ReleaseID
	for i := range 13 {
		ids = append(ids, h.deployCommit(fmt.Sprintf("%x", i)).ReleaseID)
	}
	rels := h.releaseMap()
	for i, id := range ids {
		if want := i >= 2; rels[id].Retained != want {
			t.Errorf("release %d retained = %v", i, rels[id].Retained)
		}
	}
	stored, _ := h.releases.Releases(context.Background(), testSite)
	if len(stored) != 11 {
		t.Errorf("bucket has %d releases", len(stored))
	}
}

type recordingDelete struct {
	engine.ReleaseStore
	fail  bool
	calls []deleteCall
}

type deleteCall struct {
	id   domain.ReleaseID
	keep []domain.ReleaseID
}

func (r *recordingDelete) Delete(ctx context.Context, site engine.Site, id domain.ReleaseID, keep []domain.ArtifactManifest) error {
	if r.fail {
		return domain.Errorf(domain.CodeRemoteUnreachable, "S3 is down")
	}
	call := deleteCall{id: id}
	for _, m := range keep {
		call.keep = append(call.keep, domain.ReleaseID(m.BuildFingerprint))
	}
	r.calls = append(r.calls, call)
	return r.ReleaseStore.Delete(ctx, site, id, keep)
}

func TestCleanupKeepsSharedFilesInUse(t *testing.T) {
	h := newHarness(t)
	store := &recordingDelete{ReleaseStore: h.releases}
	h.e.Cloud.Releases = store
	for i := range 12 {
		h.deployCommit(fmt.Sprintf("%x", i))
	}
	if len(store.calls) != 1 {
		t.Fatalf("calls = %+v", store.calls)
	}
	kept := 0
	for _, r := range h.releaseMap() {
		if r.Retained {
			kept++
		}
	}
	if call := store.calls[0]; len(call.keep) != kept || kept != 11 {
		t.Errorf("deleted %s keeping %d manifests, %d retained", call.id, len(call.keep), kept)
	}
}

func TestCleanupFailureDoesNotFailDeploy(t *testing.T) {
	h := newHarness(t)
	h.e.Cloud.Releases = &recordingDelete{ReleaseStore: h.releases, fail: true}
	var last domain.DeploymentStatus
	for i := range 12 {
		last = h.deployCommit(fmt.Sprintf("%x", i))
	}
	logs, err := h.e.DeploymentLogs(context.Background(), engine.LogsInput{ProjectRoot: h.root, DeploymentID: last.DeploymentID, Limit: 500})
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, l := range logs.Lines {
		found = found || strings.Contains(l.Text, "were not cleaned up")
	}
	if !found {
		t.Error("the cleanup failure was not logged")
	}
	if rels := h.releaseMap(); len(rels) != 12 {
		t.Errorf("releases = %d", len(rels))
	}
}
