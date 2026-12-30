package dashboard

import (
	"context"
	"io/fs"
	"os"
	"slices"
	"strings"
	"sync"
	"time"

	"getspin/internal/answer"
	"getspin/internal/domain"
	"getspin/internal/present"
	"getspin/internal/state"
	"getspin/internal/terminal"
)

const (
	historyLength = 30
	logPage       = 500
	comparedWith  = 5
)

// Source is a place with records of deployments.
type Source struct {
	Store     state.Store
	Simulated bool
}

type overview struct {
	Now      time.Time `json:"now"`
	Version  string    `json:"version"`
	Projects []project `json:"projects"`
}

type project struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	AccountID string `json:"accountId"`
	Region    string `json:"region"`
	Simulated bool   `json:"simulated"`
	// Problem says why the records cannot be shown.
	Problem     string           `json:"problem,omitzero"`
	Deployments []deployment     `json:"deployments"`
	Releases    []domain.Release `json:"releases"`
}

type deployment struct {
	ID             domain.DeploymentID `json:"id"`
	Operation      domain.Operation    `json:"operation"`
	State          domain.State        `json:"state"`
	Finished       bool                `json:"finished"`
	Branch         string              `json:"branch"`
	Repository     string              `json:"repository"`
	CommitSHA      domain.CommitSHA    `json:"commitSha"`
	ReleaseID      domain.ReleaseID    `json:"releaseId,omitzero"`
	ApprovalMethod string              `json:"approvalMethod,omitzero"`
	PullRequestURL string              `json:"pullRequestUrl,omitzero"`
	Failure        *domain.Failure     `json:"failure,omitzero"`
	StartedAt      time.Time           `json:"startedAt"`
	UpdatedAt      time.Time           `json:"updatedAt"`
	// Interrupted means that no getSpin process is working on it any more.
	Interrupted bool `json:"interrupted"`
	// Unsettled means that nothing can be deployed until getspin unlock has checked it.
	Unsettled bool `json:"unsettled"`
	// PlanExpiresAt is set while the plan waits for approval.
	PlanExpiresAt time.Time `json:"planExpiresAt,omitzero"`
	// Choices says what the developer can answer here for a plan.
	Choices answer.Choices `json:"choices,omitzero"`
}

// givenAnswer names the plan that the page showed, so that it cannot approve another one.
type givenAnswer struct {
	Project    string              `json:"project"`
	Deployment domain.DeploymentID `json:"deployment"`
	PlanHash   string              `json:"planHash"`
	Decision   answer.Decision     `json:"decision"`
}

type details struct {
	Now    time.Time `json:"now"`
	Stages []stage   `json:"stages"`
	Plan   *plan     `json:"plan,omitzero"`
	Logs   []logLine `json:"logs"`
	// Earlier has the stages of the successful deployments before this one, newest first.
	// They show how long each stage usually takes.
	Earlier [][]stage `json:"earlier"`
}

type stage struct {
	State     domain.State `json:"state"`
	EnteredAt time.Time    `json:"enteredAt"`
}

type plan struct {
	Subject   string                  `json:"subject"`
	Resources []domain.ResourceChange `json:"resources"`
	Warnings  []string                `json:"warnings"`
	FileCount int                     `json:"fileCount"`
	TotalSize string                  `json:"totalSize"`
	ExpiresAt time.Time               `json:"expiresAt"`
	ID        domain.PlanID           `json:"id"`
	Hash      string                  `json:"hash"`
	// Full is all that the developer must see before they approve.
	Full present.PlanView `json:"full"`
}

type logLine struct {
	Seq   int64        `json:"seq"`
	At    time.Time    `json:"at"`
	Stage domain.State `json:"stage"`
	Text  string       `json:"text"`
}

// records reads every project of its sources. It never takes a lock or writes a record,
// and keeps projects open between requests.
type records struct {
	sources []Source
	answers answer.Desk

	mu   sync.Mutex
	open map[string]opened
}

type opened struct {
	project *state.Project
	file    fs.FileInfo
}

// at identifies one project across all sources.
type at struct {
	source Source
	key    state.Key
}

func (a at) id() string {
	kind := "real"
	if a.source.Simulated {
		kind = "simulated"
	}
	return kind + "/" + a.key.AccountID + "/" + a.key.Project
}

