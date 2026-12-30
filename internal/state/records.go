package state

import (
	"database/sql"
	"embed"
	"errors"
	"io/fs"
	"path"
	"slices"
	"strconv"
	"strings"
	"time"

	"getspin/internal/domain"

	_ "modernc.org/sqlite"
)

const schemaVersion = 1

//go:embed migrations/*.sql
var migrations embed.FS

func migrate(db *sql.DB) error {
	tx, err := db.Begin()
	if err != nil {
		return stateError("cannot read the project records", err)
	}
	defer tx.Rollback()

	version, err := currentVersion(tx)
	if err != nil {
		return stateError("cannot read the project records", err)
	}
	if version > schemaVersion {
		return &domain.Error{
			Code:     domain.CodeStateInvalid,
			Message:  "the project records were written by a newer getSpin",
			NextStep: "Upgrade getSpin, then try again.",
		}
	}
	names, err := fs.Glob(migrations, "migrations/*.sql")
	if err != nil {
		return stateError("cannot read the migrations", err)
	}
	slices.Sort(names)
	for _, name := range names {
		if err := applyMigration(tx, name, version); err != nil {
			return err
		}
	}
	if err := tx.Commit(); err != nil {
		return stateError("cannot update the project records", err)
	}
	return nil
}

func currentVersion(tx *sql.Tx) (int, error) {
	if _, err := tx.Exec(`CREATE TABLE IF NOT EXISTS schema (version INTEGER NOT NULL)`); err != nil {
		return 0, err
	}
	version := 0
	err := tx.QueryRow(`SELECT version FROM schema`).Scan(&version)
	if errors.Is(err, sql.ErrNoRows) {
		_, err = tx.Exec(`INSERT INTO schema (version) VALUES (0)`)
	}
	return version, err
}

// applyMigration runs a file such as 001_initial.sql, unless the records already have it.
func applyMigration(tx *sql.Tx, name string, version int) error {
	number, err := strconv.Atoi(strings.SplitN(path.Base(name), "_", 2)[0])
	if err != nil {
		return stateError("bad migration name "+name, err)
	}
	if number <= version {
		return nil
	}
	script, err := migrations.ReadFile(name)
	if err != nil {
		return stateError("cannot read the migrations", err)
	}
	if _, err := tx.Exec(string(script)); err != nil {
		return stateError("cannot update the project records", err)
	}
	if _, err := tx.Exec(`UPDATE schema SET version = ?`, number); err != nil {
		return stateError("cannot update the project records", err)
	}
	return nil
}

func stateError(message string, err error) error {
	return &domain.Error{Code: domain.CodeStateInvalid, Message: message, Err: err}
}

func formatTime(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return t.UTC().Format(storedTime)
}

const storedTime = "2006-01-02T15:04:05.000000000Z07:00"

func parseTime(s string) (time.Time, error) {
	if s == "" {
		return time.Time{}, nil
	}
	t, err := time.Parse(time.RFC3339Nano, s)
	if err != nil {
		return time.Time{}, stateError("the project records hold an unreadable time "+strconv.Quote(s), err)
	}
	return t, nil
}
