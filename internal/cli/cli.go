// Package cli is the getspin command. It turns arguments and answers into calls to the
// engine, and results into text or JSON. It holds no deployment logic of its own.
package cli

import (
	"context"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"getspin/internal/answer"
	"getspin/internal/command"
	"getspin/internal/domain"
	"getspin/internal/engine"
	"getspin/internal/terminal"
)

// Prompter asks the developer. When they stop instead of answering, its methods return
// terminal.ErrStopped.
type Prompter interface {
	Confirm(ctx context.Context, question string) (bool, error)
	Choose(ctx context.Context, question string, choices []terminal.Choice) (string, error)
	Text(ctx context.Context, question, initial string) (string, error)
	Secret(ctx context.Context, question string) (string, error)
}

// Environment is everything the CLI needs from outside.
type Environment struct {
	Version string
	// Connect returns the engine. It is called only when a command runs, so that
	// getspin --help always works.
	Connect func() (engine.Engine, engine.ApprovalAuthority, error)
	Prompt  Prompter
	Runner  command.Runner
	// Streamer runs setup steps, whose output the developer sees.
	Streamer command.Streamer

	Dashboard Dashboard
	// WriteLink saves a page that leads to a private address, and returns its path.
	WriteLink func(address string) (string, error)
	// Answers lets the dashboard answer for a plan. It may be nil.
	Answers *answer.Desk

	// Stdin is read by the MCP server. Questions use Prompt.
	Stdin io.ReadCloser
	// Stdout receives only the result. Progress, questions and errors go to Stderr.
	Stdout, Stderr io.Writer
	Dir            string
	Platform       string
	Getenv         func(string) string

	// Terminal reports whether a person can answer questions.
	Terminal  bool
	Simulated bool
	Debug     bool
	// Wait pauses between status checks. It returns early when ctx is cancelled.
	Wait func(ctx context.Context, d time.Duration) error
}

// cancelled means the developer chose to stop. It is not a failure, but the requested
// work was not done.
type cancelled struct{ message string }

func (c cancelled) Error() string { return c.message }

var errCancelled = cancelled{"Cancelled. Nothing further was changed."}

// Run executes one command and returns the process exit code.
func Run(ctx context.Context, env Environment, args []string) domain.ExitCode {
	// Known before parsing, so that usage errors are also reported as JSON.
	flags := args
	if end := slices.Index(args, "--"); end >= 0 {
		flags = args[:end]
	}
	r := &runner{env: env, json: slices.Contains(flags, "--json")}
	root := r.rootCommand()
	root.SetArgs(args)
	err := root.ExecuteContext(ctx)
	if err != nil && !r.started {
		// Cobra reports only problems with the arguments before a command starts.
		err = &domain.Error{Code: domain.CodeInvalidInput, Message: err.Error(), NextStep: "Run getspin --help to see how to use it."}
	}
	return r.report(ctx, err)
}

// runner executes the chosen command and reports its result.
type runner struct {
	env     Environment
	json    bool
	started bool

	project        string
	nonInteractive bool
	noDashboard    bool
}

// result is what a command produces: data for --json, and text for people.
type result struct {
	data any
	text string
}

// session is what a running command works with.
type session struct {
	Environment
	engine    engine.Engine
	approvals engine.ApprovalAuthority
	// dir is the project directory, and root the repository that contains it.
	dir, root string
	// interactive is false for scripts. Nothing may then prompt, commit, or approve an
	// infrastructure change.
	interactive bool
	// autoDashboard is true until the dashboard was started, or if it should not be.
	autoDashboard bool
	followed      followed
}

func (s *session) info(text string) { fmt.Fprintln(s.Stderr, text) }

