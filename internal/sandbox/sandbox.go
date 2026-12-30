// Package sandbox builds an application in a disposable container.
//
// The container never sees a path on the host: the commit goes in, and the output comes
// out, as tar streams through the docker command. It runs without privileges, with
// limited resources, and with no network once dependencies are installed.
//
// This reduces the risk from a careless or compromised dependency. It does not safely
// contain deliberately hostile code, because containers share a kernel with their host
// or virtual machine.
package sandbox

import (
	"context"
	"crypto/rand"
	_ "embed"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"slices"
	"strings"
	"time"

	"getspin/internal/command"
	"getspin/internal/domain"
)

//go:embed firewall.nft
var firewall string

const (
	workDir = "/work"
	user    = "1000:1000"
	// killed is the exit code of a process that was sent SIGKILL.
	killed         = 137
	cleanupTimeout = 30 * time.Second
	// spareTime is how long the container outlives the longest possible build. It stops
	// by itself then, in case getSpin was killed and could not remove it.
	spareTime = 5 * time.Minute
)

// Limits bound what one build may use.
type Limits struct {
	MemoryBytes int64
	CPUs        int
	Processes   int
	// DiskBytes is checked every few seconds, so a build can briefly exceed it.
	DiskBytes      int64
	InstallTimeout time.Duration
	BuildTimeout   time.Duration
	// CacheBytes bounds the downloaded packages that are kept between builds.
	CacheBytes int64
	// OutputBytes and OutputFiles bound what is copied to the host.
	OutputBytes int64
	OutputFiles int
}

// DefaultLimits returns limits that suit a normal front-end build.
func DefaultLimits() Limits {
	return Limits{
		MemoryBytes: 4 << 30, CPUs: 4, Processes: 1024, DiskBytes: 10 << 30,
		InstallTimeout: 10 * time.Minute, BuildTimeout: 15 * time.Minute,
		CacheBytes: 5 << 30, OutputBytes: 1 << 30, OutputFiles: 50_000,
	}
}

// Stage says which part of a build a log line belongs to.
type Stage string

const (
	StagePrepare Stage = "prepare"
	StageInstall Stage = "install"
	StageBuild   Stage = "build"
)

// Request describes one build.
type Request struct {
	// Repository is the developer's checkout. It is only read, and only for the commit:
	// uncommitted files are never built.
	Repository string
	// Remote is where submodules and Git LFS files come from. The default is origin.
	Remote string
	// Inputs is what to build, as returned by Prepare.
	Inputs domain.BuildInputs
	// InstallSecrets are variables that only the install command receives, such as a
	// token for a private package registry. They are hidden in the log.
	InstallSecrets map[string]string
	// OutputDir must be an empty directory. It receives the untrusted output.
	OutputDir string
	// Log receives untrusted text, one line at a time.
	Log func(stage Stage, line string)
}

// Sandbox runs builds.
type Sandbox struct {
	docker docker
	stream command.Streamer
	limits Limits
}

// New returns a sandbox that uses the docker and git commands through streamer.
func New(streamer command.Streamer, limits Limits) *Sandbox {
	return &Sandbox{docker: docker{streamer}, stream: streamer, limits: limits}
}

// Prepare makes sure that the build environment exists, and returns the inputs completed
// with its digest. Their fingerprint then identifies the build.
func (s *Sandbox) Prepare(ctx context.Context, inputs domain.BuildInputs, log func(Stage, string)) (domain.BuildInputs, error) {
	if log == nil {
		log = func(Stage, string) {}
	}
	if _, err := s.docker.host(ctx); err != nil {
		return inputs, err
	}
	digest, err := s.ensureImage(ctx, inputs.Runtime, log)
	if err != nil {
		return inputs, err
	}
	inputs.BuilderImageDigest = digest
	return inputs, inputs.Validate().Err(domain.CodeInvalidInput, "The build")
}

