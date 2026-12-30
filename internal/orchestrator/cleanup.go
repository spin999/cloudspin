package orchestrator

import (
	"context"
	"fmt"

	"getspin/internal/domain"
	"getspin/internal/engine"
	"getspin/internal/state"
)

func (r *run) afterSuccess(ctx context.Context, site engine.Site) {
	removed, err := r.cleanup(ctx, site)
	if err != nil {
		r.log("Old releases were not cleaned up: " + payload(err).Message + " The next deployment tries again.")
		return
	}
	if removed > 0 {
		r.log(fmt.Sprintf("Removed %d old releases from the bucket.", removed))
	}
}

func (r *run) cleanup(ctx context.Context, site engine.Site) (int, error) {
	releases, err := r.p.Releases()
	if err != nil {
		return 0, err
	}
	kept, removed := keep(releases, r.p.config.Releases.Retain)
	if len(removed) == 0 {
		return 0, nil
	}
	var manifests []domain.ArtifactManifest
	for _, k := range kept {
		m, err := r.e.Cloud.Releases.Manifest(ctx, site, k.ReleaseID)
		if err != nil {
			return 0, err
		}
		manifests = append(manifests, m)
	}
	for i, old := range removed {
		if err := r.e.Cloud.Releases.Delete(ctx, site, old.ReleaseID, manifests); err != nil {
			return i, err
		}
		if err := r.lock.MarkRemoved(old.ReleaseID); err != nil {
			return i, err
		}
	}
	_ = r.lock.Audit(r.d.ID, state.AuditCleanup, map[string]any{"removed": len(removed)}, r.e.Now())
	return len(removed), nil
}

func keep(releases []state.Release, retain int) (kept, removed []state.Release) {
	verified, previous := 0, false
	for _, rel := range releases {
		if !rel.Retained {
			continue
		}
		ok := rel.Live
		if !rel.Live && !rel.VerifiedAt.IsZero() {
			if !previous {
				previous, ok = true, true
			}
			if verified < retain {
				ok = true
			}
			verified++
		}
		if ok {
			kept = append(kept, rel)
		} else {
			removed = append(removed, rel)
		}
	}
	return kept, removed
}
