// Package command runs other programs, such as git and docker.
package command

import (
	"bytes"
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"time"
)

// ErrNotInstalled is returned when the program cannot be found.
var ErrNotInstalled = errors.New("program is not installed")

const (
	defaultTimeout = 15 * time.Second
	maxOutput      = 1 << 20
	// waitDelay bounds how long to wait for output pipes that a grandchild keeps open.
	waitDelay = 2 * time.Second
)

// Runner runs a program and returns its standard output.
type Runner interface {
	Run(ctx context.Context, dir, program string, args ...string) (string, error)
}

// Exec runs real programs, without a shell, for short checks.
type Exec struct{}

// Run returns an error when the program fails or takes too long. The error does not
// include the program's output, which could contain credentials.
func (Exec) Run(ctx context.Context, dir, program string, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, defaultTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, program, args...)
	cmd.Dir = dir
	cmd.WaitDelay = waitDelay
	out := &limitedBuffer{limit: maxOutput}
	cmd.Stdout = out
	err := cmd.Run()
	if errors.Is(err, exec.ErrNotFound) {
		return "", ErrNotInstalled
	}
	return out.kept.String(), err
}

// limitedBuffer keeps the first limit bytes and discards the rest. It does not embed
// bytes.Buffer, whose ReadFrom method would let io.Copy go past the limit.
type limitedBuffer struct {
	kept  bytes.Buffer
	limit int
}

func (b *limitedBuffer) Write(p []byte) (int, error) {
	b.kept.Write(p[:min(len(p), b.limit-b.kept.Len())])
	return len(p), nil
}

// Cmd is a program to run with its input and output connected.
type Cmd struct {
	Dir     string
	Program string
	Args    []string
	// Env is added to getSpin's own environment. Use it, not Args, for secrets: other
	// users of the machine can see the arguments of a program.
	Env            []string
	Stdin          io.Reader
	Stdout, Stderr io.Writer
	// InterruptDelay replaces the default time to clean up after an interrupt.
	InterruptDelay time.Duration
}

// Streamer runs programs that take longer or produce more than Runner allows.
type Streamer interface {
	Stream(ctx context.Context, cmd Cmd) error
}

// ExitError means that the program ran and reported a failure.
type ExitError struct {
	Program string
	Code    int
}

func (e *ExitError) Error() string {
	return fmt.Sprintf("%s ended with exit code %d", e.Program, e.Code)
}

// interruptDelay is how long an interrupted program has to clean up.
const interruptDelay = 5 * time.Second

// Stream runs until the program ends or ctx is cancelled. It returns an *ExitError when
// the program reports a failure.
func (Exec) Stream(ctx context.Context, c Cmd) error {
	cmd := exec.CommandContext(ctx, c.Program, c.Args...)
	cmd.Dir, cmd.Stdin, cmd.Stdout, cmd.Stderr = c.Dir, c.Stdin, c.Stdout, c.Stderr
	if len(c.Env) > 0 {
		cmd.Env = append(os.Environ(), c.Env...)
	}
	cmd.Cancel = func() error { return cmd.Process.Signal(os.Interrupt) }
	cmd.WaitDelay = cmp.Or(c.InterruptDelay, interruptDelay)
	err := cmd.Run()
	var exit *exec.ExitError
	switch {
	case ctx.Err() != nil:
		return ctx.Err()
	case errors.Is(err, exec.ErrNotFound):
		return ErrNotInstalled
	case errors.As(err, &exit):
		return &ExitError{Program: c.Program, Code: exit.ExitCode()}
	}
	return err
}
