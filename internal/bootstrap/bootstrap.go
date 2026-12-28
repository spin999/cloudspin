// Package bootstrap chooses the implementations behind the engine contract. It is the
// only place that knows which parts of getSpin are real, unfinished or simulated.
package bootstrap

import (
	"context"
	"strings"

	"getspin/internal/analyzer"
	"getspin/internal/awscloud"
	"getspin/internal/command"
	"getspin/internal/domain"
	"getspin/internal/engine"
	"getspin/internal/simulation"
	"getspin/internal/source"
)

// Values of GETSPIN_SIMULATE.
const (
	scenarioSuccess           = "success"
	scenarioRelease           = "release"
	scenarioLocalChanges      = "local-changes"
	scenarioBranchMoved       = "branch-moved"
	scenarioVerificationFails = "verification-fails"
)

func scenarios() string {
	return strings.Join([]string{scenarioSuccess, scenarioRelease, scenarioLocalChanges, scenarioBranchMoved, scenarioVerificationFails}, ", ")
}

// New returns the engine and the authority that records approvals for it. Project
// analysis is always real, and so are the source and cloud login checks outside a simulation. Everything else fails, or is simulated when scenario is set.
func New(scenario string) (engine.Engine, engine.ApprovalAuthority, error) {
	if scenario == "" {
		return developmentEngine{
			sourceStatus: sourceStatus{source.Git{Stream: command.Exec{}}},
			cloudAuth:    cloudAuth{awscloud.Adapter()},
		}, unfinishedApprovals{}, nil
	}
	source := &simulation.Source{Report: simulation.SampleReport()}
	options := simulation.Options{Source: source}
	switch scenario {
	case scenarioSuccess:
	case scenarioRelease:
		options.Plan = new(simulation.SampleReleasePlan())
	case scenarioLocalChanges:
		source.Report.Changes = []domain.LocalChange{
			{Path: "src/App.tsx", Status: domain.ChangeModified},
			{Path: "src/Banner.tsx", Status: domain.ChangeUntracked},
		}
	case scenarioBranchMoved:
		source.Moved = true
	case scenarioVerificationFails:
		options.Plan, options.VerificationFails = new(simulation.SampleReleasePlan()), true
	default:
		return nil, nil, domain.Errorf(domain.CodeInvalidInput, "GETSPIN_SIMULATE must be one of: %s.", scenarios())
	}
	simulated := simulation.New(options)
	return simulatedEngine{simulated}, simulated.Approvals, nil
}

type developmentEngine struct {
	analyzer.Analyzer
	sourceStatus
	cloudAuth
	unfinished
}

// simulatedEngine replaces the simulated analysis with the real one.
type simulatedEngine struct {
	engine.Engine
}

func (simulatedEngine) AnalyzeProject(ctx context.Context, projectRoot string) (domain.ProjectSpec, error) {
	return analyzer.Analyzer{}.AnalyzeProject(ctx, projectRoot)
}
