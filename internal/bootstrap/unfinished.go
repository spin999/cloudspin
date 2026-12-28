package bootstrap

import (
	"context"

	"getspin/internal/domain"
	"getspin/internal/engine"
)

// unfinished refuses every operation that is not built yet, so that nothing can look
// deployed when it is not. Replace its methods as the real parts arrive.
type unfinished struct{}

func notAvailable(what string) error {
	return &domain.Error{
		Code: domain.CodeInternal, Message: what + " is not available in this development version of getSpin.",
		NextStep: "To try the command without Git or AWS, set GETSPIN_SIMULATE to one of: " + scenarios() + ".",
	}
}

func refuse[T any]() (T, error) {
	var none T
	return none, notAvailable("This command")
}

func (unfinished) ListCloudProviders(context.Context) ([]engine.CloudProvider, error) {
	return refuse[[]engine.CloudProvider]()
}
func (unfinished) CheckCloudAuth(context.Context, string) (engine.CloudAuth, error) {
	return refuse[engine.CloudAuth]()
}
func (unfinished) CreatePlan(context.Context, engine.CreatePlanInput) (domain.DeploymentID, error) {
	return refuse[domain.DeploymentID]()
}
func (unfinished) Plan(context.Context, string, domain.PlanID) (domain.DeploymentPlan, error) {
	return refuse[domain.DeploymentPlan]()
}
func (unfinished) StartDeployment(context.Context, string, domain.PlanID) (domain.DeploymentID, error) {
	return refuse[domain.DeploymentID]()
}
func (unfinished) ResolveBranchMove(context.Context, string, domain.DeploymentID, engine.BranchDecision) (domain.DeploymentStatus, error) {
	return refuse[domain.DeploymentStatus]()
}
func (unfinished) DeploymentStatus(context.Context, string, domain.DeploymentID) (domain.DeploymentStatus, error) {
	return refuse[domain.DeploymentStatus]()
}
func (unfinished) DeploymentLogs(context.Context, engine.LogsInput) (engine.Logs, error) {
	return refuse[engine.Logs]()
}
func (unfinished) ListReleases(context.Context, string) ([]domain.Release, error) {
	return refuse[[]domain.Release]()
}
func (unfinished) Rollback(context.Context, string, domain.ReleaseID) (domain.DeploymentID, error) {
	return refuse[domain.DeploymentID]()
}
func (unfinished) Destroy(context.Context, string) (domain.DeploymentID, error) {
	return refuse[domain.DeploymentID]()
}
func (unfinished) ClearStaleLock(context.Context, string) (bool, error) { return refuse[bool]() }
func (unfinished) ExportState(context.Context, engine.BackupInput) error {
	return notAvailable("This command")
}
func (unfinished) ImportState(context.Context, engine.BackupInput) ([]string, error) {
	return refuse[[]string]()
}
