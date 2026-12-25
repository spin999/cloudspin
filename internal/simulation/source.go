package simulation

import (
	"context"

	"getspin/internal/domain"
	"getspin/internal/engine"
)

// Source implements engine.SourceChecks, so that the orchestrator can be built before
// the real Git code exists.
type Source struct {
	Report domain.SourceReport
	// Moved makes the branch appear to move while a build runs.
	Moved bool
}

var _ engine.SourceChecks = (*Source)(nil)

func (s *Source) Inspect(context.Context, engine.SourceLocation) (domain.SourceReport, error) {
	return s.Report, nil
}

func (s *Source) CheckBranch(_ context.Context, _ engine.SourceLocation, built domain.CommitSHA) (domain.BranchCheck, error) {
	if s.Moved {
		return domain.BranchCheck{BuiltCommit: built, Head: NewerCommit().SHA, NewCommits: []domain.Commit{NewerCommit()}}, nil
	}
	return domain.BranchCheck{BuiltCommit: built, Head: built}, nil
}
