package state

import (
	"database/sql"
	"encoding/json/v2"
	"slices"
	"time"
	"unicode/utf8"

	"getspin/internal/domain"
)

type LogLine struct {
	Seq int64

	At time.Time

	Stage domain.State

	Text string
}

const maxLogLine = 4096

const maxLogPage = 500

type AuditAction string

const (
	AuditProvision AuditAction = "provision"
	AuditUpload    AuditAction = "upload"
	AuditPublish   AuditAction = "publish"
	AuditRollback  AuditAction = "rollback"
	AuditCleanup   AuditAction = "cleanup"
	AuditDestroy   AuditAction = "destroy"
)

var auditActions = []AuditAction{AuditProvision, AuditUpload, AuditPublish, AuditRollback, AuditCleanup, AuditDestroy}

func (l *Lock) AppendLog(id domain.DeploymentID, stage domain.State, text string, at time.Time) error {
	if err := l.held(); err != nil {
		return err
	}
	if err := appendLog(l.project.db, id, stage, text, at); err != nil {
		return stateError("cannot write the log of "+string(id), err)
	}
	return nil
}

type execer interface {
	Exec(query string, args ...any) (sql.Result, error)
}

func appendLog(db execer, id domain.DeploymentID, stage domain.State, text string, at time.Time) error {
	_, err := db.Exec(`INSERT INTO log_lines (deployment_id, seq, at, stage, text)
		SELECT ?, coalesce(max(seq), 0) + 1, ?, ?, ? FROM log_lines WHERE deployment_id = ?`,
		id, formatTime(at), stage, cutLine(text), id)
	return err
}

func cutLine(text string) string {
	if len(text) <= maxLogLine {
		return text
	}
	end := maxLogLine
	for end > 0 && !utf8.RuneStart(text[end]) {
		end--
	}
	return text[:end] + " [cut]"
}

func (p *Project) Logs(id domain.DeploymentID, after int64, limit int) ([]LogLine, error) {
	if limit < 1 || limit > maxLogPage {
		return nil, domain.Errorf(domain.CodeInvalidInput, "the limit must be from 1 to %d", maxLogPage)
	}
	rows, err := p.db.Query(`SELECT seq, at, stage, text FROM log_lines WHERE deployment_id = ? AND seq > ? ORDER BY seq LIMIT ?`,
		id, after, limit)
	if err != nil {
		return nil, stateError("cannot read the log of "+string(id), err)
	}
	defer rows.Close()
	var lines []LogLine
	for rows.Next() {
		var line LogLine
		var at string
		if err := rows.Scan(&line.Seq, &at, &line.Stage, &line.Text); err != nil {
			return nil, stateError("cannot read the log of "+string(id), err)
		}
		if !slices.Contains(knownStates, line.Stage) {
			return nil, unknownValue("state", string(line.Stage))
		}
		if line.At, err = parseTime(at); err != nil {
			return nil, err
		}
		lines = append(lines, line)
	}
	if err := rows.Err(); err != nil {
		return nil, stateError("cannot read the log of "+string(id), err)
	}
	return lines, nil
}

func (l *Lock) Audit(id domain.DeploymentID, action AuditAction, details any, at time.Time) error {
	if err := l.held(); err != nil {
		return err
	}
	if !slices.Contains(auditActions, action) {
		return domain.Errorf(domain.CodeInvalidInput, "%q is not an audited action", action)
	}
	data, err := json.Marshal(details)
	if err != nil {
		return domain.Errorf(domain.CodeInvalidInput, "cannot encode the audit details: %v", err)
	}
	_, err = l.project.db.Exec(`INSERT INTO audit (at, deployment_id, action, details) VALUES (?, ?, ?, ?)`,
		formatTime(at), id, action, string(data))
	if err != nil {
		return stateError("cannot write the audit record", err)
	}
	return nil
}
