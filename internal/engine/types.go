package engine

import (
	"path/filepath"
	"time"

	"getspin/internal/domain"
)

const (
	// MinPassphrase is the shortest passphrase accepted for a state backup.
	MinPassphrase = 12
	MaxLogLines   = 500
)

type SourceLocation struct {
	ProjectRoot string
	Remote      string
	Branch      string
}

type CloudProvider struct {
	Provider  string   `json:"provider"`
	Available bool     `json:"available"`
	Services  []string `json:"services"`
}

type CloudAuth struct {
	Provider  domain.Provider `json:"provider"`
	AccountID string          `json:"accountId"`
	Region    string          `json:"region"`
	Identity  string          `json:"identity"`
	// ExpiresAt is zero when the credentials do not expire.
	ExpiresAt         time.Time `json:"expiresAt,omitzero"`
	UsesPermanentKeys bool      `json:"usesPermanentKeys"`
}

// SourceInput selects a project and, optionally, a branch other than the configured one.
type SourceInput struct {
	ProjectRoot string `json:"projectRoot"`
	Branch      string `json:"branch,omitzero"`
}

type SourceStatus struct {
	Report domain.SourceReport `json:"report"`
	// LiveCommitSHA is empty when nothing is live.
	LiveCommitSHA domain.CommitSHA `json:"liveCommitSha,omitzero"`
}

type OpenPullRequestInput struct {
	SourceInput
	Files []string `json:"files"`
	// SourceBranch is the branch to create. When empty, getSpin chooses a name.
	SourceBranch  string `json:"sourceBranch,omitzero"`
	CommitMessage string `json:"commitMessage"`
	Title         string `json:"title"`
	Body          string `json:"body,omitzero"`
}

type MergePullRequestInput struct {
	ProjectRoot string             `json:"projectRoot"`
	Number      int                `json:"number"`
	HeadSHA     domain.CommitSHA   `json:"headSha"`
	Method      domain.MergeMethod `json:"method"`
}

type CreatePlanInput struct {
	SourceInput
	// IgnoreLocalChanges deploys the branch as it is. Otherwise local changes cause a
	// LOCAL_CHANGES error.
	IgnoreLocalChanges bool `json:"ignoreLocalChanges,omitzero"`
}

// BranchDecision answers what to do when the branch moved during a build.
type BranchDecision string

const (
	Rebuild          BranchDecision = "rebuild"
	PublishApproved  BranchDecision = "publish_approved"
	CancelDeployment BranchDecision = "cancel"
)

type LogsInput struct {
	ProjectRoot  string              `json:"projectRoot"`
	DeploymentID domain.DeploymentID `json:"deploymentId"`
	Cursor       string              `json:"cursor,omitzero"`
	Limit        int                 `json:"limit"`
}

type Logs struct {
	Lines []LogLine `json:"lines"`
	// NextCursor is empty on the last page.
	NextCursor string `json:"nextCursor,omitzero"`
}

type LogLine struct {
	At    time.Time    `json:"at"`
	Stage domain.State `json:"stage"`
	Text  string       `json:"text"`
}

// BackupInput names an encrypted state backup. It has no JSON form, so that the
// passphrase cannot be serialized by accident.
type BackupInput struct {
	ProjectRoot string `json:"-"`
	Path        string `json:"-"`
	Passphrase  string `json:"-"`
}

// ValidateRoot returns an INVALID_INPUT error unless projectRoot is an absolute path.
func ValidateRoot(projectRoot string) error {
	var is domain.Issues
	is.Check(filepath.IsAbs(projectRoot), "projectRoot", "must be an absolute path")
	return is.Err(domain.CodeInvalidInput, "The input")
}

func (in SourceInput) issues() domain.Issues {
	var is domain.Issues
	is.Check(filepath.IsAbs(in.ProjectRoot), "projectRoot", "must be an absolute path")
	is.Check(in.Branch == "" || domain.ValidBranchName(in.Branch), "branch", "must be a valid Git branch name")
	return is
}

func (in SourceInput) Validate() error {
	return in.issues().Err(domain.CodeInvalidInput, "The input")
}

func (in OpenPullRequestInput) Validate() error {
	is := in.issues()
	is.Check(in.SourceBranch == "" || domain.ValidBranchName(in.SourceBranch), "sourceBranch", "must be a valid Git branch name")
	is.Check(in.CommitMessage != "", "commitMessage", "is required")
	is.Check(in.Title != "", "title", "is required")
	for _, f := range in.Files {
		is.Check(domain.ValidRelativePath(f), "files", "contains an invalid path")
	}
	return is.Err(domain.CodeInvalidInput, "The input")
}

func (in MergePullRequestInput) Validate() error {
	var is domain.Issues
	is.Check(filepath.IsAbs(in.ProjectRoot), "projectRoot", "must be an absolute path")
	is.Check(in.Number > 0, "number", "must be positive")
	is.Check(in.HeadSHA.Valid(), "headSha", "must be a full commit SHA")
	is.Check(in.Method.Valid(), "method", "must be merge, squash or rebase")
	return is.Err(domain.CodeInvalidInput, "The input")
}

func (in LogsInput) Validate() error {
	var is domain.Issues
	is.Check(filepath.IsAbs(in.ProjectRoot), "projectRoot", "must be an absolute path")
	is.Check(in.DeploymentID.Valid(), "deploymentId", "must look like dep_...")
	is.Check(in.Limit >= 1 && in.Limit <= MaxLogLines, "limit", "must be from 1 to 500")
	return is.Err(domain.CodeInvalidInput, "The input")
}

func (in BackupInput) Validate() error {
	var is domain.Issues
	is.Check(filepath.IsAbs(in.ProjectRoot), "projectRoot", "must be an absolute path")
	is.Check(filepath.IsAbs(in.Path), "path", "must be an absolute path")
	is.Check(len(in.Passphrase) >= MinPassphrase, "passphrase", "must have at least 12 characters")
	return is.Err(domain.CodeInvalidInput, "The input")
}
