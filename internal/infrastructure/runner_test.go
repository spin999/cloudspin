package infrastructure

import (
	"context"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"testing/fstest"

	"getspin/internal/command"
	"getspin/internal/domain"
	"getspin/internal/engine"
)

const fakeTofuScript = `#!/bin/sh
echo "$PWD|$*" >> "$FAKE_LOG"
verb="$1"
shift
if [ "$verb" = "$FAKE_FAIL" ]; then
  i=1
  while [ $i -le 40 ]; do echo "error line $i" >&2; i=$((i+1)); done
  if [ -n "$FAKE_STDERR" ]; then echo "$FAKE_STDERR" >&2; fi
  exit "${FAKE_EXIT:-1}"
fi
case "$verb" in
init)
  for a in "$@"; do case "$a" in -backend-config=path=*) printf '%s' "${a#-backend-config=path=}" > .state-path;; esac; done
  env > "$FAKE_LOG.env"
  ;;
plan)
  for a in "$@"; do case "$a" in -out=*) echo "fake plan" > "${a#-out=}";; esac; done
  echo '{}' > "$(cat .state-path).backup"
  ;;
show) cat "$FAKE_SHOW" ;;
apply) echo '{"version":4,"outputs":{"url":{"value":"https://d123.cloudfront.net","type":"string"}}}' > "$(cat .state-path)" ;;
output) if [ -n "$FAKE_OUTPUT" ]; then printf '%s' "$FAKE_OUTPUT"; exit 0; fi; printf '%s' '{"url":{"value":"https://d123.cloudfront.net","type":"string"},"bucket":{"value":"shop-123456789012","type":"string"},"count":{"value":3,"type":"number"}}' ;;
esac
`

type fixedTofu string

func (f fixedTofu) Path(context.Context) (string, error) { return string(f), nil }

type fakeModule struct{}

func (fakeModule) Module(engine.CloudTarget) (engine.Module, error) {
	return engine.Module{
		Files: fstest.MapFS{
			"main.tf":             {Data: []byte("terraform {}\n")},
			"nested/function.js":  {Data: []byte("x")},
			".terraform.lock.hcl": {Data: []byte("lock")},
		},
		Version:   "1",
		Variables: map[string]string{"region": "us-east-1", "project": "shop", "account_id": "123456789012"},
	}, nil
}

type harness struct {
	runner Runner
	tofu   string
	log    string
}

func newHarness(t *testing.T) harness {
	t.Helper()
	dir := t.TempDir()
	script := filepath.Join(dir, "bin", "tofu")
	os.MkdirAll(filepath.Dir(script), 0o700)
	if err := os.WriteFile(script, []byte(fakeTofuScript), 0o700); err != nil {
		t.Fatal(err)
	}
	h := harness{tofu: filepath.Join(dir, "project", "tofu"), log: filepath.Join(dir, "tofu.log")}
	os.MkdirAll(h.tofu, 0o700)
	t.Setenv("FAKE_LOG", h.log)
	t.Setenv("FAKE_SHOW", filepath.Join(mustAbs(t, "testdata"), "create.json"))
	t.Setenv("FAKE_FAIL", "")
	t.Setenv("FAKE_STDERR", "")
	t.Setenv("FAKE_OUTPUT", "")
	h.runner = Runner{
		Tofu:        fixedTofu(script),
		Module:      fakeModule{},
		Folder:      func(engine.CloudTarget) (string, error) { return h.tofu, nil },
		PluginCache: filepath.Join(dir, "providers"),
		Exec:        command.Exec{},
	}
	return h
}

func mustAbs(t *testing.T, path string) string {
	abs, err := filepath.Abs(path)
	if err != nil {
		t.Fatal(err)
	}
	return abs
}

func (h harness) calls(t *testing.T) []string {
	t.Helper()
	data, err := os.ReadFile(h.log)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		t.Fatal(err)
	}
	return strings.Split(strings.TrimSpace(string(data)), "\n")
}

func (h harness) work() string { return filepath.Join(h.tofu, "work") }

func liveTarget() engine.CloudTarget {
	return engine.CloudTarget{
		PlanTarget: domain.PlanTarget{Provider: domain.ProviderAWS, AccountID: "123456789012", Region: "us-east-1"},
		Project:    "shop", Environment: domain.EnvironmentProduction, Routing: domain.RoutingSPA, Framework: domain.FrameworkVite,
	}
}

