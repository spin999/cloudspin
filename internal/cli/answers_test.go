package cli_test

import (
	"context"
	"os"
	"testing"
	"time"

	desk "getspin/internal/answer"
	"getspin/internal/cli"
	"getspin/internal/domain"
	"getspin/internal/simulation"
	"getspin/internal/terminal"
)

func newDesk(t *testing.T) *desk.Desk {
	t.Helper()
	dir, err := os.MkdirTemp("/tmp", "spin") // Sockets need a short path.
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	return &desk.Desk{Dir: dir, Presence: func(context.Context) desk.Confirm {
		return func(context.Context, string) error { return nil }
	}}
}

// press answers like the dashboard, as soon as it can.
func press(t *testing.T, d *desk.Desk, decision desk.Decision) {
	hash := simulation.SamplePlan().Hash()
	for range 400 {
		if c := d.Look(hash, true); c.Approve {
			if err := d.Send(context.Background(), hash, true, decision); err != nil {
				t.Error(err)
			}
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Error("no question is open")
}

// silent is a developer who does not answer in the terminal.
type silent struct{ cli.Prompter }

func (silent) Confirm(ctx context.Context, _ string) (bool, error) {
	<-ctx.Done()
	return false, terminal.ErrStopped
}

func TestAnsweringOnTheDashboard(t *testing.T) {
	for decision, want := range map[desk.Decision]domain.ExitCode{desk.Approve: domain.ExitSuccess, desk.Cancel: domain.ExitCancelled} {
		d := newDesk(t)
		pressed := make(chan struct{})
		go func() { defer close(pressed); press(t, d, decision) }()
		o := run(t, setup{simulate: "success", answers: []answer{}, change: func(env *cli.Environment) {
			env.Answers, env.Prompt = d, silent{env.Prompt}
		}}, "deploy").wantCode(want).wantErr("on the dashboard")
		if <-pressed; decision == desk.Approve {
			o.wantOut("Deployed and verified")
		}
	}
}

func TestAnsweringInTheTerminalEndsTheQuestionOnTheDashboard(t *testing.T) {
	d := newDesk(t)
	run(t, setup{simulate: "success", answers: []answer{{"Deploy", "yes"}}, change: func(env *cli.Environment) { env.Answers = d }}, "deploy").wantCode(0)
	if d.Look(simulation.SamplePlan().Hash(), true).Waiting {
		t.Error("the dashboard can still answer")
	}
}
