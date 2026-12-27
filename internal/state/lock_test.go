package state

import (
	"bufio"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"getspin/internal/domain"
)

const helperEnv = "GETSPIN_STATE_HELPER"

func lockDir(t *testing.T) string {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "p")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	return dir
}

func startHelper(t *testing.T, dir string) *exec.Cmd {
	t.Helper()
	cmd := exec.Command(os.Args[0], "-test.run=^TestHelperLock$")
	cmd.Env = append(os.Environ(), helperEnv+"="+dir)
	stdin, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		stdin.Close()
		cmd.Process.Kill()
		cmd.Wait()
	})
	scanner := bufio.NewScanner(stdout)
	for scanner.Scan() {
		if scanner.Text() == "locked" {
			return cmd
		}
	}
	t.Fatal("helper did not take the lock")
	return nil
}

func TestHelperLock(t *testing.T) {
	dir := os.Getenv(helperEnv)
	if dir == "" {
		t.Skip("only runs as a helper process")
	}
	if _, err := lockFolder(dir, Holder{PID: os.Getpid(), Purpose: PurposeDeploy, StartedAt: time.Now()}); err != nil {
		t.Fatal(err)
	}
	os.Stdout.WriteString("locked\n")
	buf := make([]byte, 1)
	os.Stdin.Read(buf)
}

func TestLockOtherProcess(t *testing.T) {
	dir := lockDir(t)
	cmd := startHelper(t, dir)
	_, err := lockFolder(dir, Holder{PID: os.Getpid(), Purpose: PurposeDeploy})
	e := wantCode(t, err, domain.CodeLocked)
	if holder, ok := e.Details.(Holder); !ok || holder.PID != cmd.Process.Pid || holder.Purpose != PurposeDeploy {
		t.Fatalf("details %#v", e.Details)
	}
	cmd.Process.Kill()
	cmd.Wait()
	f, err := lockFolder(dir, Holder{PID: os.Getpid(), Purpose: PurposeDeploy})
	if err != nil {
		t.Fatal(err)
	}
	f.Close()
}

func TestLockSameProcess(t *testing.T) {
	dir := lockDir(t)
	h := Holder{PID: os.Getpid(), Purpose: PurposePlan}
	f, err := lockFolder(dir, h)
	if err != nil {
		t.Fatal(err)
	}
	_, err = lockFolder(dir, h)
	wantCode(t, err, domain.CodeLocked)
	if err := (&Lock{file: f}).Release(); err != nil {
		t.Fatal(err)
	}
	f, err = lockFolder(dir, h)
	if err != nil {
		t.Fatal(err)
	}
	f.Close()
}

func TestLockUnreadableHolder(t *testing.T) {
	dir := lockDir(t)
	startHelper(t, dir)
	if err := os.WriteFile(filepath.Join(dir, "lock"), []byte("{not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	_, err := lockFolder(dir, Holder{PID: os.Getpid(), Purpose: PurposeDeploy})
	e := wantCode(t, err, domain.CodeLocked)
	if e.Details != (Holder{}) {
		t.Fatalf("details %#v", e.Details)
	}
}

func TestLockUnknownPurpose(t *testing.T) {
	dir := lockDir(t)
	_, err := lockFolder(dir, Holder{Purpose: "party"})
	wantCode(t, err, domain.CodeInvalidInput)
	f, err := lockFolder(dir, Holder{Purpose: PurposeUnlock})
	if err != nil {
		t.Fatal(err)
	}
	f.Close()
}

func TestLockRefusesWideFile(t *testing.T) {
	dir := lockDir(t)
	if err := os.WriteFile(filepath.Join(dir, "lock"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(filepath.Join(dir, "lock"), 0o644); err != nil {
		t.Fatal(err)
	}
	_, err := lockFolder(dir, Holder{Purpose: PurposeDeploy})
	wantCode(t, err, domain.CodeStateInvalid)
}

func TestReleaseTwice(t *testing.T) {
	f, err := lockFolder(lockDir(t), Holder{Purpose: PurposeDeploy})
	if err != nil {
		t.Fatal(err)
	}
	l := &Lock{file: f}
	if err := l.Release(); err != nil {
		t.Fatal(err)
	}
	wantCode(t, l.Release(), domain.CodeInvalidInput)
}

func TestWritePrivateFileReplacesAtomically(t *testing.T) {
	dir := lockDir(t)
	for _, body := range []string{"one", "two"} {
		if err := writePrivateFile(dir, "a", []byte(body)); err != nil {
			t.Fatal(err)
		}
	}
	got, err := os.ReadFile(filepath.Join(dir, "a"))
	if err != nil || string(got) != "two" {
		t.Fatalf("got %q, %v", got, err)
	}
	info, _ := os.Stat(filepath.Join(dir, "a"))
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("mode %v", info.Mode().Perm())
	}
	if _, err := os.Stat(filepath.Join(dir, ".a.tmp")); !os.IsNotExist(err) {
		t.Fatalf("temp file left: %v", err)
	}
}

func TestWritePrivateFileLeavesOldOnFailure(t *testing.T) {
	dir := lockDir(t)
	if err := writePrivateFile(dir, "a", []byte("one")); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(dir, 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Chmod(dir, 0o700) })
	if err := writePrivateFile(dir, "a", []byte("two")); err == nil {
		t.Fatal("write into a read-only folder succeeded")
	}
	got, _ := os.ReadFile(filepath.Join(dir, "a"))
	if string(got) != "one" {
		t.Fatalf("got %q", got)
	}
}
