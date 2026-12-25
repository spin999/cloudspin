// Package build turns a commit into an artifact that can be published.
package build

import (
	"context"
	"maps"
	"os"
	"slices"
	"strings"
	"time"

	"getspin/internal/artifact"
	"getspin/internal/domain"
	"getspin/internal/sandbox"
)

// Sandbox runs builds. *sandbox.Sandbox implements it.
type Sandbox interface {
	Prepare(ctx context.Context, inputs domain.BuildInputs, log func(sandbox.Stage, string)) (domain.BuildInputs, error)
	Build(ctx context.Context, req sandbox.Request) error
}

// Builder builds the projects of one developer.
type Builder struct {
	Sandbox Sandbox
	// LookupEnv reads the environment of the deploying machine, like os.LookupEnv.
	LookupEnv func(name string) (string, bool)
	Now       func() time.Time
}

// Request says what to build.
type Request struct {
	Repository string
	Commit     domain.CommitSHA
	// Config is the configuration in that commit.
	Config domain.Config
	Store  artifact.Store
	Log    func(stage sandbox.Stage, line string)
}

// Result is a stored artifact, with what the developer should know before publishing it.
type Result struct {
	artifact.Artifact
	Inputs   domain.BuildInputs
	Omitted  []string
	Warnings []string
	// Reused is true when an identical build was already stored.
	Reused bool
}

// Build returns the stored artifact for the commit, and builds it only when needed.
func (b Builder) Build(ctx context.Context, req Request) (Result, error) {
	inputs, secrets, err := b.resolve(req)
	if err != nil {
		return Result{}, err
	}
	if inputs, err = b.Sandbox.Prepare(ctx, inputs, req.Log); err != nil {
		return Result{}, err
	}
	// A stored artifact that is missing or damaged is simply built again.
	if stored, err := req.Store.Load(inputs.Fingerprint()); err == nil {
		return Result{Artifact: stored, Inputs: inputs, Reused: true}, nil
	}

	output, err := os.MkdirTemp("", "getspin-output-*")
	if err != nil {
		return Result{}, err
	}
	defer func() { _ = os.RemoveAll(output) }()
	if err := b.Sandbox.Build(ctx, sandbox.Request{
		Repository: req.Repository, Remote: req.Config.Source.Remote, Inputs: inputs, InstallSecrets: secrets, OutputDir: output, Log: req.Log,
	}); err != nil {
		return Result{}, err
	}
	inspected, err := artifact.Inspect(output, artifact.Spec{
		ProjectName: req.Config.Project.Name, Framework: req.Config.Project.Framework, Inputs: inputs, CreatedAt: b.Now(), Secrets: secrets,
	})
	if err != nil {
		return Result{}, err
	}
	stored, err := req.Store.Save(output, inspected.Manifest)
	return Result{Artifact: stored, Inputs: inputs, Omitted: inspected.Omitted, Warnings: inspected.Warnings}, err
}

// resolve takes values from the environment. It reports every missing one, before
// anything is built.
func (b Builder) resolve(req Request) (domain.BuildInputs, map[string]string, error) {
	build := req.Config.Build
	inputs := domain.BuildInputs{
		CommitSHA: req.Commit, ProjectRoot: req.Config.Project.Root, Runtime: build.Runtime, Install: build.Install,
		Command: build.Command, Output: build.Output, Network: build.Network, Env: make(map[string]string, len(build.Env)),
	}
	secrets := make(map[string]string, len(build.InstallSecrets))
	var missing []string
	for _, name := range slices.Sorted(maps.Keys(build.Env)) {
		variable := build.Env[name]
		if variable.Value != nil {
			inputs.Env[name] = *variable.Value
			continue
		}
		value, ok := b.LookupEnv(variable.FromEnv)
		if !ok {
			missing = append(missing, variable.FromEnv)
		}
		inputs.Env[name] = value
	}
	for _, name := range build.InstallSecrets {
		value, _ := b.LookupEnv(name)
		if value == "" {
			missing = append(missing, name)
		}
		secrets[name] = value
	}
	if len(missing) > 0 {
		return inputs, nil, &domain.Error{
			Code: domain.CodeBuildVariableMissing, Message: "These environment variables are not set: " + strings.Join(missing, ", ") + ".",
			NextStep: "Set them in this terminal and try again. " + domain.ConfigFile + " says that the build needs them.", Details: map[string]any{"missing": missing},
		}
	}
	return inputs, secrets, nil
}
