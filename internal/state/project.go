package state

import (
	"database/sql"
	"errors"
	"io/fs"
	"net/url"
	"os"
	"path/filepath"
	"slices"

	"getspin/internal/domain"
)

type Project struct {
	key Key

	dir string

	db *sql.DB
}

func (s Store) Open(k Key) (*Project, error) {
	if err := k.Validate(); err != nil {
		return nil, err
	}
	return s.openAt(k, s.dir(k))
}

func (s Store) openAt(k Key, dir string) (*Project, error) {
	if err := ensurePrivateDir(s.root, dir); err != nil {
		return nil, err
	}
	records := filepath.Join(dir, "records.db")
	if err := createRecords(dir, records); err != nil {
		return nil, err
	}
	db, err := sql.Open("sqlite", "file:"+(&url.URL{Path: records}).EscapedPath()+
		"?_txlock=immediate&_pragma=journal_mode(WAL)&_pragma=synchronous(FULL)&_pragma=busy_timeout(5000)&_pragma=foreign_keys(1)")
	if err != nil {
		return nil, stateError("cannot open "+records, err)
	}
	p := &Project{key: k, dir: dir, db: db}
	if err := p.prepare(s.root); err != nil {
		db.Close()
		return nil, err
	}
	return p, nil
}

func createRecords(dir, records string) error {
	_, err := os.Lstat(records)
	if err == nil {
		return nil
	}
	if !errors.Is(err, fs.ErrNotExist) {
		return stateError("cannot read "+records, err)
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return stateError("cannot read "+dir, err)
	}
	if slices.ContainsFunc(entries, func(e fs.DirEntry) bool { return e.Name() != finderFile }) {
		return &domain.Error{
			Code:     domain.CodeStateInvalid,
			Message:  "the records of this project are missing from " + dir,
			NextStep: "Restore them with getspin state import, or move the folder away to start again.",
		}
	}
	f, err := os.OpenFile(records, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return stateError("cannot create "+records, err)
	}
	return errors.Join(f.Close(), syncDir(dir))
}

func (p *Project) prepare(root string) error {
	if err := checkPrivate(filepath.Join(p.dir, "records.db")); err != nil {
		return err
	}
	if err := p.refuseLostRecords(); err != nil {
		return err
	}
	if err := migrate(p.db); err != nil {
		return err
	}
	if err := p.checkKey(); err != nil {
		return err
	}
	err := filepath.WalkDir(p.dir, func(path string, entry fs.DirEntry, err error) error {
		// A build in another process replaces files while this looks at them.
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		if err != nil {
			return stateError("cannot read "+path, err)
		}
		if entry.Name() == finderFile && entry.Type().IsRegular() {
			return nil
		}
		if path == filepath.Join(p.TofuDir(), "work") && entry.IsDir() {
			return fs.SkipDir
		}
		if err := checkPrivate(path); !errors.Is(err, fs.ErrNotExist) {
			return err
		}
		return nil
	})
	if err != nil {
		return err
	}
	for _, dir := range []string{p.TofuDir(), p.ArtifactsDir()} {
		if err := ensurePrivateDir(root, dir); err != nil {
			return err
		}
	}
	return nil
}

const finderFile = ".DS_Store"

var freshEntries = []string{"records.db", "records.db-wal", "records.db-shm", "lock"}

func (p *Project) refuseLostRecords() error {
	var tables int
	if err := p.db.QueryRow(`SELECT count(*) FROM sqlite_master WHERE name = 'schema'`).Scan(&tables); err != nil {
		return stateError("cannot read the project records", err)
	}
	if tables > 0 {
		return nil
	}
	entries, err := os.ReadDir(p.dir)
	if err != nil {
		return stateError("cannot read "+p.dir, err)
	}
	for _, entry := range entries {
		if entry.Name() != finderFile && !slices.Contains(freshEntries, entry.Name()) {
			return &domain.Error{
				Code:     domain.CodeStateInvalid,
				Message:  "the records of this project in " + p.dir + " are empty, but other state is there",
				NextStep: "Restore them with getspin state import, or move the folder away to start again.",
			}
		}
	}
	return nil
}

func (p *Project) checkKey() error {
	if _, err := p.db.Exec(
		`INSERT INTO project (id, account_id, project, environment) SELECT 1, ?, ?, ? WHERE NOT EXISTS (SELECT 1 FROM project)`,
		p.key.AccountID, p.key.Project, p.key.Environment,
	); err != nil {
		return stateError("cannot write the project record", err)
	}
	var stored Key
	if err := p.db.QueryRow(`SELECT account_id, project, environment FROM project WHERE id = 1`).
		Scan(&stored.AccountID, &stored.Project, &stored.Environment); err != nil {
		return stateError("cannot read the project record", err)
	}
	if stored != p.key {
		return &domain.Error{
			Code:     domain.CodeStateInvalid,
			Message:  "the records in " + p.dir + " belong to project " + stored.Project + " in account " + stored.AccountID,
			NextStep: "Move the folder back to where it belongs.",
		}
	}
	return nil
}

func (p *Project) Close() error {
	return p.db.Close()
}

func (p *Project) Key() Key {
	return p.key
}

func (p *Project) TofuDir() string {
	return filepath.Join(p.dir, "tofu")
}

func (p *Project) ArtifactsDir() string {
	return filepath.Join(p.dir, "artifacts")
}

func (p *Project) Lock(h Holder) (*Lock, error) {
	f, err := lockFolder(p.dir, h)
	if err != nil {
		return nil, err
	}
	return &Lock{project: p, file: f}, nil
}
