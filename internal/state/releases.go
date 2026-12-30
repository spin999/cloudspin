package state

import (
	"database/sql"
	"errors"
	"time"

	"getspin/internal/domain"
)

type Release struct {
	domain.Release

	BuildFingerprint string

	ArtifactChecksum string

	VerifiedAt time.Time
}

func (l *Lock) SaveRelease(r Release) error {
	if err := l.held(); err != nil {
		return err
	}
	if !r.ReleaseID.Valid() {
		return domain.Errorf(domain.CodeInvalidInput, "%q is not a release ID", r.ReleaseID)
	}
	result, err := l.project.db.Exec(`INSERT INTO releases (release_id, deployment_id, branch, commit_sha, build_fingerprint,
		artifact_checksum, published_at, verified_at, rolled_back, retained) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, 1)
		ON CONFLICT (release_id) DO UPDATE SET verified_at = excluded.verified_at WHERE releases.deployment_id = excluded.deployment_id`,
		r.ReleaseID, r.DeploymentID, r.Branch, r.CommitSHA, r.BuildFingerprint, r.ArtifactChecksum,
		formatTime(r.PublishedAt), formatTime(r.VerifiedAt), r.RolledBack)
	if err != nil {
		return stateError("cannot save release "+string(r.ReleaseID), err)
	}
	if n, err := result.RowsAffected(); err != nil || n != 1 {
		return domain.Errorf(domain.CodeStateInvalid, "release %s belongs to another deployment", r.ReleaseID)
	}
	return nil
}

func (l *Lock) Succeed(id domain.DeploymentID, live domain.ReleaseID, at time.Time) error {
	if err := l.held(); err != nil {
		return err
	}
	return l.project.transaction(func(tx *sql.Tx) error {
		if err := requireRelease(tx, live); err != nil {
			return err
		}
		var verified string
		if err := tx.QueryRow(`SELECT verified_at FROM releases WHERE release_id = ?`, live).Scan(&verified); err != nil {
			return err
		}
		if verified == "" {
			return domain.Errorf(domain.CodeInvalidInput, "release %s has not been verified", live)
		}
		if err := advanceIn(tx, id, domain.StateSucceeded, at); err != nil {
			return err
		}
		_, err := tx.Exec(`UPDATE project SET live_release_id = ? WHERE id = 1`, live)
		return err
	})
}

func (l *Lock) SetLive(id domain.ReleaseID) error {
	if err := l.held(); err != nil {
		return err
	}
	return l.project.transaction(func(tx *sql.Tx) error {
		if err := requireRelease(tx, id); err != nil {
			return err
		}
		_, err := tx.Exec(`UPDATE project SET live_release_id = ? WHERE id = 1`, id)
		return err
	})
}

func (l *Lock) MarkRolledBack(id domain.ReleaseID) error {
	if err := l.held(); err != nil {
		return err
	}
	result, err := l.project.db.Exec(`UPDATE releases SET rolled_back = 1 WHERE release_id = ?`, id)
	if err != nil {
		return stateError("cannot write release "+string(id), err)
	}
	return requireRow(result, id)
}

func (l *Lock) MarkRemoved(id domain.ReleaseID) error {
	if err := l.held(); err != nil {
		return err
	}
	return l.project.transaction(func(tx *sql.Tx) error {
		if err := requireRelease(tx, id); err != nil {
			return err
		}
		var live domain.ReleaseID
		if err := tx.QueryRow(`SELECT live_release_id FROM project WHERE id = 1`).Scan(&live); err != nil {
			return err
		}
		if live == id {
			return domain.Errorf(domain.CodeInvalidInput, "%s is the live release and cannot be removed", id)
		}
		_, err := tx.Exec(`UPDATE releases SET retained = 0 WHERE release_id = ?`, id)
		return err
	})
}

func requireRelease(tx *sql.Tx, id domain.ReleaseID) error {
	var found int
	err := tx.QueryRow(`SELECT 1 FROM releases WHERE release_id = ?`, id).Scan(&found)
	if errors.Is(err, sql.ErrNoRows) {
		return notFound(id)
	}
	return err
}

func (p *Project) Releases() ([]Release, error) {
	rows, err := p.db.Query(`SELECT r.release_id, r.deployment_id, r.branch, r.commit_sha, r.build_fingerprint, r.artifact_checksum,
		r.published_at, r.verified_at, r.rolled_back, r.retained, r.release_id = p.live_release_id
		FROM releases r, project p WHERE p.id = 1 ORDER BY r.published_at DESC, r.release_id DESC`)
	if err != nil {
		return nil, stateError("cannot read the releases", err)
	}
	defer rows.Close()
	var list []Release
	for rows.Next() {
		var r Release
		var published, verified string
		if err := rows.Scan(&r.ReleaseID, &r.DeploymentID, &r.Branch, &r.CommitSHA, &r.BuildFingerprint, &r.ArtifactChecksum,
			&published, &verified, &r.RolledBack, &r.Retained, &r.Live); err != nil {
			return nil, stateError("cannot read the releases", err)
		}
		if r.PublishedAt, err = parseTime(published); err != nil {
			return nil, err
		}
		if r.VerifiedAt, err = parseTime(verified); err != nil {
			return nil, err
		}
		list = append(list, r)
	}
	if err := rows.Err(); err != nil {
		return nil, stateError("cannot read the releases", err)
	}
	return list, nil
}