func TestPlanRunsInitThenPlan(t *testing.T) {
	h := newHarness(t)
	plan, err := h.runner.Plan(context.Background(), liveTarget(), engine.PlanToApply)
	if err != nil {
		t.Fatal(err)
	}
	calls := h.calls(t)
	if len(calls) != 3 {
		t.Fatalf("calls = %q", calls)
	}
	file := filepath.Join(h.tofu, "plans", string(plan.PlanID)+".tfplan")
	want := []string{
		h.work() + "|init -input=false -lockfile=readonly -backend-config=path=" + filepath.Join(h.tofu, "terraform.tfstate"),
		h.work() + "|plan -input=false -out=" + file + " -var account_id=123456789012 -var project=shop -var region=us-east-1",
		h.work() + "|show -json " + file,
	}
	for i := range want {
		if resolved(calls[i]) != resolved(want[i]) {
			t.Errorf("call %d = %q\nwant %q", i, calls[i], want[i])
		}
	}
	if !plan.PlanID.Valid() {
		t.Errorf("plan ID %q is not valid", plan.PlanID)
	}
	if plan.Hash != domain.HashBytes([]byte("fake plan\n")) {
		t.Errorf("hash = %s", plan.Hash)
	}
	if len(plan.Changes) != 5 || plan.Drift != nil {
		t.Errorf("changes = %v, drift = %v", plan.Changes, plan.Drift)
	}
}

func resolved(s string) string {
	return strings.ReplaceAll(s, "/private/var/", "/var/")
}

func TestPlanToDestroy(t *testing.T) {
	h := newHarness(t)
	if _, err := h.runner.Plan(context.Background(), liveTarget(), engine.PlanToDestroy); err != nil {
		t.Fatal(err)
	}
	if calls := h.calls(t); !strings.Contains(calls[1], "|plan ") || !strings.HasSuffix(calls[1], " -destroy") {
		t.Errorf("plan call = %q", calls[1])
	}
}

func TestPlanRefusesUnknownPurpose(t *testing.T) {
	h := newHarness(t)
	_, err := h.runner.Plan(context.Background(), liveTarget(), "import")
	if got := errorCode(t, err); got != domain.CodeInvalidInput {
		t.Errorf("code = %s, want INVALID_INPUT", got)
	}
	if calls := h.calls(t); calls != nil {
		t.Errorf("calls = %q", calls)
	}
}

func TestWorkFolderIsReplaced(t *testing.T) {
	h := newHarness(t)
	os.MkdirAll(h.work(), 0o700)
	os.WriteFile(filepath.Join(h.work(), "stale.tf"), []byte("old"), 0o600)
	if _, err := h.runner.Plan(context.Background(), liveTarget(), engine.PlanToApply); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(h.work(), "stale.tf")); !os.IsNotExist(err) {
		t.Errorf("stale.tf survived: %v", err)
	}
	for _, name := range []string{"main.tf", "nested/function.js", ".terraform.lock.hcl"} {
		info, err := os.Stat(filepath.Join(h.work(), name))
		if err != nil || info.Mode().Perm() != 0o600 {
			t.Errorf("%s: %v %v", name, info, err)
		}
	}
}

func TestApplyRunsTheSavedPlan(t *testing.T) {
	h := newHarness(t)
	plan, err := h.runner.Plan(context.Background(), liveTarget(), engine.PlanToApply)
	if err != nil {
		t.Fatal(err)
	}
	site, err := h.runner.Apply(context.Background(), liveTarget(), plan)
	if err != nil {
		t.Fatal(err)
	}
	calls := h.calls(t)
	file := filepath.Join(h.tofu, "plans", string(plan.PlanID)+".tfplan")
	if resolved(calls[len(calls)-2]) != resolved(h.work()+"|apply -input=false -backup=- "+file) || !strings.HasSuffix(calls[len(calls)-1], "|output -json") {
		t.Errorf("calls = %q", calls)
	}
	if site.URL != "https://d123.cloudfront.net" || site.Outputs["bucket"] != "shop-123456789012" {
		t.Errorf("site = %+v", site)
	}
	if _, ok := site.Outputs["count"]; ok {
		t.Error("a number output was kept")
	}
}

func TestApplyRefusesChangedPlan(t *testing.T) {
	h := newHarness(t)
	plan, err := h.runner.Plan(context.Background(), liveTarget(), engine.PlanToApply)
	if err != nil {
		t.Fatal(err)
	}
	os.WriteFile(filepath.Join(h.tofu, "plans", string(plan.PlanID)+".tfplan"), []byte("another plan"), 0o600)
	_, err = h.runner.Apply(context.Background(), liveTarget(), plan)
	if got := errorCode(t, err); got != domain.CodeApprovalMismatch {
		t.Errorf("code = %s, want APPROVAL_MISMATCH", got)
	}
	for _, c := range h.calls(t) {
		if strings.Contains(c, "|apply") {
			t.Errorf("apply ran: %q", c)
		}
	}
}

