package state

import (
	"errors"
	"os"
	"path/filepath"

	"getspin/internal/domain"
)

func writePrivateFile(dir, name string, data []byte) error {
	target := filepath.Join(dir, name)
	temp := filepath.Join(dir, "."+name+".tmp")
	if err := writeSynced(temp, data); err != nil {
		os.Remove(temp)
		return &domain.Error{Code: domain.CodeStateInvalid, Message: "cannot write " + target, Err: err}
	}
	if err := os.Rename(temp, target); err != nil {
		os.Remove(temp)
		return &domain.Error{Code: domain.CodeStateInvalid, Message: "cannot write " + target, Err: err}
	}
	if err := syncDir(dir); err != nil {
		return &domain.Error{Code: domain.CodeStateInvalid, Message: "cannot write " + target, Err: err}
	}
	return nil
}

func writeSynced(name string, data []byte) error {
	f, err := os.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	_, err = f.Write(data)
	return errors.Join(err, f.Sync(), f.Close())
}

func syncDir(dir string) error {
	d, err := os.Open(dir)
	if err != nil {
		return err
	}
	return errors.Join(d.Sync(), d.Close())
}
