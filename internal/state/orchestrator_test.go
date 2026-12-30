package state

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"getspin/internal/domain"
)

func TestBranchCheckRoundTrip(t *testing.T) {
	p, l := lockProject(t)
	newDeployment(t, l, "dep_abc123", domain.OperationDeploy, t0)
	d, err := p.Deployment("dep_abc123")
	if err != nil || d.BranchCheck != nil {
		t.Fatalf("got %+v, %v", d.BranchCheck, err)
	}
	check := &domain.BranchCheck{BuiltCommit: domain.CommitSHA(strings.Repeat("a", 40)), Head: domain.CommitSHA(strings.Repeat("b", 40)),
		NewCommits: []domain.Commit{{SHA: domain.CommitSHA(strings.Repeat("b", 40)), Subject: "Fix"}}}
	d.BranchCheck = check
	if err := l.UpdateDeployment(d); err != nil {
		t.Fatal(err)
	}
	got, err := p.Deployment("dep_abc123")
	if err != nil || got.BranchCheck == nil || got.BranchCheck.Head != check.Head || len(got.BranchCheck.NewCommits) != 1 {
		t.Errorf("got %+v, %v", got.BranchCheck, err)
	}
	got.BranchCheck = nil
	if err := l.UpdateDeployment(got); err != nil {
		t.Fatal(err)
	}
	if again, _ := p.Deployment("dep_abc123"); again.BranchCheck != nil {
		t.Errorf("not cleared: %+v", again.BranchCheck)
	}
}

func TestSetLiveAcceptsUnverifiedRelease(t *testing.T) {
	p, l := lockProject(t)
	newDeployment(t, l, "dep_abc123", domain.OperationDeploy, t0)
	if err := l.SaveRelease(Release{Release: domain.Release{ReleaseID: "rel_abc123", DeploymentID: "dep_abc123", PublishedAt: t0}}); err != nil {
		t.Fatal(err)
	}
	if err := l.SetLive("rel_missing"); !domain.HasCode(err, domain.CodeNotFound) {
		t.Errorf("unknown release: %v", err)
	}
	if err := l.SetLive("rel_abc123"); err != nil {
		t.Fatal(err)
	}
	if r, _ := p.Record(); r.LiveReleaseID != "rel_abc123" {
		t.Errorf("live = %s", r.LiveReleaseID)
	}
	_ = time.Second
}

func TestUseApprovalOnce(t *testing.T) {
	p, l := lockProject(t)
	a := recordApproval(t, p)
	got, err := l.UseApproval(a.ApprovalID, t0.Add(time.Minute))
	if err != nil || got.UsedAt.IsZero() {
		t.Fatalf("got %+v, %v", got, err)
	}
	if _, err := l.UseApproval(a.ApprovalID, t0.Add(2*time.Minute)); !domain.HasCode(err, domain.CodeApprovalUsed) {
		t.Errorf("second use: %v", err)
	}
}

func TestArchiveMovesProjectAside(t *testing.T) {
	s, err := NewStore(stateRoot(t))
	if err != nil {
		t.Fatal(err)
	}
	p, err := s.Open(testKey)
	if err != nil {
		t.Fatal(err)
	}
	p.Close()
	moved, err := s.Archive(testKey, t0)
	if err != nil {
		t.Fatal(err)
	}
	if want := filepath.Join(s.root, "archive", testKey.AccountID, testKey.Project, "production-20261227T100000Z"); moved != want {
		t.Errorf("moved to %s", moved)
	}
	if _, err := os.Stat(filepath.Join(moved, "records.db")); err != nil {
		t.Error(err)
	}
	if keys, _ := s.Find(); len(keys) != 0 {
		t.Errorf("still found %v", keys)
	}
	if _, err := s.Archive(testKey, t0); !domain.HasCode(err, domain.CodeNotFound) {
		t.Errorf("second archive: %v", err)
	}
}

func TestOpenIgnoresOpenTofuWorkFolder(t *testing.T) {
	p, s := openProject(t)
	work := filepath.Join(p.TofuDir(), "work", ".terraform", "providers")
	if err := os.MkdirAll(work, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(t.TempDir(), filepath.Join(work, "aws")); err != nil {
		t.Fatal(err)
	}
	p.Close()
	again, err := s.Open(testKey)
	if err != nil {
		t.Fatal(err)
	}
	again.Close()
	if err := os.Symlink(t.TempDir(), filepath.Join(p.TofuDir(), "elsewhere")); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Open(testKey); !domain.HasCode(err, domain.CodeStateInvalid) {
		t.Errorf("a link outside the work folder: %v", err)
	}
}

func TestSaveReleaseAgainRecordsVerification(t *testing.T) {
	p, l := lockProject(t)
	newDeployment(t, l, "dep_abc123", domain.OperationDeploy, t0)
	r := Release{Release: domain.Release{ReleaseID: "rel_abc123", DeploymentID: "dep_abc123", PublishedAt: t0}}
	if err := l.SaveRelease(r); err != nil {
		t.Fatal(err)
	}
	r.VerifiedAt = t0.Add(time.Minute)
	if err := l.SaveRelease(r); err != nil {
		t.Fatalf("saving again: %v", err)
	}
	rels, _ := p.Releases()
	if len(rels) != 1 || rels[0].VerifiedAt.IsZero() {
		t.Errorf("releases = %+v", rels)
	}
	r.DeploymentID = "dep_other1"
	if err := l.SaveRelease(r); err == nil {
		t.Error("another deployment took over the release")
	}
}
