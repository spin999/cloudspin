package state

import (
	"encoding/json/v2"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"syscall"
	"time"

	"getspin/internal/domain"
)

// Find lists the projects that have records. Unlike Open, it creates nothing.
func (s Store) Find() ([]Key, error) {
	pattern := Key{AccountID: "*", Project: "*", Environment: domain.EnvironmentProduction}
	files, err := fs.Glob(os.DirFS(s.root), filepath.Join("projects", pattern.AccountID, pattern.Project, pattern.Environment, "records.db"))
	if err != nil {
		return nil, stateError("cannot list the projects in "+s.root, err)
	}
	var keys []Key
	for _, file := range files {
		environment := filepath.Dir(file)
		project := filepath.Dir(environment)
		k := Key{AccountID: filepath.Base(filepath.Dir(project)), Project: filepath.Base(project), Environment: filepath.Base(environment)}
		if k.Validate() == nil {
			keys = append(keys, k)
		}
	}
	return keys, nil
}

// RecordsFile is the path of a project's records. A long-running reader can use it to
// notice that the records were replaced or moved away.
func (s Store) RecordsFile(k Key) string { return filepath.Join(s.dir(k), "records.db") }

// Holder returns who holds the lock, and false when nobody does. It never takes the
// lock, so it cannot get in the way of a deployment. A process that ended without
// releasing the lock does not hold it.
func (p *Project) Holder() (Holder, bool, error) {
	data, err := os.ReadFile(filepath.Join(p.dir, "lock"))
	if errors.Is(err, fs.ErrNotExist) {
		return Holder{}, false, nil
	}
	if err != nil {
		return Holder{}, false, stateError("cannot read the lock file", err)
	}
	var h Holder
	if json.Unmarshal(data, &h) != nil || h.PID <= 0 {
		return Holder{}, false, nil
	}
	err = syscall.Kill(h.PID, 0)
	return h, err == nil || errors.Is(err, syscall.EPERM), nil
}

func (s Store) Archive(k Key, at time.Time) (string, error) {
	from := s.dir(k)
	if _, err := os.Stat(filepath.Join(from, "records.db")); os.IsNotExist(err) {
		return "", domain.Errorf(domain.CodeNotFound, "There are no records for %s to archive.", k.Project)
	}
	parent := filepath.Join(s.root, "archive", k.AccountID, k.Project)
	if err := ensurePrivateDir(s.root, parent); err != nil {
		return "", err
	}
	to := filepath.Join(parent, k.Environment+"-"+at.UTC().Format("20060102T150405Z"))
	if err := os.Rename(from, to); err != nil {
		return "", stateError("cannot archive the records of "+k.Project, err)
	}
	return to, nil
}

func (s Store) Root() string { return s.root }
