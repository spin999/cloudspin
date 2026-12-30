package domain

import (
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"fmt"
	"time"
)

// ApprovalLifetime is the longest an approval can stay valid.
const ApprovalLifetime = time.Hour

type ApprovalAction string

const (
	ApproveOpenPullRequest  ApprovalAction = "open_pull_request"
	ApproveMergePullRequest ApprovalAction = "merge_pull_request"
	ApproveDeploy           ApprovalAction = "deploy"
	ApproveAfterBranchMoved ApprovalAction = "publish_after_branch_moved"
	ApproveRollback         ApprovalAction = "rollback"
	ApproveDestroy          ApprovalAction = "destroy"
)

// Subject is exactly what the developer agrees to. Interfaces must display all of it.
// The set of subjects is closed: only the types in this file implement it.
type Subject interface {
	Action() ApprovalAction
	Validate() Issues
}

type OpenPullRequestSubject struct {
	Repository       string `json:"repository"`
	SourceBranch     string `json:"sourceBranch"`
	CreatesBranch    bool   `json:"createsBranch"`
	DeploymentBranch string `json:"deploymentBranch"`
	// Files are the uncommitted files to commit.
	Files []string `json:"files"`
	// DiffHash covers the exact diff shown, so later edits need a new approval.
	DiffHash        string   `json:"diffHash"`
	UnpushedCommits []Commit `json:"unpushedCommits"`
	CommitMessage   string   `json:"commitMessage"`
	Title           string   `json:"title"`
	Body            string   `json:"body"`
	// UpdatesPullRequest is the open pull request that these commits are added to. Its
	// title and description stay as they are. It is 0 when a new one is opened.
	UpdatesPullRequest int `json:"updatesPullRequest,omitzero"`
	// PushOnly means that getSpin cannot open pull requests on this Git host, so the
	// developer does that after the push.
	PushOnly bool `json:"pushOnly,omitzero"`
	// DiffSummary says how much the pull request changes, such as "2 files changed".
	DiffSummary string `json:"diffSummary,omitzero"`
	// Warnings name likely secrets, credential files and unusually large files.
	Warnings []string `json:"warnings,omitzero"`
}

type MergePullRequestSubject struct {
	Repository       string      `json:"repository"`
	Number           int         `json:"number"`
	DeploymentBranch string      `json:"deploymentBranch"`
	HeadSHA          CommitSHA   `json:"headSha"`
	Method           MergeMethod `json:"method"`
}

type DeploySubject struct {
	PlanID   PlanID `json:"planId"`
	PlanHash string `json:"planHash"`
	// Routine copies DeploymentPlan.Routine.
	Routine bool `json:"routine"`
}

type BranchMovedSubject struct {
	DeploymentID DeploymentID `json:"deploymentId"`
	PlanHash     string       `json:"planHash"`
	BuiltCommit  CommitSHA    `json:"builtCommit"`
	NewHead      CommitSHA    `json:"newHead"`
}

type RollbackSubject struct {
	Project       string     `json:"project"`
	Target        PlanTarget `json:"target"`
	FromReleaseID ReleaseID  `json:"fromReleaseId"`
	ToReleaseID   ReleaseID  `json:"toReleaseId"`
}

type DestroySubject struct {
	// Project must be typed by the developer to confirm.
	Project                string      `json:"project"`
	Target                 PlanTarget  `json:"target"`
	Resources              []string    `json:"resources"`
	ReleaseIDs             []ReleaseID `json:"releaseIds"`
	InfrastructurePlanHash string      `json:"infrastructurePlanHash"`
}

func (OpenPullRequestSubject) Action() ApprovalAction  { return ApproveOpenPullRequest }
func (MergePullRequestSubject) Action() ApprovalAction { return ApproveMergePullRequest }
func (DeploySubject) Action() ApprovalAction           { return ApproveDeploy }
func (BranchMovedSubject) Action() ApprovalAction      { return ApproveAfterBranchMoved }
func (RollbackSubject) Action() ApprovalAction         { return ApproveRollback }
func (DestroySubject) Action() ApprovalAction          { return ApproveDestroy }

