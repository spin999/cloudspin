package cli

import (
	"context"
	"strings"

	"github.com/spf13/cobra"

	"getspin/internal/command"
	"getspin/internal/domain"
	"getspin/internal/present"
	"getspin/internal/setup"
)

const runtimeReady = "Ready to build. The container runtime is running."

func (r *runner) setupCommand() *cobra.Command {
	return r.newCommand("setup", "Install or start what getSpin needs to build", cobra.NoArgs,
		func(ctx context.Context, s *session, _ []string) (result, error) {
			changed, err := s.setUp(ctx)
			return result{data: map[string]any{"ready": true, "changed": changed}, text: runtimeReady}, err
		})
}

// setUp gets a container runtime running. It runs nothing without the developer's
// agreement, so a script only learns what is missing.
func (s *session) setUp(ctx context.Context) (changed bool, err error) {
	planner := setup.NewPlanner(s.Runner, s.Platform)
	plan, err := planner.Plan(ctx)
	if err != nil || plan.Ready {
		return false, err
	}
	if len(plan.Steps) == 0 {
		return false, unavailable(plan.Problem, strings.Join(plan.Manual, "\n"))
	}
	if !s.interactive {
		return false, unavailable(plan.Problem, "Run getspin setup in a terminal.")
	}
	agreed, err := s.askToSetUp(ctx, plan)
	if err != nil {
		return false, err
	}
	if !agreed {
		return false, cancelled{"Cancelled. Nothing was installed or started."}
	}

	for _, step := range plan.Steps {
		if err := s.runSetupStep(ctx, step); err != nil {
			return true, err
		}
	}
	ready, err := planner.AwaitReady(ctx, s.Wait)
	if err == nil && !ready {
		err = unavailable("The container runtime did not become ready.", "Check it for messages, then run getspin setup again.")
	}
	return true, err
}

func (s *session) askToSetUp(ctx context.Context, plan setup.Plan) (bool, error) {
	var p present.Page
	p.Line("%s", plan.Problem)
	p.Line("getSpin will:")
	for _, step := range plan.Steps {
		p.Line("  %s", step.Purpose)
		p.Line("      %s", step)
	}
	s.info(p.String())
	return s.Prompt.Confirm(ctx, "Continue?")
}

func (s *session) runSetupStep(ctx context.Context, step setup.Step) error {
	err := s.Streamer.Stream(ctx, command.Cmd{Program: step.Program, Args: step.Args, Stdout: s.Stderr, Stderr: s.Stderr})
	if err == nil {
		return nil
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	return &domain.Error{
		Code: domain.CodeSandboxUnavailable, Message: "This step failed: " + step.String(),
		NextStep: "Read the messages above, fix the problem, and run getspin setup again.", Err: err,
	}
}

func unavailable(problem, next string) error {
	return &domain.Error{Code: domain.CodeSandboxUnavailable, Message: problem, NextStep: next}
}
