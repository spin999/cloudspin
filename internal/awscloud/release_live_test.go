package awscloud_test

import (
	"context"
	"crypto/rand"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"getspin/internal/artifact"
	"getspin/internal/awscloud"
	"getspin/internal/command"
	"getspin/internal/domain"
	"getspin/internal/engine"
	"getspin/internal/infrastructure"
	"getspin/internal/providertest"
	"getspin/internal/publish"
	"getspin/internal/verify"
)

type failFor struct {
	verify.Checker
	release domain.ReleaseID
}

func (f failFor) Release(ctx context.Context, e verify.Expect) (verify.Result, error) {
	if e.Release == f.release {
		return verify.Result{}, domain.Errorf(domain.CodeVerificationFailed, "Release %s is made to fail.", e.Release)
	}
	return f.Checker.Release(ctx, e)
}

func hash() string { return "B4" + strings.ToLower(rand.Text()[:6]) }

type built struct {
	publish.Release
	files engine.ArtifactFiles
}

func build(t *testing.T, css, js string) built {
	t.Helper()
	dir := t.TempDir()
	files := map[string]string{
		"index.html":                   `<!doctype html><link rel="stylesheet" href="/assets/index-` + css + `.css"><script type="module" src="/assets/index-` + js + `.js"></script>`,
		"assets/index-" + css + ".css": "body{margin:0}",
		"assets/index-" + js + ".js":   "console.log('" + js + "')",
		"robots.txt":                   "User-agent: *\n",
	}
	for name, body := range files {
		path := filepath.Join(dir, name)
		os.MkdirAll(filepath.Dir(path), 0o700)
		if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	inputs := domain.BuildInputs{
		CommitSHA: domain.CommitSHA(strings.Repeat("c", 40)), ProjectRoot: ".", Runtime: "node@24", Output: "dist",
		Network: domain.NetworkInstallOnly, Env: map[string]string{"JS": js}, BuilderImageDigest: "sha256:" + strings.Repeat("0", 64),
	}
	result, err := artifact.Inspect(dir, artifact.Spec{ProjectName: "live", Framework: domain.FrameworkVite, Inputs: inputs, CreatedAt: time.Now()})
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range result.Manifest.Files {
		if strings.HasPrefix(f.Path, "assets/") && !f.Immutable {
			t.Fatalf("%s is not treated as hashed", f.Path)
		}
	}
	return built{publish.Release{ID: providertest.NewReleaseID(), Manifest: result.Manifest}, engine.ArtifactFiles{Dir: dir, Manifest: result.Manifest}}
}

func TestReleasesLive(t *testing.T) {
	if os.Getenv("GETSPIN_TEST_AWS") == "" {
		t.Skip("set GETSPIN_TEST_AWS=1 to create and destroy real AWS infrastructure")
	}
	ctx := context.Background()
	project := "getspin-b4-" + strings.ToLower(rand.Text()[:6])
	target := engine.CloudTarget{
		PlanTarget:  domain.PlanTarget{Provider: domain.ProviderAWS, AccountID: os.Getenv("GETSPIN_TEST_AWS_ACCOUNT"), Region: os.Getenv("GETSPIN_TEST_AWS_REGION")},
		Project:     project,
		Environment: domain.EnvironmentProduction,
		Routing:     domain.RoutingSPA,
		Framework:   domain.FrameworkVite,
	}
	tools, tofuDir := t.TempDir(), filepath.Join(t.TempDir(), "tofu")
	runner := infrastructure.Runner{
		Tofu:        infrastructure.PinnedTofu(tools),
		Module:      awscloud.Module{},
		Folder:      func(engine.CloudTarget) (string, error) { return tofuDir, nil },
		PluginCache: filepath.Join(tools, "providers"),
		Exec:        command.Exec{},
	}
	css := hash()
	a, b, c := build(t, css, hash()), build(t, css, hash()), build(t, hash(), hash())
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
	created = true
	site, err := runner.Apply(ctx, target, plan)
	if err != nil {
		t.Fatal(err)
	}
	if site.Outputs["region"] != target.Region {
		t.Fatalf("region output = %q", site.Outputs["region"])
	}

	releases, pointer, checker := awscloud.Releases{}, awscloud.Pointer{}, verify.Default()
	t.Run("release store contract", func(t *testing.T) { providertest.ReleaseStore(t, releases, site) })
	t.Run("an interrupted upload resumes", func(t *testing.T) {
		files := a.files
		cut, cancel := context.WithCancel(ctx)
		err := releases.Upload(cut, site, a.ID, files, func(uploaded, total int64) {
			if uploaded > 0 {
				cancel()
			}
		})
		if err == nil {
			t.Fatal("the cancelled upload succeeded")
		}
		if _, err := releases.Manifest(ctx, site, a.ID); !domain.HasCode(err, domain.CodeNotFound) {
			t.Fatalf("manifest after a cancelled upload: %v", err)
		}
		if err := releases.Upload(ctx, site, a.ID, files, nil); err != nil {
			t.Fatal(err)
		}
	})

	first, err := publish.Publish(ctx, pointer, checker, publish.Request{Site: site, Routing: target.Routing, New: a.Release})
	if err != nil {
		t.Fatalf("publish %s: %v", a.ID, err)
	}
	t.Logf("%s verified in %s over %d rounds", a.ID, first.Verification.Duration, first.Verification.Rounds)

	if err := releases.Upload(ctx, site, b.ID, b.files, nil); err != nil {
		t.Fatal(err)
	}
	second, err := publish.Publish(ctx, pointer, checker, publish.Request{Site: site, Routing: target.Routing, New: b.Release, Previous: &a.Release})
	if err != nil {
		t.Fatalf("publish %s: %v", b.ID, err)
	}
	t.Logf("%s verified in %s over %d rounds", b.ID, second.Verification.Duration, second.Verification.Rounds)

	if err := releases.Upload(ctx, site, c.ID, c.files, nil); err != nil {
		t.Fatal(err)
	}
	third, err := publish.Publish(ctx, pointer, failFor{checker, c.ID}, publish.Request{Site: site, Routing: target.Routing, New: c.Release, Previous: &b.Release})
	if !domain.HasCode(err, domain.CodeVerificationFailed) || !third.Restored || third.Live != b.ID {
		t.Fatalf("failed release: outcome %+v, err %v", third, err)
	}
	if _, err := checker.Release(ctx, verify.Expect{URL: site.URL, Release: b.ID, Manifest: b.Manifest, Routing: target.Routing}); err != nil {
		t.Errorf("after the restore the site does not serve %s: %v", b.ID, err)
	}
	if _, err := publish.Publish(ctx, pointer, checker, publish.Request{Site: site, Routing: target.Routing, New: c.Release, Previous: &a.Release}); !domain.HasCode(err, domain.CodeLiveReleaseChanged) {
		t.Errorf("publishing from a stale record: %v", err)
	}

	again, err := runner.Plan(ctx, target, engine.PlanToApply)
	if err != nil {
		t.Fatal(err)
	}
	if len(again.Changes) != 0 || len(again.Drift) != 0 {
		t.Errorf("switching releases changed the infrastructure plan: changes %v, drift %v", again.Changes, again.Drift)
	}
	t.Run("live pointer contract", func(t *testing.T) { providertest.LivePointer(t, pointer, site) })
}