// Build builds the commit and copies its output into req.OutputDir.
func (s *Sandbox) Build(ctx context.Context, req Request) error {
	if entries, err := os.ReadDir(req.OutputDir); err != nil || len(entries) > 0 {
		return errors.Join(errors.New("the output directory must exist and be empty"), err)
	}
	if req.Log == nil {
		req.Log = func(Stage, string) {}
	}
	if err := req.Inputs.Validate().Err(domain.CodeInvalidInput, "The build"); err != nil {
		return err
	}
	host, err := s.docker.host(ctx)
	if err != nil {
		return err
	}
	checkout, err := s.checkOut(ctx, req)
	if err != nil {
		return err
	}
	defer checkout.remove()

	volume := CacheVolumeName(req.Repository)
	if err := s.ensureCache(ctx, volume); err != nil {
		return err
	}
	c, err := s.start(ctx, req.Inputs.BuilderImageDigest, volume, host)
	if err != nil {
		return err
	}
	// A cache that is too large is dropped. Another build may still be using it, in which
	// case Docker refuses and the next build tries again.
	cacheTooLarge := false
	defer func() {
		c.remove()
		if cacheTooLarge {
			_, _ = s.docker.output(context.WithoutCancel(ctx), "volume", "rm", volume)
		}
	}()
	if err := c.receive(ctx, checkout); err != nil {
		return err
	}
	return c.build(ctx, req, &cacheTooLarge)
}

// container is one running build.
type container struct {
	docker docker
	limits Limits
	name   string
}

// start returns a container that is running, isolated, and still empty.
func (s *Sandbox) start(ctx context.Context, image, volume string, host hostInfo) (_ *container, err error) {
	c := &container{docker: s.docker, limits: s.limits, name: "getspin-build-" + strings.ToLower(rand.Text())}
	lifetime := s.limits.InstallTimeout + s.limits.BuildTimeout + spareTime
	// Leave room for the runtime itself, which may be a small virtual machine.
	memory := min(s.limits.MemoryBytes, host.memoryBytes*3/4)
	args := []string{
		"run", "--detach", "--rm", "--init", "--name", c.name, "--label", "getspin.build=true",
		"--pull", "never", "--network", "bridge", "--hostname", "build",
		"--user", user, "--cap-drop", "ALL", "--security-opt", "no-new-privileges",
		"--memory", fmt.Sprint(memory), "--memory-swap", fmt.Sprint(memory),
		"--cpus", fmt.Sprint(min(s.limits.CPUs, host.cpus)), "--pids-limit", fmt.Sprint(s.limits.Processes),
		"--mount", "type=volume,source=" + volume + ",target=" + cacheDir,
		"--log-driver", "none", "--workdir", workDir,
		image, "sleep", fmt.Sprint(int(lifetime.Seconds())),
	}
	defer func() {
		if err != nil {
			c.remove()
		}
	}()
	if _, err := s.docker.output(ctx, args...); err != nil {
		return nil, sandboxError(ctx, "The build container could not be started.", err)
	}
	// Nothing untrusted has run yet. Without the firewall, nothing will.
	if err := s.docker.run(ctx, strings.NewReader(firewall), io.Discard,
		"run", "--rm", "--interactive", "--pull", "never", "--network", "container:"+c.name,
		"--user", "0", "--cap-drop", "ALL", "--cap-add", "NET_ADMIN", "--security-opt", "no-new-privileges",
		image, "nft", "--file", "-"); err != nil {
		return nil, sandboxError(ctx, "The build container could not be isolated from your network.", err)
	}
	return c, nil
}

// remove deletes the container even when the build was interrupted.
func (c *container) remove() {
	ctx, cancel := context.WithTimeout(context.Background(), cleanupTimeout)
	defer cancel()
	_, _ = c.docker.output(ctx, "rm", "--force", "--volumes", c.name)
}

// receive copies the checkout into the container.
func (c *container) receive(ctx context.Context, from *checkout) error {
	reader, writer := io.Pipe()
	packed := make(chan error, 1)
	go func() {
		err := from.writeTar(writer)
		writer.CloseWithError(err)
		packed <- err
	}()
	// The archive is unpacked by the build user, so it cannot replace system files.
	err := c.docker.run(ctx, reader, io.Discard, "exec", "--interactive", c.name, "tar", "--extract", "--file", "-", "--directory", workDir)
	_ = reader.Close()
	if packErr := <-packed; packErr != nil && !errors.Is(packErr, io.ErrClosedPipe) {
		return packErr
	}
	if err != nil {
		return sandboxError(ctx, "The source code could not be copied into the sandbox.", err)
	}
	return nil
}

