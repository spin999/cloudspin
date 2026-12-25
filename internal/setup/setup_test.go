package setup_test

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"getspin/internal/command"
	"getspin/internal/setup"
)

// machine fakes the installed programs. Docker reports an error unless running is set.
type machine struct {
	programs []string
	endpoint string
	running  bool
}

func (m machine) Run(_ context.Context, _, program string, args ...string) (string, error) {
	switch {
	case !slices.Contains(m.programs, program):
		return "", command.ErrNotInstalled
	case program == "docker" && args[0] == "context":
		return m.endpoint, nil
	case program == "docker" && !m.running:
		return "", errors.New("cannot connect")
	}
	return "1.0", nil
}

func TestPlan(t *testing.T) {
	const colima = "unix:///Users/x/.colima/default/docker.sock"
	tests := []struct {
		name     string
		platform string
		machine  machine
		apps     string
		kernel   string
		steps    string // The commands, separated by "; ".
		manual   string // Text the instructions must contain.
	}{
		{name: "colima stopped", platform: "darwin", machine: machine{programs: []string{"docker", "colima", "brew"}, endpoint: colima}, steps: "colima start"},
		{name: "colima selected, Docker Desktop also installed", platform: "darwin", machine: machine{programs: []string{"docker", "colima"}, endpoint: colima}, apps: "/Applications/Docker.app", steps: "colima start"},
		{name: "Docker Desktop stopped", platform: "darwin", machine: machine{programs: []string{"docker", "brew"}, endpoint: "unix:///var/run/docker.sock"}, apps: "/Applications/Docker.app", steps: "open -a Docker"},
		{name: "OrbStack never opened", platform: "darwin", machine: machine{programs: []string{"brew"}}, apps: "/Applications/OrbStack.app", steps: "open -a OrbStack"},
		{name: "nothing installed", platform: "darwin", machine: machine{programs: []string{"brew"}}, steps: "brew install colima docker; colima start --cpu 4 --memory 6"},
		{name: "only colima", platform: "darwin", machine: machine{programs: []string{"brew", "colima"}}, steps: "brew install docker; colima start"},
		{name: "no Homebrew", platform: "darwin", manual: "https://brew.sh"},
		{name: "Linux without Docker", platform: "linux", manual: "docs.docker.com/engine/install"},
		{name: "Linux stopped", platform: "linux", machine: machine{programs: []string{"docker"}}, manual: "systemctl start docker"},
		{name: "WSL", platform: "linux", kernel: "Linux 5.15 Microsoft-standard-WSL2", manual: "WSL integration"},
		{name: "Windows", platform: "windows", manual: "wsl --install"},
		{name: "other", platform: "plan9", manual: "Use macOS"},
	}
	for _, tt := range tests {
		planner := setup.Planner{Runner: tt.machine, Platform: tt.platform, KernelVersion: tt.kernel, Exists: func(p string) bool { return p == tt.apps }}
		plan, err := planner.Plan(t.Context())
		if err != nil || plan.Ready || plan.Problem == "" {
			t.Errorf("%s: got %+v, %v", tt.name, plan, err)
		}
		var steps []string
		for _, s := range plan.Steps {
			steps = append(steps, s.String())
			if s.Program == "sudo" {
				t.Errorf("%s: getSpin must never use administrator rights", tt.name)
			}
		}
		if got := strings.Join(steps, "; "); got != tt.steps {
			t.Errorf("%s: steps are %q, want %q", tt.name, got, tt.steps)
		}
		if manual := strings.Join(plan.Manual, "\n"); (tt.manual == "") != (manual == "") || !strings.Contains(manual, tt.manual) {
			t.Errorf("%s: instructions are %q", tt.name, manual)
		}
	}
	ready := setup.Planner{Runner: machine{programs: []string{"docker"}, running: true}, Platform: "linux"}
	if plan, _ := ready.Plan(t.Context()); !plan.Ready {
		t.Error("a running runtime was not recognized")
	}
}

func TestAwaitReadyGivesUp(t *testing.T) {
	waits := 0
	planner := setup.Planner{Runner: machine{programs: []string{"docker"}}, Platform: "darwin"}
	ready, err := planner.AwaitReady(t.Context(), func(context.Context, time.Duration) error { waits++; return nil })
	if ready || err != nil || waits == 0 || waits > 100 {
		t.Errorf("got %v, %v after %d waits", ready, err, waits)
	}
}
