package orchestrator

import (
	"context"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"strconv"

	"getspin/internal/domain"
	"getspin/internal/engine"
	"getspin/internal/source"
	"getspin/internal/state"
)

func (e *Engine) DeploymentStatus(ctx context.Context, projectRoot string, id domain.DeploymentID) (domain.DeploymentStatus, error) {
	p, err := e.open(projectRoot)
	if err != nil {
		return domain.DeploymentStatus{}, err
	}
	defer p.Close()
	d, err := p.Deployment(id)
	if err != nil {
		return domain.DeploymentStatus{}, err
	}
	return e.status(ctx, p, d), nil
}

func (e *Engine) status(ctx context.Context, p project, d state.Deployment) domain.DeploymentStatus {
	s := domain.DeploymentStatus{
		DeploymentID: d.ID, Operation: d.Operation, State: d.State, StartedAt: d.StartedAt, UpdatedAt: d.UpdatedAt,
		PlanID: d.PlanID, ReleaseID: d.ReleaseID, PullRequestURL: d.PullRequestURL, Failure: d.Failure,
	}
	if d.State == domain.StateAwaitingDecision {
		s.BranchCheck = d.BranchCheck
	}
	switch d.State {
	case domain.StateSucceeded, domain.StateReverted, domain.StateFailed, domain.StateNeedsAttention:
		if site, err := e.Tofu(p.TofuDir()).Site(ctx, engine.NewCloudTarget(p.config)); err == nil {
			s.URL = site.URL
		}
	}
	return s
}

func (e *Engine) DeploymentLogs(_ context.Context, in engine.LogsInput) (engine.Logs, error) {
	if err := in.Validate(); err != nil {
		return engine.Logs{}, err
	}
	var after int64
	if in.Cursor != "" {
		var err error
		if after, err = strconv.ParseInt(in.Cursor, 10, 64); err != nil || after < 0 {
			return engine.Logs{}, domain.Errorf(domain.CodeInvalidInput, "The cursor is not valid.")
		}
	}
	p, err := e.open(in.ProjectRoot)
	if err != nil {
		return engine.Logs{}, err
	}
	defer p.Close()
	if _, err := p.Deployment(in.DeploymentID); err != nil {
		return engine.Logs{}, err
	}
	lines, err := p.Logs(in.DeploymentID, after, in.Limit)
	if err != nil {
		return engine.Logs{}, err
	}
	logs := engine.Logs{Lines: make([]engine.LogLine, len(lines))}
	for i, l := range lines {
		logs.Lines[i] = engine.LogLine{At: l.At, Stage: l.Stage, Text: l.Text}
	}
	if len(lines) == in.Limit {
		logs.NextCursor = strconv.FormatInt(lines[len(lines)-1].Seq, 10)
	}
	return logs, nil
}

func (e *Engine) ListReleases(_ context.Context, projectRoot string) ([]domain.Release, error) {
	p, err := e.open(projectRoot)
	if err != nil {
		return nil, err
	}
	defer p.Close()
	releases, err := p.Releases()
	if err != nil {
		return nil, err
	}
	list := make([]domain.Release, len(releases))
	for i, r := range releases {
		list[i] = r.Release
	}
	return list, nil
}

func (e *Engine) CheckSource(ctx context.Context, in engine.SourceInput) (engine.SourceStatus, error) {
	at, err := source.Locate(in)
	if err != nil {
		return engine.SourceStatus{}, err
	}
	report, err := e.Source.Inspect(ctx, at)
	if err != nil {
		return engine.SourceStatus{Report: report}, err
	}
	status := engine.SourceStatus{Report: report}
	p, err := e.open(in.ProjectRoot)
	if err != nil {
		return status, err
	}
	defer p.Close()
	record, err := p.Record()
	if err != nil {
		return status, err
	}
	releases, err := p.Releases()
	if err != nil {
		return status, err
	}
	if live := liveRelease(releases, record.LiveReleaseID); live != nil {
		status.LiveCommitSHA = live.CommitSHA
	}
	return status, nil
}

func (e *Engine) ListCloudProviders(context.Context) ([]engine.CloudProvider, error) {
	return []engine.CloudProvider{
		{Provider: string(e.Cloud.Provider), Available: true, Services: e.Cloud.Services},
		{Provider: "gcp"},
		{Provider: "azure"},
	}, nil
}

func encode(v any) (jsontext.Value, error) {
	data, err := json.Marshal(v)
	return jsontext.Value(data), err
}