func TestApplyUnknownPlan(t *testing.T) {
	h := newHarness(t)
	_, err := h.runner.Apply(context.Background(), liveTarget(), engine.InfrastructurePlan{PlanID: "plan_unknown01", Hash: "x"})
	if got := errorCode(t, err); got != domain.CodeNotFound {
		t.Errorf("code = %s, want NOT_FOUND", got)
	}
	_, err = h.runner.Apply(context.Background(), liveTarget(), engine.InfrastructurePlan{PlanID: "../../etc/passwd", Hash: "x"})
	if got := errorCode(t, err); got != domain.CodeNotFound {
		t.Errorf("invalid ID: code = %s, want NOT_FOUND", got)
	}
}

func TestSiteBeforeCreation(t *testing.T) {
	h := newHarness(t)
	_, err := h.runner.Site(context.Background(), liveTarget())
	if got := errorCode(t, err); got != domain.CodeNotFound {
		t.Errorf("code = %s, want NOT_FOUND", got)
	}
	if calls := h.calls(t); calls != nil {
		t.Errorf("calls = %q", calls)
	}
}

func TestSiteAfterApply(t *testing.T) {
	h := newHarness(t)
	plan, _ := h.runner.Plan(context.Background(), liveTarget(), engine.PlanToApply)
	if _, err := h.runner.Apply(context.Background(), liveTarget(), plan); err != nil {
		t.Fatal(err)
	}
	site, err := h.runner.Site(context.Background(), liveTarget())
	if err != nil || site.URL != "https://d123.cloudfront.net" {
		t.Errorf("Site = %+v, %v", site, err)
	}
}

func TestRunnerFilesArePrivate(t *testing.T) {
	old := syscall.Umask(0o022)
	defer syscall.Umask(old)
	h := newHarness(t)
	plan, err := h.runner.Plan(context.Background(), liveTarget(), engine.PlanToApply)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := h.runner.Apply(context.Background(), liveTarget(), plan); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(h.tofu, "terraform.tfstate.backup")); err != nil {
		t.Fatalf("the fake did not write a backup: %v", err)
	}
	filepath.WalkDir(h.tofu, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			t.Fatal(err)
		}
		info, _ := d.Info()
		want := os.FileMode(0o600)
		if d.IsDir() {
			want = 0o700
		}
		if info.Mode().Perm() != want {
			t.Errorf("%s has mode %v, want %v", path, info.Mode().Perm(), want)
		}
		return nil
	})
}

func TestFailureIsProvisioningFailed(t *testing.T) {
	h := newHarness(t)
	plan, _ := h.runner.Plan(context.Background(), liveTarget(), engine.PlanToApply)
	t.Setenv("FAKE_FAIL", "apply")
	_, err := h.runner.Apply(context.Background(), liveTarget(), plan)
	if got := errorCode(t, err); got != domain.CodeProvisioningFailed {
		t.Fatalf("code = %s, want PROVISIONING_FAILED", got)
	}
	output := err.(*domain.Error).Details.(map[string]string)["output"]
	lines := strings.Split(output, "\n")
	if len(lines) != 30 || lines[0] != "error line 11" || lines[29] != "error line 40" {
		t.Errorf("output has %d lines: %q … %q", len(lines), lines[0], lines[len(lines)-1])
	}
}

func TestExistingResourceIsNotAdopted(t *testing.T) {
	h := newHarness(t)
	plan, _ := h.runner.Plan(context.Background(), liveTarget(), engine.PlanToApply)
	t.Setenv("FAKE_FAIL", "apply")
	t.Setenv("FAKE_STDERR", "Error: creating S3 Bucket (shop-123456789012): BucketAlreadyOwnedByYou")
	_, err := h.runner.Apply(context.Background(), liveTarget(), plan)
	if e, ok := err.(*domain.Error); !ok || !strings.Contains(e.Message, "does not take over resources") {
		t.Errorf("err = %v", err)
	}
}

func TestRunnerEnvironment(t *testing.T) {
	h := newHarness(t)
	if _, err := h.runner.Plan(context.Background(), liveTarget(), engine.PlanToApply); err != nil {
		t.Fatal(err)
	}
	env, err := os.ReadFile(h.log + ".env")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"TF_IN_AUTOMATION=1", "TF_INPUT=0", "CHECKPOINT_DISABLE=1", "TF_PLUGIN_CACHE_DIR=" + h.runner.PluginCache} {
		if !strings.Contains(string(env), want+"\n") {
			t.Errorf("environment lacks %s", want)
		}
	}
}

func TestCancelledRun(t *testing.T) {
	h := newHarness(t)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := h.runner.Plan(ctx, liveTarget(), engine.PlanToApply); err != context.Canceled {
		t.Errorf("err = %v, want context.Canceled", err)
	}
}
