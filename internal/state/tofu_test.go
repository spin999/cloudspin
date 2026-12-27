package state

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func writeTofuState(t *testing.T, p *Project, body string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(p.TofuDir(), "terraform.tfstate"), []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
}

func history(t *testing.T, p *Project) []string {
	t.Helper()
	entries, err := os.ReadDir(filepath.Join(p.TofuDir(), "history"))
	if err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	var names []string
	for _, e := range entries {
		names = append(names, e.Name())
	}
	return names
}

func TestSnapshotTofuState(t *testing.T) {
	p, l := lockProject(t)
	writeTofuState(t, p, "v1")
	if err := l.SnapshotTofuState("dep_abc123", t0); err != nil {
		t.Fatal(err)
	}
	names := history(t, p)
	if len(names) != 1 || names[0] != "20261227T100000.000000000Z-dep_abc123.tfstate" {
		t.Fatalf("history %v", names)
	}
	file := filepath.Join(p.TofuDir(), "history", names[0])
	body, _ := os.ReadFile(file)
	info, _ := os.Stat(file)
	dir, _ := os.Stat(filepath.Dir(file))
	if string(body) != "v1" || info.Mode().Perm() != 0o600 || dir.Mode().Perm() != 0o700 {
		t.Fatalf("body %q, mode %v, folder %v", body, info.Mode().Perm(), dir.Mode().Perm())
	}
}

func TestSnapshotKeepsTwenty(t *testing.T) {
	p, l := lockProject(t)
	writeTofuState(t, p, "v")
	for i := range 25 {
		if err := l.SnapshotTofuState("dep_abc123", t0.Add(time.Duration(i)*time.Second)); err != nil {
			t.Fatal(err)
		}
	}
	names := history(t, p)
	if len(names) != keptStateCopies || names[0] != "20261227T100005.000000000Z-dep_abc123.tfstate" {
		t.Fatalf("history %v", names)
	}
}

func TestSnapshotWithoutState(t *testing.T) {
	p, l := lockProject(t)
	if err := l.SnapshotTofuState("dep_abc123", t0); err != nil {
		t.Fatal(err)
	}
	if names := history(t, p); len(names) != 0 {
		t.Fatalf("history %v", names)
	}
}
