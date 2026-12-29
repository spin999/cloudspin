package command_test

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"getspin/internal/command"
)

func TestExec(t *testing.T) {
	run := func(ctx context.Context, args ...string) (string, error) {
		return command.Exec{}.Run(ctx, t.TempDir(), args[0], args[1:]...)
	}
	if out, err := run(t.Context(), "echo", "$HOME; ls"); err != nil || strings.TrimSpace(out) != "$HOME; ls" {
		t.Errorf("a shell was used: %q, %v", out, err)
	}
	if _, err := run(t.Context(), "getspin-no-such-program"); !errors.Is(err, command.ErrNotInstalled) {
		t.Errorf("got %v", err)
	}
	if _, err := run(t.Context(), "sh", "-c", "echo hunter2 >&2; exit 3"); err == nil || strings.Contains(err.Error(), "hunter2") {
		t.Errorf("got %v", err)
	}
	if out, err := run(t.Context(), "sh", "-c", "head -c 3000000 /dev/zero"); err != nil || len(out) != 1<<20 {
		t.Errorf("kept %d bytes, %v", len(out), err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
	defer cancel()
	if start := time.Now(); func() bool { _, err := run(ctx, "sleep", "30"); return err == nil }() || time.Since(start) > 5*time.Second {
		t.Error("the program was not stopped")
	}
}

func TestStreamInterruptDelay(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
	defer cancel()
	start := time.Now()
	err := command.Exec{}.Stream(ctx, command.Cmd{Program: "sh", Args: []string{"-c", "trap '' INT; sleep 30"}, InterruptDelay: 200 * time.Millisecond})
	if err == nil || time.Since(start) > 3*time.Second {
		t.Errorf("err = %v after %v, want a stop within the interrupt delay", err, time.Since(start))
	}
}
