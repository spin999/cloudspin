package engine

// Access says what an operation can change.
type Access string

const (
	AccessRead Access = "read"
	// AccessLocalWrite changes only this machine.
	AccessLocalWrite Access = "local_write"
	// AccessWrite and AccessDestructive change Git or the cloud, and need human approval.
	AccessWrite       Access = "write"
	AccessDestructive Access = "destructive"
)

// OperationInfo describes one method of Engine to the MCP server.
type OperationInfo struct {
	Method string
	Access Access
	// Tool is the MCP tool name. Empty means the operation is available only in the CLI.
	Tool string
}

// Operations returns every method of Engine. A test keeps it complete.
func Operations() []OperationInfo {
	return []OperationInfo{
		{"AnalyzeProject", AccessRead, "analyze_project"},
		{"ListCloudProviders", AccessRead, "list_cloud_providers"},
		{"CheckCloudAuth", AccessRead, "check_cloud_auth"},
		{"CheckSource", AccessRead, "check_source"},
		{"OpenPullRequest", AccessWrite, "open_pull_request"},
		{"PullRequestStatus", AccessRead, "get_pull_request_status"},
		{"MergePullRequest", AccessWrite, "merge_pull_request"},
		{"CreatePlan", AccessLocalWrite, "create_deployment_plan"},
		{"Plan", AccessRead, "get_deployment_plan"},
		{"StartDeployment", AccessWrite, "start_deployment"},
		{"ResolveBranchMove", AccessWrite, "resolve_branch_move"},
		{"DeploymentStatus", AccessRead, "get_deployment_status"},
		{"DeploymentLogs", AccessRead, "get_deployment_logs"},
		{"ListReleases", AccessRead, "list_releases"},
		{"Rollback", AccessWrite, "rollback_deployment"},
		{"Destroy", AccessDestructive, "destroy_project_resources"},
		{"ClearStaleLock", AccessLocalWrite, ""},
		{"ExportState", AccessLocalWrite, ""},
		{"ImportState", AccessLocalWrite, ""},
	}
}