func (s OpenPullRequestSubject) Validate() Issues {
	var is Issues
	is.Check(s.Repository != "", "repository", "is required")
	is.Check(ValidBranchName(s.SourceBranch), "sourceBranch", "must be a valid Git branch name")
	is.Check(ValidBranchName(s.DeploymentBranch), "deploymentBranch", "must be a valid Git branch name")
	is.Check(s.SourceBranch != s.DeploymentBranch, "sourceBranch", "must differ from the deployment branch")
	is.Check(ValidSHA256(s.DiffHash), "diffHash", "must be a SHA-256 hex digest")
	is.Check(s.CommitMessage != "", "commitMessage", "is required")
	is.Check(s.Title != "", "title", "is required")
	is.Check(s.UpdatesPullRequest >= 0, "updatesPullRequest", "must not be negative")
	is.Check(!s.PushOnly || s.UpdatesPullRequest == 0, "pushOnly", "must not be set when a pull request is updated")
	for _, f := range s.Files {
		is.Check(ValidRelativePath(f), "files", "contains an invalid path")
	}
	return is
}

func (s MergePullRequestSubject) Validate() Issues {
	var is Issues
	is.Check(s.Repository != "", "repository", "is required")
	is.Check(s.Number > 0, "number", "must be positive")
	is.Check(ValidBranchName(s.DeploymentBranch), "deploymentBranch", "must be a valid Git branch name")
	is.Check(s.HeadSHA.Valid(), "headSha", "must be a full commit SHA")
	is.Check(s.Method.Valid(), "method", "must be merge, squash or rebase")
	return is
}

func (s DeploySubject) Validate() Issues {
	var is Issues
	is.Check(s.PlanID.Valid(), "planId", "must look like plan_...")
	is.Check(ValidSHA256(s.PlanHash), "planHash", "must be a SHA-256 hex digest")
	return is
}

func (s BranchMovedSubject) Validate() Issues {
	var is Issues
	is.Check(s.DeploymentID.Valid(), "deploymentId", "must look like dep_...")
	is.Check(ValidSHA256(s.PlanHash), "planHash", "must be a SHA-256 hex digest")
	is.Check(s.BuiltCommit.Valid(), "builtCommit", "must be a full commit SHA")
	is.Check(s.NewHead.Valid(), "newHead", "must be a full commit SHA")
	return is
}

func (s RollbackSubject) Validate() Issues {
	var is Issues
	is.Check(ValidProjectName(s.Project), "project", "must be a project name")
	is.Nest("target", s.Target.Validate())
	is.Check(s.FromReleaseID.Valid(), "fromReleaseId", "must look like rel_...")
	is.Check(s.ToReleaseID.Valid(), "toReleaseId", "must look like rel_...")
	return is
}

func (s DestroySubject) Validate() Issues {
	var is Issues
	is.Check(ValidProjectName(s.Project), "project", "must be a project name")
	is.Nest("target", s.Target.Validate())
	is.Check(len(s.Resources) > 0, "resources", "must not be empty")
	is.Check(ValidSHA256(s.InfrastructurePlanHash), "infrastructurePlanHash", "must be a SHA-256 hex digest")
	return is
}

// NewDeploySubject returns the subject for approving plan.
func NewDeploySubject(plan DeploymentPlan) DeploySubject {
	return DeploySubject{PlanID: plan.PlanID, PlanHash: plan.Hash(), Routine: plan.Routine()}
}

// HashSubject identifies a subject. The action is included so that two kinds of subject
// can never share a hash.
func HashSubject(s Subject) string {
	return HashValue(struct {
		Action  ApprovalAction `json:"action"`
		Subject Subject        `json:"subject"`
	}{s.Action(), s})
}

// ApprovalRequest is saved when an operation needs approval, so that another process,
// such as getspin approve, can display it.
type ApprovalRequest struct {
	RequestID   RequestID
	Subject     Subject
	SubjectHash string
	CreatedAt   time.Time
}

func (r ApprovalRequest) Validate() Issues {
	var is Issues
	is.Check(r.RequestID.Valid(), "requestId", "must look like req_...")
	if r.Subject == nil {
		is.Check(false, "subject", "is required")
		return is
	}
	is.Nest("subject", r.Subject.Validate())
	is.Check(r.SubjectHash == HashSubject(r.Subject), "subjectHash", "does not match the subject")
	return is
}

type approvalRequestJSON struct {
	RequestID   RequestID      `json:"requestId"`
	Action      ApprovalAction `json:"action"`
	Subject     jsontext.Value `json:"subject"`
	SubjectHash string         `json:"subjectHash"`
	CreatedAt   time.Time      `json:"createdAt"`
}

