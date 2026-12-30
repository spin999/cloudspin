package domain

import (
	"errors"
	"fmt"
)

// ExitCode is a process exit code. The values are public API: never renumber them.
type ExitCode int

const (
	ExitSuccess      ExitCode = 0
	ExitInternal     ExitCode = 1
	ExitConfig       ExitCode = 2
	ExitPrerequisite ExitCode = 3
	ExitAuth         ExitCode = 4
	ExitSource       ExitCode = 5
	ExitBuild        ExitCode = 6
	ExitApproval     ExitCode = 7
	ExitDeployment   ExitCode = 8
	ExitState        ExitCode = 9
	ExitAttention    ExitCode = 10
	// ExitCancelled follows the shell convention for Ctrl+C.
	ExitCancelled ExitCode = 130
)

// ErrorCode identifies a kind of failure for scripts and agents. Codes are public API.
type ErrorCode string

const (
	CodeInternal           ErrorCode = "INTERNAL"
	CodeInvalidInput       ErrorCode = "INVALID_INPUT"
	CodeConfigInvalid      ErrorCode = "CONFIG_INVALID"
	CodeConfigMissing      ErrorCode = "CONFIG_MISSING"
	CodeUnsupportedProject ErrorCode = "UNSUPPORTED_PROJECT"

	CodePrerequisiteMissing ErrorCode = "PREREQUISITE_MISSING"
	CodeSandboxUnavailable  ErrorCode = "SANDBOX_UNAVAILABLE"

	CodeAuthRequired     ErrorCode = "AUTH_REQUIRED"
	CodeAuthExpired      ErrorCode = "AUTH_EXPIRED"
	CodeAccountMismatch  ErrorCode = "ACCOUNT_MISMATCH"
	CodePermissionDenied ErrorCode = "PERMISSION_DENIED"

	CodeLocalChanges       ErrorCode = "LOCAL_CHANGES"
	CodeRemoteUnreachable  ErrorCode = "REMOTE_UNREACHABLE"
	CodeBranchNotFound     ErrorCode = "BRANCH_NOT_FOUND"
	CodeBranchMoved        ErrorCode = "BRANCH_MOVED"
	CodeGitHookFailed      ErrorCode = "GIT_HOOK_FAILED"
	CodePushRejected       ErrorCode = "PUSH_REJECTED"
	CodePullRequestFailed  ErrorCode = "PULL_REQUEST_FAILED"
	CodePullRequestBlocked ErrorCode = "PULL_REQUEST_BLOCKED"
	CodeSecretDetected     ErrorCode = "SECRET_DETECTED"

	CodeBuildVariableMissing ErrorCode = "BUILD_VARIABLE_MISSING"
	CodeBuildFailed          ErrorCode = "BUILD_FAILED"
	CodeArtifactInvalid      ErrorCode = "ARTIFACT_INVALID"

	CodeApprovalRequired         ErrorCode = "APPROVAL_REQUIRED"
	CodeApprovalDeclined         ErrorCode = "APPROVAL_DECLINED"
	CodeApprovalMismatch         ErrorCode = "APPROVAL_MISMATCH"
	CodeApprovalExpired          ErrorCode = "APPROVAL_EXPIRED"
	CodeApprovalUsed             ErrorCode = "APPROVAL_USED"
	CodeApprovalMethodNotAllowed ErrorCode = "APPROVAL_METHOD_NOT_ALLOWED"

	CodeProvisioningFailed ErrorCode = "PROVISIONING_FAILED"
	CodeUploadFailed       ErrorCode = "UPLOAD_FAILED"
	CodePublishFailed      ErrorCode = "PUBLISH_FAILED"
	CodeVerificationFailed ErrorCode = "VERIFICATION_FAILED"

	CodeLocked             ErrorCode = "LOCKED"
	CodeNotFound           ErrorCode = "NOT_FOUND"
	CodeStateMissing       ErrorCode = "STATE_MISSING"
	CodeStateInvalid       ErrorCode = "STATE_INVALID"
	CodeLiveReleaseChanged ErrorCode = "LIVE_RELEASE_CHANGED"
	CodeInvalidTransition  ErrorCode = "INVALID_TRANSITION"
	CodeOutcomeUnknown     ErrorCode = "OUTCOME_UNKNOWN"
)

