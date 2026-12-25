package domain

import "strings"

// Identifiers are distinct types so that, for example, a plan ID cannot be passed where
// a release ID is expected. The empty string means "none".
type (
	DeploymentID string
	ReleaseID    string
	PlanID       string
	ApprovalID   string
	RequestID    string
	CommitSHA    string
)

func (id DeploymentID) Valid() bool { return validID(string(id), "dep_") }
func (id ReleaseID) Valid() bool    { return validID(string(id), "rel_") }
func (id PlanID) Valid() bool       { return validID(string(id), "plan_") }
func (id ApprovalID) Valid() bool   { return validID(string(id), "apr_") }
func (id RequestID) Valid() bool    { return validID(string(id), "req_") }

// Valid reports whether the SHA is complete. Abbreviated SHAs are never accepted.
func (sha CommitSHA) Valid() bool { return commitPattern.MatchString(string(sha)) }

// Short is for display only.
func (sha CommitSHA) Short() string { return string(sha[:min(7, len(sha))]) }

func validID(id, prefix string) bool {
	suffix, ok := strings.CutPrefix(id, prefix)
	return ok && idSuffixPattern.MatchString(suffix)
}

// Commit is a commit and the first line of its message. The subject is untrusted text.
type Commit struct {
	SHA     CommitSHA `json:"sha"`
	Subject string    `json:"subject"`
}
