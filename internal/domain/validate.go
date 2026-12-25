package domain

import (
	"fmt"
	"regexp"
	"strings"
	"unicode"
)

// Issue is one problem found in a value, located by its dotted path.
type Issue struct {
	Path    string `json:"path"`
	Message string `json:"message"`
}

// Issues collects every problem in a value, so that a developer can fix them all at once.
type Issues []Issue

// Check records an issue unless ok is true.
func (is *Issues) Check(ok bool, path, message string) {
	if !ok {
		*is = append(*is, Issue{Path: path, Message: message})
	}
}

// Nest records the issues of a child value under path.
func (is *Issues) Nest(path string, child Issues) {
	for _, issue := range child {
		joined := strings.Trim(path+"."+issue.Path, ".")
		*is = append(*is, Issue{Path: joined, Message: issue.Message})
	}
}

// Has reports whether an issue was already recorded at path or below it.
func (is Issues) Has(path string) bool {
	for _, issue := range is {
		if issue.Path == path || strings.HasPrefix(issue.Path, path+".") {
			return true
		}
	}
	return false
}

func (is Issues) String() string {
	parts := make([]string, len(is))
	for i, issue := range is {
		parts[i] = issue.Message
		if issue.Path != "" {
			parts[i] = issue.Path + ": " + issue.Message
		}
	}
	return strings.Join(parts, "; ")
}

// Err returns nil when there are no issues, and otherwise an error with the given code.
func (is Issues) Err(code ErrorCode, what string) error {
	if len(is) == 0 {
		return nil
	}
	return &Error{
		Code:    code,
		Message: fmt.Sprintf("%s is not valid: %s", what, is),
		Details: map[string]any{"issues": is},
	}
}

var (
	sha256Pattern    = regexp.MustCompile(`^[a-f0-9]{64}$`)
	commitPattern    = regexp.MustCompile(`^(?:[a-f0-9]{40}|[a-f0-9]{64})$`)
	imagePattern     = regexp.MustCompile(`^sha256:[a-f0-9]{64}$`)
	projectPattern   = regexp.MustCompile(`^[a-z](?:[a-z0-9-]{0,38}[a-z0-9])?$`)
	remotePattern    = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9_.-]*$`)
	envPattern       = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)
	accountPattern   = regexp.MustCompile(`^\d{12}$`)
	regionPattern    = regexp.MustCompile(`^[a-z]{2}(?:-[a-z]+)+-\d$`)
	runtimePattern   = regexp.MustCompile(`^node@\d+(?:\.\d+){0,2}$`)
	drivePattern     = regexp.MustCompile(`^[A-Za-z]:`)
	idSuffixPattern  = regexp.MustCompile(`^[A-Za-z0-9]{6,64}$`)
	branchDisallowed = regexp.MustCompile(`[\s~^:?*\[\\]`)
)

// ValidSHA256 reports whether s is a lowercase SHA-256 hex digest.
func ValidSHA256(s string) bool { return sha256Pattern.MatchString(s) }

// ValidProjectName reports whether s is 1 to 40 lowercase letters, digits or hyphens.
func ValidProjectName(s string) bool { return projectPattern.MatchString(s) }

// ValidRemoteName reports whether s can be a Git remote name.
func ValidRemoteName(s string) bool { return remotePattern.MatchString(s) }

// ValidEnvName reports whether s can be an environment variable name.
func ValidEnvName(s string) bool { return envPattern.MatchString(s) }

// ValidAccountID reports whether s is a 12-digit AWS account ID.
func ValidAccountID(s string) bool { return accountPattern.MatchString(s) }

// ValidRegion reports whether s looks like an AWS region.
func ValidRegion(s string) bool { return regionPattern.MatchString(s) }

// ValidRuntime reports whether s looks like node@24 or node@24.1.0.
func ValidRuntime(s string) bool { return runtimePattern.MatchString(s) }

// ValidRelativePath reports whether p is a POSIX path that cannot escape the directory
// it is relative to.
func ValidRelativePath(p string) bool {
	if p == "" || strings.Contains(p, `\`) || drivePattern.MatchString(p) || strings.ContainsFunc(p, unicode.IsControl) {
		return false
	}
	for part := range strings.SplitSeq(p, "/") {
		if part == "" || part == "." || part == ".." {
			return false
		}
	}
	return true
}

// ValidRelativeDirectory is ValidRelativePath, but also allows "." for the directory itself.
func ValidRelativeDirectory(p string) bool { return p == "." || ValidRelativePath(p) }

// ValidBranchName applies the subset of Git's rules that getSpin supports. Refusing a
// leading "-" stops a branch name from being read as an option by the git command.
func ValidBranchName(b string) bool {
	if b == "" || len(b) > 200 || b == "@" || strings.HasPrefix(b, "-") || strings.HasSuffix(b, ".") ||
		strings.Contains(b, "..") || strings.Contains(b, "@{") ||
		branchDisallowed.MatchString(b) || strings.ContainsFunc(b, unicode.IsControl) {
		return false
	}
	for part := range strings.SplitSeq(b, "/") {
		if part == "" || strings.HasPrefix(part, ".") || strings.HasSuffix(part, ".lock") {
			return false
		}
	}
	return true
}

// oneOf reports whether value is in allowed.
func oneOf[T comparable](value T, allowed ...T) bool {
	for _, a := range allowed {
		if value == a {
			return true
		}
	}
	return false
}
