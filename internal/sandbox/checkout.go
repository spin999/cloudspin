package sandbox

import (
	"archive/tar"
	"bytes"
	"context"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"time"

	"getspin/internal/command"
	"getspin/internal/domain"
)

// checkout is a temporary copy of one commit, without the developer's local changes.
type checkout struct {
	parent string
	dir    string
}

// checkOut creates a copy of the commit, which must already be in the repository.
func (s *Sandbox) checkOut(ctx context.Context, repository string, commit domain.CommitSHA) (_ *checkout, err error) {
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
	// The developer's own Git settings must not change what is built, and no hook may run.
	settings := []string{
		"-c", "core.hooksPath=/dev/null", "-c", "core.autocrlf=false", "-c", "core.eol=lf", "-c", "core.attributesFile=/dev/null",
		"-c", "core.symlinks=true", "-c", "filter.lfs.process=", "-c", "filter.lfs.smudge=cat", "-c", "filter.lfs.required=false",
		"-c", "advice.detachedHead=false",
	}
	for _, args := range [][]string{
		{"clone", "--quiet", "--shared", "--no-checkout", "--template=", "--", repository, c.dir},
		{"-C", c.dir, "checkout", "--quiet", "--detach", string(commit), "--"},
	} {
		var problem bytes.Buffer
		if err := s.stream.Stream(ctx, command.Cmd{Program: "git", Args: append(append([]string{}, settings...), args...), Stdout: io.Discard, Stderr: &problem}); err != nil {
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			return nil, &domain.Error{
				Code: domain.CodeInvalidInput, Message: "Commit " + commit.Short() + " could not be checked out.",
				NextStep: "Fetch the branch and try again.", Err: errors.Join(err, errors.New(problem.String())),
			}
		}
	}
	if _, err := os.Lstat(filepath.Join(c.dir, ".gitmodules")); err == nil {
		return nil, domain.Errorf(domain.CodeUnsupportedProject, "This repository uses Git submodules, which getSpin cannot build yet.")
	}
	return c, nil
}

func (c *checkout) remove() { _ = os.RemoveAll(c.parent) }

// fileTime is given to every file, so that the same commit always looks the same.
var fileTime = time.Date(2000, 1, 1, 0, 0, 0, 0, time.UTC)

// writeTar packs the checkout without its Git directory. Links are packed as links, and
// never followed.
func (c *checkout) writeTar(out io.Writer) error {
	archive := tar.NewWriter(out)
	err := filepath.WalkDir(c.dir, func(name string, entry fs.DirEntry, err error) error {
		if err != nil || name == c.dir {
			return err
		}
		relative, err := filepath.Rel(c.dir, name)
		if err != nil {
			return err
		}
		if relative == ".git" {
			if entry.IsDir() {
				return fs.SkipDir
			}
			return nil
		}
		return c.pack(archive, name, filepath.ToSlash(relative), entry)
	})
	if err != nil {
		return err
	}
	return archive.Close()
}

func (c *checkout) pack(archive *tar.Writer, name, relative string, entry fs.DirEntry) error {
	info, err := entry.Info()
	if err != nil {
		return err
	}
	header := &tar.Header{Name: relative, ModTime: fileTime, Mode: 0o644}
	switch {
	case entry.IsDir():
		header.Typeflag, header.Mode = tar.TypeDir, 0o755
		return archive.WriteHeader(header)
	case info.Mode()&fs.ModeSymlink != 0:
		header.Typeflag = tar.TypeSymlink
		if header.Linkname, err = os.Readlink(name); err != nil {
			return err
		}
		return archive.WriteHeader(header)
	}
	header.Typeflag, header.Size = tar.TypeReg, info.Size()
	if info.Mode()&0o100 != 0 {
		header.Mode = 0o755
	}
	file, err := os.Open(name)
	if err != nil {
		return err
	}
	defer file.Close()
	start := make([]byte, len(lfsPointer))
	n, err := io.ReadFull(file, start)
	if err != nil && !errors.Is(err, io.EOF) && !errors.Is(err, io.ErrUnexpectedEOF) {
		return err
	}
	if string(start[:n]) == lfsPointer {
		return domain.Errorf(domain.CodeUnsupportedProject, "%s is stored in Git LFS, which getSpin cannot build yet.", relative)
	}
	if err := archive.WriteHeader(header); err != nil {
		return err
	}
	_, err = io.Copy(archive, io.MultiReader(bytes.NewReader(start[:n]), file))
	return err
}

const lfsPointer = "version https://git-lfs.github.com/spec/"
