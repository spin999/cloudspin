package state

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"syscall"

	"getspin/internal/domain"
)

func ensurePrivateDir(root, path string) error {
	rel, err := filepath.Rel(root, path)
	if err != nil || rel == ".." || strings.HasPrefix(rel, "../") {
		return domain.Errorf(domain.CodeInternal, "%s is outside the state folder %s", path, root)
	}
	dirs := []string{root}
	if rel != "." {
		current := root
		for _, part := range strings.Split(rel, string(filepath.Separator)) {
			current = filepath.Join(current, part)
			dirs = append(dirs, current)
		}
	}
	for _, dir := range dirs {
		if err := makePrivateDir(dir); err != nil {
			return err
		}
		if err := checkPrivate(dir); err != nil {
			return err
		}
	}
	return nil
}

func makePrivateDir(dir string) error {
	err := os.Mkdir(dir, 0o700)
	if errors.Is(err, fs.ErrExist) {
		return nil
	}
	if err == nil {
		err = os.Chmod(dir, 0o700)
	}
	if err != nil {
		return &domain.Error{Code: domain.CodeStateInvalid, Message: "cannot create the state folder " + dir, Err: err}
	}
	return nil
}

func checkPrivate(path string) error {
	info, err := os.Lstat(path)
	if err != nil {
		return &domain.Error{Code: domain.CodeStateInvalid, Message: "cannot read " + path, Err: err}
	}
	if info.Mode()&fs.ModeSymlink != 0 {
		return &domain.Error{
			Code:     domain.CodeStateInvalid,
			Message:  path + " is a symbolic link",
			NextStep: "Replace the link with the real file or folder.",
		}
	}
	if stat, ok := info.Sys().(*syscall.Stat_t); ok && int(stat.Uid) != os.Getuid() {
		return &domain.Error{
			Code:     domain.CodeStateInvalid,
			Message:  path + " belongs to another user",
			NextStep: "Give it back to your user with chown.",
		}
	}
	if info.Mode().Perm()&0o077 != 0 {
		mode := "600"
		if info.IsDir() {
			mode = "700"
		}
		return &domain.Error{
			Code:     domain.CodeStateInvalid,
			Message:  path + " can be read by other users",
			NextStep: "Run chmod " + mode + " " + path,
		}
	}
	return nil
}
