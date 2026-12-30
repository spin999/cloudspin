package orchestrator

import (
	"archive/tar"
	"bytes"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/pbkdf2"
	"crypto/rand"
	"crypto/sha256"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"

	"getspin/internal/domain"
	"getspin/internal/engine"
	"getspin/internal/state"
	"getspin/internal/workspace"
)

const (
	backupMagic      = "GETSPIN-BACKUP-1\n"
	backupIterations = 600_000
	saltSize         = 16
	maxBackup        = 256 << 20
)

func (e *Engine) ExportState(_ context.Context, in engine.BackupInput) error {
	if err := in.Validate(); err != nil {
		return err
	}
	if repo, found := workspace.RepositoryRoot(filepath.Dir(in.Path)); found {
		return domain.Errorf(domain.CodeInvalidInput, "The backup would be inside the Git repository %s. Write it outside every repository.", repo)
	}
	if _, err := os.Lstat(in.Path); err == nil {
		return domain.Errorf(domain.CodeInvalidInput, "%s already exists. Choose a new file name.", in.Path)
	}
	p, err := e.open(in.ProjectRoot)
	if err != nil {
		return err
	}
	defer p.Close()
	lock, err := p.Lock(state.Holder{PID: os.Getpid(), Purpose: state.PurposeStateExport, StartedAt: e.Now(), Version: e.Version})
	if err != nil {
		return err
	}
	defer lock.Release()
	archive, err := packState(p)
	if err != nil {
		return err
	}
	sealed, err := seal(archive, in.Passphrase)
	if err != nil {
		return err
	}
	if err := writeAtomically(in.Path, sealed); err != nil {
		return err
	}
	record, err := p.Record()
	if err != nil {
		return err
	}
	record.LastExportAt = e.Now()
	return lock.SaveRecord(record)
}

func (e *Engine) ImportState(ctx context.Context, in engine.BackupInput) ([]string, error) {
	if err := in.Validate(); err != nil {
		return nil, err
	}
	cfg, err := e.config(in.ProjectRoot)
	if err != nil {
		return nil, err
	}
	sealed, err := readLimited(in.Path)
	if err != nil {
		return nil, err
	}
	archive, err := open(sealed, in.Passphrase)
	if err != nil {
		return nil, err
	}
	records, tofuState, err := unpackState(archive)
	if err != nil {
		return nil, err
	}
	if err := e.Store.Restore(state.KeyFor(cfg), records, tofuState); err != nil {
		return nil, err
	}
	notes := []string{}
	if e.Cloud.Finder != nil {
		found, err := e.Cloud.Finder.Managed(ctx, engine.NewCloudTarget(cfg))
		if err != nil {
			return nil, err
		}
		notes = differences(tofuState, found, e.Cloud.Finder.Types())
	}
	return append(notes, "Stop deploying "+cfg.Project.Name+" from the old machine: only one machine may manage a project."), nil
}

func (e *Engine) config(projectRoot string) (domain.Config, error) {
	p, err := e.open(projectRoot)
	if err != nil {
		return domain.Config{}, err
	}
	defer p.Close()
	return p.config, nil
}

func packState(p project) ([]byte, error) {
	dir, err := os.MkdirTemp("", "getspin-export-*")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(dir)
	snapshot := filepath.Join(dir, "records.db")
	if err := p.Snapshot(snapshot); err != nil {
		return nil, err
	}
	var buf bytes.Buffer
	w := tar.NewWriter(&buf)
	for name, path := range map[string]string{"records.db": snapshot, "terraform.tfstate": filepath.Join(p.TofuDir(), "terraform.tfstate")} {
		data, err := os.ReadFile(path)
		if errors.Is(err, os.ErrNotExist) && name == "terraform.tfstate" {
			continue
		}
		if err != nil {
			return nil, err
		}
		if err := w.WriteHeader(&tar.Header{Name: name, Mode: 0o600, Size: int64(len(data)), Typeflag: tar.TypeReg}); err != nil {
			return nil, err
		}
		if _, err := w.Write(data); err != nil {
			return nil, err
		}
	}
	return buf.Bytes(), w.Close()
}

