package sandbox

import (
	"archive/tar"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"getspin/internal/command"
	"getspin/internal/domain"
)

func gitIn(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-c", "user.name=t", "-c", "user.email=t@example.invalid", "-c", "commit.gpgsign=false", "-c", "protocol.file.allow=always"}, args...)...)
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

func repositoryWith(t *testing.T, dir string, files map[string]string) {
	t.Helper()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	gitIn(t, dir, "init", "-q")
	for name, body := range files {
		name = filepath.Join(dir, name)
		if err := errors.Join(os.MkdirAll(filepath.Dir(name), 0o755), os.WriteFile(name, []byte(body), 0o644)); err != nil {
			t.Fatal(err)
		}
	}
	gitIn(t, dir, "add", "-A")
	gitIn(t, dir, "commit", "-q", "-m", "x")
}

// packed checks out HEAD and returns what would be copied into the sandbox.
func packed(t *testing.T, repository string) (map[string]string, error) {
	t.Helper()
	s := New(command.Exec{}, DefaultLimits())
	c, err := s.checkOut(t.Context(), Request{Repository: repository, Inputs: domain.BuildInputs{CommitSHA: domain.CommitSHA(gitIn(t, repository, "rev-parse", "HEAD"))}})
	if err != nil {
		return nil, err
	}
	defer c.remove()
	reader, writer := io.Pipe()
	go func() { writer.CloseWithError(c.writeTar(writer)) }()
	files := map[string]string{}
	archive := tar.NewReader(reader)
	for {
		header, err := archive.Next()
		if errors.Is(err, io.EOF) {
			return files, nil
		}
		if err != nil {
			return files, err
		}
		body, err := io.ReadAll(archive)
		if err != nil {
			return files, err
		}
		if header.Typeflag != tar.TypeDir {
			files[header.Name] = string(body) + header.Linkname
		}
	}
}

func wantCode(t *testing.T, err error, code domain.ErrorCode) {
	t.Helper()
	if !domain.HasCode(err, code) {
		t.Errorf("got %v, want %s", err, code)
	}
}

func TestCheckoutHasExactlyTheCommittedFiles(t *testing.T) {
	dir := t.TempDir()
	repositoryWith(t, dir, map[string]string{"a/b": "one\ntwo\n", ".env.example": "x"})
	if err := os.Symlink("/etc/passwd", filepath.Join(dir, "link")); err != nil {
		t.Fatal(err)
	}
	gitIn(t, dir, "add", "-A")
	gitIn(t, dir, "commit", "-q", "-m", "link")
	if err := os.WriteFile(filepath.Join(dir, "untracked"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	files, err := packed(t, dir)
	if err != nil || len(files) != 3 || files["a/b"] != "one\ntwo\n" || files["link"] != "/etc/passwd" {
		t.Errorf("got %q, %v", files, err)
	}
}

func TestCheckoutRunsNoHooks(t *testing.T) {
	dir := t.TempDir()
	repositoryWith(t, dir, map[string]string{"a": "x"})
	ran := filepath.Join(t.TempDir(), "ran")
	if err := os.WriteFile(filepath.Join(dir, ".git", "hooks", "post-checkout"), []byte("#!/bin/sh\ntouch '"+ran+"'\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := packed(t, dir); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(ran); err == nil {
		t.Error("a hook ran")
	}
}

func TestSubmodules(t *testing.T) {
	parent := t.TempDir()
	lib, app := filepath.Join(parent, "lib"), filepath.Join(parent, "app")
	repositoryWith(t, lib, map[string]string{"lib.js": "library"})
	repositoryWith(t, app, map[string]string{"app.js": "app"})
	// The relative address can only be resolved through the real remote.
	gitIn(t, app, "remote", "add", "origin", "file://"+app)
	gitIn(t, app, "submodule", "--quiet", "add", "../lib", "vendor/lib")
	gitIn(t, app, "commit", "-q", "-m", "submodule")

	_, err := packed(t, app)
	wantCode(t, err, domain.CodeRemoteUnreachable) // Only https and ssh are allowed.

	t.Setenv("GIT_ALLOW_PROTOCOL", "file")
	files, err := packed(t, app)
	if err != nil || files["vendor/lib/lib.js"] != "library" {
		t.Fatalf("got %q, %v", files, err)
	}
	for name := range files {
		if filepath.Base(name) == ".git" {
			t.Errorf("%s would enter the sandbox", name)
		}
	}
}

const pointer = lfsPointer + "v1\noid sha256:4d7a214614ab2935c943f9e0ff69d22eadbb8f32b1258daaa5e2ca24d17e2393\nsize 5\n"

func TestLFS(t *testing.T) {
	dir := t.TempDir()
	repositoryWith(t, dir, map[string]string{"logo.png": pointer})
	_, err := packed(t, dir)
	wantCode(t, err, domain.CodeUnsupportedProject)

	if _, err := exec.LookPath("git-lfs"); err != nil {
		attributes := t.TempDir()
		repositoryWith(t, attributes, map[string]string{"assets/.gitattributes": "*.png filter=lfs -text\n"})
		_, err := packed(t, attributes)
		wantCode(t, err, domain.CodePrerequisiteMissing)
		t.Skip("fetching needs git-lfs")
	}
	source, clone := filepath.Join(t.TempDir(), "source"), filepath.Join(t.TempDir(), "clone")
	if err := os.MkdirAll(source, 0o755); err != nil {
		t.Fatal(err)
	}
	gitIn(t, source, "init", "-q")
	gitIn(t, source, "lfs", "install", "--local")
	for name, body := range map[string]string{".gitattributes": "*.png filter=lfs diff=lfs merge=lfs -text\n", "logo.png": "picture"} {
		if err := os.WriteFile(filepath.Join(source, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	gitIn(t, source, "add", "-A")
	gitIn(t, source, "commit", "-q", "-m", "x")
	// The developer's clone has only the pointer, so the file must come from the remote.
	gitIn(t, "", "clone", "-q", "file://"+source, clone)
	files, err := packed(t, clone)
	if err != nil || files["logo.png"] != "picture" {
		t.Errorf("got %q, %v", files, err)
	}
}

func TestStepErrorsSuggestAFix(t *testing.T) {
	for output, want := range map[string]string{
		"npm error code E401": "build.install_secrets", "ERR_PNPM_FETCH_403  GET https://x": "build.install_secrets", "syntax error": "shown in the log",
	} {
		err := stepError(step{stage: StageInstall}, 1, []string{output})
		var known *domain.Error
		if !errors.As(err, &known) || !strings.Contains(known.NextStep, want) {
			t.Errorf("%s: got %v", output, err)
		}
	}
}
