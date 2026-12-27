package state

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"

	"getspin/internal/domain"
)

func wantCode(t *testing.T, err error, code domain.ErrorCode) *domain.Error {
	t.Helper()
	var e *domain.Error
	if !errors.As(err, &e) || e.Code != code {
		t.Fatalf("got %v, want code %s", err, code)
	}
	return e
}

func withUmask(t *testing.T, mask int) {
	t.Helper()
	old := syscall.Umask(mask)
	t.Cleanup(func() { syscall.Umask(old) })
}

func stateRoot(t *testing.T) string {
	t.Helper()
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return filepath.Join(dir, "getspin")
}

func TestKeyValidate(t *testing.T) {
	if err := (Key{"123456789012", "blog", "production"}).Validate(); err != nil {
		t.Fatal(err)
	}
	e := wantCode(t, Key{"12345", "Blog!", "staging"}.Validate(), domain.CodeInvalidInput)
	for _, field := range []string{"accountId", "project", "environment"} {
		if !strings.Contains(e.Message, field) {
			t.Errorf("message %q does not name %s", e.Message, field)
		}
	}
}

func TestKeyFor(t *testing.T) {
	var cfg domain.Config
	cfg.Target.AccountID = "123456789012"
	cfg.Project.Name = "blog"
	if got := KeyFor(cfg); got != (Key{"123456789012", "blog", domain.EnvironmentProduction}) {
		t.Fatalf("got %+v", got)
	}
}

func TestNewStoreRefusesRepository(t *testing.T) {
	dir := t.TempDir()
	if err := os.Mkdir(filepath.Join(dir, ".git"), 0o700); err != nil {
		t.Fatal(err)
	}
	_, err := NewStore(filepath.Join(dir, "state"))
	wantCode(t, err, domain.CodeStateInvalid)
	_, err = NewStore("relative/path")
	wantCode(t, err, domain.CodeInvalidInput)
}

func TestStoreDir(t *testing.T) {
	root := stateRoot(t)
	s, err := NewStore(root)
	if err != nil {
		t.Fatal(err)
	}
	want := filepath.Join(root, "projects", "123456789012", "blog", "production")
	if got := s.dir(Key{"123456789012", "blog", "production"}); got != want {
		t.Fatalf("got %s, want %s", got, want)
	}
}

func TestEnsurePrivateDirCreatesOwnerOnly(t *testing.T) {
	withUmask(t, 0o022)
	root := stateRoot(t)
	path := filepath.Join(root, "projects", "1", "b", "production")
	if err := ensurePrivateDir(root, path); err != nil {
		t.Fatal(err)
	}
	for p := path; p != filepath.Dir(root); p = filepath.Dir(p) {
		info, err := os.Stat(p)
		if err != nil {
			t.Fatal(err)
		}
		if info.Mode().Perm() != 0o700 {
			t.Errorf("%s has mode %v", p, info.Mode().Perm())
		}
	}
}

func TestCheckPrivateRefusesWideMode(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "wide")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	e := wantCode(t, checkPrivate(dir), domain.CodeStateInvalid)
	if !strings.Contains(e.NextStep, "chmod 700 ") || !strings.Contains(e.NextStep, dir) {
		t.Fatalf("next step %q", e.NextStep)
	}
}

func TestCheckPrivateRefusesSymlink(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "target")
	link := filepath.Join(dir, "link")
	if err := os.Mkdir(target, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}
	wantCode(t, checkPrivate(link), domain.CodeStateInvalid)
}