func (r *records) find() ([]at, error) {
	var found []at
	for _, source := range r.sources {
		keys, err := source.Store.Find()
		if err != nil {
			return nil, err
		}
		for _, key := range keys {
			found = append(found, at{source, key})
		}
	}
	return found, nil
}

// project opens the records, or returns the open ones when they are still the same file.
func (r *records) project(a at) (*state.Project, error) {
	file, err := os.Stat(a.source.Store.RecordsFile(a.key))
	current, isOpen := r.open[a.id()]
	if isOpen && err == nil && os.SameFile(file, current.file) {
		return current.project, nil
	}
	if isOpen {
		current.project.Close()
		delete(r.open, a.id())
	}
	if err != nil {
		return nil, domain.Errorf(domain.CodeNotFound, "The records of this project are gone.")
	}
	p, err := a.source.Store.Open(a.key)
	if err != nil {
		return nil, err
	}
	r.open[a.id()] = opened{p, file}
	return p, nil
}

func (r *records) close() {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, o := range r.open {
		o.project.Close()
	}
	clear(r.open)
}

func (r *records) overview() ([]project, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	found, err := r.find()
	if err != nil {
		return nil, err
	}
	list := []project{}
	for _, a := range found {
		p := project{ID: a.id(), Name: a.key.Project, AccountID: a.key.AccountID, Simulated: a.source.Simulated}
		// One project with a problem must not hide the others.
		if err := r.fill(&p, a); err != nil {
			p.Problem = explain(err)
		}
		list = append(list, p)
	}
	slices.SortStableFunc(list, func(a, b project) int { return b.lastChange().Compare(a.lastChange()) })
	return list, nil
}

func (p project) lastChange() time.Time {
	if len(p.Deployments) == 0 {
		return time.Time{}
	}
	return p.Deployments[0].UpdatedAt
}

func (r *records) fill(p *project, a at) error {
	p.Deployments, p.Releases = []deployment{}, []domain.Release{}
	from, err := r.project(a)
	if err != nil {
		return err
	}
	record, err := from.Record()
	if err != nil {
		return err
	}
	p.Region = record.Region
	// Read before the deployments: one that finishes in between must not look interrupted.
	holder, held, err := from.Holder()
	if err != nil {
		return err
	}
	saved, err := from.Deployments(historyLength)
	if err != nil {
		return err
	}
	// A plan may wait for approval without a process, and a newer one can exist while an
	// older plan is carried out.
	working := slices.IndexFunc(saved, func(d state.Deployment) bool { return !d.State.Finished() && d.State != domain.StatePlanned })
	for i, d := range saved {
		waits := d.State == domain.StatePlanned
		works := held && i == working && (holder.DeploymentID == "" || holder.DeploymentID == d.ID)
		interrupted := !d.State.Finished() && !waits && !works
		var expires time.Time
		var choices answer.Choices
		if waits && d.PlanID != "" {
			waiting, err := from.Plan(d.PlanID)
			if err != nil && !domain.HasCode(err, domain.CodeNotFound) {
				return err
			}
			if expires = waiting.ExpiresAt; time.Now().Before(expires) {
				choices = r.answers.Look(waiting.Hash, a.source.Simulated)
			}
		}
		p.Deployments = append(p.Deployments, deployment{
			ID: d.ID, Operation: d.Operation, State: d.State, Finished: d.State.Finished(), Branch: d.Branch, Repository: d.Repository,
			CommitSHA: d.CommitSHA, ReleaseID: d.ReleaseID, ApprovalMethod: string(d.ApprovalMethod), PullRequestURL: d.PullRequestURL,
			Failure: d.Failure, StartedAt: d.StartedAt, UpdatedAt: d.UpdatedAt,
			Interrupted: interrupted, Unsettled: unsettled(d, interrupted), PlanExpiresAt: expires, Choices: choices,
		})
	}
	releases, err := from.Releases()
	for _, release := range releases {
		p.Releases = append(p.Releases, release.Release)
	}
	return err
}

// unsettled follows the rule of the state package: getSpin refuses to deploy when it
// stopped while it was changing the site.
func unsettled(d state.Deployment, interrupted bool) bool {
	if d.State == domain.StateNeedsAttention {
		return !d.Settled
	}
	return interrupted && slices.Contains([]domain.State{domain.StateProvisioning, domain.StatePublishing, domain.StateVerifying}, d.State)
}

