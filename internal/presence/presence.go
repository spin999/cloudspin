// Package presence asks the operating system to confirm that a person at this computer
// agrees to something. A program that controls the browser cannot do that for them.
package presence

import (
	"context"
	_ "embed"
	"errors"
	"strings"

	"getspin/internal/command"
)

// The full path, so that no other program of that name can answer.
const osascript = "/usr/bin/osascript"

//go:embed confirm.js
var script string

// Find returns how to confirm on this computer, or nil when it cannot. On a Mac, the
// person uses Touch ID, their watch or their password. Others are not supported yet.
func Find(ctx context.Context, platform string, runner command.Runner) func(ctx context.Context, what string) error {
	if platform != "darwin" {
		return nil
	}
	ask := func(ctx context.Context, args ...string) bool {
		out, err := runner.Run(ctx, "/", osascript, append([]string{"-l", "JavaScript", "-e", script}, args...)...)
		return err == nil && strings.TrimSpace(out) == "yes"
	}
	if !ask(ctx, "check") {
		return nil
	}
	return func(ctx context.Context, what string) error {
		if !ask(ctx, "confirm", what) {
			return errors.New("not confirmed")
		}
		return nil
	}
}
