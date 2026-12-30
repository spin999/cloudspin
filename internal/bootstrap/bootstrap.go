// Package bootstrap chooses the implementations behind the engine contract. It is the
// only place that knows which parts of getSpin are real, unfinished or simulated.
package bootstrap

import (
	"context"
	"strings"
	"time"

	"getspin/internal/analyzer"
	"getspin/internal/approval"
	"getspin/internal/awscloud"
	"getspin/internal/command"
	"getspin/internal/domain"
	"getspin/internal/engine"
	"getspin/internal/pullrequest"
	"getspin/internal/simulation"
	"getspin/internal/source"
	"getspin/internal/state"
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
// analysis is always real. Outside a simulation, so are the source check, the cloud login
// check and pull requests, and everything else fails. A simulation is recorded in the state
// folder records, unless that is empty.
func New(scenario, records string) (engine.Engine, engine.ApprovalAuthority, error) {
	if scenario == "" {
		checks := source.Git{Stream: command.Exec{}}
		approvals := approval.New(time.Now, approval.RandomID)
		return developmentEngine{
			sourceStatus: sourceStatus{checks},
			cloudAuth:    cloudAuth{awscloud.Adapter()},
			Service:      pullrequest.New(command.Exec{}, checks, approvals, time.Now),
		}, approvals, nil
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
	if records == "" {
		simulated := simulation.New(options)
		return simulatedEngine{simulated}, simulated.Approvals, nil
	}
	store, err := state.NewStore(records)
	if err != nil {
		return nil, nil, err
	}
	options.NewID = approval.RandomID
	simulated := simulation.New(options)
	return simulatedEngine{simulation.NewRecorder(simulated, store)}, simulated.Approvals, nil
}

type developmentEngine struct {
	analyzer.Analyzer
	sourceStatus
	cloudAuth
	*pullrequest.Service
	unfinished
}

// simulatedEngine replaces the simulated analysis with the real one.
type simulatedEngine struct {
	engine.Engine
}

func (simulatedEngine) AnalyzeProject(ctx context.Context, projectRoot string) (domain.ProjectSpec, error) {
	return analyzer.Analyzer{}.AnalyzeProject(ctx, projectRoot)
}
