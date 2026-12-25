// Package simulation is an in-memory engine. It stands in for the parts of getSpin that
// are not built yet, in tests and when GETSPIN_SIMULATE is set.
//
// It applies the real approval and lifecycle rules, so code that works against it is
// using the contracts correctly. It never touches Git, Docker or a cloud provider.
package simulation

import (
	"strings"
	"time"

	"getspin/internal/domain"
)

const (
	SamplePlanID          domain.PlanID    = "plan_sample0001"
	SampleReleaseID       domain.ReleaseID = "rel_sample0002"
	SamplePreviousRelease domain.ReleaseID = "rel_sample0001"
	SampleOldestRelease   domain.ReleaseID = "rel_sample0000"

	sampleRepository = "github.com/owner/my-frontend"
	sampleURL        = "https://d111111abcdef8.cloudfront.net"
	pullRequestID    = 42
)

var sampleDeploymentID domain.DeploymentID = "dep_sample0001"

// SampleTime is when the samples were created.
func SampleTime() time.Time { return time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC) }

func SampleCommit() domain.Commit   { return sampleCommit("a", "Add banner") }
func PreviousCommit() domain.Commit { return sampleCommit("b", "Fix header spacing") }
func NewerCommit() domain.Commit    { return sampleCommit("c", "Update footer") }

func sampleCommit(digit, subject string) domain.Commit {
	return domain.Commit{SHA: domain.CommitSHA(strings.Repeat(digit, 40)), Subject: subject}
}

// SampleReport describes a clean checkout of the deployment branch.
func SampleReport() domain.SourceReport {
	return domain.SourceReport{
		Repository: sampleRepository, Remote: "origin", DeploymentBranch: "main", RemoteHead: SampleCommit(),
		CurrentBranch: "main", Situation: domain.OnDeploymentBranch,
	}
}

// SampleBuild returns the inputs of the sample artifact in testdata/artifact.
func SampleBuild() domain.BuildInputs {
	return domain.BuildInputs{
		CommitSHA: SampleCommit().SHA, ProjectRoot: ".", Runtime: "node@22",
		Install: "pnpm install --frozen-lockfile", Command: "pnpm build", Output: "dist", Network: domain.NetworkInstallOnly,
		Env:                map[string]string{"VITE_API_URL": "https://api.example.com", "VITE_RELEASE_CHANNEL": "stable"},
		BuilderImageDigest: "sha256:" + strings.Repeat("0", 64),
	}
}

// SamplePlan is a first deployment, which creates infrastructure.
func SamplePlan() domain.DeploymentPlan {
	return domain.DeploymentPlan{
		SchemaVersion: 1, PlanID: SamplePlanID, CreatedAt: SampleTime(), Kind: domain.PlanInfrastructure,
		Project: "my-frontend", Environment: domain.EnvironmentProduction,
		Target: domain.PlanTarget{Provider: domain.ProviderAWS, AccountID: "123456789012", Region: "ap-south-1"},
		Source: domain.PlanSource{Repository: sampleRepository, Branch: "main", Commit: SampleCommit()},
		Artifact: domain.PlanArtifact{
			Checksum: domain.HashBytes([]byte("sample artifact")), BuildFingerprint: SampleBuild().Fingerprint(),
			FileCount: 4, TotalSize: 455, Network: domain.NetworkInstallOnly,
		},
		Resources: []domain.ResourceChange{
			{Address: "module.site.aws_s3_bucket.site", Type: "aws_s3_bucket", Action: domain.ChangeCreate},
			{Address: "module.site.aws_cloudfront_distribution.site", Type: "aws_cloudfront_distribution", Action: domain.ChangeCreate},
		},
		InfrastructurePlanHash: domain.HashBytes([]byte("sample OpenTofu plan")),
		RequiredPermissions:    []string{"s3:CreateBucket", "cloudfront:CreateDistribution"},
		Cost:                   domain.CostEstimate{UnavailableReason: "Sample plan"},
	}
}

// SampleReleasePlan only publishes a release: the common case after the first deployment.
func SampleReleasePlan() domain.DeploymentPlan {
	plan := SamplePlan()
	plan.Kind = domain.PlanReleaseOnly
	plan.BasedOnReleaseID = SamplePreviousRelease
	plan.Resources, plan.InfrastructurePlanHash = nil, ""
	plan.RequiredPermissions = nil
	plan.Source.LiveCommitSHA = PreviousCommit().SHA
	plan.Source.CommitsSinceLive = []domain.Commit{SampleCommit()}
	return plan
}
