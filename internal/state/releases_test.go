package state

import (
	"testing"
	"time"

	"getspin/internal/domain"
)

func saveRelease(t *testing.T, l *Lock, id domain.ReleaseID, at time.Time) {
	t.Helper()
	r := Release{Release: domain.Release{ReleaseID: id, DeploymentID: "dep_abc123", Branch: "main", PublishedAt: at},
		BuildFingerprint: "f", ArtifactChecksum: "c", VerifiedAt: at.Add(time.Minute)}
	if err := l.SaveRelease(r); err != nil {
		t.Fatal(err)
	}
}

func TestReleasesLiveFlag(t *testing.T) {
	p, l := lockProject(t)
	saveRelease(t, l, "rel_aaaaaa", t0)
	saveRelease(t, l, "rel_bbbbbb", t0.Add(time.Hour))
	if err := l.Succeed(liveDeployment(t, l), "rel_bbbbbb", t0); err != nil {
		t.Fatal(err)
	}
	list, err := p.Releases()
	if err != nil || len(list) != 2 {
		t.Fatalf("got %+v, %v", list, err)
	}
	if list[0].ReleaseID != "rel_bbbbbb" || !list[0].Live || list[1].Live || !list[1].Retained || !list[0].VerifiedAt.Equal(t0.Add(61*time.Minute)) {
		t.Fatalf("got %+v", list)
	}
	if r, _ := p.Record(); r.LiveReleaseID != "rel_bbbbbb" {
		t.Fatalf("record %+v", r)
	}
}

func TestSaveReleaseInvalid(t *testing.T) {
	_, l := lockProject(t)
	wantCode(t, l.SaveRelease(Release{Release: domain.Release{ReleaseID: "bad"}}), domain.CodeInvalidInput)
}

func TestSetLiveUnknownRelease(t *testing.T) {
	_, l := lockProject(t)
	wantCode(t, l.Succeed(liveDeployment(t, l), "rel_missing01", t0), domain.CodeNotFound)
}

func TestMarkRemovedRefusesLive(t *testing.T) {
	p, l := lockProject(t)
	saveRelease(t, l, "rel_aaaaaa", t0)
	saveRelease(t, l, "rel_bbbbbb", t0.Add(time.Hour))
	if err := l.Succeed(liveDeployment(t, l), "rel_bbbbbb", t0); err != nil {
		t.Fatal(err)
	}
	wantCode(t, l.MarkRemoved("rel_bbbbbb"), domain.CodeInvalidInput)
	if err := l.MarkRemoved("rel_aaaaaa"); err != nil {
		t.Fatal(err)
	}
	if err := l.MarkRolledBack("rel_aaaaaa"); err != nil {
		t.Fatal(err)
	}
	list, _ := p.Releases()
	if list[1].Retained || !list[1].RolledBack {
		t.Fatalf("got %+v", list[1])
	}
	wantCode(t, l.MarkRemoved("rel_missing01"), domain.CodeNotFound)
}

func liveDeployment(t *testing.T, l *Lock) domain.DeploymentID {
	t.Helper()
	id := domain.DeploymentID("dep_live01")
	newDeployment(t, l, id, domain.OperationRollback, t0)
	advance(t, l, id, t0, domain.StatePublishing, domain.StateVerifying)
	return id
}
