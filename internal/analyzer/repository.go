package analyzer

import (
	"context"
	"errors"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"syscall"

	"getspin/internal/domain"
	"getspin/internal/workspace"
)

const maxFileBytes = 1 << 20

// repository is a read-only view of a project and the repository around it. Paths are
// slash-separated and relative to the repository root. os.Root refuses any link that
// leads outside.
type repository struct {
	root *os.Root
	// project is the application's directory, or "." for the repository root.
	project string
	// name is the base name of the project directory.
	name string
}

func openRepository(projectRoot string) (*repository, error) {
	cannotOpen := func(err error) error {
		return &domain.Error{Code: domain.CodeInvalidInput, Message: "Cannot open the project directory " + projectRoot + ".", Err: err}
	}
	dir, err := filepath.EvalSymlinks(projectRoot)
	if err != nil {
		return nil, cannotOpen(err)
	}
	if info, err := os.Stat(dir); err != nil || !info.IsDir() {
		return nil, cannotOpen(errors.Join(err, errors.New("not a directory")))
	}
	top := workspace.Root(dir)
	relative, err := filepath.Rel(top, dir)
	if err != nil {
		return nil, cannotOpen(err)
	}
	root, err := os.OpenRoot(top)
	if err != nil {
		return nil, cannotOpen(err)
	}
	return &repository{root: root, project: filepath.ToSlash(relative), name: filepath.Base(dir)}, nil
}

func (r *repository) close() { _ = r.root.Close() }

// read returns false when the file is missing, too large, not a regular file, or
// outside the repository.
func (r *repository) read(name string) (string, bool) {
	// O_NONBLOCK stops a named pipe from hanging the analyzer.
	file, err := r.root.OpenFile(name, os.O_RDONLY|syscall.O_NONBLOCK, 0)
	if err != nil {
		return "", false
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Size() > maxFileBytes {
		return "", false
	}
	data, err := io.ReadAll(io.LimitReader(file, maxFileBytes))
	return string(data), err == nil
}

func (r *repository) readProject(name string) (string, bool) {
	return r.read(path.Join(r.project, name))
}

// firstInProject returns the content of the first file that exists, or "".
func (r *repository) firstInProject(names ...string) string {
	for _, name := range names {
		if text, ok := r.readProject(name); ok {
			return text
		}
	}
	return ""
}

func (r *repository) exists(name string) bool {
	_, err := r.root.Stat(name)
	return err == nil
}

// directoriesUp returns the project directory and each parent up to the repository root.
func (r *repository) directoriesUp() []string {
	dirs := []string{r.project}
	for dir := r.project; dir != "."; {
		dir = path.Dir(dir)
		dirs = append(dirs, dir)
	}
	return dirs
}

var (
	skippedDirectories = []string{"node_modules", "dist", "build", "out", "coverage", "vendor"}
	sourceExtensions   = []string{".js", ".jsx", ".mjs", ".ts", ".tsx", ".mts", ".vue", ".html"}
)

// sources calls visit with each source file in the project, without following links.
// It reports false when it stopped at limit.
func (r *repository) sources(ctx context.Context, limit int, visit func(name, text string)) (complete bool, err error) {
	complete = true
	count := 0
	err = fs.WalkDir(r.root.FS(), r.project, func(name string, entry fs.DirEntry, err error) error {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		hidden := name != r.project && strings.HasPrefix(entry.Name(), ".")
		skipped := name != r.project && slices.Contains(skippedDirectories, entry.Name())
		switch {
		case err != nil: // Unreadable directories are skipped.
			return fs.SkipDir
		case entry.IsDir() && (hidden || skipped):
			return fs.SkipDir
		case hidden || !entry.Type().IsRegular() || !slices.Contains(sourceExtensions, path.Ext(name)):
			return nil
		case count == limit:
			complete = false
			return fs.SkipAll
		}
		count++
		if text, ok := r.read(name); ok {
			visit(name, text)
		}
		return nil
	})
	return complete, err
}