func unpackState(archive []byte) (records, tofuState []byte, err error) {
	r := tar.NewReader(bytes.NewReader(archive))
	for {
		h, err := r.Next()
		if err == io.EOF {
			break
		}
		if err != nil || h.Typeflag != tar.TypeReg {
			return nil, nil, damaged()
		}
		data, err := io.ReadAll(io.LimitReader(r, maxBackup))
		if err != nil {
			return nil, nil, damaged()
		}
		switch h.Name {
		case "records.db":
			records = data
		case "terraform.tfstate":
			tofuState = data
		default:
			return nil, nil, damaged()
		}
	}
	if records == nil {
		return nil, nil, damaged()
	}
	return records, tofuState, nil
}

func key(passphrase string, salt []byte) ([]byte, error) {
	return pbkdf2.Key(sha256.New, passphrase, salt, backupIterations, 32)
}

func seal(plain []byte, passphrase string) ([]byte, error) {
	salt := make([]byte, saltSize)
	rand.Read(salt)
	k, err := key(passphrase, salt)
	if err != nil {
		return nil, err
	}
	block, err := aes.NewCipher(k)
	if err != nil {
		return nil, err
	}
	gcm, err := cipher.NewGCMWithRandomNonce(block)
	if err != nil {
		return nil, err
	}
	header := append([]byte(backupMagic), salt...)
	return gcm.Seal(header, nil, plain, header), nil
}

func open(sealed []byte, passphrase string) ([]byte, error) {
	headerSize := len(backupMagic) + saltSize
	if len(sealed) < headerSize || string(sealed[:len(backupMagic)]) != backupMagic {
		return nil, domain.Errorf(domain.CodeInvalidInput, "This file is not a getSpin backup.")
	}
	header := sealed[:headerSize]
	k, err := key(passphrase, header[len(backupMagic):])
	if err != nil {
		return nil, err
	}
	block, err := aes.NewCipher(k)
	if err != nil {
		return nil, err
	}
	gcm, err := cipher.NewGCMWithRandomNonce(block)
	if err != nil {
		return nil, err
	}
	plain, err := gcm.Open(nil, nil, sealed[headerSize:], header)
	if err != nil {
		return nil, domain.Errorf(domain.CodeInvalidInput, "The passphrase is wrong, or the backup is damaged.")
	}
	return plain, nil
}

func damaged() error {
	return domain.Errorf(domain.CodeInvalidInput, "The backup is damaged.")
}

func readLimited(path string) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, domain.Errorf(domain.CodeInvalidInput, "%s cannot be read.", path)
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, maxBackup+1))
	if err != nil || len(data) > maxBackup {
		return nil, domain.Errorf(domain.CodeInvalidInput, "%s cannot be read, or is too large to be a getSpin backup.", path)
	}
	return data, nil
}

func writeAtomically(path string, data []byte) error {
	tmp, err := os.CreateTemp(filepath.Dir(path), ".getspin-backup-*")
	if err != nil {
		return domain.Errorf(domain.CodeInvalidInput, "%s cannot be written: %v", path, err)
	}
	defer os.Remove(tmp.Name())
	if err := tmp.Chmod(0o600); err != nil {
		tmp.Close()
		return err
	}
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Link(tmp.Name(), path); err != nil {
		return domain.Errorf(domain.CodeInvalidInput, "%s cannot be written: %v", path, err)
	}
	return nil
}

func differences(tofuState []byte, found []engine.CloudResource, types []string) []string {
	var parsed struct {
		Resources []struct {
			Mode      string `json:"mode"`
			Type      string `json:"type"`
			Instances []struct {
				Attributes struct {
					ID string `json:"id"`
				} `json:"attributes"`
			} `json:"instances"`
		} `json:"resources"`
	}
	var recorded []string
	if tofuState != nil {
		if err := json.Unmarshal(tofuState, &parsed); err != nil {
			return []string{"The OpenTofu state in the backup cannot be read, so it was not compared with AWS."}
		}
	}
	for _, r := range parsed.Resources {
		if r.Mode != "managed" || !slices.Contains(types, r.Type) {
			continue
		}
		for _, i := range r.Instances {
			recorded = append(recorded, r.Type+" "+i.Attributes.ID)
		}
	}
	var actual []string
	for _, f := range found {
		actual = append(actual, f.Type+" "+f.ID)
	}
	var notes []string
	for _, r := range recorded {
		if !slices.Contains(actual, r) {
			notes = append(notes, fmt.Sprintf("In the backup but not found in AWS: %s", r))
		}
	}
	for _, a := range actual {
		if !slices.Contains(recorded, a) {
			notes = append(notes, fmt.Sprintf("In AWS but not in the backup: %s", a))
		}
	}
	return notes
}
