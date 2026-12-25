package build_test

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"getspin/internal/artifact"
	"getspin/internal/build"
	"getspin/internal/command"
	"getspin/internal/domain"
	"getspin/internal/sandbox"
)

// fakeSandbox writes files instead of running a build.
type fakeSandbox struct {
	files    map[string]string
	builds   int
	requests []sandbox.Request
}

func (f *fakeSandbox) Prepare(_ context.Context, in domain.BuildInputs, _ func(sandbox.Stage, string)) (domain.BuildInputs, error) {
	in.BuilderImageDigest = "sha256:" + strings.Repeat("b", 64)
	return in, nil
}

func (f *fakeSandbox) Build(_ context.Context, req sandbox.Request) error {
	f.builds++
	f.requests = append(f.requests, req)
	for name, body := range f.files {
		if err := os.WriteFile(filepath.Join(req.OutputDir, name), []byte(body), 0o600); err != nil {
			return err
		}
	}
	return nil
}

func projectConfig() domain.Config {
	cfg := domain.DefaultConfig()
	cfg.Project.Name, cfg.Project.Framework = "app", domain.FrameworkVite
	cfg.Build.Runtime, cfg.Build.Output = "node@24", "dist"
	cfg.Build.Env = map[string]domain.BuildVariable{"VITE_A": {Value: new("fixed")}, "VITE_B": {FromEnv: "HOST_B"}}
	cfg.Build.InstallSecrets = []string{"NPM_TOKEN"}
	return cfg
}

func builder(box build.Sandbox, env map[string]string) build.Builder {
	return build.Builder{Sandbox: box, Now: time.Now, LookupEnv: func(name string) (string, bool) { v, ok := env[name]; return v, ok }}
}

func TestBuildStoresAndReuses(t *testing.T) {
	box := &fakeSandbox{files: map[string]string{"index.html": "x", "a.js.map": "{}"}}
	env := map[string]string{"HOST_B": "", "NPM_TOKEN": "hunter2222"}
	req := build.Request{Repository: "/repo", Commit: domain.CommitSHA(strings.Repeat("a", 40)), Config: projectConfig(), Store: artifact.NewStore(t.TempDir())}
	first, err := builder(box, env).Build(t.Context(), req)
	if err != nil || first.Reused || len(first.Omitted) != 1 {
		t.Fatalf("got %+v, %v", first, err)
	}
	sent := box.requests[0]
	if sent.InstallSecrets["NPM_TOKEN"] != "hunter2222" || sent.Inputs.Env["VITE_A"] != "fixed" || len(sent.Inputs.Env) != 2 || sent.Remote != "origin" {
		t.Errorf("sent %+v", sent)
	}
	env["NPM_TOKEN"] = "another token" // It cannot change what is built.
	if again, err := builder(box, env).Build(t.Context(), req); err != nil || !again.Reused || box.builds != 1 {
		t.Errorf("not reused: %v, %d builds", err, box.builds)
	}
	env["HOST_B"] = "changed"
	if other, err := builder(box, env).Build(t.Context(), req); err != nil || other.Reused || box.builds != 2 {
		t.Errorf("a changed variable was ignored: %v, %d builds", err, box.builds)
	}
	if err := os.WriteFile(filepath.Join(first.Dir, "index.html"), []byte("y"), 0o600); err != nil {
		t.Fatal(err)
	}
	env["HOST_B"] = ""
	if fixed, err := builder(box, env).Build(t.Context(), req); err != nil || fixed.Reused {
		t.Errorf("a damaged artifact was reused: %v", err)
	}
}

func TestMissingVariablesStopBeforeBuilding(t *testing.T) {
	box := &fakeSandbox{}
	_, err := builder(box, map[string]string{"NPM_TOKEN": ""}).Build(t.Context(), build.Request{Config: projectConfig()})
	if !domain.HasCode(err, domain.CodeBuildVariableMissing) || !strings.Contains(err.Error(), "HOST_B, NPM_TOKEN") || box.builds > 0 {
		t.Errorf("got %v", err)
	}
}

