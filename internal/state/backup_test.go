package state

import (
	"os"
	"path/filepath"
	"testing"

	"getspin/internal/domain"
)

func TestSnapshotThenRestore(t *testing.T) {
	p, l := lockProject(t)
	newDeployment(t, l, "dep_abc123", domain.OperationDeploy, t0)
	snapshot := filepath.Join(t.TempDir(), "records.db")
	if err := p.Snapshot(snapshot); err != nil {
		t.Fatal(err)
	}
	records, err := os.ReadFile(snapshot)
	if err != nil {
		t.Fatal(err)
	}
	other, err := NewStore(stateRoot(t))
	if err != nil {
		t.Fatal(err)
	}
	if err := other.Restore(testKey, records, []byte(`{"version":4}`)); err != nil {
		t.Fatal(err)
	}
	restored, err := other.Open(testKey)
	if err != nil {
		t.Fatal(err)
	}
	defer restored.Close()
	if _, err := restored.Deployment("dep_abc123"); err != nil {
		t.Errorf("deployment missing: %v", err)
	}
	if data, err := os.ReadFile(filepath.Join(restored.TofuDir(), "terraform.tfstate")); err != nil || string(data) != `{"version":4}` {
		t.Errorf("tfstate = %q, %v", data, err)
	}
	info, _ := os.Stat(other.RecordsFile(testKey))
	if info.Mode().Perm() != 0o600 {
		t.Errorf("mode %v", info.Mode().Perm())
	}
}

func TestRestoreRefusesExistingHistory(t *testing.T) {
	p, store := openProject(t)
	l, err := p.Lock(Holder{PID: os.Getpid(), Purpose: PurposeDeploy})
	if err != nil {
		t.Fatal(err)
	}
	newDeployment(t, l, "dep_abc123", domain.OperationDeploy, t0)
	snapshot := filepath.Join(t.TempDir(), "records.db")
	if err := p.Snapshot(snapshot); err != nil {
		t.Fatal(err)
	}
	records, _ := os.ReadFile(snapshot)
	l.Release()
	p.Close()
	if err := store.Restore(testKey, records, nil); !domain.HasCode(err, domain.CodeStateInvalid) {
		t.Errorf("err = %v", err)
	}
}

func TestRestoreReplacesEmptyRecords(t *testing.T) {
	s, err := NewStore(stateRoot(t))
	if err != nil {
		t.Fatal(err)
	}
	empty, err := s.Open(testKey)
	if err != nil {
		t.Fatal(err)
	}
	empty.Close()
	source, l := lockProject(t)
	newDeployment(t, l, "dep_abc123", domain.OperationDeploy, t0)
	snapshot := filepath.Join(t.TempDir(), "records.db")
	if err := source.Snapshot(snapshot); err != nil {
		t.Fatal(err)
	}
	records, _ := os.ReadFile(snapshot)
	if err := s.Restore(testKey, records, nil); err != nil {
		t.Fatal(err)
	}
}

func TestRestoreRefusesGarbage(t *testing.T) {
	s, err := NewStore(stateRoot(t))
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Restore(testKey, []byte("not sqlite"), nil); err == nil {
		t.Error("restored garbage")
	}
	if keys, _ := s.Find(); len(keys) != 0 {
		t.Errorf("left records behind: %v", keys)
	}
}
