package artifact

import (
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"

	"getspin/internal/domain"
)

const (
	manifestFile = "manifest.json"
	filesDir     = "dist"
	maxManifest  = 64 << 20
)

// Store keeps the artifacts of one project, by build fingerprint.
type Store struct{ dir string }

// NewStore returns a store in dir, which is created when needed.
func NewStore(dir string) Store { return Store{dir} }

// Artifact is a stored artifact.
type Artifact struct {
	Manifest domain.ArtifactManifest
	// Dir holds the files that the manifest lists.
	Dir string
}

// Save copies the files that the manifest lists from dir. It checks each one again while
// copying. An artifact with the same fingerprint is replaced.
func (s Store) Save(dir string, manifest domain.ArtifactManifest) (_ Artifact, err error) {
	if err := manifest.Validate().Err(domain.CodeArtifactInvalid, "The build artifact"); err != nil {
		return Artifact{}, err
	}
	if err := os.MkdirAll(s.dir, 0o700); err != nil {
		return Artifact{}, err
	}
	// Prepared next to its final place, so that a half-written artifact is never used.
	staging, err := os.MkdirTemp(s.dir, ".new-*")
	if err != nil {
		return Artifact{}, err
	}
	defer func() { _ = os.RemoveAll(staging) }()
	if err := copyFiles(dir, filepath.Join(staging, filesDir), manifest.Files); err != nil {
		return Artifact{}, err
	}
	text, err := json.Marshal(manifest, jsontext.WithIndent("  "))
	if err != nil {
		return Artifact{}, err
	}
	if err := os.WriteFile(filepath.Join(staging, manifestFile), append(text, '\n'), 0o600); err != nil {
		return Artifact{}, err
	}
	final := s.path(manifest.BuildFingerprint)
	if err := os.RemoveAll(final); err != nil {
		return Artifact{}, err
	}
	if err := os.Rename(staging, final); err != nil {
		return Artifact{}, err
	}
	return Artifact{Manifest: manifest, Dir: filepath.Join(final, filesDir)}, nil
}

// Load returns a stored artifact after checking every file. The error is NOT_FOUND when
// there is none, and ARTIFACT_INVALID when it was changed.
func (s Store) Load(fingerprint string) (Artifact, error) {
	if !domain.ValidSHA256(fingerprint) {
		return Artifact{}, domain.Errorf(domain.CodeInvalidInput, "The build fingerprint is not valid.")
	}
	found, err := Open(s.path(fingerprint))
	if err == nil && found.Manifest.BuildFingerprint != fingerprint {
		err = changed(errChanged)
	}
	return found, err
}

// Remove deletes a stored artifact, if there is one.
func (s Store) Remove(fingerprint string) error {
	if !domain.ValidSHA256(fingerprint) {
		return domain.Errorf(domain.CodeInvalidInput, "The build fingerprint is not valid.")
	}
	return os.RemoveAll(s.path(fingerprint))
}

func (s Store) path(fingerprint string) string { return filepath.Join(s.dir, fingerprint) }

// Open reads the artifact in dir and checks every file against the manifest.
func Open(dir string) (Artifact, error) {
	file, err := os.Open(filepath.Join(dir, manifestFile))
	if errors.Is(err, fs.ErrNotExist) {
		return Artifact{}, &domain.Error{Code: domain.CodeNotFound, Message: "This build is not stored on this machine.", Err: err}
	}
	if err != nil {
		return Artifact{}, err
	}
	defer file.Close()
	found := Artifact{Dir: filepath.Join(dir, filesDir)}
	if err := json.UnmarshalRead(io.LimitReader(file, maxManifest), &found.Manifest, json.RejectUnknownMembers(true)); err != nil {
		return Artifact{}, changed(err)
	}
	if issues := found.Manifest.Validate(); len(issues) > 0 {
		return Artifact{}, changed(errors.New(issues.String()))
	}
	return found, verify(found)
}

func verify(a Artifact) error {
	root, err := os.OpenRoot(a.Dir)
	if err != nil {
		return changed(err)
	}
	defer root.Close()
	for _, want := range a.Manifest.Files {
		got, err := describe(root, want.Path)
		if err != nil {
			return changed(err)
		}
		if got.Size != want.Size || got.SHA256 != want.SHA256 {
			return changed(errChanged)
		}
	}
	return nil
}

func changed(cause error) error {
	return &domain.Error{
		Code: domain.CodeArtifactInvalid, Message: "The stored build was changed or damaged, so it cannot be published.", NextStep: "Build it again.", Err: cause,
	}
}

func copyFiles(from, to string, files []domain.ArtifactFile) error {
	if err := os.MkdirAll(to, 0o700); err != nil {
		return err
	}
	source, err := os.OpenRoot(from)
	if err != nil {
		return err
	}
	defer source.Close()
	target, err := os.OpenRoot(to)
	if err != nil {
		return err
	}
	defer target.Close()
	for _, want := range files {
		if err := target.MkdirAll(path.Dir(want.Path), 0o700); err != nil {
			return err
		}
		out, err := target.OpenFile(want.Path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
		if err != nil {
			return err
		}
		got, err := describe(source, want.Path, out)
		if err := errors.Join(err, out.Close()); err != nil {
			return err
		}
		if got.Size != want.Size || got.SHA256 != want.SHA256 {
			return changed(errChanged)
		}
	}
	return nil
}
