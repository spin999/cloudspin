// Package bootstrap chooses the implementations behind the engine contract. It is the
// only place that knows which parts of getSpin are real or simulated.
package bootstrap

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"time"

	"getspin/internal/analyzer"
	"getspin/internal/approval"
	"getspin/internal/awscloud"
	"getspin/internal/build"
	"getspin/internal/command"
	"getspin/internal/domain"
	"getspin/internal/engine"
	"getspin/internal/infrastructure"
	"getspin/internal/orchestrator"
	"getspin/internal/pullrequest"
	"getspin/internal/sandbox"
	"getspin/internal/simulation"
	"getspin/internal/source"
	"getspin/internal/state"
	"getspin/internal/verify"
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

type Options struct {
	Scenario    string
	Records     string
	Simulations string
	Version     string
}

func New(o Options) (engine.Engine, engine.ApprovalAuthority, error) {
	scenario, records := o.Scenario, o.Simulations
	if scenario == "" {
		return deployEngine(o)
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

type realEngine struct {
	analyzer.Analyzer
	cloudAuth
	*pullrequest.Service
	*orchestrator.Engine
}

func deployEngine(o Options) (engine.Engine, engine.ApprovalAuthority, error) {
	if o.Records == "" {
		return nil, nil, domain.Errorf(domain.CodeInternal, "getSpin has no folder for its records.")
	}
	store, err := state.NewStore(o.Records)
	if err != nil {
		return nil, nil, err
	}
	checks := source.Git{Stream: command.Exec{}}
	memory := approval.New(time.Now, approval.RandomID)
	approvals := orchestrator.Approvals{Store: store, Memory: memory, Now: time.Now, NewID: approval.RandomID}
	tools := filepath.Join(o.Records, "tools")
	tofu := infrastructure.PinnedTofu(tools)
	adapter := awscloud.Adapter()
	return realEngine{
		cloudAuth: cloudAuth{adapter},
		Service:   pullrequest.New(command.Exec{}, checks, approvals, time.Now),
		Engine: &orchestrator.Engine{
			Store: store, Source: checks, Cloud: adapter, Approvals: approvals,
			Builder:  build.Builder{Sandbox: sandbox.New(command.Exec{}, sandbox.DefaultLimits()), LookupEnv: os.LookupEnv, Now: time.Now},
			Verifier: verify.Default(),
			Tofu: func(dir string) engine.Infrastructure {
				return infrastructure.Runner{
					Tofu: tofu, Module: adapter.Module, PluginCache: filepath.Join(tools, "providers"), Exec: command.Exec{},
					Folder: func(engine.CloudTarget) (string, error) { return dir, nil },
				}
			},
			Now: time.Now, NewID: approval.RandomID, Version: o.Version, OpenTofu: tofu.Version,
		},
	}, approvals, nil
}

// simulatedEngine replaces the simulated analysis with the real one.
type simulatedEngine struct {
	engine.Engine
}

func (simulatedEngine) AnalyzeProject(ctx context.Context, projectRoot string) (domain.ProjectSpec, error) {
	return analyzer.Analyzer{}.AnalyzeProject(ctx, projectRoot)
}
