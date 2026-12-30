package state

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"
)

func TestFindListsProjectsAndCreatesNothing(t *testing.T) {
	root := filepath.Join(t.TempDir(), "state")
	store, err := NewStore(root)
	if err != nil {
		t.Fatal(err)
	}
	if keys, err := store.Find(); err != nil || len(keys) != 0 {
		t.Fatalf("got %v, %v", keys, err)
	}
	if _, err := os.Stat(root); !os.IsNotExist(err) {
		t.Error("looking for projects created the state folder")
	}
	key := Key{AccountID: "123456789012", Project: "shop", Environment: "production"}
	p, err := store.Open(key)
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close()
	if err := os.MkdirAll(filepath.Join(root, "projects", "not-an-account", "x", "production"), 0o700); err != nil {
		t.Fatal(err)
	}
	keys, err := store.Find()
	if err != nil || len(keys) != 1 || keys[0] != key {
		t.Fatalf("got %v, %v", keys, err)
	}
	if _, err := os.Stat(store.RecordsFile(key)); err != nil {
		t.Error(err)
	}
}

func TestHolderIsTheLiveProcessWithTheLock(t *testing.T) {
	store, err := NewStore(filepath.Join(t.TempDir(), "state"))
	if err != nil {
		t.Fatal(err)
	}
	p, err := store.Open(Key{AccountID: "123456789012", Project: "shop", Environment: "production"})
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close()
	want := func(when string, held bool) {
		t.Helper()
		if _, got, err := p.Holder(); err != nil || got != held {
			t.Errorf("%s: held is %v, %v", when, got, err)
		}
	}
	want("before any lock", false)
	lock, err := p.Lock(Holder{PID: os.Getpid(), Purpose: PurposeDeploy, StartedAt: time.Now()})
	if err != nil {
		t.Fatal(err)
	}
	want("while locked", true)
	if err := lock.Release(); err != nil {
		t.Fatal(err)
	}
	want("after release", false)

	ended := exec.Command("true")
	if err := ended.Run(); err != nil {
		t.Fatal(err)
	}
	lock, err = p.Lock(Holder{PID: ended.Process.Pid, Purpose: PurposeDeploy, StartedAt: time.Now()})
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Release()
	want("after a crash", false)
}
