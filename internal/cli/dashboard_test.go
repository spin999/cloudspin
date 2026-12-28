package cli_test

import (
	"context"
	"errors"
	"strings"
	"testing"

	"getspin/internal/cli"
	"getspin/internal/domain"
)

type fakeDashboard struct {
	starts, port int
	running      bool
	err          error
}

func (d *fakeDashboard) Start(_ context.Context, port int) (string, bool, error) {
	d.starts++
	d.port = port
	started := !d.running
	d.running = d.err == nil
	return "http://localhost:7746/#key=k", started, d.err
}

func (d *fakeDashboard) Stop(context.Context) (bool, error) {
	was := d.running
	d.running = false
	return was, nil
}
func (d *fakeDashboard) Serve(context.Context, int) error { return nil }

func TestDashboardStartsAndStops(t *testing.T) {
	board := &fakeDashboard{}
	with := setup{change: func(e *cli.Environment) { e.Dashboard = board }}
	run(t, with, "dashboard", "--port", "9000").wantCode(0).wantOut(`is running: http://localhost:7746/#key=k`)
	if board.port != 9000 {
		t.Errorf("port is %d", board.port)
	}
	run(t, with, "dashboard").wantCode(0).wantOut("already running")
	run(t, with, "dashboard", "stop").wantCode(0).wantOut("is stopped")
	run(t, with, "dashboard", "stop").wantCode(0).wantOut("was not running")
	run(t, with, "dashboard", "--port", "80").wantCode(domain.ExitConfig)
}

func TestDeployStartsTheDashboardOnlyForAPerson(t *testing.T) {
	yes := []answer{{"Deploy this plan", "yes"}}
	for name, c := range map[string]struct {
		answers []answer
		args    []string
		setting string
		err     error
		starts  int
		says    string
	}{
		"person":  {answers: yes, args: []string{"deploy"}, starts: 1, says: "Watch it in the browser: http://localhost:7746"},
		"flag":    {answers: yes, args: []string{"deploy", "--no-dashboard"}},
		"setting": {answers: yes, args: []string{"deploy"}, setting: "off"},
		"script":  {args: []string{"deploy", "--json", "--approve-release"}},
		"broken":  {answers: yes, args: []string{"deploy"}, err: errors.New("secret"), starts: 1, says: "not available: it did not start"},
	} {
		t.Run(name, func(t *testing.T) {
			board := &fakeDashboard{err: c.err}
			s := setup{simulate: "success", answers: c.answers, change: func(e *cli.Environment) {
				e.Dashboard = board
				e.Getenv = func(string) string { return c.setting }
			}}
			if c.answers == nil {
				s.simulate = "release"
			}
			o := run(t, s, c.args...).wantCode(0).wantErr(c.says)
			if board.starts != c.starts || strings.Contains(o.err, "secret") {
				t.Errorf("started %d times\n%s", board.starts, o.err)
			}
		})
	}
}
