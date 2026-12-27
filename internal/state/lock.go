package state

import (
	"encoding/json/v2"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"syscall"
	"time"

	"getspin/internal/domain"
)

type Purpose string

const (
	PurposePlan        Purpose = "plan"
	PurposeDeploy      Purpose = "deploy"
	PurposeRollback    Purpose = "rollback"
	PurposeDestroy     Purpose = "destroy"
	PurposeUnlock      Purpose = "unlock"
	PurposeCleanup     Purpose = "cleanup"
	PurposeStateExport Purpose = "state export"
	PurposeStateImport Purpose = "state import"
)

var purposes = []Purpose{
	PurposePlan, PurposeDeploy, PurposeRollback, PurposeDestroy,
	PurposeUnlock, PurposeCleanup, PurposeStateExport, PurposeStateImport,
}

type Holder struct {
	PID          int                 `json:"pid"`
	DeploymentID domain.DeploymentID `json:"deploymentId,omitzero"`
	Purpose      Purpose             `json:"purpose"`
	StartedAt    time.Time           `json:"startedAt"`
	Version      string              `json:"version"`
}

type Lock struct {
	project *Project

	file *os.File
}

func lockFolder(dir string, h Holder) (*os.File, error) {
	if !slices.Contains(purposes, h.Purpose) {
		return nil, domain.Errorf(domain.CodeInvalidInput, "%q is not a reason to take the lock", h.Purpose)
	}
	name := filepath.Join(dir, "lock")
	f, err := os.OpenFile(name, os.O_RDWR|os.O_CREATE|syscall.O_NOFOLLOW, 0o600)
	if err != nil {
		return nil, &domain.Error{Code: domain.CodeStateInvalid, Message: "cannot open the lock file " + name, Err: err}
	}
	if err := checkPrivate(name); err != nil {
		f.Close()
		return nil, err
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		defer f.Close()
		if errors.Is(err, syscall.EWOULDBLOCK) {
			return nil, lockedError(f)
		}
		return nil, &domain.Error{Code: domain.CodeStateInvalid, Message: "cannot lock " + name, Err: err}
	}
	data, err := json.Marshal(h)
	if err == nil {
		err = writeHolder(f, data)
	}
	if err != nil {
		f.Close()
		return nil, &domain.Error{Code: domain.CodeStateInvalid, Message: "cannot write the lock file " + name, Err: err}
	}
	return f, nil
}

func writeHolder(f *os.File, data []byte) error {
	if err := f.Truncate(0); err != nil {
		return err
	}
	if _, err := f.WriteAt(data, 0); err != nil {
		return err
	}
	return f.Sync()
}

func lockedError(f *os.File) error {
	var holder Holder
	message := "another getSpin operation is running on this project"
	data, err := io.ReadAll(f)
	if err != nil || json.Unmarshal(data, &holder) != nil {
		holder = Holder{}
		message = "another getSpin operation holds the lock on this project, and its details cannot be read"
	}
	return &domain.Error{
		Code:     domain.CodeLocked,
		Message:  message,
		NextStep: "Wait for it to finish, then try again.",
		Details:  holder,
	}
}

func (l *Lock) Release() error {
	if l.file == nil {
		return domain.Errorf(domain.CodeInvalidInput, "the lock was already released")
	}
	f := l.file
	l.file = nil
	err := errors.Join(f.Truncate(0), syscall.Flock(int(f.Fd()), syscall.LOCK_UN), f.Close())
	if err != nil {
		return &domain.Error{Code: domain.CodeStateInvalid, Message: "cannot release the lock", Err: err}
	}
	return nil
}
