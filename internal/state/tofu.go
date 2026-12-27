package state

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"time"

	"getspin/internal/domain"
)

const keptStateCopies = 20

const snapshotTime = "20060102T150405.000000000Z"

func (l *Lock) SnapshotTofuState(id domain.DeploymentID, at time.Time) error {
	if err := l.held(); err != nil {
		return err
	}
	current := filepath.Join(l.project.TofuDir(), "terraform.tfstate")
	if _, err := os.Lstat(current); errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err := checkPrivate(current); err != nil {
		return err
	}
	data, err := os.ReadFile(current)
	if err != nil {
		return stateError("cannot read "+current, err)
	}
	dir := filepath.Join(l.project.TofuDir(), "history")
	if err := ensurePrivateDir(l.project.TofuDir(), dir); err != nil {
		return err
	}
	if err := writePrivateFile(dir, at.UTC().Format(snapshotTime)+"-"+string(id)+".tfstate", data); err != nil {
		return err
	}
	return pruneHistory(dir)
}

func pruneHistory(dir string) error {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return stateError("cannot read "+dir, err)
	}
	var names []string
	for _, e := range entries {
		if e.Type().IsRegular() && filepath.Ext(e.Name()) == ".tfstate" {
			names = append(names, e.Name())
		}
	}
	slices.Sort(names)
	for len(names) > keptStateCopies {
		if err := os.Remove(filepath.Join(dir, names[0])); err != nil {
			return stateError("cannot remove an old OpenTofu state copy", err)
		}
		names = names[1:]
	}
	return nil
}
