package state

import (
	"os"
	"path/filepath"

	"getspin/internal/domain"
)

func (p *Project) Snapshot(to string) error {
	if _, err := p.db.Exec(`VACUUM INTO ?`, to); err != nil {
		return stateError("cannot copy the project records", err)
	}
	return nil
}

func (s Store) Restore(k Key, records, tofuState []byte) error {
	if err := k.Validate(); err != nil {
		return err
	}
	if err := s.refuseHistory(k); err != nil {
		return err
	}
	dir := s.dir(k)
	staging := dir + ".restoring"
	if err := os.RemoveAll(staging); err != nil {
		return stateError("cannot prepare "+staging, err)
	}
	if err := ensurePrivateDir(s.root, filepath.Join(staging, "tofu")); err != nil {
		return err
	}
	defer os.RemoveAll(staging)
	if err := writePrivate(filepath.Join(staging, "records.db"), records); err != nil {
		return err
	}
	if tofuState != nil {
		if err := writePrivate(filepath.Join(staging, "tofu", "terraform.tfstate"), tofuState); err != nil {
			return err
		}
	}
	if err := checkRestored(s.root, staging, k); err != nil {
		return err
	}
	if err := os.RemoveAll(dir); err != nil {
		return stateError("cannot replace "+dir, err)
	}
	if err := os.Rename(staging, dir); err != nil {
		return stateError("cannot restore "+dir, err)
	}
	return nil
}

func (s Store) refuseHistory(k Key) error {
	if _, err := os.Stat(s.RecordsFile(k)); os.IsNotExist(err) {
		return nil
	}
	p, err := s.Open(k)
	if err != nil {
		return err
	}
	defer p.Close()
	record, err := p.Record()
	if err != nil {
		return err
	}
	deployments, err := p.Deployments(1)
	if err != nil {
		return err
	}
	if record.LiveReleaseID != "" || len(deployments) > 0 {
		return &domain.Error{
			Code:     domain.CodeStateInvalid,
			Message:  "This machine already has records for " + k.Project + ".",
			NextStep: "Import only on a machine that has never deployed this project, or move " + s.dir(k) + " away first.",
		}
	}
	return nil
}

func checkRestored(root, staging string, k Key) error {
	p, err := Store{root: root}.openAt(k, staging)
	if err != nil {
		return err
	}
	defer p.Close()
	_, err = p.Record()
	return err
}

func writePrivate(path string, data []byte) error {
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return stateError("cannot write "+path, err)
	}
	if _, err := f.Write(data); err != nil {
		f.Close()
		return stateError("cannot write "+path, err)
	}
	if err := f.Sync(); err != nil {
		f.Close()
		return stateError("cannot write "+path, err)
	}
	return f.Close()
}
