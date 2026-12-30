package engine

import (
	"context"
	"io/fs"

	"getspin/internal/domain"
)

type CloudTarget struct {
	domain.PlanTarget
	Project     string
	Environment string
	Routing     domain.Routing
	Framework   domain.Framework
}

func NewCloudTarget(cfg domain.Config) CloudTarget {
	return CloudTarget{
		PlanTarget:  domain.PlanTarget{Provider: cfg.Target.Provider, AccountID: cfg.Target.AccountID, Region: cfg.Target.Region},
		Project:     cfg.Project.Name,
		Environment: domain.EnvironmentProduction,
		Routing:     cfg.Target.Routing,
		Framework:   cfg.Project.Framework,
	}
}

type CloudIdentity interface {
	Identify(ctx context.Context, target CloudTarget) (CloudAuth, error)
	MissingPermissions(ctx context.Context, target CloudTarget, actions []string) ([]string, error)
}

type CloudAdapter struct {
	Provider domain.Provider
	Services []string
	Identity CloudIdentity
	Module   InfrastructureModule
	Releases ReleaseStore
	Pointer  LivePointer
	Finder   ResourceFinder
}

type InfrastructureModule interface {
	Module(target CloudTarget) (Module, error)
}

type Module struct {
	Files              fs.FS
	Version            string
	Variables          map[string]string
	SetupPermissions   []string
	ReleasePermissions []string
}

type Infrastructure interface {
	Plan(ctx context.Context, target CloudTarget, purpose PlanPurpose) (InfrastructurePlan, error)
	Apply(ctx context.Context, target CloudTarget, plan InfrastructurePlan) (Site, error)
	Site(ctx context.Context, target CloudTarget) (Site, error)
}

type PlanPurpose string

const (
	PlanToApply   PlanPurpose = "apply"
	PlanToDestroy PlanPurpose = "destroy"
)

func (p PlanPurpose) Valid() bool { return p == PlanToApply || p == PlanToDestroy }

type InfrastructurePlan struct {
	PlanID  domain.PlanID
	Hash    string
	Changes []domain.ResourceChange
	Drift   []domain.ResourceChange
}

type Site struct {
	URL     string
	Outputs map[string]string
}

type ArtifactFiles struct {
	Dir      string
	Manifest domain.ArtifactManifest
}

type ReleaseStore interface {
	Upload(ctx context.Context, site Site, id domain.ReleaseID, files ArtifactFiles, progress func(uploaded, total int64)) error
	Manifest(ctx context.Context, site Site, id domain.ReleaseID) (domain.ArtifactManifest, error)
	Releases(ctx context.Context, site Site) ([]domain.ReleaseID, error)
	Delete(ctx context.Context, site Site, id domain.ReleaseID, keep []domain.ArtifactManifest) error
}

type LiveRelease struct {
	ReleaseID domain.ReleaseID
	Version   string
}

type LivePointer interface {
	Read(ctx context.Context, site Site) (LiveRelease, error)
	Write(ctx context.Context, site Site, to domain.ReleaseID, ifVersion string) error
}

type CloudResource struct {
	Type string `json:"type"`
	ID   string `json:"id"`
}

type ResourceFinder interface {
	Managed(ctx context.Context, target CloudTarget) ([]CloudResource, error)
	Types() []string
}
