// Package command runs other programs, such as git and docker.
package command

import (
	"bytes"
	"context"
	"errors"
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
