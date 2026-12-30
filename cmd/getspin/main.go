// Command getspin builds an application in a sandbox and deploys it to the developer's
// own cloud account.
package main

import (
	"context"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"runtime"
	"syscall"
	"time"

	"golang.org/x/term"

	"getspin/internal/answer"
	"getspin/internal/bootstrap"
	"getspin/internal/cli"
	"getspin/internal/command"
	"getspin/internal/dashboard"
	"getspin/internal/domain"
	"getspin/internal/engine"
	"getspin/internal/presence"
	"getspin/internal/state"
	"getspin/internal/terminal"
)

// version is set by the release build.
var version = "development"

func main() { os.Exit(int(run())) }

func run() domain.ExitCode {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	// After the first Ctrl+C, a second one ends the process at once.
	context.AfterFunc(ctx, stop)

	dir, err := os.Getwd()
	if err != nil {
		fmt.Fprintln(os.Stderr, "Error: the current directory cannot be read.")
		return domain.ExitInternal
	}
	scenario := os.Getenv("GETSPIN_SIMULATE")
	home, err := os.UserHomeDir()
	if err != nil {
		fmt.Fprintln(os.Stderr, "Error: the home directory cannot be found.")
		return domain.ExitInternal
	}
	records := filepath.Join(home, ".getspin")
	simulations := records + "-simulation"
	executable, err := os.Executable()
	if err != nil {
		fmt.Fprintln(os.Stderr, "Error: the getspin program cannot be found.")
		return domain.ExitInternal
	}
	answers := &answer.Desk{Dir: filepath.Join(records, "answers"), Presence: func(ctx context.Context) answer.Confirm {
		return presence.Find(ctx, runtime.GOOS, command.Exec{})
	}}
	board := dashboard.Control{Dir: records, Answers: *answers, Version: version, Executable: executable, Sources: func() ([]dashboard.Source, error) {
		deployed, err := state.NewStore(records)
		if err != nil {
			return nil, err
		}
		simulated, err := state.NewStore(simulations)
		return []dashboard.Source{{Store: deployed}, {Store: simulated, Simulated: true}}, err
	}}
	return cli.Run(ctx, cli.Environment{
		Version: version,
		Connect: func() (engine.Engine, engine.ApprovalAuthority, error) {
			return bootstrap.New(bootstrap.Options{Scenario: scenario, Records: records, Simulations: simulations, Version: version})
		},
		Dashboard: board,
		Answers:   answers,
		WriteLink: board.WriteLink,
		Prompt:    terminal.NewPrompt(os.Stdin, os.Stderr),
		Runner:    command.Exec{},
		Streamer:  command.Exec{},
		Stdin:     os.Stdin,
		Stdout:    os.Stdout,
		Stderr:    os.Stderr,
		Dir:       dir,
		Platform:  runtime.GOOS,
		Getenv:    os.Getenv,
		Terminal:  term.IsTerminal(int(os.Stdin.Fd())) && term.IsTerminal(int(os.Stderr.Fd())),
		Simulated: scenario != "",
		Debug:     os.Getenv("GETSPIN_DEBUG") != "",
		Wait:      waiter(scenario != ""),
	}, os.Args[1:])
}

// waiter returns a pause that ends early on cancellation. Simulations do not need to
// wait for anything real.
func waiter(simulated bool) func(context.Context, time.Duration) error {
	// Slow enough to follow the stages.
	const simulatedPause = time.Second
	return func(ctx context.Context, d time.Duration) error {
		if simulated {
			d = min(d, simulatedPause)
		}
		timer := time.NewTimer(d)
		defer timer.Stop()
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-timer.C:
			return nil
		}
	}
}
