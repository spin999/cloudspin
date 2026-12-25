package sandbox

import (
	"context"
	_ "embed"
	"fmt"
	"strings"

	"getspin/internal/command"
	"getspin/internal/domain"
)

//go:embed Dockerfile
var dockerfile string

const imageRepository = "getspin-builder"

// pinnedBases are reviewed versions of the official Node.js image. Update them for
// security fixes; doing so changes build fingerprints.
var pinnedBases = map[string]string{
	"22": "node:22-bookworm-slim@sha256:c88745c2d38bc82ba20d2bdfdb18423b1d2b8968dbcfc6dbae140044ed14b31e",
	"24": "node:24-bookworm-slim@sha256:57701ab7c5e907b8a28c043c4ae5dad66156fc2016bc05602f07d688cf2c0202",
	"26": "node:26-bookworm-slim@sha256:91800df00693b328158b9ed5ed77eb28d63afdba500fed37789eed57dc17e214",
}

// baseImage returns the image for a runtime such as node@24. For a version that is not
// pinned here, it trusts the tag of the official image. Either way, the digest of the
// finished image becomes part of the build fingerprint.
func baseImage(runtime string) (string, error) {
	version, ok := strings.CutPrefix(runtime, "node@")
	if !ok || !domain.ValidRuntime(runtime) {
		return "", domain.Errorf(domain.CodeInvalidInput, "The build runtime %s is not supported.", runtime)
	}
	if pinned, ok := pinnedBases[version]; ok {
		return pinned, nil
	}
	return "node:" + version + "-bookworm-slim", nil
}

// ensureImage returns the digest of the builder image, and creates it when needed.
func (s *Sandbox) ensureImage(ctx context.Context, runtime string, log func(Stage, string)) (string, error) {
	base, err := baseImage(runtime)
	if err != nil {
		return "", err
	}
	// The tag covers the recipe, so that a new getSpin version creates a new image.
	recipe := domain.HashBytes([]byte(base + "\n" + dockerfile))
	tag := fmt.Sprintf("%s:%s-%s", imageRepository, strings.TrimPrefix(runtime, "node@"), recipe[:16])
	if digest, err := s.docker.output(ctx, "image", "inspect", "--format", "{{.Id}}", tag); err == nil {
		return digest, nil
	}

	log(StagePrepare, "Creating the build environment for "+runtime+". This happens once.")
	lines := newLineWriter(func(line string) { log(StagePrepare, line) }, nil)
	err = s.docker.stream.Stream(ctx, command.Cmd{
		Program: "docker", Args: []string{"build", "--tag", tag, "--build-arg", "BASE=" + base, "-"},
		Stdin: strings.NewReader(dockerfile), Stdout: lines, Stderr: lines,
	})
	lines.flush()
	if err != nil {
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		return "", &domain.Error{
			Code: domain.CodeSandboxUnavailable, Message: "The build environment for " + runtime + " could not be created.",
			NextStep: "Check your internet connection, and that this Node.js version exists.", Details: map[string]any{"log": lines.tail()}, Err: err,
		}
	}
	digest, err := s.docker.output(ctx, "image", "inspect", "--format", "{{.Id}}", tag)
	if err != nil {
		return "", sandboxError(ctx, "The build environment could not be found.", err)
	}
	return digest, nil
}
