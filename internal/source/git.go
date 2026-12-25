package source

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"strings"

	"getspin/internal/command"
)

// repository runs Git in the developer's checkout. Except for fetching, it changes
// neither files, branches nor the index.
type repository struct {
	stream command.Streamer
	dir    string
}

// The developer's settings must not change the format of what is read here.
var settings = []string{"-c", "log.showSignature=false", "-c", "color.ui=false", "-c", "core.quotePath=false", "-c", "status.relativePaths=false", "-c", "gc.auto=0", "-c", "maintenance.auto=false"}

var environment = []string{
	"GIT_TERMINAL_PROMPT=0", // Fail instead of waiting for a password that nobody can type.
	"GIT_OPTIONAL_LOCKS=0",  // Do not get in the way of the developer's own Git commands.
	// For the unreferenced commit that landed creates. It is never published.
	"GIT_AUTHOR_NAME=getspin", "GIT_AUTHOR_EMAIL=getspin@localhost", "GIT_COMMITTER_NAME=getspin", "GIT_COMMITTER_EMAIL=getspin@localhost",
}

// run returns Git's output without the final line break. Its error holds what Git
// reported, which is for debugging only: it can contain addresses with logins.
func (r repository) run(ctx context.Context, args ...string) (string, error) {
	var out, problem bytes.Buffer
	err := r.stream.Stream(ctx, command.Cmd{
		Dir: r.dir, Program: "git", Args: append(append([]string{}, settings...), args...), Env: environment, Stdout: &out, Stderr: &problem,
	})
	if err != nil && ctx.Err() == nil {
		err = fmt.Errorf("git %s: %w: %s", args[0], err, strings.TrimSpace(problem.String()))
	}
	return strings.TrimSuffix(out.String(), "\n"), err
}

// ask runs a command that answers yes or no with exit code 0 or 1.
func (r repository) ask(ctx context.Context, args ...string) (string, bool, error) {
	out, err := r.run(ctx, args...)
	if exitCode(err) == 1 {
		return out, false, nil
	}
	return out, err == nil, err
}

func exitCode(err error) int {
	var exit *command.ExitError
	if errors.As(err, &exit) {
		return exit.Code
	}
	return 0
}
