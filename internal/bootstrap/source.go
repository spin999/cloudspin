package bootstrap

import (
	"cmp"
	"context"

	"getspin/internal/config"
	"getspin/internal/engine"
	"getspin/internal/workspace"
)

// sourceStatus answers CheckSource from the real repository. It cannot say what is live
// until releases are recorded.
type sourceStatus struct{ checks engine.SourceChecks }

func (s sourceStatus) CheckSource(ctx context.Context, in engine.SourceInput) (engine.SourceStatus, error) {
	if err := in.Validate(); err != nil {
		return engine.SourceStatus{}, err
	}
	cfg, err := config.Load(workspace.ConfigPath(in.ProjectRoot))
	if err != nil {
		return engine.SourceStatus{}, err
	}
	report, err := s.checks.Inspect(ctx, engine.SourceLocation{
		ProjectRoot: in.ProjectRoot, Remote: cfg.Source.Remote, Branch: cmp.Or(in.Branch, cfg.Source.Branch),
	})
	return engine.SourceStatus{Report: report}, err
}
