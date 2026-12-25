// Package workspace locates a project within its Git repository.
package workspace

import (
	"os"
	"path/filepath"

	"getspin/internal/domain"
)

// RepositoryRoot returns the closest directory at or above dir that contains .git.
func RepositoryRoot(dir string) (root string, found bool) {
	for {
		if _, err := os.Stat(filepath.Join(dir, ".git")); err == nil {
			return dir, true
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return "", false
		}
		dir = parent
	}
}

// Root returns the repository root, or dir itself when it is not in a repository.
func Root(dir string) string {
	if root, found := RepositoryRoot(dir); found {
		return root
	}
	return dir
}

// ConfigPath returns where getspin.yaml belongs for the project in dir.
func ConfigPath(dir string) string { return filepath.Join(Root(dir), domain.ConfigFile) }