// answer passes the developer's answer on, if the plan is still the one they saw.
func (r *records) answer(ctx context.Context, in givenAnswer) error {
	if in.Decision != answer.Approve && in.Decision != answer.Cancel {
		return domain.Errorf(domain.CodeInvalidInput, "The answer must be approve or cancel.")
	}
	simulated, err := r.waitsFor(in)
	if err != nil {
		return err
	}
	// It can take minutes until the person confirms, and the page must stay up to date.
	return r.answers.Send(ctx, in.PlanHash, simulated, in.Decision)
}

func (r *records) waitsFor(in givenAnswer) (simulated bool, err error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	found, err := r.find()
	if err != nil {
		return false, err
	}
	i := slices.IndexFunc(found, func(a at) bool { return a.id() == in.Project })
	if i < 0 {
		return false, domain.Errorf(domain.CodeNotFound, "The records of this project are gone.")
	}
	from, err := r.project(found[i])
	if err != nil {
		return false, err
	}
	d, err := from.Deployment(in.Deployment)
	if err != nil {
		return false, err
	}
	saved, err := from.Plan(d.PlanID)
	if err != nil {
		return false, err
	}
	if d.State != domain.StatePlanned || saved.DeploymentID != d.ID || saved.Hash != in.PlanHash || saved.Plan.Hash() != in.PlanHash {
		return false, domain.Errorf(domain.CodeApprovalMismatch, "The plan changed since this page showed it. Check it again.")
	}
	return found[i].source.Simulated, nil
}

// details returns one deployment, with the log lines after the given one.
func (r *records) details(projectID string, id domain.DeploymentID, after int64) (details, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	d := details{Stages: []stage{}, Logs: []logLine{}, Earlier: [][]stage{}}
	found, err := r.find()
	if err != nil {
		return d, err
	}
	i := slices.IndexFunc(found, func(a at) bool { return a.id() == projectID })
	if i < 0 {
		return d, domain.Errorf(domain.CodeNotFound, "The records of this project are gone.")
	}
	from, err := r.project(found[i])
	if err != nil {
		return d, err
	}
	saved, err := from.Deployment(id)
	if err != nil {
		return d, err
	}
	if d.Stages, err = stagesOf(from, id); err != nil {
		return d, err
	}
	if d.Earlier, err = earlierStages(from, saved); err != nil {
		return d, err
	}
	if saved.PlanID != "" {
		p, err := from.Plan(saved.PlanID)
		switch {
		case err == nil && p.DeploymentID == id:
			d.Plan = &plan{
				Subject: terminal.Clean(p.Plan.Source.Commit.Subject), Resources: p.Plan.Resources, Warnings: p.Plan.Warnings,
				FileCount: p.Plan.Artifact.FileCount, TotalSize: terminal.FormatBytes(p.Plan.Artifact.TotalSize), ExpiresAt: p.ExpiresAt,
				ID: p.Plan.PlanID, Hash: p.Hash, Full: present.View(p.Plan),
			}
		case err != nil && !domain.HasCode(err, domain.CodeNotFound):
			return d, err
		}
	}
	lines, err := from.Logs(id, after, logPage)
	for _, l := range lines {
		d.Logs = append(d.Logs, logLine{l.Seq, l.At, l.Stage, terminal.Clean(l.Text)})
	}
	return d, err
}

func stagesOf(from *state.Project, id domain.DeploymentID) ([]stage, error) {
	saved, err := from.Stages(id)
	list := []stage{}
	for _, s := range saved {
		list = append(list, stage{s.State, s.EnteredAt})
	}
	return list, err
}

func earlierStages(from *state.Project, d state.Deployment) ([][]stage, error) {
	list := [][]stage{}
	saved, err := from.Deployments(historyLength)
	if err != nil {
		return list, err
	}
	for _, other := range saved {
		if other.Operation != d.Operation || other.State != domain.StateSucceeded || !other.StartedAt.Before(d.StartedAt) {
			continue
		}
		stages, err := stagesOf(from, other.ID)
		if err != nil {
			return list, err
		}
		if list = append(list, stages); len(list) == comparedWith {
			break
		}
	}
	return list, nil
}

// explain returns the text of a known error. Others may contain anything.
func explain(err error) string {
	known, ok := domainError(err)
	if !ok {
		return "The records cannot be read."
	}
	return terminal.Clean(strings.TrimSpace(known.Message + ". " + known.NextStep))
}
