package bootstrap

import (
	"context"

	"getspin/internal/engine"
	"getspin/internal/source"
)

// sourceStatus answers CheckSource from the real repository. It cannot say what is live
// until releases are recorded.
type sourceStatus struct{ checks engine.SourceChecks }

func (s sourceStatus) CheckSource(ctx context.Context, in engine.SourceInput) (engine.SourceStatus, error) {
	at, err := source.Locate(in)
	if err != nil {
		return engine.SourceStatus{}, err
	}
	report, err := s.checks.Inspect(ctx, at)
	return engine.SourceStatus{Report: report}, err
}
