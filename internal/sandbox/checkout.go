package sandbox

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"

	"getspin/internal/command"
	"getspin/internal/domain"
)

// checkout is a temporary copy of one commit, without the developer's local changes.
type checkout struct {
	parent string
	dir    string
}

func (c *checkout) remove() { _ = os.RemoveAll(c.parent) }

// gitSettings keep the developer's own Git settings from changing what is built, keep
// hooks from running, and limit where a repository's submodules may come from.
var gitSettings = []string{
	"-c", "core.hooksPath=/dev/null", "-c", "core.autocrlf=false", "-c", "core.eol=lf", "-c", "core.attributesFile=/dev/null",
	"-c", "core.symlinks=true", "-c", "advice.detachedHead=false",
	"-c", "protocol.allow=never", "-c", "protocol.https.allow=always", "-c", "protocol.ssh.allow=always",
}

// skipLFS leaves Git LFS files as pointers. They are fetched afterwards, in one step.
var skipLFS = []string{"-c", "filter.lfs.process=", "-c", "filter.lfs.smudge=cat", "-c", "filter.lfs.required=false"}

// useLFS works whether or not the developer ran git lfs install.
var useLFS = []string{
	"-c", "filter.lfs.process=git-lfs filter-process", "-c", "filter.lfs.smudge=git-lfs smudge -- %f",
	"-c", "filter.lfs.clean=git-lfs clean -- %f", "-c", "filter.lfs.required=true",
}

// checkOut creates a copy of the commit, which must already be in the repository.
// Submodules and Git LFS files are fetched with the developer's own Git login, which
// never enters the sandbox.
func (s *Sandbox) checkOut(ctx context.Context, req Request) (_ *checkout, err error) {
	parent, err := os.MkdirTemp("", "getspin-checkout-*")
	if err != nil {
		return nil, err
	}
	c := &checkout{parent: parent, dir: filepath.Join(parent, "source")}
	defer func() {
		if err != nil {
			c.remove()
		}
	}()

	commit := req.Inputs.CommitSHA
	unusable := &domain.Error{
		Code: domain.CodeInvalidInput, Message: "Commit " + commit.Short() + " could not be checked out.", NextStep: "Fetch the branch and try again.",
	}
	// Cloning a local path is allowed here only: it is the developer's own repository.
	if _, err := s.git(ctx, unusable, "", "-c", "protocol.file.allow=always", "clone", "--quiet", "--shared", "--no-checkout", "--template=", "--", req.Repository, c.dir); err != nil {
		return nil, err
	}
	if _, err := s.git(ctx, unusable, c.dir, "checkout", "--quiet", "--detach", string(commit), "--"); err != nil {
		return nil, err
	}
	if err := s.useRealRemote(ctx, req, c.dir); err != nil {
		return nil, err
	}
	if err := s.fetchSubmodules(ctx, c.dir); err != nil {
		return nil, err
	}
	return c, s.fetchLFS(ctx, c.dir)
}

// git runs one Git command. When it fails, the result is problem with the cause added.
func (s *Sandbox) git(ctx context.Context, problem *domain.Error, dir string, args ...string) (string, error) {
	var out, details bytes.Buffer
	filter := skipLFS
	if args[0] == "lfs" {
		filter = useLFS
	}
	all := append(append([]string{}, gitSettings...), filter...)
	err := s.stream.Stream(ctx, command.Cmd{
		Dir: dir, Program: "git", Args: append(all, args...), Stdout: &out, Stderr: &details,
		Env: []string{"GIT_TERMINAL_PROMPT=0"},
	})
	if err == nil {
		return strings.TrimSpace(out.String()), nil
	}
	if ctx.Err() != nil {
		return "", ctx.Err()
	}
	failed := *problem
	failed.Err = errors.Join(err, errors.New(details.String()))
	return "", &failed
}

// useRealRemote replaces the clone's remote, which is a local path. Relative submodule
// addresses and Git LFS depend on it.
func (s *Sandbox) useRealRemote(ctx context.Context, req Request, dir string) error {
	remote := req.Remote
	if remote == "" {
		remote = "origin"
	}
	problem := &domain.Error{Code: domain.CodeInvalidInput, Message: "The Git remote could not be read."}
	address, err := s.git(ctx, problem, req.Repository, "config", "--get", "remote."+remote+".url")
	if err != nil {
		// A repository without a remote can still be built, if it needs nothing from there.
		return ctx.Err()
	}
	_, err = s.git(ctx, problem, dir, "config", "remote.origin.url", address)
	return err
}

func (s *Sandbox) fetchSubmodules(ctx context.Context, dir string) error {
	if _, err := os.Lstat(filepath.Join(dir, ".gitmodules")); err != nil {
		return nil
	}
	_, err := s.git(ctx, &domain.Error{
		Code: domain.CodeRemoteUnreachable, Message: "The repository's Git submodules could not be fetched.",
		NextStep: "Check that git submodule update --init works for you, and that their addresses use https or ssh.",
	}, dir, "submodule", "--quiet", "update", "--init", "--recursive")
	return err
}

func (s *Sandbox) fetchLFS(ctx context.Context, dir string) error {
	// Git exits with an error when nothing matches.
	ignored := &domain.Error{Code: domain.CodeInternal}
	if _, err := s.git(ctx, ignored, dir, "grep", "--quiet", "--fixed-strings", "filter=lfs", "--", ".gitattributes", "**/.gitattributes"); err != nil {
		return ctx.Err()
	}
	if err := s.stream.Stream(ctx, command.Cmd{Program: "git", Args: []string{"lfs", "version"}, Stdout: io.Discard, Stderr: io.Discard}); err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return &domain.Error{
			Code: domain.CodePrerequisiteMissing, Message: "This repository uses Git LFS, which is not installed.",
			NextStep: "Install it from https://git-lfs.com and try again.", Err: err,
		}
	}
	_, err := s.git(ctx, &domain.Error{
		Code: domain.CodeRemoteUnreachable, Message: "The repository's Git LFS files could not be fetched.", NextStep: "Check that git lfs pull works for you.",
	}, dir, "lfs", "pull")
	return err
}
