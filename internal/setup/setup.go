// Package setup works out how to get a container runtime on the developer's machine.
//
// It only proposes. The caller must show the plan and get the developer's agreement
// before running any step, and no step uses administrator rights.
package setup

import (
	"context"
	"errors"
	"os"
	"strings"
	"time"

	"getspin/internal/command"
)

// Step is one program to run.
type Step struct {
	// Purpose completes the sentence "getSpin will ...".
	Purpose string
	Program string
	Args    []string
}

// String returns the step as the developer would type it.
func (s Step) String() string { return strings.Join(append([]string{s.Program}, s.Args...), " ") }

// Plan says what is needed before getSpin can build. At most one of Steps and Manual is set.
type Plan struct {
	Ready bool
	// Problem says what is wrong when the runtime is not ready.
	Problem string
	// Steps can be run by getSpin, once the developer agrees.
	Steps []Step
	// Manual lists what the developer has to do themselves.
	Manual []string
}

// Planner examines the machine. It changes nothing.
type Planner struct {
	Runner command.Runner
	// Platform is the operating system, as in runtime.GOOS.
	Platform string
	// Exists reports whether a path exists.
	Exists func(path string) bool
	// KernelVersion is the content of /proc/version, which identifies WSL.
	KernelVersion string
}

// NewPlanner returns a planner for this machine.
func NewPlanner(runner command.Runner, platform string) Planner {
	kernel, _ := os.ReadFile("/proc/version") // Exists only on Linux.
	return Planner{
		Runner: runner, Platform: platform, KernelVersion: string(kernel),
		Exists: func(path string) bool { _, err := os.Stat(path); return err == nil },
	}
}

// Ready reports whether the runtime answers.
func (p Planner) Ready(ctx context.Context) bool { return p.dockerError(ctx) == nil }

func (p Planner) dockerError(ctx context.Context) error {
	version, err := p.Runner.Run(ctx, "", "docker", "info", "--format", "{{.ServerVersion}}")
	if err == nil && strings.TrimSpace(version) == "" {
		err = errors.New("docker did not report a server")
	}
	return err
}

func (p Planner) installed(ctx context.Context, program string) bool {
	_, err := p.Runner.Run(ctx, "", program, "--version")
	return !errors.Is(err, command.ErrNotInstalled)
}

// Plan returns what is needed on this machine.
func (p Planner) Plan(ctx context.Context) (Plan, error) {
	err := p.dockerError(ctx)
	if ctx.Err() != nil {
		return Plan{}, ctx.Err()
	}
	if err == nil {
		return Plan{Ready: true}, nil
	}
	missing := errors.Is(err, command.ErrNotInstalled)
	switch {
	case p.Platform == "darwin":
		return p.planMac(ctx, missing), nil
	case p.Platform == "linux" && strings.Contains(strings.ToLower(p.KernelVersion), "microsoft"):
		return planWSL(missing), nil
	case p.Platform == "linux":
		return planLinux(missing), nil
	case p.Platform == "windows":
		return planWindows(), nil
	}
	return Plan{Problem: "getSpin does not support this operating system.", Manual: []string{"Use macOS, Linux, or Windows through WSL2."}}, nil
}

var (
	startColima = Step{"start Colima", "colima", []string{"start"}}
	// Colima's own defaults have too little memory for many builds.
	createColima = Step{"create and start a Colima virtual machine with 4 CPUs and 6 GB of memory", "colima", []string{"start", "--cpu", "4", "--memory", "6"}}
)

// macApps are runtimes that start as a normal application.
var macApps = []struct{ name, path string }{
	{"OrbStack", "/Applications/OrbStack.app"},
	{"Docker", "/Applications/Docker.app"},
}

func (p Planner) planMac(ctx context.Context, dockerMissing bool) Plan {
	stopped := "The container runtime is installed but not running."
	if !dockerMissing {
		// The selected context says which runtime the developer uses.
		endpoint, _ := p.Runner.Run(ctx, "", "docker", "context", "inspect", "--format", "{{.Endpoints.docker.Host}}")
		if strings.Contains(endpoint, "colima") && p.installed(ctx, "colima") {
			return Plan{Problem: stopped, Steps: []Step{startColima}}
		}
	}
	for _, app := range macApps {
		if p.Exists(app.path) {
			return Plan{Problem: stopped, Steps: []Step{{"open " + app.name, "open", []string{"-a", app.name}}}}
		}
	}

	var packages []string
	start := startColima
	if !p.installed(ctx, "colima") {
		packages, start = append(packages, "colima"), createColima
	}
	if dockerMissing {
		packages = append(packages, "docker")
	}
	if len(packages) == 0 {
		return Plan{Problem: stopped, Steps: []Step{start}}
	}
	problem := "getSpin needs a container runtime to build your application safely."
	if !p.installed(ctx, "brew") {
		return Plan{Problem: problem, Manual: []string{
			"Install Homebrew from https://brew.sh, then run getspin setup again.",
			"Or install Docker Desktop, OrbStack or another runtime that provides the docker command.",
		}}
	}
	install := Step{"install " + strings.Join(packages, " and ") + " with Homebrew", "brew", append([]string{"install"}, packages...)}
	return Plan{Problem: problem, Steps: []Step{install, start}}
}

func planLinux(dockerMissing bool) Plan {
	if dockerMissing {
		return Plan{Problem: "Docker is not installed.", Manual: []string{
			"Follow the steps for your distribution at https://docs.docker.com/engine/install/",
			"Then run getspin setup again.",
		}}
	}
	return Plan{Problem: "Docker is installed but cannot be used.", Manual: []string{
		"If it is not running: sudo systemctl start docker",
		"If you see a permission error: sudo usermod -aG docker $USER, then sign out and in again.",
		"Members of the docker group can act as administrator on this machine. Rootless Docker avoids that: https://docs.docker.com/engine/security/rootless/",
	}}
}

func planWSL(dockerMissing bool) Plan {
	plan := planLinux(dockerMissing)
	plan.Manual = append([]string{"If you have Docker Desktop on Windows: open Settings, Resources, WSL integration, and turn it on for this distribution."}, plan.Manual...)
	return plan
}

func planWindows() Plan {
	return Plan{Problem: "On Windows, getSpin runs inside WSL2.", Manual: []string{
		"Open PowerShell as administrator and run: wsl --install",
		"Restart if Windows asks you to, then open Ubuntu from the Start menu.",
		"Install getSpin there, and keep your project in the Linux home folder. Projects under /mnt/c build slowly.",
	}}
}

const (
	readyTimeout  = 2 * time.Minute
	readyInterval = 2 * time.Second
)

// AwaitReady waits for a runtime that starts in the background, and reports whether it did.
func (p Planner) AwaitReady(ctx context.Context, wait func(context.Context, time.Duration) error) (bool, error) {
	for waited := time.Duration(0); ; waited += readyInterval {
		if p.Ready(ctx) {
			return true, nil
		}
		if waited >= readyTimeout {
			return false, nil
		}
		if err := wait(ctx, readyInterval); err != nil {
			return false, err
		}
	}
}
