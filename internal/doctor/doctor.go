// Package doctor checks that a machine is ready to use getSpin. It changes nothing.
package doctor

import (
	"context"
	"errors"
	"strings"
	"sync"

	"getspin/internal/command"
	"getspin/internal/config"
	"getspin/internal/domain"
	"getspin/internal/workspace"
)

type Status string

const (
	OK      Status = "ok"
	Warning Status = "warning"
	Failed  Status = "failed"
)

// Check is the result of one check. Fix says how to resolve a problem.
type Check struct {
	Name    string `json:"name"`
	Status  Status `json:"status"`
	Message string `json:"message"`
	Fix     string `json:"fix,omitzero"`
}

// Doctor runs the checks. Program output is never shown, because it could contain credentials.
type Doctor struct {
	Runner command.Runner
	// Platform is the operating system, as in runtime.GOOS.
	Platform string
}

// Run checks the machine and the project in dir.
func (d Doctor) Run(ctx context.Context, dir string) []Check {
	checks := []func(context.Context, string) Check{d.system, d.git, d.container, d.gitHub, d.aws, configuration}
	results := make([]Check, len(checks))
	var wg sync.WaitGroup
	for i, check := range checks {
		wg.Go(func() { results[i] = check(ctx, dir) })
	}
	wg.Wait()
	return results
}

func (d Doctor) system(context.Context, string) Check {
	const name = "Operating system"
	if d.Platform == "darwin" || d.Platform == "linux" {
		return Check{Name: name, Status: OK, Message: d.Platform}
	}
	return Check{name, Failed, d.Platform + " is not supported", "Use macOS, Linux, or Windows through WSL2."}
}

func (d Doctor) git(ctx context.Context, dir string) Check {
	const name = "Git"
	if _, err := d.Runner.Run(ctx, dir, "git", "--version"); err != nil {
		return Check{name, Failed, "Git is not available", "Install Git."}
	}
	if _, found := workspace.RepositoryRoot(dir); !found {
		return Check{name, Failed, "This directory is not in a Git repository", "Run getSpin inside your project's repository."}
	}
	if remotes, err := d.Runner.Run(ctx, dir, "git", "remote"); err != nil || strings.TrimSpace(remotes) == "" {
		return Check{name, Failed, "The repository has no usable remote", "Add a remote and push the branch you want to deploy."}
	}
	return Check{Name: name, Status: OK, Message: "Repository with a remote"}
}

func (d Doctor) container(ctx context.Context, dir string) Check {
	const name = "Build sandbox"
	version, err := d.Runner.Run(ctx, dir, "docker", "info", "--format", "{{.ServerVersion}}")
	switch {
	case errors.Is(err, command.ErrNotInstalled):
		return Check{name, Failed, "Docker is not installed", "Install Docker or a runtime that provides the docker command."}
	case err != nil || strings.TrimSpace(version) == "":
		return Check{name, Failed, "Docker is installed but not responding", "Start Docker and try again."}
	}
	return Check{Name: name, Status: OK, Message: "Docker is running"}
}

func (d Doctor) gitHub(ctx context.Context, dir string) Check {
	const (
		name = "GitHub CLI"
		why  = "Needed only to open pull requests for you. "
	)
	_, err := d.Runner.Run(ctx, dir, "gh", "auth", "status")
	switch {
	case errors.Is(err, command.ErrNotInstalled):
		return Check{name, Warning, "Not installed", why + "Install the GitHub CLI, then run gh auth login."}
	case err != nil:
		return Check{name, Warning, "Not signed in", why + "Run gh auth login."}
	}
	return Check{Name: name, Status: OK, Message: "Signed in"}
}

func (d Doctor) aws(ctx context.Context, dir string) Check {
	const (
		name = "AWS login"
		how  = " in with aws login or aws sso login. Set AWS_PROFILE if you use a named profile."
	)
	account, err := d.Runner.Run(ctx, dir, "aws", "sts", "get-caller-identity", "--query", "Account", "--output", "text")
	account = strings.TrimSpace(account)
	switch {
	case errors.Is(err, command.ErrNotInstalled):
		return Check{name, Failed, "The AWS CLI is not installed", "Install the AWS CLI, then sign" + how}
	case err != nil || !domain.ValidAccountID(account):
		return Check{name, Failed, "No working AWS login was found", "Sign" + how}
	}
	return Check{Name: name, Status: OK, Message: "Signed in to account " + account}
}

func configuration(_ context.Context, dir string) Check {
	const name = "Configuration"
	_, err := config.Load(workspace.ConfigPath(dir))
	switch {
	case err == nil:
		return Check{Name: name, Status: OK, Message: domain.ConfigFile + " is valid"}
	case domain.HasCode(err, domain.CodeConfigMissing):
		return Check{name, Warning, domain.ConfigFile + " does not exist yet", "Run getspin init."}
	}
	return Check{name, Failed, err.Error(), "Fix " + domain.ConfigFile + "."}
}
