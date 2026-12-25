package config_test

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"getspin/internal/config"
	"getspin/internal/domain"
)

const samples = "../../testdata/config"

func files(t *testing.T, dir string) map[string][]byte {
	t.Helper()
	paths, err := filepath.Glob(filepath.Join(samples, dir, "*.yaml"))
	if err != nil || len(paths) == 0 {
		t.Fatalf("no samples in %s (%v)", dir, err)
	}
	found := map[string][]byte{}
	for _, path := range paths {
		if found[filepath.Base(path)], err = os.ReadFile(path); err != nil {
			t.Fatal(err)
		}
	}
	return found
}

func issues(t *testing.T, err error) domain.Issues {
	t.Helper()
	var e *domain.Error
	if !errors.As(err, &e) || e.Code != domain.CodeConfigInvalid {
		t.Fatalf("got %v, want CONFIG_INVALID", err)
	}
	return e.Details.(map[string]any)["issues"].(domain.Issues)
}

func TestValidConfigurations(t *testing.T) {
	for name, text := range files(t, "valid") {
		if _, err := config.Parse(text); err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
	cfg, err := config.Parse(files(t, "valid")["static-minimal.yaml"])
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Source != domain.DefaultConfig().Source || cfg.Build.Network != domain.NetworkInstallOnly || cfg.Releases.Retain != 10 || cfg.Project.Root != "." {
		t.Errorf("defaults are missing: %+v", cfg)
	}
}

// The part of each file name before the first "-" is the field that must be reported.
func TestInvalidConfigurationsNameTheField(t *testing.T) {
	for name, text := range files(t, "invalid") {
		_, err := config.Parse(text)
		field, _, _ := strings.Cut(name, "-")
		if got := issues(t, err); len(got) != 1 || got[0].Path != field {
			t.Errorf("%s: got %v", name, got)
		}
	}
}

func TestBrokenFiles(t *testing.T) {
	valid := string(files(t, "valid")["static-minimal.yaml"])
	for _, text := range []string{"", "a: [", "- 1", "a: *missing", "version: 1\nversion: 1", valid + "version: 1\n", "a: &a [*a]", valid + "source: [x]\n", valid + "releases: null\n"} {
		_, err := config.Parse([]byte(text))
		if len(issues(t, err)) == 0 {
			t.Errorf("%q: no issues", text)
		}
	}
	_, err := config.Load(filepath.Join(t.TempDir(), "none.yaml"))
	if !domain.HasCode(err, domain.CodeConfigMissing) {
		t.Errorf("got %v", err)
	}
	if _, err := config.Load(t.TempDir()); !domain.HasCode(err, domain.CodeConfigInvalid) {
		t.Errorf("a directory was read: %v", err)
	}
}

func TestEveryProblemIsReportedOnce(t *testing.T) {
	_, err := config.Parse([]byte("version: 2\nproject: { name: Bad Name, framework: 5 }\nbuild: { runtime: node, output: /x }\ntarget: nope\n"))
	want := []string{"project.framework", "target", "version", "project.name", "build.runtime", "build.output"}
	var got []string
	for _, i := range issues(t, err) {
		got = append(got, i.Path)
	}
	if strings.Join(got, " ") != strings.Join(want, " ") {
		t.Errorf("got  %v\nwant %v", got, want)
	}
}

func spec() domain.ProjectSpec {
	return domain.ProjectSpec{
		Name: "shop", Root: ".", Framework: domain.FrameworkVite, Runtime: "node@24", ApplicationType: domain.ApplicationStatic, Routing: domain.RoutingSPA,
		Build: domain.BuildCommands{Install: "npm ci", Command: "npm run build", Output: "dist"},
	}
}

func TestGeneratedConfigurationReadsBackUnchanged(t *testing.T) {
	values := map[string]string{"VITE_A": "yes", "VITE_B": "", "VITE_C": "0123", "VITE_D": "a: b # c\n'\"", "VITE_E": "null", "VITE_F": "\nversion: 2"}
	env := map[string]domain.BuildVariable{"VITE_Z": {FromEnv: "B"}}
	for name, value := range values {
		env[name] = domain.BuildVariable{Value: &value}
	}
	text, err := config.Generate(spec(), config.Answers{AccountID: "012345678901", Region: "ap-south-1", Env: env})
	if err != nil {
		t.Fatal(err)
	}
	cfg, err := config.Parse(text)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Target.AccountID != "012345678901" {
		t.Errorf("account ID became %q", cfg.Target.AccountID)
	}
	for name, want := range values {
		if got := cfg.Build.Env[name].Value; got == nil || *got != want {
			t.Errorf("%s changed from %q in:\n%s", name, want, text)
		}
	}
	if cfg.Build.Env["VITE_Z"].FromEnv != "B" {
		t.Error("from_env was lost")
	}
}

func TestGenerateRefusesBadAnswersAndProjects(t *testing.T) {
	if _, err := config.Generate(spec(), config.Answers{AccountID: "1", Region: "ap-south-1"}); !domain.HasCode(err, domain.CodeConfigInvalid) {
		t.Errorf("got %v", err)
	}
	server := spec()
	server.ApplicationType = domain.ApplicationServer
	if _, err := config.Generate(server, config.Answers{}); !domain.HasCode(err, domain.CodeUnsupportedProject) {
		t.Errorf("got %v", err)
	}
}

func TestLooksSecret(t *testing.T) {
	for name, value := range map[string]string{
		"VITE_STRIPE_SECRET": "", "VITE_URL": "https://user:pass@host", "VITE_A": "AKIAABCDEFGHIJKLMNOP", "VITE_B": "sk_live_x",
	} {
		if !config.LooksSecret(name, value) {
			t.Errorf("%s was not flagged", name)
		}
	}
	if config.LooksSecret("VITE_API_URL", "https://api.example.com") {
		t.Error("a plain URL was flagged")
	}
}
