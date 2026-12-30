package domain

import (
	"slices"
	"strings"
)

type ChangeStatus string

const (
	ChangeAdded      ChangeStatus = "added"
	ChangeModified   ChangeStatus = "modified"
	ChangeDeleted    ChangeStatus = "deleted"
	ChangeRenamed    ChangeStatus = "renamed"
	ChangeUntracked  ChangeStatus = "untracked"
	ChangeConflicted ChangeStatus = "conflicted"
)

type LocalChange struct {
	Path string `json:"path"`
	// From is the old path of a renamed file.
	From   string       `json:"from,omitzero"`
	Status ChangeStatus `json:"status"`
	Staged bool         `json:"staged"`
}

// Situation describes the local checkout relative to the deployment branch.
type Situation string

const (
	OnDeploymentBranch  Situation = "on_deployment_branch"
	BehindOrDiverged    Situation = "behind_or_diverged"
	OnOtherBranch       Situation = "other_branch"
	DetachedHead        Situation = "detached_head"
	OperationInProgress Situation = "operation_in_progress"
)

// SourceReport compares the developer's checkout with the remote deployment branch.
type SourceReport struct {
	// Repository is for display, such as github.com/owner/repo, and has no credentials.
	Repository       string `json:"repository"`
	Remote           string `json:"remote"`
	DeploymentBranch string `json:"deploymentBranch"`
	RemoteHead       Commit `json:"remoteHead"`
	// CurrentBranch is empty when no branch is checked out.
	CurrentBranch string        `json:"currentBranch,omitzero"`
	Situation     Situation     `json:"situation"`
	Changes       []LocalChange `json:"changes"`
	// UnpushedCommits have content that is not on the remote deployment branch.
	UnpushedCommits []Commit `json:"unpushedCommits"`
}

func (r SourceReport) Validate() Issues {
	var is Issues
	is.Check(r.Repository != "" && !strings.Contains(r.Repository, "@"), "repository", "must be set and contain no credentials")
	is.Check(ValidRemoteName(r.Remote), "remote", "must be a Git remote name")
	is.Check(ValidBranchName(r.DeploymentBranch), "deploymentBranch", "must be a valid Git branch name")
	is.Check(r.RemoteHead.SHA.Valid(), "remoteHead", "must be a full commit SHA")
	is.Check(r.CurrentBranch == "" || ValidBranchName(r.CurrentBranch), "currentBranch", "must be a valid Git branch name")
	is.Check(oneOf(r.Situation, OnDeploymentBranch, BehindOrDiverged, OnOtherBranch, DetachedHead, OperationInProgress), "situation", "is not known")
	for _, c := range r.Changes {
		is.Check(ValidRelativePath(c.Path), "changes", "contains an invalid path")
	}
	return is
}

// HasLocalChanges reports whether any local work is missing from the deployment branch.
func (r SourceReport) HasLocalChanges() bool {
	return len(r.Changes) > 0 || len(r.UnpushedCommits) > 0
}

type LocalChangeAction string

const (
	ActionOpenPullRequest LocalChangeAction = "open_pull_request"
	ActionDeployRemote    LocalChangeAction = "deploy_remote"
	ActionCancel          LocalChangeAction = "cancel"
)

// Actions returns the choices to offer the developer (requirements section 7.2). None
// means there is nothing to ask.
func (r SourceReport) Actions() []LocalChangeAction {
	if !r.HasLocalChanges() {
		return nil
	}
	conflicted := slices.ContainsFunc(r.Changes, func(c LocalChange) bool { return c.Status == ChangeConflicted })
	if conflicted || r.Situation == DetachedHead || r.Situation == OperationInProgress {
		return []LocalChangeAction{ActionDeployRemote, ActionCancel}
	}
	return []LocalChangeAction{ActionOpenPullRequest, ActionDeployRemote, ActionCancel}
}

// BranchCheck compares the built commit with the branch just before publishing.
type BranchCheck struct {
	BuiltCommit CommitSHA `json:"builtCommit"`
	Head        CommitSHA `json:"head"`
	NewCommits  []Commit  `json:"newCommits"`
}

// Moved reports whether the branch changed, including by a force-push.
func (b BranchCheck) Moved() bool { return b.Head != b.BuiltCommit }

type MergeMethod string

const (
	MergeCommit MergeMethod = "merge"
	MergeSquash MergeMethod = "squash"
	MergeRebase MergeMethod = "rebase"
)

func (m MergeMethod) Valid() bool { return oneOf(m, MergeCommit, MergeSquash, MergeRebase) }

type PullRequestState string

const (
	PullRequestOpen   PullRequestState = "open"
	PullRequestMerged PullRequestState = "merged"
	PullRequestClosed PullRequestState = "closed"
)

type Mergeability string

const (
	// MergeReady is the only value for which merging may be offered.
	MergeReady          Mergeability = "ready"
	MergeChecksPending  Mergeability = "checks_pending"
	MergeChecksFailed   Mergeability = "checks_failed"
	MergeReviewRequired Mergeability = "review_required"
	MergeConflicts      Mergeability = "conflicts"
	MergeNoPermission   Mergeability = "no_permission"
	// MergeBlocked means that the Git host refuses for another reason, such as a draft or
	// a branch rule.
	MergeBlocked Mergeability = "blocked"
	MergeUnknown Mergeability = "unknown"
)

type PullRequest struct {
	Number           int              `json:"number"`
	URL              string           `json:"url"`
	SourceBranch     string           `json:"sourceBranch"`
	DeploymentBranch string           `json:"deploymentBranch"`
	HeadSHA          CommitSHA        `json:"headSha"`
	State            PullRequestState `json:"state"`
	Mergeability     Mergeability     `json:"mergeability"`
	MergeMethods     []MergeMethod    `json:"mergeMethods"`
}

// SourceBranchPrefix starts the name of every branch that getSpin suggests.
const SourceBranchPrefix = "getspin/"

// SuggestBranch turns a description of the changes into a branch name.
func SuggestBranch(description string) string {
	const maxLength = 40
	var name strings.Builder
	for _, r := range strings.ToLower(description) {
		switch {
		case name.Len() >= maxLength:
		case r >= 'a' && r <= 'z' || r >= '0' && r <= '9':
			name.WriteRune(r)
		case name.Len() > 0 && !strings.HasSuffix(name.String(), "-"):
			name.WriteByte('-')
		}
	}
	if slug := strings.Trim(name.String(), "-"); slug != "" {
		return SourceBranchPrefix + slug
	}
	return SourceBranchPrefix + "changes"
}
