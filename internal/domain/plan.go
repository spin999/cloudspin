package domain

import (
	"slices"
	"time"
)

type PlanKind string

const (
	PlanInfrastructure PlanKind = "infrastructure"
	PlanReleaseOnly    PlanKind = "release_only"
)

// EnvironmentProduction is the only environment in the MVP.
const EnvironmentProduction = "production"

type ChangeAction string

const (
	ChangeCreate  ChangeAction = "create"
	ChangeUpdate  ChangeAction = "update"
	ChangeReplace ChangeAction = "replace"
	ChangeDelete  ChangeAction = "delete"
)

type ResourceChange struct {
	Address string       `json:"address"`
	Type    string       `json:"type"`
	Action  ChangeAction `json:"action"`
}

// Destructive reports whether the change removes the existing resource.
func (r ResourceChange) Destructive() bool { return oneOf(r.Action, ChangeReplace, ChangeDelete) }

type PlanTarget struct {
	Provider  Provider `json:"provider"`
	AccountID string   `json:"accountId"`
	Region    string   `json:"region"`
}

func (t PlanTarget) Validate() Issues {
	var is Issues
	is.Check(t.Provider == ProviderAWS, "provider", "must be aws")
	is.Check(ValidAccountID(t.AccountID), "accountId", "must be a 12-digit account ID")
	is.Check(ValidRegion(t.Region), "region", "must be an AWS region")
	return is
}

type PlanSource struct {
	Repository string `json:"repository"`
	Branch     string `json:"branch"`
	Commit     Commit `json:"commit"`
	// LiveCommitSHA is empty for a first deployment.
	LiveCommitSHA    CommitSHA `json:"liveCommitSha,omitzero"`
	CommitsSinceLive []Commit  `json:"commitsSinceLive"`
	// ExcludedChanges is local work the developer chose not to include.
	ExcludedChanges           []string `json:"excludedChanges"`
	RedeploysRolledBackCommit bool     `json:"redeploysRolledBackCommit"`
}

type PlanArtifact struct {
	Checksum         string      `json:"checksum"`
	BuildFingerprint string      `json:"buildFingerprint"`
	FileCount        int         `json:"fileCount"`
	TotalSize        int64       `json:"totalSize"`
	Network          NetworkMode `json:"network"`
}

// CostEstimate has either an amount with its assumptions, or the reason there is none.
type CostEstimate struct {
	Available         bool     `json:"available"`
	Currency          string   `json:"currency,omitzero"`
	MonthlyAmount     float64  `json:"monthlyAmount,omitzero"`
	Assumptions       []string `json:"assumptions,omitempty"`
	UnavailableReason string   `json:"reason,omitzero"`
}

// DeploymentPlan is exactly what the developer reviews before anything changes.
type DeploymentPlan struct {
	SchemaVersion int          `json:"schemaVersion"`
	PlanID        PlanID       `json:"planId"`
	CreatedAt     time.Time    `json:"createdAt"`
	Kind          PlanKind     `json:"kind"`
	Project       string       `json:"project"`
	Environment   string       `json:"environment"`
	Target        PlanTarget   `json:"target"`
	Source        PlanSource   `json:"source"`
	Artifact      PlanArtifact `json:"artifact"`
	// BasedOnReleaseID must still be live when publishing. Empty for a first deployment.
	BasedOnReleaseID ReleaseID        `json:"basedOnReleaseId,omitzero"`
	Resources        []ResourceChange `json:"resources"`
	// InfrastructurePlanHash is the hash of the saved OpenTofu plan that will be applied.
	InfrastructurePlanHash string       `json:"infrastructurePlanHash,omitzero"`
	RequiredPermissions    []string     `json:"requiredPermissions"`
	MissingPermissions     []string     `json:"missingPermissions"`
	Warnings               []string     `json:"warnings"`
	Cost                   CostEstimate `json:"cost"`
}

func (p DeploymentPlan) Validate() Issues {
	var is Issues
	is.Check(p.SchemaVersion == 1, "schemaVersion", "must be 1")
	is.Check(p.PlanID.Valid(), "planId", "must look like plan_...")
	is.Check(!p.CreatedAt.IsZero(), "createdAt", "is required")
	is.Check(ValidProjectName(p.Project), "project", "must be a project name")
	is.Check(p.Environment == EnvironmentProduction, "environment", "must be production")
	is.Nest("target", p.Target.Validate())

	is.Check(p.Source.Repository != "", "source.repository", "is required")
	is.Check(ValidBranchName(p.Source.Branch), "source.branch", "must be a valid Git branch name")
	is.Check(p.Source.Commit.SHA.Valid(), "source.commit", "must be a full commit SHA")
	is.Check(p.Source.LiveCommitSHA == "" || p.Source.LiveCommitSHA.Valid(), "source.liveCommitSha", "must be a full commit SHA")

	is.Check(ValidSHA256(p.Artifact.Checksum), "artifact.checksum", "must be a SHA-256 hex digest")
	is.Check(ValidSHA256(p.Artifact.BuildFingerprint), "artifact.buildFingerprint", "must be a SHA-256 hex digest")
	is.Check(p.Artifact.FileCount > 0, "artifact.fileCount", "must be positive")
	is.Check(p.Artifact.Network.Valid(), "artifact.network", "must be install_only or full")
	is.Check(p.BasedOnReleaseID == "" || p.BasedOnReleaseID.Valid(), "basedOnReleaseId", "must look like rel_...")

	hasChanges := len(p.Resources) > 0
	is.Check(oneOf(p.Kind, PlanInfrastructure, PlanReleaseOnly) && (p.Kind == PlanInfrastructure) == hasChanges, "kind", "does not match the resource changes")
	is.Check(hasChanges == (p.InfrastructurePlanHash != ""), "infrastructurePlanHash", "is required only for resource changes")
	is.Check(p.InfrastructurePlanHash == "" || ValidSHA256(p.InfrastructurePlanHash), "infrastructurePlanHash", "must be a SHA-256 hex digest")
	for _, r := range p.Resources {
		is.Check(r.Address != "" && r.Type != "" && oneOf(r.Action, ChangeCreate, ChangeUpdate, ChangeReplace, ChangeDelete), "resources", "contains an invalid change")
	}
	if p.Cost.Available {
		is.Check(len(p.Cost.Currency) == 3 && p.Cost.MonthlyAmount >= 0 && len(p.Cost.Assumptions) > 0, "cost", "needs a currency, an amount and assumptions")
	} else {
		is.Check(p.Cost.UnavailableReason != "", "cost", "needs a reason when there is no estimate")
	}
	return is
}

// Hash covers every field, so any change to what the developer saw invalidates an approval.
func (p DeploymentPlan) Hash() string { return HashValue(p) }

// Routine reports whether the plan only publishes a new release, which a script may
// approve with --approve-release.
func (p DeploymentPlan) Routine() bool {
	return p.Kind == PlanReleaseOnly && !p.Source.RedeploysRolledBackCommit
}

// DestructiveChanges returns the changes that delete or replace a resource.
func (p DeploymentPlan) DestructiveChanges() []ResourceChange {
	return slices.DeleteFunc(slices.Clone(p.Resources), func(r ResourceChange) bool { return !r.Destructive() })
}
