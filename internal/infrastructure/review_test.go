package infrastructure

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"getspin/internal/command"
	"getspin/internal/domain"
	"getspin/internal/engine"
)

func TestApplyDestroyHasNoSite(t *testing.T) {
	h := newHarness(t)
	plan, err := h.runner.Plan(context.Background(), liveTarget(), engine.PlanToDestroy)
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("FAKE_OUTPUT", "{}")
	site, err := h.runner.Apply(context.Background(), liveTarget(), plan)
	if err != nil || site.URL != "" {
		t.Errorf("Apply after destroy = %+v, %v; want an empty site and no error", site, err)
	}
}

func writeState(t *testing.T, h harness, outputs string) {
	t.Helper()
	state := `{"version":4,"outputs":` + outputs + `,"resources":[]}`
	if err := os.WriteFile(filepath.Join(h.tofu, "terraform.tfstate"), []byte(state), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestSiteReadsStateWithoutTofu(t *testing.T) {
	h := newHarness(t)
	writeState(t, h, `{"url":{"value":"https://d9.cloudfront.net","type":"string"},"bucket":{"value":"shop-123456789012","type":"string"}}`)
	site, err := h.runner.Site(context.Background(), liveTarget())
	if err != nil || site.URL != "https://d9.cloudfront.net" || site.Outputs["bucket"] != "shop-123456789012" {
		t.Errorf("Site = %+v, %v", site, err)
	}
	if calls := h.calls(t); calls != nil {
		t.Errorf("Site ran tofu: %q", calls)
	}
	if _, err := os.Stat(h.work()); !os.IsNotExist(err) {
		t.Errorf("Site touched the work folder: %v", err)
	}
}

func TestSiteAfterDestroyIsNotFound(t *testing.T) {
	h := newHarness(t)
	writeState(t, h, `{}`)
	_, err := h.runner.Site(context.Background(), liveTarget())
	if got := errorCode(t, err); got != domain.CodeNotFound {
		t.Errorf("code = %s, want NOT_FOUND", got)
	}
}

func TestRunnerIgnoresDevelopersTofuSettings(t *testing.T) {
	h := newHarness(t)
	t.Setenv("TF_CLI_ARGS", "-refresh=false")
	t.Setenv("TF_CLI_ARGS_plan", "-target=aws_s3_bucket.site")
	t.Setenv("TF_LOG", "debug")
	t.Setenv("TF_CLI_CONFIG_FILE", filepath.Join(t.TempDir(), "dev.tofurc"))
	t.Setenv("TF_DATA_DIR", "/tmp/elsewhere")
	if _, err := h.runner.Plan(context.Background(), liveTarget(), engine.PlanToApply); err != nil {
		t.Fatal(err)
	}
	env, err := os.ReadFile(h.log + ".env")
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(string(env), "\n")
	for _, want := range []string{"TF_CLI_ARGS=", "TF_CLI_ARGS_plan=", "TF_LOG=", "TF_DATA_DIR=", "TF_CLI_CONFIG_FILE=" + os.DevNull} {
		if !slices.Contains(lines, want) {
			t.Errorf("the child environment lacks %q", want)
		}
	}
	for _, line := range lines {
		if strings.Contains(line, "-target=") || strings.Contains(line, "dev.tofurc") || line == "TF_LOG=debug" {
			t.Errorf("the developer's setting reached tofu: %q", line)
		}
	}
}

type recording struct {
	command.Exec
	cmds *[]command.Cmd
}

func (r recording) Stream(ctx context.Context, c command.Cmd) error {
	*r.cmds = append(*r.cmds, c)
	return r.Exec.Stream(ctx, c)
}

func TestTofuGetsTimeToStopCleanly(t *testing.T) {
	h := newHarness(t)
	var cmds []command.Cmd
	h.runner.Exec = recording{cmds: &cmds}
	plan, err := h.runner.Plan(context.Background(), liveTarget(), engine.PlanToApply)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := h.runner.Apply(context.Background(), liveTarget(), plan); err != nil {
		t.Fatal(err)
	}
	for _, c := range cmds {
		if c.InterruptDelay < 10*time.Minute {
			t.Errorf("%v: interrupt delay %v, want at least 10 minutes", c.Args[3:], c.InterruptDelay)
		}
	}
}

func TestApplyTurnsOffTheBackup(t *testing.T) {
	h := newHarness(t)
	plan, err := h.runner.Plan(context.Background(), liveTarget(), engine.PlanToApply)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := h.runner.Apply(context.Background(), liveTarget(), plan); err != nil {
		t.Fatal(err)
	}
	calls := h.calls(t)
	apply := calls[len(calls)-2]
	if !strings.Contains(apply, "|apply -input=false -backup=- ") {
		t.Errorf("apply call = %q", apply)
	}
}
