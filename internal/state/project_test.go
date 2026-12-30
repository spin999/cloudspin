package state

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"getspin/internal/domain"
)

var testKey = Key{"123456789012", "blog", domain.EnvironmentProduction}

func openProject(t *testing.T) (*Project, Store) {
	t.Helper()
	s, err := NewStore(stateRoot(t))
	if err != nil {
		t.Fatal(err)
	}
	p, err := s.Open(testKey)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { p.Close() })
	return p, s
}

func TestOpenCreatesProject(t *testing.T) {
	withUmask(t, 0o022)
	p, s := openProject(t)
	if _, err := p.db.Exec(`UPDATE project SET region = 'ap-south-1'`); err != nil {
		t.Fatal(err)
	}
	dir := s.dir(testKey)
	for name, mode := range map[string]os.FileMode{
		"records.db": 0o600, "records.db-wal": 0o600, "tofu": 0o700, "artifacts": 0o700, ".": 0o700,
	} {
		info, err := os.Stat(filepath.Join(dir, name))
		if err != nil {
			t.Fatal(err)
		}
		if info.Mode().Perm() != mode {
			t.Errorf("%s has mode %v, want %v", name, info.Mode().Perm(), mode)
		}
	}
	var version int
	if err := p.db.QueryRow(`SELECT version FROM schema`).Scan(&version); err != nil || version != schemaVersion {
		t.Fatalf("version %d, %v", version, err)
	}
	if p.TofuDir() != filepath.Join(dir, "tofu") || p.ArtifactsDir() != filepath.Join(dir, "artifacts") || p.Key() != testKey {
		t.Fatal("wrong project paths or key")
	}
}

func TestOpenTwiceKeepsData(t *testing.T) {
	p, s := openProject(t)
	if _, err := p.db.Exec(`UPDATE project SET region = 'ap-south-1'`); err != nil {
		t.Fatal(err)
	}
	p.Close()
	again, err := s.Open(testKey)
	if err != nil {
		t.Fatal(err)
	}
	defer again.Close()
	var region string
	var rows int
	if err := again.db.QueryRow(`SELECT region, (SELECT count(*) FROM schema) FROM project`).Scan(&region, &rows); err != nil {
		t.Fatal(err)
	}
	if region != "ap-south-1" || rows != 1 {
		t.Fatalf("region %q, schema rows %d", region, rows)
	}
}

func TestOpenMissingRecords(t *testing.T) {
	s, err := NewStore(stateRoot(t))
	if err != nil {
		t.Fatal(err)
	}
	dir := s.dir(testKey)
	if err := ensurePrivateDir(s.root, filepath.Join(dir, "tofu")); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "tofu", "terraform.tfstate"), []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	_, err = s.Open(testKey)
	wantCode(t, err, domain.CodeStateInvalid)
	if _, err := os.Stat(filepath.Join(dir, "records.db")); !os.IsNotExist(err) {
		t.Fatalf("records.db was created: %v", err)
	}
}

func TestOpenNewerSchema(t *testing.T) {
	p, s := openProject(t)
	if _, err := p.db.Exec(`UPDATE schema SET version = 99`); err != nil {
		t.Fatal(err)
	}
	p.Close()
	_, err := s.Open(testKey)
	e := wantCode(t, err, domain.CodeStateInvalid)
	if !strings.Contains(e.NextStep, "Upgrade getSpin") {
		t.Fatalf("next step %q", e.NextStep)
	}
}

func TestOpenRefusesWideFile(t *testing.T) {
	p, s := openProject(t)
	p.Close()
	if err := os.Chmod(filepath.Join(s.dir(testKey), "records.db"), 0o644); err != nil {
		t.Fatal(err)
	}
	_, err := s.Open(testKey)
	wantCode(t, err, domain.CodeStateInvalid)
}

func TestOpenInvalidKey(t *testing.T) {
	s, err := NewStore(stateRoot(t))
	if err != nil {
		t.Fatal(err)
	}
	_, err = s.Open(Key{"1", "../x", "production"})
	wantCode(t, err, domain.CodeInvalidInput)
}

func TestProjectLock(t *testing.T) {
	p, _ := openProject(t)
	h := Holder{PID: os.Getpid(), Purpose: PurposeDeploy}
	l, err := p.Lock(h)
	if err != nil {
		t.Fatal(err)
	}
	defer l.Release()
	_, err = p.Lock(h)
	wantCode(t, err, domain.CodeLocked)
}

func TestOpenWhileABuildReplacesFiles(t *testing.T) {
	p, store := openProject(t)
	stop, stopped := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(stopped)
		for {
			select {
			case <-stop:
				return
			default:
			}
			staging, err := os.MkdirTemp(p.ArtifactsDir(), ".new-*")
			if err != nil {
				t.Error(err)
				return
			}
			for _, name := range []string{"a", "b", "c"} {
				_ = os.WriteFile(filepath.Join(staging, name), nil, 0o600)
			}
			_ = os.RemoveAll(staging)
		}
	}()
	for range 300 {
		again, err := store.Open(p.Key())
		if err != nil {
			t.Error(err)
			break
		}
		again.Close()
	}
	close(stop)
	<-stopped
}