func (c *container) build(ctx context.Context, req Request, cacheTooLarge *bool) error {
	inputs := req.Inputs
	project := path.Join(workDir, inputs.ProjectRoot)
	if _, err := c.docker.output(ctx, "exec", c.name, "test", "-d", project); err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return domain.Errorf(domain.CodeInvalidInput, "The commit has no directory %s.", inputs.ProjectRoot)
	}
	if len(req.InstallSecrets) > 0 {
		if err := c.trustRegistryLogin(ctx, project); err != nil {
			return err
		}
	}
	watched, stop := c.watchDisk(ctx, cacheTooLarge)
	defer stop()

	steps := []step{
		{stage: StageInstall, what: "Installing dependencies", command: inputs.Install, timeout: c.limits.InstallTimeout, secrets: req.InstallSecrets},
		{stage: StageBuild, what: "The build", command: inputs.Command, timeout: c.limits.BuildTimeout, offline: inputs.Network == domain.NetworkInstallOnly},
	}
	for _, st := range steps {
		if st.offline {
			if _, err := c.docker.output(watched, "network", "disconnect", "bridge", c.name); err != nil {
				return failure(watched, sandboxError(ctx, "The network could not be turned off for the build.", err))
			}
		}
		if st.command == "" {
			continue
		}
		if err := c.runStep(watched, st, project, req); err != nil {
			return failure(watched, err)
		}
	}
	// Freeze every process, so that the output cannot change while it is copied.
	if _, err := c.docker.output(watched, "pause", c.name); err != nil {
		return failure(watched, sandboxError(ctx, "The build container could not be paused.", err))
	}
	return failure(watched, c.copyOutput(watched, project, inputs.Output, req.OutputDir))
}

// trustRegistryLogin copies the login lines of the project's .npmrc to the build user's
// own. pnpm does not fill in variables in a committed file, because the file could send
// them to any registry. Here the developer has named the variables to provide, and install
// scripts could read them anyway. The lines hold the variables' names, not their values.
func (c *container) trustRegistryLogin(ctx context.Context, project string) error {
	const script = `for f in "$1/.npmrc" "$2/.npmrc"; do test -f "$f" && grep -hE '^[[:space:]]*//.*:(_authToken|_auth|_password|username)[[:space:]]*=' "$f"; done > /home/node/.npmrc; true`
	if _, err := c.docker.output(ctx, "exec", c.name, "sh", "-c", script, "sh", workDir, project); err != nil {
		return sandboxError(ctx, "The package registry login could not be prepared.", err)
	}
	return nil
}

// failure prefers the reason a context was cancelled, such as a full disk, over the
// error that the cancellation caused.
func failure(ctx context.Context, err error) error {
	if err != nil && ctx.Err() != nil {
		return context.Cause(ctx)
	}
	return err
}

type step struct {
	stage   Stage
	what    string
	command string
	timeout time.Duration
	offline bool
	secrets map[string]string
}

func (c *container) runStep(ctx context.Context, st step, dir string, req Request) error {
	limited, cancel := context.WithTimeoutCause(ctx, st.timeout, &domain.Error{
		Code: domain.CodeBuildFailed, Message: fmt.Sprintf("%s took longer than %s and was stopped.", st.what, st.timeout),
	})
	defer cancel()

	settings, secrets := stepEnvironment(st, req)
	args := slices.Concat([]string{"exec", "--workdir", dir}, settings, []string{c.name, "sh", "-c", st.command})

	lines := newLineWriter(func(line string) { req.Log(st.stage, line) }, req.InstallSecrets)
	req.Log(st.stage, "$ "+st.command)
	err := c.docker.stream.Stream(limited, command.Cmd{Program: "docker", Args: args, Env: secrets, Stdout: lines, Stderr: lines})
	lines.flush()
	if err == nil {
		return nil
	}
	if limited.Err() != nil {
		return context.Cause(limited)
	}
	var exit *command.ExitError
	if !errors.As(err, &exit) {
		return sandboxError(ctx, "The sandbox stopped working.", err)
	}
	return stepError(st, exit.Code, lines.tail())
}

// stepEnvironment returns the --env arguments for a step, and the secrets that docker must
// have in its own environment.
func stepEnvironment(st step, req Request) (args, secrets []string) {
	// Declared variables come first, so that a project cannot override what follows.
	for name, value := range req.Inputs.Env {
		args = append(args, "--env", name+"="+value)
	}
	fixed := []string{
		"CI=true", "NO_COLOR=1", "HOME=/home/node", "COREPACK_ENABLE_DOWNLOAD_PROMPT=0", "COREPACK_DEFAULT_TO_LATEST=0",
		"NEXT_TELEMETRY_DISABLED=1", "NG_CLI_ANALYTICS=false",
	}
	for _, setting := range slices.Concat(fixed, cacheSettings(st.command)) {
		args = append(args, "--env", setting)
	}
	for name := range req.InstallSecrets {
		// Without a value, docker takes it from its own environment. Later steps get an
		// empty one, because package managers reject a setting that names a missing variable.
		if value, given := st.secrets[name]; given {
			secrets = append(secrets, name+"="+value)
			args = append(args, "--env", name)
		} else {
			args = append(args, "--env", name+"=")
		}
	}
	return args, secrets
}

