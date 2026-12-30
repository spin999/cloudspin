package state

import (
	"database/sql"
	"slices"
	"strings"
	"time"

	"getspin/internal/domain"
)

var cancelledWhenInterrupted = []domain.State{
	domain.StateCheckingSource, domain.StateBuilding, domain.StateApproved, domain.StateUploading, domain.StateAwaitingDecision,
}

var blockingWhenInterrupted = []domain.State{domain.StateProvisioning, domain.StatePublishing, domain.StateVerifying}

const cancelledLine = "Cancelled: getSpin stopped before this deployment changed the live site."

func (l *Lock) Interrupted(now time.Time) ([]Deployment, error) {
	if err := l.held(); err != nil {
		return nil, err
	}
	open, err := l.project.queryDeployments(`SELECT ` + deploymentColumns + ` FROM deployments
		WHERE settled = 0 OR state NOT IN (` + finishedList() + `) ORDER BY started_at, deployment_id`)
	if err != nil {
		return nil, err
	}
	var blocking []Deployment
	for _, d := range open {
		harmless, err := l.canCancel(d, now)
		if err != nil {
			return nil, err
		}
		if harmless {
			if err := l.cancel(d.ID, now); err != nil {
				return nil, err
			}
		} else if blocks(d) {
			blocking = append(blocking, d)
		}
	}
	return blocking, nil
}

// canCancel reports whether d stopped before it changed anything. A plan that can still
// be approved is left alone.
func (l *Lock) canCancel(d Deployment, now time.Time) (bool, error) {
	if d.State == domain.StatePlanned {
		return l.planExpired(d.ID, now)
	}
	return slices.Contains(cancelledWhenInterrupted, d.State), nil
}

func blocks(d Deployment) bool {
	return slices.Contains(blockingWhenInterrupted, d.State) || d.State == domain.StateNeedsAttention && !d.Settled
}

func (l *Lock) cancel(id domain.DeploymentID, now time.Time) error {
	var plans []domain.PlanID
	err := l.project.transaction(func(tx *sql.Tx) error {
		var err error
		if plans, err = plansOf(tx, id); err != nil {
			return err
		}
		if _, err := tx.Exec(`DELETE FROM plans WHERE deployment_id = ?`, id); err != nil {
			return err
		}
		if err := advanceIn(tx, id, domain.StateCancelled, now); err != nil {
			return err
		}
		return appendLog(tx, id, domain.StateCancelled, cancelledLine, now)
	})
	if err != nil {
		return err
	}
	for _, plan := range plans {
		if err := l.DeletePlan(plan); err != nil {
			return err
		}
	}
	return nil
}

func plansOf(tx *sql.Tx, id domain.DeploymentID) ([]domain.PlanID, error) {
	rows, err := tx.Query(`SELECT plan_id FROM plans WHERE deployment_id = ?`, id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var plans []domain.PlanID
	for rows.Next() {
		var plan domain.PlanID
		if err := rows.Scan(&plan); err != nil {
			return nil, err
		}
		plans = append(plans, plan)
	}
	return plans, rows.Err()
}

func (l *Lock) planExpired(id domain.DeploymentID, now time.Time) (bool, error) {
	rows, err := l.project.db.Query(`SELECT expires_at FROM plans WHERE deployment_id = ?`, id)
	if err != nil {
		return false, stateError("cannot read the plans", err)
	}
	defer rows.Close()
	expired := true
	for rows.Next() {
		var text string
		if err := rows.Scan(&text); err != nil {
			return false, stateError("cannot read the plans", err)
		}
		expires, err := parseTime(text)
		if err != nil {
			return false, err
		}
		if expires.After(now) {
			expired = false
		}
	}
	if err := rows.Err(); err != nil {
		return false, stateError("cannot read the plans", err)
	}
	return expired, nil
}

func (l *Lock) MarkSettled(id domain.DeploymentID) error {
	if err := l.held(); err != nil {
		return err
	}
	d, err := l.project.Deployment(id)
	if err != nil {
		return err
	}
	if d.State != domain.StateNeedsAttention {
		return domain.Errorf(domain.CodeInvalidInput, "%s is %s, and only a NEEDS_ATTENTION deployment can be settled", id, d.State)
	}
	if _, err := l.project.db.Exec(`UPDATE deployments SET settled = 1 WHERE deployment_id = ?`, id); err != nil {
		return stateError("cannot write deployment "+string(id), err)
	}
	return nil
}

func finishedList() string {
	var quoted []string
	for _, s := range knownStates {
		if s.Finished() {
			quoted = append(quoted, "'"+string(s)+"'")
		}
	}
	return strings.Join(quoted, ", ")
}
