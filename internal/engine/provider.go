package engine

import (
	"context"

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
}
