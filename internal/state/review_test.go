package state

import (
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"getspin/internal/domain"
)

func TestRollbackUsesApprovalOnce(t *testing.T) {
	p, l := lockProject(t)
	a := recordApproval(t, p)
	d := Deployment{ID: "dep_rollb1", Operation: domain.OperationRollback, State: domain.StateApproved, ApprovalID: a.ApprovalID, StartedAt: t0}
	if err := l.CreateDeployment(d); err != nil {
		t.Fatal(err)
	}
	got, _ := p.Deployment("dep_rollb1")
	stored, _ := p.Approval(a.ApprovalID)
	if got.ApprovalMethod != domain.ApprovedInTerminal || !got.ApprovedAt.Equal(a.ApprovedAt) || !stored.UsedAt.Equal(t0) {
		t.Fatalf("deployment %+v, approval %+v", got, stored)
	}
	d.ID = "dep_rollb2"
	wantCode(t, l.CreateDeployment(d), domain.CodeApprovalUsed)
	if _, err := p.Deployment("dep_rollb2"); !domain.HasCode(err, domain.CodeNotFound) {
		t.Fatalf("second rollback was recorded: %v", err)
	}
	d.ID, d.ApprovalID = "dep_rollb3", ""
	wantCode(t, l.CreateDeployment(d), domain.CodeApprovalRequired)
}

func TestOpenChecksNestedFiles(t *testing.T) {
	p, s := openProject(t)
	if err := os.WriteFile(filepath.Join(p.TofuDir(), "terraform.tfstate.backup"), []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(filepath.Join(p.TofuDir(), "terraform.tfstate.backup"), 0o644); err != nil {
		t.Fatal(err)
	}
	p.Close()
	_, err := s.Open(testKey)
	wantCode(t, err, domain.CodeStateInvalid)
}

func TestOpenEmptyRecordsBesideState(t *testing.T) {
	p, s := openProject(t)
	writeTofuState(t, p, "{}")
	p.Close()
	dir := s.dir(testKey)
	for _, name := range []string{"records.db-wal", "records.db-shm"} {
		os.Remove(filepath.Join(dir, name))
	}
	if err := os.Truncate(filepath.Join(dir, "records.db"), 0); err != nil {
		t.Fatal(err)
	}
	_, err := s.Open(testKey)
	wantCode(t, err, domain.CodeStateInvalid)
}

func TestOpenRefusesOtherKey(t *testing.T) {
	p, s := openProject(t)
	if _, err := p.db.Exec(`UPDATE project SET project = 'other'`); err != nil {
		t.Fatal(err)
	}
	p.Close()
	_, err := s.Open(testKey)
	wantCode(t, err, domain.CodeStateInvalid)
}

func TestUpdateDeploymentKeepsApproval(t *testing.T) {
	p, l := lockProject(t)
	a := recordApproval(t, p)
	plannedDeployment(t, l, "dep_abc123")
	stale, _ := p.Deployment("dep_abc123")
	if err := l.Approve("dep_abc123", a.ApprovalID, t0); err != nil {
		t.Fatal(err)
	}
	stale.ApprovalMethod = "party"
	if err := l.UpdateDeployment(stale); err != nil {
		t.Fatal(err)
	}
	got, err := p.Deployment("dep_abc123")
	if err != nil || got.ApprovalID != a.ApprovalID || got.ApprovalMethod != domain.ApprovedInTerminal {
		t.Fatalf("got %+v, %v", got, err)
	}
}

func TestAdvanceWhileApprovalsAreWritten(t *testing.T) {
	p, s := openProject(t)
	other, err := s.Open(testKey)
	if err != nil {
		t.Fatal(err)
	}
	defer other.Close()
	l, err := p.Lock(Holder{Purpose: PurposeDeploy})
	if err != nil {
		t.Fatal(err)
	}
	defer l.Release()
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		for i := range 100 {
			r := deployRequest()
			r.RequestID = domain.RequestID("req_" + string(rune('a'+i%26)) + string(rune('a'+i/26)) + "zzzz")
			if err := other.SaveApprovalRequest(r); err != nil {
				t.Error(err)
				return
			}
		}
	}()
	for i := range 100 {
		id := domain.DeploymentID("dep_" + string(rune('a'+i%26)) + string(rune('a'+i/26)) + "zzzz")
		if err := l.CreateDeployment(Deployment{ID: id, Operation: domain.OperationDeploy, State: domain.StateCheckingSource, StartedAt: t0}); err != nil {
			t.Fatal(err)
		}
		if err := l.Advance(id, domain.StateBuilding, t0); err != nil {
			t.Fatal(err)
		}
	}
	wg.Wait()
}

func TestSucceedPublishesVerifiedRelease(t *testing.T) {
	p, l := lockProject(t)
	id := domain.DeploymentID("dep_rollb1")
	newDeployment(t, l, id, domain.OperationRollback, t0)
	advance(t, l, id, t0, domain.StatePublishing, domain.StateVerifying)
	if err := l.SaveRelease(Release{Release: domain.Release{ReleaseID: "rel_unver1", PublishedAt: t0}}); err != nil {
		t.Fatal(err)
	}
	wantCode(t, l.Succeed(id, "rel_unver1", t0), domain.CodeInvalidInput)
	if stateOf(t, p, id) != domain.StateVerifying {
		t.Fatal("deployment moved with an unverified release")
	}
	saveRelease(t, l, "rel_aaaaaa", t0)
	if err := l.Succeed(id, "rel_aaaaaa", t0.Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	r, _ := p.Record()
	if stateOf(t, p, id) != domain.StateSucceeded || r.LiveReleaseID != "rel_aaaaaa" {
		t.Fatalf("state %s, live %s", stateOf(t, p, id), r.LiveReleaseID)
	}
}

func TestInterruptedDeletesExpiredPlan(t *testing.T) {
	p, l := lockProject(t)
	plannedDeployment(t, l, "dep_stale1")
	saved := SavedPlan{Plan: samplePlan(t), DeploymentID: "dep_stale1", Hash: "h", ExpiresAt: t0.Add(time.Minute)}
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
	if _, err := l.Interrupted(t0.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	if _, err := p.Plan(saved.Plan.PlanID); !domain.HasCode(err, domain.CodeNotFound) {
		t.Fatalf("plan kept: %v", err)
	}
	if _, err := os.Stat(file); !os.IsNotExist(err) {
		t.Fatalf("plan file kept: %v", err)
	}
}

func TestLockRefusesSymlinkWithoutCreatingTarget(t *testing.T) {
	dir := lockDir(t)
	target := filepath.Join(t.TempDir(), "elsewhere")
	if err := os.Symlink(target, filepath.Join(dir, "lock")); err != nil {
		t.Fatal(err)
	}
	_, err := lockFolder(dir, Holder{Purpose: PurposeDeploy})
	wantCode(t, err, domain.CodeStateInvalid)
	if _, err := os.Lstat(target); !os.IsNotExist(err) {
		t.Fatalf("link target was created: %v", err)
	}
}

func TestOpenIgnoresFinderFile(t *testing.T) {
	s, err := NewStore(stateRoot(t))
	if err != nil {
		t.Fatal(err)
	}
	dir := s.dir(testKey)
	if err := ensurePrivateDir(s.root, dir); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, ".DS_Store"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(filepath.Join(dir, ".DS_Store"), 0o644); err != nil {
		t.Fatal(err)
	}
	p, err := s.Open(testKey)
	if err != nil {
		t.Fatal(err)
	}
	p.Close()
	if p, err = s.Open(testKey); err != nil {
		t.Fatal(err)
	}
	p.Close()
}