var exitCodes = map[ErrorCode]ExitCode{
	CodeInternal: ExitInternal, CodeInvalidTransition: ExitInternal,

	CodeInvalidInput: ExitConfig, CodeConfigInvalid: ExitConfig, CodeConfigMissing: ExitConfig, CodeUnsupportedProject: ExitConfig,

	CodePrerequisiteMissing: ExitPrerequisite, CodeSandboxUnavailable: ExitPrerequisite,

	CodeAuthRequired: ExitAuth, CodeAuthExpired: ExitAuth, CodeAccountMismatch: ExitAuth, CodePermissionDenied: ExitAuth,

	CodeLocalChanges: ExitSource, CodeRemoteUnreachable: ExitSource, CodeBranchNotFound: ExitSource, CodeBranchMoved: ExitSource,
	CodeGitHookFailed: ExitSource, CodePushRejected: ExitSource, CodePullRequestFailed: ExitSource, CodePullRequestBlocked: ExitSource,
	CodeSecretDetected: ExitSource,

	CodeBuildVariableMissing: ExitBuild, CodeBuildFailed: ExitBuild, CodeArtifactInvalid: ExitBuild,

	CodeApprovalRequired: ExitApproval, CodeApprovalDeclined: ExitApproval, CodeApprovalMismatch: ExitApproval, CodeApprovalExpired: ExitApproval,
	CodeApprovalUsed: ExitApproval, CodeApprovalMethodNotAllowed: ExitApproval,

	CodeProvisioningFailed: ExitDeployment, CodeUploadFailed: ExitDeployment, CodePublishFailed: ExitDeployment, CodeVerificationFailed: ExitDeployment,

	CodeLocked: ExitState, CodeNotFound: ExitState, CodeStateMissing: ExitState, CodeStateInvalid: ExitState, CodeLiveReleaseChanged: ExitState,

	CodeOutcomeUnknown: ExitAttention,
}

// ExitCode returns the exit code for a command that fails with this error code.
func (c ErrorCode) ExitCode() ExitCode {
	if exit, ok := exitCodes[c]; ok {
		return exit
	}
	return ExitInternal
}

// Retryable reports whether the same call may succeed without the developer changing anything.
func (c ErrorCode) Retryable() bool {
	return oneOf(c, CodeRemoteUnreachable, CodeUploadFailed, CodeLocked)
}

// Error is a failure that can be shown to developers and agents.
//
// Message, NextStep and Details are displayed, so callers must redact secrets first.
// Err is the cause: it is for errors.Is and debugging, and is never displayed.
type Error struct {
	Code    ErrorCode
	Message string
	// NextStep tells the developer what to do.
	NextStep string
	Details  any
	Err      error
}

func (e *Error) Error() string { return e.Message }
func (e *Error) Unwrap() error { return e.Err }

// ProgramOutput holds, as Details, what a program such as a Git hook printed. It is
// untrusted text, without secrets.
type ProgramOutput struct {
	Output string `json:"output"`
}

// Errorf returns an Error without a next step or details.
func Errorf(code ErrorCode, format string, args ...any) *Error {
	return &Error{Code: code, Message: fmt.Sprintf(format, args...)}
}

// HasCode reports whether err is, or wraps, an Error with one of the codes.
func HasCode(err error, codes ...ErrorCode) bool {
	var e *Error
	return errors.As(err, &e) && oneOf(e.Code, codes...)
}

// ErrorPayload is the JSON form of an Error.
type ErrorPayload struct {
	Code      ErrorCode `json:"code"`
	Message   string    `json:"message"`
	NextStep  string    `json:"nextStep,omitzero"`
	Retryable bool      `json:"retryable"`
	Details   any       `json:"details,omitzero"`
}

// Payload returns the form of the error that leaves the process. It omits the cause.
func (e *Error) Payload() ErrorPayload {
	return ErrorPayload{Code: e.Code, Message: e.Message, NextStep: e.NextStep, Retryable: e.Code.Retryable(), Details: e.Details}
}
