package providertest

import (
	"crypto/rand"
	"errors"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"getspin/internal/domain"
	"getspin/internal/engine"
)

const SharedPath = "assets/index-Bc4dE5f6.js"

func NewReleaseID() domain.ReleaseID { return domain.ReleaseID("rel_" + strings.ToLower(rand.Text())) }

func Artifact(t *testing.T, variant string) engine.ArtifactFiles {
	t.Helper()
	dir := t.TempDir()
	contents := map[string]string{
		"index.html": `<!doctype html><script type="module" src="/` + SharedPath + `"></script>`,
		SharedPath:   "console.log(" + `"` + variant + `"` + ")",
		"robots.txt": "User-agent: *\n",
	}
	types := map[string]string{"index.html": "text/html; charset=utf-8", SharedPath: "text/javascript; charset=utf-8", "robots.txt": "text/plain; charset=utf-8"}
	var files []domain.ArtifactFile
	for _, name := range slices.Sorted(maps.Keys(contents)) {
		path := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(contents[name]), 0o600); err != nil {
			t.Fatal(err)
		}
		files = append(files, domain.ArtifactFile{
			Path: name, Size: int64(len(contents[name])), SHA256: domain.HashBytes([]byte(contents[name])),
			ContentType: types[name], Immutable: name == SharedPath,
		})
	}
	manifest := domain.ArtifactManifest{
		SchemaVersion: 1, ProjectName: "contract", CommitSHA: domain.CommitSHA(strings.Repeat("a", 40)),
		BuildFingerprint: domain.HashBytes([]byte(variant)), CreatedAt: time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC),
		Entry: "index.html", Files: files, TotalSize: domain.TotalSize(files), Checksum: domain.ArtifactChecksum(files),
	}
	return engine.ArtifactFiles{Dir: dir, Manifest: manifest}
}

func ReleaseStore(t *testing.T, store engine.ReleaseStore, site engine.Site) {
	ctx := t.Context()
	id := NewReleaseID()
	files := Artifact(t, "a")

	t.Run("upload then read the manifest", func(t *testing.T) {
		if err := store.Upload(ctx, site, id, files, nil); err != nil {
			t.Fatal(err)
		}
		got, err := store.Manifest(ctx, site, id)
		if err != nil || !reflect.DeepEqual(got, files.Manifest) {
			t.Errorf("Manifest = %+v, %v", got, err)
		}
	})
	t.Run("uploading again resumes", func(t *testing.T) {
		if err := store.Upload(ctx, site, id, files, nil); err != nil {
			t.Error(err)
		}
	})
	t.Run("different content under a published key is refused", func(t *testing.T) {
		err := store.Upload(ctx, site, NewReleaseID(), Artifact(t, "b"), nil)
		if got := Code(err); got != domain.CodeUploadFailed {
			t.Errorf("code = %q (%v), want UPLOAD_FAILED", got, err)
		}
	})
	t.Run("an unknown release has no manifest", func(t *testing.T) {
		if _, err := store.Manifest(ctx, site, NewReleaseID()); Code(err) != domain.CodeNotFound {
			t.Errorf("err = %v, want NOT_FOUND", err)
		}
	})
	t.Run("releases lists the upload", func(t *testing.T) {
		ids, err := store.Releases(ctx, site)
		if err != nil || !slices.Contains(ids, id) {
			t.Errorf("Releases = %v, %v; want %s", ids, err, id)
		}
	})
}

func ReleaseDelete(t *testing.T, store engine.ReleaseStore, site engine.Site) {
	ctx := t.Context()
	files := Artifact(t, "a")
	first, second := NewReleaseID(), NewReleaseID()
	for _, id := range []domain.ReleaseID{first, second} {
		if err := store.Upload(ctx, site, id, files, nil); err != nil {
			t.Fatal(err)
		}
	}
	t.Run("deleting one keeps shared files a kept release lists", func(t *testing.T) {
		if err := store.Delete(ctx, site, first, []domain.ArtifactManifest{files.Manifest}); err != nil {
			t.Fatal(err)
		}
		if _, err := store.Manifest(ctx, site, first); Code(err) != domain.CodeNotFound {
			t.Errorf("deleted manifest: %v", err)
		}
		if ids, _ := store.Releases(ctx, site); slices.Contains(ids, first) || !slices.Contains(ids, second) {
			t.Errorf("Releases = %v", ids)
		}
		if err := store.Upload(ctx, site, NewReleaseID(), Artifact(t, "b"), nil); Code(err) != domain.CodeUploadFailed {
			t.Errorf("shared files were removed while in use: %v", err)
		}
	})
	t.Run("deleting the last removes the shared files", func(t *testing.T) {
		if err := store.Delete(ctx, site, second, nil); err != nil {
			t.Fatal(err)
		}
		if err := store.Upload(ctx, site, NewReleaseID(), Artifact(t, "b"), nil); err != nil {
			t.Errorf("shared files remain: %v", err)
		}
	})
	t.Run("deleting again is harmless", func(t *testing.T) {
		if err := store.Delete(ctx, site, second, nil); err != nil {
			t.Error(err)
		}
	})
}

func LivePointer(t *testing.T, pointer engine.LivePointer, site engine.Site) {
	ctx := t.Context()
	before, err := pointer.Read(ctx, site)
	if err != nil {
		t.Fatal(err)
	}
	first, second := NewReleaseID(), NewReleaseID()
	t.Run("a write changes the value and the version", func(t *testing.T) {
		if err := pointer.Write(ctx, site, first, before.Version); err != nil {
			t.Fatal(err)
		}
		after, err := pointer.Read(ctx, site)
		if err != nil || after.ReleaseID != first || after.Version == before.Version {
			t.Errorf("Read = %+v, %v (before %+v)", after, err, before)
		}
	})
	t.Run("a stale write is refused", func(t *testing.T) {
		if err := pointer.Write(ctx, site, second, before.Version); Code(err) != domain.CodeLiveReleaseChanged {
			t.Errorf("err = %v, want LIVE_RELEASE_CHANGED", err)
		}
		if after, err := pointer.Read(ctx, site); err != nil || after.ReleaseID != first {
			t.Errorf("Read = %+v, %v; want %s", after, err, first)
		}
	})
}

func Code(err error) domain.ErrorCode {
	var e *domain.Error
	if errors.As(err, &e) {
		return e.Code
	}
	return ""
}
