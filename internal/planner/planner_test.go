package planner

import (
	"slices"
	"strings"
	"testing"
	"time"

	"getspin/internal/domain"
	"getspin/internal/engine"
)

func sha(c string) domain.CommitSHA { return domain.CommitSHA(strings.Repeat(c, 40)) }

func facts() Facts {
	cfg := domain.DefaultConfig()
	cfg.Project.Name = "shop"
	cfg.Target = domain.TargetConfig{Provider: domain.ProviderAWS, AccountID: "123456789012", Region: "ap-south-1", Service: domain.ServiceS3CloudFront, Routing: domain.RoutingSPA}
	files := []domain.ArtifactFile{{Path: "index.html", Size: 1200, SHA256: strings.Repeat("a", 64), ContentType: "text/html"}}
	return Facts{
		PlanID: "plan_abcdef12", Now: time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC), Config: cfg,
		Repository: "github.com/acme/shop", Commit: domain.Commit{SHA: sha("a"), Subject: "Add banner"},
		Artifact: domain.ArtifactManifest{Files: files, TotalSize: 1200, Checksum: strings.Repeat("b", 64), BuildFingerprint: strings.Repeat("c", 64)},
		Network:  domain.NetworkInstallOnly,
		Infrastructure: engine.InfrastructurePlan{PlanID: "plan_abcdef12", Hash: strings.Repeat("d", 64), Changes: []domain.ResourceChange{
			{Address: "aws_s3_bucket.site", Type: "aws_s3_bucket", Action: domain.ChangeCreate},
		}},
		Required: []string{"s3:CreateBucket"},
	}
}

func mustPlan(t *testing.T, f Facts) domain.DeploymentPlan {
	t.Helper()
	p, err := Plan(f)
	if err != nil {
		t.Fatal(err)
	}
	if issues := p.Validate(); len(issues) > 0 {
		t.Fatalf("plan does not validate: %s", issues)
	}
	return p
}

func TestFirstDeploymentIsInfrastructure(t *testing.T) {
	p := mustPlan(t, facts())
	if p.Kind != domain.PlanInfrastructure || len(p.Resources) != 1 || p.InfrastructurePlanHash != strings.Repeat("d", 64) || p.BasedOnReleaseID != "" {
		t.Errorf("plan = %+v", p)
	}
	if p.Project != "shop" || p.Target.Region != "ap-south-1" || p.Source.Branch != "main" || p.Artifact.FileCount != 1 || p.Artifact.TotalSize != 1200 {
		t.Errorf("plan = %+v", p)
	}
}

func TestReleaseOnlyHasNoHash(t *testing.T) {
	f := facts()
	f.Infrastructure.Changes = nil
	f.LiveRelease, f.LiveCommit = "rel_previous1", sha("b")
	f.CommitsSinceLive = []domain.Commit{f.Commit}
	p := mustPlan(t, f)
	if p.Kind != domain.PlanReleaseOnly || p.InfrastructurePlanHash != "" || len(p.Resources) != 0 || p.BasedOnReleaseID != "rel_previous1" || !p.Routine() {
		t.Errorf("plan = %+v", p)
	}
	if p.Source.LiveCommitSHA != sha("b") || len(p.Source.CommitsSinceLive) != 1 {
		t.Errorf("source = %+v", p.Source)
	}
}

func TestRolledBackCommitIsNotRoutine(t *testing.T) {
	f := facts()
	f.Infrastructure.Changes = nil
	f.RolledBack = true
	if p := mustPlan(t, f); p.Routine() || !p.Source.RedeploysRolledBackCommit {
		t.Errorf("plan = %+v", p)
	}
}

func TestDriftBecomesWarning(t *testing.T) {
	f := facts()
	f.Infrastructure.Drift = []domain.ResourceChange{{Address: "aws_s3_bucket.site", Type: "aws_s3_bucket", Action: domain.ChangeUpdate}}
	p := mustPlan(t, f)
	if !slices.ContainsFunc(p.Warnings, func(w string) bool {
		return strings.Contains(w, "aws_s3_bucket.site") && strings.Contains(w, "outside getSpin")
	}) {
		t.Errorf("warnings = %v", p.Warnings)
	}
}

func TestExcludedChangesAndMissingPermissions(t *testing.T) {
	f := facts()
	f.Excluded = []string{"src/App.tsx"}
	f.Missing = []string{"s3:CreateBucket"}
	p := mustPlan(t, f)
	if !slices.Equal(p.Source.ExcludedChanges, f.Excluded) || !slices.Equal(p.MissingPermissions, f.Missing) {
		t.Errorf("plan = %+v", p)
	}
}

func TestCostHasAssumptions(t *testing.T) {
	c := Cost(50 << 20)
	if !c.Available || c.Currency != "USD" || c.MonthlyAmount <= 0 || len(c.Assumptions) < 3 {
		t.Errorf("cost = %+v", c)
	}
	if bigger := Cost(50 << 30); bigger.MonthlyAmount <= c.MonthlyAmount {
		t.Errorf("a bigger site costs %v, smaller %v", bigger.MonthlyAmount, c.MonthlyAmount)
	}
}

func TestHashChangesWithCommitAndArtifact(t *testing.T) {
	base := mustPlan(t, facts()).Hash()
	f := facts()
	f.Commit.SHA = sha("e")
	if mustPlan(t, f).Hash() == base {
		t.Error("another commit has the same hash")
	}
	f = facts()
	f.Artifact.Checksum = strings.Repeat("f", 64)
	if mustPlan(t, f).Hash() == base {
		t.Error("another artifact has the same hash")
	}
}

func TestPlanRefusesInvalidFacts(t *testing.T) {
	f := facts()
	f.PlanID = "nope"
	if _, err := Plan(f); err == nil {
		t.Error("an invalid plan ID was accepted")
	}
}
