package bootstrap

import (
	"context"

	"getspin/internal/config"
	"getspin/internal/engine"
	"getspin/internal/workspace"
)

type cloudAuth struct{ adapter engine.CloudAdapter }

func (c cloudAuth) CheckCloudAuth(ctx context.Context, projectRoot string) (engine.CloudAuth, error) {
	if err := engine.ValidateRoot(projectRoot); err != nil {
		return engine.CloudAuth{}, err
	}
	cfg, err := config.Load(workspace.ConfigPath(projectRoot))
	if err != nil {
		return engine.CloudAuth{}, err
	}
	return c.adapter.Identity.Identify(ctx, engine.NewCloudTarget(cfg))
}