func stepError(st step, code int, tail []string) error {
	e := &domain.Error{
		Code: domain.CodeBuildFailed, Message: fmt.Sprintf("%s failed with exit code %d: %s", st.what, code, st.command),
		NextStep: "Fix the problem shown in the log, commit it, and try again.",
		Details:  map[string]any{"stage": st.stage, "exitCode": code, "log": tail},
	}
	output := strings.Join(tail, "\n")
	switch {
	case code == killed:
		e.Message = st.what + " was killed, most likely because it ran out of memory."
		e.NextStep = "Give the container runtime more memory, or make the build use less."
	case st.stage == StageInstall && containsAny(output, "E401", "E403", "ERR_PNPM_FETCH_401", "ERR_PNPM_FETCH_403", "401 Unauthorized", "403 Forbidden"):
		e.NextStep = "A package registry refused access. If a package is private, add the variable that your .npmrc uses for its token to build.install_secrets in " + domain.ConfigFile + "."
	case st.offline && containsAny(output, "EAI_AGAIN", "ENETUNREACH", "ENOTFOUND", "Could not resolve host", "getaddrinfo"):
		e.NextStep = "The build tried to use the network, which is off after installing. If it needs to, set build.network to full in " + domain.ConfigFile + "."
	}
	return e
}

func containsAny(text string, candidates ...string) bool {
	for _, c := range candidates {
		if strings.Contains(text, c) {
			return true
		}
	}
	return false
}

// watchDisk returns a context that is cancelled when the container uses too much disk.
// Docker has no portable limit for this. The first check is made at once, so that a cache
// that is already too large is noticed even in a short build.
func (c *container) watchDisk(ctx context.Context, cacheTooLarge *bool) (context.Context, func()) {
	const interval = 5 * time.Second
	watched, cancel := context.WithCancelCause(ctx)
	done := make(chan struct{})
	go func() {
		defer close(done)
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		for {
			if err := c.checkDisk(watched, cacheTooLarge); err != nil {
				cancel(err)
			}
			select {
			case <-watched.Done():
				return
			case <-ticker.C:
			}
		}
	}()
	return watched, func() { cancel(context.Canceled); <-done }
}

// checkDisk returns an error when the build has to stop. A measurement that fails is
// skipped, because the next one follows soon.
func (c *container) checkDisk(ctx context.Context, cacheTooLarge *bool) error {
	used, err := c.docker.diskUsage(ctx, c.name)
	if err == nil && used > c.limits.DiskBytes {
		return domain.Errorf(domain.CodeBuildFailed, "The build used more than %d GB of disk and was stopped.", c.limits.DiskBytes>>30)
	}
	used, err = c.cacheUsage(ctx)
	if err != nil || used <= c.limits.CacheBytes {
		return nil
	}
	*cacheTooLarge = true
	if used > 2*c.limits.CacheBytes {
		return domain.Errorf(domain.CodeBuildFailed, "The build downloaded more than %d GB of packages and was stopped.", 2*c.limits.CacheBytes>>30)
	}
	return nil
}

func (c *container) copyOutput(ctx context.Context, project, output, into string) error {
	reader, writer := io.Pipe()
	copied := make(chan error, 1)
	go func() {
		err := c.docker.run(ctx, nil, writer, "cp", c.name+":"+path.Join(project, output), "-")
		writer.CloseWithError(err)
		copied <- err
	}()
	files, err := extract(reader, into, c.limits)
	_ = reader.Close()
	copyErr := <-copied
	var invalid *domain.Error
	switch {
	case errors.As(err, &invalid):
		return err
	case ctx.Err() != nil:
		return ctx.Err()
	case copyErr != nil:
		return &domain.Error{
			Code: domain.CodeArtifactInvalid, Message: fmt.Sprintf("The build finished, but did not create %s.", output),
			NextStep: "Check build.output in " + domain.ConfigFile + ".", Err: copyErr,
		}
	case err != nil:
		return fmt.Errorf("copy build output: %w", err)
	case files == 0:
		return domain.Errorf(domain.CodeArtifactInvalid, "The build finished, but %s is empty.", output)
	}
	return nil
}

// sandboxError describes a problem with the sandbox itself rather than the project.
func sandboxError(ctx context.Context, message string, cause error) error {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	return &domain.Error{Code: domain.CodeSandboxUnavailable, Message: message, NextStep: "Run getspin setup, then try again.", Err: cause}
}
