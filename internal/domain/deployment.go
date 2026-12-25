package domain

import "time"

// DeploymentStatus is the current state of a deployment, rollback or destroy.
type DeploymentStatus struct {
	DeploymentID DeploymentID `json:"deploymentId"`
	Operation    Operation    `json:"operation"`
	State        State        `json:"state"`
	StartedAt    time.Time    `json:"startedAt"`
	UpdatedAt    time.Time    `json:"updatedAt"`
	PlanID       PlanID       `json:"planId,omitzero"`
	ReleaseID    ReleaseID    `json:"releaseId,omitzero"`
	URL          string       `json:"url,omitzero"`
	// PullRequestURL is set while State is AWAITING_MERGE.
	PullRequestURL string `json:"pullRequestUrl,omitzero"`
	// BranchCheck is set only while State is AWAITING_DECISION.
	BranchCheck *BranchCheck `json:"branchCheck,omitzero"`
	Failure     *Failure     `json:"failure,omitzero"`
}

// Failure says at which stage a deployment failed, and why.
type Failure struct {
	Stage State        `json:"stage"`
	Error ErrorPayload `json:"error"`
}

// Release is one published version of the site.
type Release struct {
	ReleaseID    ReleaseID    `json:"releaseId"`
	DeploymentID DeploymentID `json:"deploymentId"`
	Branch       string       `json:"branch"`
	CommitSHA    CommitSHA    `json:"commitSha"`
	PublishedAt  time.Time    `json:"publishedAt"`
	Live         bool         `json:"live"`
	RolledBack   bool         `json:"rolledBack"`
	// Retained is false once the release's files have been cleaned up.
	Retained bool `json:"retained"`
}
