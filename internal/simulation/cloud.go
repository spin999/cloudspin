package simulation

import (
	"context"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync"

	"getspin/internal/domain"
	"getspin/internal/engine"
)

type Releases struct {
	mu        sync.Mutex
	objects   map[string]domain.ArtifactFile
	manifests map[domain.ReleaseID]domain.ArtifactManifest
}

var _ engine.ReleaseStore = (*Releases)(nil)

func NewReleases() *Releases {
	return &Releases{objects: map[string]domain.ArtifactFile{}, manifests: map[domain.ReleaseID]domain.ArtifactManifest{}}
}

func (r *Releases) Upload(ctx context.Context, _ engine.Site, id domain.ReleaseID, files engine.ArtifactFiles, progress func(uploaded, total int64)) error {
	if !id.Valid() {
		return domain.Errorf(domain.CodeInvalidInput, "The release ID must look like rel_...")
	}
	if err := files.Manifest.Validate().Err(domain.CodeInvalidInput, "The artifact manifest"); err != nil {
		return err
	}
	root, err := os.OpenRoot(files.Dir)
	if err != nil {
		return &domain.Error{Code: domain.CodeUploadFailed, Message: "The build files cannot be read.", Err: err}
	}
	defer root.Close()
	r.mu.Lock()
	defer r.mu.Unlock()
	var uploaded int64
	for _, shared := range []bool{true, false} {
		for _, f := range files.Manifest.Files {
			if f.Immutable != shared {
				continue
			}
			if err := ctx.Err(); err != nil {
				return err
			}
			if info, err := root.Stat(f.Path); err != nil || info.Size() != f.Size {
				return &domain.Error{Code: domain.CodeUploadFailed, Message: f.Path + " changed after the build. Build again before deploying.", Err: err}
			}
			key := "releases/" + string(id) + "/" + f.Path
			if shared {
				key = "shared/" + f.Path
			}
			if existing, ok := r.objects[key]; ok && existing != f {
				return &domain.Error{Code: domain.CodeUploadFailed, Message: key + " already exists in the bucket with different content. getSpin never replaces a published file."}
			}
			r.objects[key] = f
			uploaded += f.Size
			if progress != nil {
				progress(uploaded, files.Manifest.TotalSize)
			}
		}
	}
	if existing, ok := r.manifests[id]; ok && existing.Checksum != files.Manifest.Checksum {
		return &domain.Error{Code: domain.CodeUploadFailed, Message: "manifests/" + string(id) + ".json already exists in the bucket with different content. getSpin never replaces a published file."}
	}
	r.manifests[id] = files.Manifest
	return nil
}

func (r *Releases) Manifest(_ context.Context, _ engine.Site, id domain.ReleaseID) (domain.ArtifactManifest, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	m, ok := r.manifests[id]
	if !ok {
		return domain.ArtifactManifest{}, &domain.Error{Code: domain.CodeNotFound, Message: "Release " + string(id) + " has no manifest in the bucket, so it is not complete."}
	}
	return m, nil
}

func (r *Releases) Releases(context.Context, engine.Site) ([]domain.ReleaseID, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	var ids []domain.ReleaseID
	for id := range r.manifests {
		ids = append(ids, id)
	}
	slices.Sort(ids)
	return ids, nil
}

func (r *Releases) Delete(_ context.Context, _ engine.Site, id domain.ReleaseID, keep []domain.ArtifactManifest) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	inUse := map[string]bool{}
	for _, m := range keep {
		for _, f := range m.Files {
			inUse[f.Path] = true
		}
	}
	for _, f := range r.manifests[id].Files {
		if f.Immutable && !inUse[f.Path] {
			delete(r.objects, "shared/"+f.Path)
		}
	}
	for key := range r.objects {
		if strings.HasPrefix(key, "releases/"+string(id)+"/") {
			delete(r.objects, key)
		}
	}
	delete(r.manifests, id)
	return nil
}

type Pointer struct {
	mu      sync.Mutex
	live    domain.ReleaseID
	version int
}

var _ engine.LivePointer = (*Pointer)(nil)

func NewPointer() *Pointer { return &Pointer{version: 1} }

func (p *Pointer) Read(context.Context, engine.Site) (engine.LiveRelease, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return engine.LiveRelease{ReleaseID: p.live, Version: strconv.Itoa(p.version)}, nil
}

func (p *Pointer) Write(_ context.Context, _ engine.Site, to domain.ReleaseID, ifVersion string) error {
	if !to.Valid() {
		return domain.Errorf(domain.CodeInvalidInput, "The release ID must look like rel_...")
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if ifVersion != strconv.Itoa(p.version) {
		return &domain.Error{Code: domain.CodeLiveReleaseChanged, Message: "The live release was changed by someone else since getSpin read it."}
	}
	p.live = to
	p.version++
	return nil
}
