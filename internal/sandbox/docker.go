package sandbox

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"

	"getspin/internal/command"
)

// docker runs the docker command, which works with every compatible runtime and uses
// the one the developer selected.
type docker struct{ stream command.Streamer }

// run connects the command's input and output. Its error includes what docker reported,
// for debugging only.
func (d docker) run(ctx context.Context, in io.Reader, out io.Writer, args ...string) error {
	var problem bytes.Buffer
	err := d.stream.Stream(ctx, command.Cmd{Program: "docker", Args: args, Stdin: in, Stdout: out, Stderr: &problem})
	if err != nil && ctx.Err() == nil {
		return fmt.Errorf("docker %s: %w: %s", args[0], err, strings.TrimSpace(problem.String()))
	}
	return err
}

func (d docker) output(ctx context.Context, args ...string) (string, error) {
	var out bytes.Buffer
	err := d.run(ctx, nil, &out, args...)
	return strings.TrimSpace(out.String()), err
}

type hostInfo struct {
	memoryBytes int64
	cpus        int
}

// host describes the machine or virtual machine that runs containers.
func (d docker) host(ctx context.Context) (hostInfo, error) {
	var info hostInfo
	out, err := d.output(ctx, "info", "--format", "{{.MemTotal}} {{.NCPU}}")
	if err == nil {
		_, err = fmt.Sscan(out, &info.memoryBytes, &info.cpus)
	}
	switch {
	case ctx.Err() != nil:
		return info, ctx.Err()
	case errors.Is(err, command.ErrNotInstalled):
		return info, sandboxError(ctx, "getSpin builds in a container, and no container runtime is installed.", err)
	case err != nil || info.memoryBytes <= 0 || info.cpus <= 0:
		return info, sandboxError(ctx, "getSpin builds in a container, and the container runtime is not responding.", err)
	}
	return info, nil
}

// diskUsage returns the size of everything written in the container.
func (d docker) diskUsage(ctx context.Context, container string) (int64, error) {
	out, err := d.output(ctx, "container", "inspect", "--size", "--format", "{{.SizeRw}}", container)
	if err != nil {
		return 0, err
	}
	return strconv.ParseInt(out, 10, 64)
}
