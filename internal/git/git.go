// Package git runs Git commands in the developer's repository.
package git

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"strings"

	"getspin/internal/command"
)

// The developer's settings must not change the format of what is read, or start
// maintenance in the middle of an operation.
var settings = []string{"-c", "log.showSignature=false", "-c", "color.ui=false", "-c", "core.quotePath=false", "-c", "status.relativePaths=false", "-c", "gc.auto=0", "-c", "maintenance.auto=false"}

// Repo is a checkout. Its commands use the developer's own login, identity, hooks and
// signing, except where Env says otherwise.
type Repo struct {
	Stream command.Streamer
	Dir    string
	Env    []string
}

// With returns the same repository with more environment variables.
func (r Repo) With(env ...string) Repo {
	r.Env = append(append([]string{}, r.Env...), env...)
	return r
}

// stream runs Git with its input and output connected.
func (r Repo) stream(ctx context.Context, in io.Reader, out, problem io.Writer, args []string) error {
	return r.Stream.Stream(ctx, command.Cmd{
		Dir: r.Dir, Program: "git", Args: append(append([]string{}, settings...), args...),
		// Fail instead of waiting for a password that nobody can type.
		Env: append([]string{"GIT_TERMINAL_PROMPT=0"}, r.Env...), Stdin: in, Stdout: out, Stderr: problem,
	})
}

// Run returns Git's output without the final line break. Its error holds what Git
// reported, which is for debugging only: it can contain addresses with logins.
func (r Repo) Run(ctx context.Context, args ...string) (string, error) {
	return r.Feed(ctx, nil, args...)
}

// Feed is Run with standard input.
func (r Repo) Feed(ctx context.Context, in io.Reader, args ...string) (string, error) {
	var out bytes.Buffer
	err := r.Read(ctx, in, &out, args...)
	return strings.TrimSuffix(out.String(), "\n"), err
}

// Read is Feed for output that is too long to keep.
func (r Repo) Read(ctx context.Context, in io.Reader, out io.Writer, args ...string) error {
	var problem bytes.Buffer
	err := r.stream(ctx, in, out, &problem, args)
	if err != nil && ctx.Err() == nil {
		err = fmt.Errorf("git %s: %w: %s", args[0], err, strings.TrimSpace(problem.String()))
	}
	return err
}

// Ask runs a command that answers yes or no with exit code 0 or 1.
func (r Repo) Ask(ctx context.Context, args ...string) (string, bool, error) {
	out, err := r.Run(ctx, args...)
	if ExitCode(err) == 1 {
		return out, false, nil
	}
	return out, err == nil, err
}

// Report runs a command that may run the developer's hooks. It returns everything that
// was printed, on both outputs.
func (r Repo) Report(ctx context.Context, in io.Reader, args ...string) (string, error) {
	printed := &tail{limit: 64 << 10}
	// The same writer for both, so that os/exec keeps the lines in order.
	err := r.stream(ctx, in, printed, printed, args)
	return string(printed.kept), err
}

// tail keeps the last limit bytes, because a failing hook says why at the end.
type tail struct {
	kept  []byte
	limit int
}

func (t *tail) Write(p []byte) (int, error) {
	t.kept = append(t.kept, p...)
	if extra := len(t.kept) - t.limit; extra > 0 {
		t.kept = append(t.kept[:0], t.kept[extra:]...)
	}
	return len(p), nil
}

// ExitCode returns the exit code in err, or 0 when Git did not run to its end.
func ExitCode(err error) int {
	var exit *command.ExitError
	if errors.As(err, &exit) {
		return exit.Code
	}
	return 0
}