func (r *runner) execute(ctx context.Context, action func(context.Context, *session) (result, error)) error {
	r.started = true
	if r.env.Simulated {
		fmt.Fprintln(r.env.Stderr, "SIMULATION: nothing is built, pushed or deployed.")
	}
	s, err := r.newSession()
	if err != nil {
		return err
	}
	defer s.finish(ctx)
	out, err := action(ctx, s)
	if err != nil {
		return err
	}
	if r.json {
		return r.writeJSON(envelope{OK: true, Data: out.data})
	}
	_, err = fmt.Fprintln(r.env.Stdout, out.text)
	return err
}

func (r *runner) newSession() (*session, error) {
	dir := r.project
	if !filepath.IsAbs(dir) {
		dir = filepath.Join(r.env.Dir, dir)
	}
	if info, err := os.Stat(dir); err != nil || !info.IsDir() {
		return nil, domain.Errorf(domain.CodeInvalidInput, "The project directory does not exist.")
	}
	eng, approvals, err := r.env.Connect()
	if err != nil {
		return nil, err
	}
	return &session{
		Environment: r.env, engine: eng, approvals: approvals, dir: dir, root: repositoryRoot(dir),
		interactive: r.env.Terminal && !r.json && !r.nonInteractive, autoDashboard: r.wantsDashboard(),
	}, nil
}

// envelope is the single JSON document that every command prints with --json.
type envelope struct {
	OK        bool                 `json:"ok"`
	Data      any                  `json:"data,omitzero"`
	Error     *domain.ErrorPayload `json:"error,omitzero"`
	Cancelled bool                 `json:"cancelled,omitzero"`
	Simulated bool                 `json:"simulated,omitzero"`
}

func (r *runner) writeJSON(e envelope) error {
	e.Simulated = r.env.Simulated
	data, err := json.Marshal(e, json.Deterministic(true), jsontext.WithIndent("  "))
	if err != nil {
		return err
	}
	_, err = fmt.Fprintf(r.env.Stdout, "%s\n", data)
	return err
}

// report prints err, if any, and returns the exit code for it.
func (r *runner) report(ctx context.Context, err error) domain.ExitCode {
	if err == nil {
		return domain.ExitSuccess
	}
	if r.env.Debug {
		for cause := err; cause != nil; cause = errors.Unwrap(cause) {
			fmt.Fprintf(r.env.Stderr, "debug: %T: %v\n", cause, cause)
		}
	}
	if message, ok := cancellation(ctx, err); ok {
		if r.json {
			_ = r.writeJSON(envelope{Cancelled: true})
		} else {
			fmt.Fprintln(r.env.Stderr, message)
		}
		return domain.ExitCancelled
	}

	var known *domain.Error
	if !errors.As(err, &known) {
		// Unexpected errors may contain secrets, so their text is shown only on request.
		known = &domain.Error{Code: domain.CodeInternal, Message: "Something unexpected went wrong.", NextStep: "Set GETSPIN_DEBUG=1 to see the details."}
	}
	if r.json {
		_ = r.writeJSON(envelope{Error: new(known.Payload())})
	} else {
		printError(r.env.Stderr, known)
	}
	return known.Code.ExitCode()
}

func printError(w io.Writer, e *domain.Error) {
	fmt.Fprintf(w, "Error: %s\n", terminal.Clean(e.Message))
	if printed, ok := e.Details.(domain.ProgramOutput); ok {
		fmt.Fprintln(w, terminal.CleanBlock(printed.Output))
	}
	if e.NextStep == "" {
		return
	}
	label := "Next: "
	for line := range strings.SplitSeq(e.NextStep, "\n") {
		fmt.Fprintf(w, "%s%s\n", label, terminal.Clean(line))
		label = "      "
	}
}

// cancellation reports whether the developer stopped the command, and what to tell them.
func cancellation(ctx context.Context, err error) (string, bool) {
	var c cancelled
	switch {
	case errors.As(err, &c):
		return c.message, true
	case errors.Is(err, terminal.ErrStopped):
		return errCancelled.message, true
	case ctx.Err() != nil:
		// A deployment may already have changed something, so do not claim otherwise.
		return "Interrupted. Run getspin status to see what is live.", true
	}
	return "", false
}