func TestSecretInOutputIsNotStored(t *testing.T) {
	box := &fakeSandbox{files: map[string]string{"index.html": "token hunter2222"}}
	dir := t.TempDir()
	_, err := builder(box, map[string]string{"HOST_B": "", "NPM_TOKEN": "hunter2222"}).Build(t.Context(), build.Request{
		Commit: domain.CommitSHA(strings.Repeat("a", 40)), Config: projectConfig(), Store: artifact.NewStore(dir),
	})
	if entries, _ := os.ReadDir(dir); !domain.HasCode(err, domain.CodeSecretDetected) || len(entries) > 0 {
		t.Errorf("got %v, stored %v", err, entries)
	}
}

// A real build, from a commit to a stored artifact that can be published.
func TestViteProjectBecomesAnArtifact(t *testing.T) {
	if os.Getenv("GETSPIN_TEST_SANDBOX") == "" {
		t.Skip("needs a container runtime: run make check-sandbox")
	}
	repository := t.TempDir()
	for name, body := range map[string]string{
		"package.json":   `{"name":"app","private":true,"type":"module","scripts":{"build":"vite build"},"dependencies":{"react":"^19","react-dom":"^19"},"devDependencies":{"vite":"^7","@vitejs/plugin-react":"^5"}}`,
		"vite.config.js": `import react from "@vitejs/plugin-react"; export default {plugins:[react()],build:{sourcemap:true}}`,
		"index.html":     `<div id="root"></div><script type="module" src="/main.jsx"></script>`,
		"main.jsx":       `import {createRoot} from "react-dom/client"; createRoot(document.getElementById("root")).render(<h1>{import.meta.env.VITE_A}</h1>)`,
	} {
		if err := os.WriteFile(filepath.Join(repository, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	var commit string
	for _, args := range [][]string{{"init", "-q"}, {"add", "-A"}, {"-c", "user.name=t", "-c", "user.email=t@example.invalid", "-c", "commit.gpgsign=false", "commit", "-q", "-m", "x"}, {"rev-parse", "HEAD"}} {
		cmd := exec.Command("git", args...)
		cmd.Dir = repository
		out, err := cmd.Output()
		if err != nil {
			t.Fatal(errors.Join(err, errors.New(args[0])))
		}
		commit = strings.TrimSpace(string(out))
	}
	t.Cleanup(func() {
		out, _ := exec.Command("docker", "volume", "ls", "-q", "--filter", "label=getspin.cache", "--filter", "name="+sandbox.CacheVolumeName(repository)).Output()
		if name := strings.TrimSpace(string(out)); name != "" {
			_ = exec.Command("docker", "volume", "rm", name).Run()
		}
	})
	cfg := projectConfig()
	cfg.Build.Install, cfg.Build.Command, cfg.Build.InstallSecrets = "npm install", "npm run build", nil
	cfg.Build.Env = map[string]domain.BuildVariable{"VITE_A": {Value: new("hello")}}
	limits := sandbox.DefaultLimits()
	limits.MemoryBytes = 1 << 30
	req := build.Request{Repository: repository, Commit: domain.CommitSHA(commit), Config: cfg, Store: artifact.NewStore(t.TempDir())}
	result, err := builder(sandbox.New(command.Exec{}, limits), nil).Build(t.Context(), req)
	if err != nil {
		t.Fatal(err)
	}
	files := result.Manifest.Files
	if len(files) != 2 || !files[0].Immutable || files[0].ContentType != "text/javascript; charset=utf-8" || files[1].Path != "index.html" || files[1].Immutable {
		t.Errorf("files are %+v", files)
	}
	if len(result.Omitted) != 1 || !strings.HasSuffix(result.Omitted[0], ".js.map") {
		t.Errorf("omitted %v", result.Omitted)
	}
	if _, err := artifact.Open(filepath.Dir(result.Dir)); err != nil {
		t.Error(err)
	}
	started := time.Now()
	if again, err := builder(sandbox.New(command.Exec{}, limits), nil).Build(t.Context(), req); err != nil || !again.Reused {
		t.Errorf("the same build was not reused: %v", err)
	}
	t.Logf("%s, %d bytes; reused in %s", files[0].Path, result.Manifest.TotalSize, time.Since(started).Round(time.Millisecond))
}
