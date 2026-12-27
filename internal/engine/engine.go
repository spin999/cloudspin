// Package engine defines what the CLI and the MCP server can ask getSpin to do, and what
// the deployment engine needs from the rest of the system. It holds contracts only.
//
// # Approval
//
// An operation that needs approval returns an error for which domain.PendingApproval
// reports a request. The interface shows that request to the developer, records the
// answer through an ApprovalAuthority, and calls the operation again with the same
// input. No input can carry an approval, so an agent has nothing to forge.
package engine

import (
	"context"

	"getspin/internal/domain"
)

// Engine is everything an interface can ask for. Code that needs only part of it should
// accept the smaller interface.
type Engine interface {
	ProjectAnalyzer
	Cloud
	PullRequests
	Deployments
	Releases
	State
}

// ProjectAnalyzer describes an application by reading its files.
type ProjectAnalyzer interface {
	AnalyzeProject(ctx context.Context, projectRoot string) (domain.ProjectSpec, error)
}

// Cloud answers questions about cloud providers and the developer's login.
type Cloud interface {
	ListCloudProviders(ctx context.Context) ([]CloudProvider, error)
	CheckCloudAuth(ctx context.Context, projectRoot string) (CloudAuth, error)
}

// PullRequests moves local work onto the deployment branch.
type PullRequests interface {
	CheckSource(ctx context.Context, in SourceInput) (SourceStatus, error)
	OpenPullRequest(ctx context.Context, in OpenPullRequestInput) (domain.PullRequest, error)
	PullRequestStatus(ctx context.Context, projectRoot string, number int) (domain.PullRequest, error)
	MergePullRequest(ctx context.Context, in MergePullRequestInput) (domain.PullRequest, error)
}

// Deployments plans, starts and follows deployments.
type Deployments interface {
	// CreatePlan returns at once. Poll the status until PLANNED, then read the plan.
	CreatePlan(ctx context.Context, in CreatePlanInput) (domain.DeploymentID, error)
	Plan(ctx context.Context, projectRoot string, id domain.PlanID) (domain.DeploymentPlan, error)
	// StartDeployment continues the deployment that produced the plan.
	StartDeployment(ctx context.Context, projectRoot string, id domain.PlanID) (domain.DeploymentID, error)
	// ResolveBranchMove needs approval only for PublishApproved. After Rebuild, create a
	// new plan.
	ResolveBranchMove(ctx context.Context, projectRoot string, id domain.DeploymentID, decision BranchDecision) (domain.DeploymentStatus, error)
	DeploymentStatus(ctx context.Context, projectRoot string, id domain.DeploymentID) (domain.DeploymentStatus, error)
	// DeploymentLogs returns untrusted text: it can contain anything a build prints.
	DeploymentLogs(ctx context.Context, in LogsInput) (Logs, error)
}

// Releases lists, restores and removes what was published.
type Releases interface {
	ListReleases(ctx context.Context, projectRoot string) ([]domain.Release, error)
	// Rollback restores releaseID, or the previous successful release when it is empty.
	Rollback(ctx context.Context, projectRoot string, releaseID domain.ReleaseID) (domain.DeploymentID, error)
	Destroy(ctx context.Context, projectRoot string) (domain.DeploymentID, error)
}

// State manages the records kept on this machine. It is not available to agents.
type State interface {
	// ClearStaleLock reports whether there was a stale lock to clear.
	ClearStaleLock(ctx context.Context, projectRoot string) (bool, error)
	ExportState(ctx context.Context, in BackupInput) error
	// ImportState returns the differences between the backup and the real resources.
	ImportState(ctx context.Context, in BackupInput) ([]string, error)
}

// ApprovalAuthority records approvals. Only code that has just received an answer from
// the developer may hold one, and it must never be reachable from an MCP tool.
type ApprovalAuthority interface {
	Request(ctx context.Context, projectRoot string, id domain.RequestID) (domain.ApprovalRequest, error)
	Approve(ctx context.Context, projectRoot string, id domain.RequestID, method domain.ApprovalMethod) (domain.Approval, error)
}

// SourceChecks is what the deployment engine needs from Git. Both methods fetch first,
// and fail with REMOTE_UNREACHABLE or BRANCH_NOT_FOUND rather than use stale data.
type SourceChecks interface {
	Inspect(ctx context.Context, at SourceLocation) (domain.SourceReport, error)
	// CheckBranch is the final check, immediately before publishing.
	CheckBranch(ctx context.Context, at SourceLocation, built domain.CommitSHA) (domain.BranchCheck, error)
}
