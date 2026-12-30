package infrastructure

import (
	"context"
	"crypto/rand"
	"encoding/json/v2"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"getspin/internal/awscloud"
	"getspin/internal/command"
	"getspin/internal/domain"
	"getspin/internal/engine"
)

func TestInfrastructureLive(t *testing.T) {
	if os.Getenv("GETSPIN_TEST_AWS") == "" {
		t.Skip("set GETSPIN_TEST_AWS=1 to create and destroy real AWS infrastructure")
	}
	ctx := context.Background()
	project := "getspin-b3-" + strings.ToLower(rand.Text()[:6])
	target := engine.CloudTarget{
		PlanTarget:  domain.PlanTarget{Provider: domain.ProviderAWS, AccountID: os.Getenv("GETSPIN_TEST_AWS_ACCOUNT"), Region: os.Getenv("GETSPIN_TEST_AWS_REGION")},
		Project:     project,
		Environment: domain.EnvironmentProduction,
		Routing:     domain.RoutingSPA,
		Framework:   domain.FrameworkVite,
	}
	tools, tofuDir := t.TempDir(), filepath.Join(t.TempDir(), "tofu")
	runner := Runner{
		Tofu:        PinnedTofu(tools),
		Module:      awscloud.Module{},
		Folder:      func(engine.CloudTarget) (string, error) { return tofuDir, nil },
		PluginCache: filepath.Join(tools, "providers"),
		Exec:        command.Exec{},
	}
	t.Logf("project %s", project)
	created := false
	t.Cleanup(func() {
		if !created {
			return
		}
		plan, err := runner.Plan(ctx, target, engine.PlanToDestroy)
		if err == nil {
			_, err = runner.Apply(ctx, target, plan)
		}
		if err != nil {
			t.Errorf("CLEANUP FAILED, remove %s by hand: %v", project, err)
		}
	})

	plan, err := runner.Plan(ctx, target, engine.PlanToApply)
	if err != nil {
		t.Fatal(err)
	}
	if len(plan.Changes) < 5 || len(plan.Drift) != 0 {
		t.Fatalf("first plan: changes %v, drift %v", plan.Changes, plan.Drift)
	}
	for _, c := range plan.Changes {
		if c.Action != domain.ChangeCreate {
			t.Errorf("first plan has %s %s", c.Action, c.Address)
		}
	}
	created = true
	site, err := runner.Apply(ctx, target, plan)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(site.URL, "https://") || !strings.HasSuffix(site.URL, ".cloudfront.net") {
		t.Errorf("url = %s", site.URL)
	}
	for _, name := range []string{"bucket", "distribution_id", "kvs_arn", "function_name"} {
		if site.Outputs[name] == "" {
			t.Errorf("output %s is missing", name)
		}
	}

	again, err := runner.Plan(ctx, target, engine.PlanToApply)
	if err != nil {
		t.Fatal(err)
	}
	logDrift(t, runner, tofuDir, again.PlanID)
	if len(again.Changes) != 0 || len(again.Drift) != 0 {
		t.Errorf("a repeat plan is not empty: changes %v, drift %v", again.Changes, again.Drift)
	}
	if read, err := runner.Site(ctx, target); err != nil || read.URL != site.URL {
		t.Errorf("Site = %+v, %v", read, err)
	}
	if _, err := os.Lstat(filepath.Join(tofuDir, "terraform.tfstate.backup")); !os.IsNotExist(err) {
		t.Errorf("OpenTofu wrote a backup file: %v", err)
	}

	destroy, err := runner.Plan(ctx, target, engine.PlanToDestroy)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := runner.Apply(ctx, target, destroy); err != nil {
		t.Fatal(err)
	}
	created = false
	if _, err := runner.Site(ctx, target); !domain.HasCode(err, domain.CodeNotFound) {
		t.Errorf("Site after destroy = %v, want NOT_FOUND", err)
	}
	after, err := runner.Plan(ctx, target, engine.PlanToApply)
	if err != nil {
		t.Fatal(err)
	}
	if len(after.Changes) != len(plan.Changes) {
		t.Errorf("after destroy the plan has %d changes, want %d", len(after.Changes), len(plan.Changes))
	}
	filepath.WalkDir(tofuDir, func(path string, d fs.DirEntry, err error) error {
		if err != nil || strings.Contains(path, string(filepath.Separator)+".terraform") {
			return nil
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

func logDrift(t *testing.T, runner Runner, tofuDir string, id domain.PlanID) {
	binary, err := runner.Tofu.Path(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(binary, "show", "-json", filepath.Join(tofuDir, "plans", string(id)+".tfplan"))
	cmd.Dir, cmd.Env = filepath.Join(tofuDir, "work"), append(os.Environ(), sealedEnvironment...)
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("tofu show: %v", err)
	}
	var plan planJSON
	if err := json.Unmarshal(out, &plan); err != nil {
		t.Fatal(err)
	}
	relevant := relevantDrift(plan)
	for _, d := range plan.ResourceDrift {
		t.Logf("raw drift %s: changed %v, relevant %v", d.Address, changedAttributes(d), slices.ContainsFunc(relevant, func(r resourceChange) bool { return r.Address == d.Address }))
	}
	t.Logf("relevant attributes: %v", plan.RelevantAttributes)
}
