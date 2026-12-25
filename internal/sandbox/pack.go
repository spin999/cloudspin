package sandbox

import (
	"archive/tar"
	"bytes"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"time"

	"getspin/internal/domain"
)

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
		// Submodules have one too. It can hold the address and login of the Git host.
		if entry.Name() == ".git" {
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
		return domain.Errorf(domain.CodeUnsupportedProject, "%s is a Git LFS pointer instead of the real file. getSpin cannot fetch Git LFS files of submodules.", relative)
	}
	if err := archive.WriteHeader(header); err != nil {
		return err
	}
	_, err = io.Copy(archive, io.MultiReader(bytes.NewReader(start[:n]), file))
	return err
}

const lfsPointer = "version https://git-lfs.github.com/spec/"