func (r ApprovalRequest) MarshalJSON() ([]byte, error) {
	if r.Subject == nil {
		return nil, errors.New("approval request has no subject")
	}
	subject, err := json.Marshal(r.Subject)
	if err != nil {
		return nil, err
	}
	return json.Marshal(approvalRequestJSON{r.RequestID, r.Subject.Action(), subject, r.SubjectHash, r.CreatedAt})
}

func (r *ApprovalRequest) UnmarshalJSON(data []byte) error {
	var raw approvalRequestJSON
	if err := json.Unmarshal(data, &raw, json.RejectUnknownMembers(true)); err != nil {
		return err
	}
	subject, err := decodeSubject(raw.Action, raw.Subject)
	if err != nil {
		return err
	}
	*r = ApprovalRequest{RequestID: raw.RequestID, Subject: subject, SubjectHash: raw.SubjectHash, CreatedAt: raw.CreatedAt}
	return nil
}

func decodeSubject(action ApprovalAction, data []byte) (Subject, error) {
	switch action {
	case ApproveOpenPullRequest:
		return decodeStrict[OpenPullRequestSubject](data)
	case ApproveMergePullRequest:
		return decodeStrict[MergePullRequestSubject](data)
	case ApproveDeploy:
		return decodeStrict[DeploySubject](data)
	case ApproveAfterBranchMoved:
		return decodeStrict[BranchMovedSubject](data)
	case ApproveRollback:
		return decodeStrict[RollbackSubject](data)
	case ApproveDestroy:
		return decodeStrict[DestroySubject](data)
	default:
		return nil, fmt.Errorf("unknown approval action %q", action)
	}
}

func decodeStrict[T Subject](data []byte) (Subject, error) {
	var subject T
	err := json.Unmarshal(data, &subject, json.RejectUnknownMembers(true))
	return subject, err
}

type ApprovalMethod string

const (
	ApprovedInTerminal ApprovalMethod = "terminal"
	ApprovedInClient   ApprovalMethod = "client_elicitation"
	// ApprovedOnDashboard permits only deployments. The operating system confirmed that a
	// person approved.
	ApprovedOnDashboard ApprovalMethod = "dashboard"
	// ApprovedByFlag permits only routine releases.
	ApprovedByFlag ApprovalMethod = "cli_flag"
)

// Approval records that the developer agreed to one subject, once.
type Approval struct {
	ApprovalID  ApprovalID     `json:"approvalId"`
	SubjectHash string         `json:"subjectHash"`
	Method      ApprovalMethod `json:"method"`
	ApprovedAt  time.Time      `json:"approvedAt"`
	ExpiresAt   time.Time      `json:"expiresAt"`
	// UsedAt is zero until the approval is used.
	UsedAt time.Time `json:"usedAt,omitzero"`
}

// Permits returns "" when the approval allows subject at now, and otherwise the reason
// it does not.
func (a Approval) Permits(subject Subject, now time.Time) ErrorCode {
	if a.SubjectHash != HashSubject(subject) {
		return CodeApprovalMismatch
	}
	if !a.UsedAt.IsZero() {
		return CodeApprovalUsed
	}
	end := a.ApprovedAt.Add(ApprovalLifetime)
	if a.ExpiresAt.Before(end) {
		end = a.ExpiresAt
	}
	if now.Before(a.ApprovedAt) || !now.Before(end) {
		return CodeApprovalExpired
	}
	switch a.Method {
	case ApprovedInTerminal, ApprovedInClient:
		return ""
	case ApprovedOnDashboard:
		if _, ok := subject.(DeploySubject); ok {
			return ""
		}
	case ApprovedByFlag:
		if deploy, ok := subject.(DeploySubject); ok && deploy.Routine {
			return ""
		}
	}
	return CodeApprovalMethodNotAllowed
}

// NewApprovalError returns the error for an operation that needs approval. The request
// tells the interface what to show.
func NewApprovalError(reason ErrorCode, request ApprovalRequest) *Error {
	return &Error{
		Code: reason, Message: "The developer must approve this action.",
		NextStep: fmt.Sprintf("Ask the developer to run: getspin approve %s", request.RequestID),
		Details:  request,
	}
}

// PendingApproval returns the request carried by an error that approval would resolve.
func PendingApproval(err error) (ApprovalRequest, bool) {
	var e *Error
	if !errors.As(err, &e) || !HasCode(e, CodeApprovalRequired, CodeApprovalExpired, CodeApprovalUsed) {
		return ApprovalRequest{}, false
	}
	request, ok := e.Details.(ApprovalRequest)
	return request, ok
}
