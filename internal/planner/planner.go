package planner

import (
	"fmt"
	"math"
	"time"

	"getspin/internal/domain"
	"getspin/internal/engine"
)

const (
	storagePerGB       = 0.023
	transferPerGB      = 0.085
	requestsPerMillion = 1.00
	functionPerMillion = 0.10
	storePerMillion    = 0.03
	monthlyTransferGB  = 10
	monthlyRequests    = 1
	keptReleases       = 10
	gigabyte           = 1 << 30
)

type Facts struct {
	PlanID           domain.PlanID
	Now              time.Time
	Config           domain.Config
	Repository       string
	Commit           domain.Commit
	LiveRelease      domain.ReleaseID
	LiveCommit       domain.CommitSHA
	CommitsSinceLive []domain.Commit
	Excluded         []string
	RolledBack       bool
	Artifact         domain.ArtifactManifest
	Network          domain.NetworkMode
	Infrastructure   engine.InfrastructurePlan
	Required         []string
	Missing          []string
	Warnings         []string
}

func Plan(f Facts) (domain.DeploymentPlan, error) {
	p := domain.DeploymentPlan{
		SchemaVersion: 1, PlanID: f.PlanID, CreatedAt: f.Now.UTC(), Kind: domain.PlanReleaseOnly,
		Project: f.Config.Project.Name, Environment: domain.EnvironmentProduction,
		Target: domain.PlanTarget{Provider: f.Config.Target.Provider, AccountID: f.Config.Target.AccountID, Region: f.Config.Target.Region},
		Source: domain.PlanSource{
			Repository: f.Repository, Branch: f.Config.Source.Branch, Commit: f.Commit, LiveCommitSHA: f.LiveCommit,
			CommitsSinceLive: nonNil(f.CommitsSinceLive), ExcludedChanges: nonNil(f.Excluded), RedeploysRolledBackCommit: f.RolledBack,
		},
		Artifact: domain.PlanArtifact{
			Checksum: f.Artifact.Checksum, BuildFingerprint: f.Artifact.BuildFingerprint,
			FileCount: len(f.Artifact.Files), TotalSize: f.Artifact.TotalSize, Network: f.Network,
		},
		BasedOnReleaseID:    f.LiveRelease,
		Resources:           nonNil(f.Infrastructure.Changes),
		RequiredPermissions: nonNil(f.Required),
		MissingPermissions:  nonNil(f.Missing),
		Warnings:            nonNil(f.Warnings),
		Cost:                Cost(f.Artifact.TotalSize),
	}
	if len(p.Resources) > 0 {
		p.Kind, p.InfrastructurePlanHash = domain.PlanInfrastructure, f.Infrastructure.Hash
	}
	for _, d := range f.Infrastructure.Drift {
		p.Warnings = append(p.Warnings, fmt.Sprintf("Changed outside getSpin: %s (%s). Applying this plan sets it back.", d.Address, d.Action))
	}
	if f.RolledBack {
		p.Warnings = append(p.Warnings, "Commit "+f.Commit.SHA.Short()+" was rolled back before. Deploying it again needs your explicit approval.")
	}
	return p, p.Validate().Err(domain.CodeInternal, "The plan")
}

func Cost(artifactBytes int64) domain.CostEstimate {
	storedGB := float64(artifactBytes) * keptReleases / gigabyte
	amount := storedGB*storagePerGB + monthlyTransferGB*transferPerGB +
		monthlyRequests*(requestsPerMillion+functionPerMillion+storePerMillion)
	return domain.CostEstimate{
		Available: true, Currency: "USD", MonthlyAmount: math.Round(amount*100) / 100,
		Assumptions: []string{
			fmt.Sprintf("%d GB served and %d million requests a month", monthlyTransferGB, monthlyRequests),
			fmt.Sprintf("Up to %d releases of this size kept in S3 Standard", keptReleases),
			"AWS list prices for North America and Europe, before tax",
			"The AWS free tier, when the account has it, lowers this",
		},
	}
}

func nonNil[T any](s []T) []T {
	if s == nil {
		return []T{}
	}
	return s
}
