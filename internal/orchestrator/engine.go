package orchestrator

import (
	"context"
	"errors"
	"fmt"
	"os"
	"sync"
	"time"

	"getspin/internal/build"
	"getspin/internal/config"
	"getspin/internal/domain"
	"getspin/internal/engine"
	"getspin/internal/publish"
	"getspin/internal/state"
	"getspin/internal/workspace"
)

type Source interface {
	engine.SourceChecks
	Config(ctx context.Context, projectRoot string, commit domain.CommitSHA) (domain.Config, error)
	Commits(ctx context.Context, projectRoot string, from, to domain.CommitSHA) ([]domain.Commit, error)
}

type Builder interface {
	Build(ctx context.Context, req build.Request) (build.Result, error)
}

type Engine struct {
	Store     state.Store
	Source    Source
	Builder   Builder
	Cloud     engine.CloudAdapter
	Tofu      func(tofuDir string) engine.Infrastructure
	Verifier  publish.Verifier
	Approvals Approvals
	Now       func() time.Time
	NewID     func() string
	Version   string
	OpenTofu  string

	runs     sync.WaitGroup
	mu       sync.Mutex
	waiting  map[domain.DeploymentID]chan decision
	destroys map[state.Key]pendingDestroy
}

type decision struct {
	choice   engine.BranchDecision
	approval domain.ApprovalID
}

type project struct {
	*state.Project
	root   string
	config domain.Config
}

func (e *Engine) open(projectRoot string) (project, error) {
	if err := engine.ValidateRoot(projectRoot); err != nil {
		return project{}, err
	}
	cfg, err := config.Load(workspace.ConfigPath(projectRoot))
	if err != nil {
		return project{}, err
	}
	p, err := e.Store.Open(state.KeyFor(cfg))
	if err != nil {
		return project{}, err
	}
	return project{Project: p, root: projectRoot, config: cfg}, nil
}

func (e *Engine) lock(p *project, purpose state.Purpose) (*state.Lock, error) {
	holder := state.Holder{PID: os.Getpid(), Purpose: purpose, StartedAt: e.Now(), Version: e.Version}
	l, err := p.Lock(holder)
	if err != nil {
		return nil, err
	}
	if l, err = e.archiveDestroyed(p, l, holder); err != nil {
		return nil, err
	}
	blocking, err := l.Interrupted(e.Now())
	if err == nil && len(blocking) > 0 {
		err = &domain.Error{
			Code:     domain.CodeOutcomeUnknown,
			Message:  fmt.Sprintf("Deployment %s stopped in %s, and its outcome is not known yet.", blocking[0].ID, blocking[0].State),
			NextStep: "Run getspin unlock to settle it, then try again.",
			Details:  map[string]any{"deploymentId": blocking[0].ID, "state": blocking[0].State},
		}
	}
	if err != nil {
		l.Release()
		return nil, err
	}
	return l, nil
}

func (e *Engine) archiveDestroyed(p *project, l *state.Lock, holder state.Holder) (*state.Lock, error) {
	latest, err := p.Deployments(1)
	if err != nil || len(latest) == 0 || latest[0].Operation != domain.OperationDestroy || latest[0].State != domain.StateSucceeded {
		if err != nil {
			l.Release()
		}
		return l, err
	}
	closeErr := p.Close()
	_, archiveErr := e.Store.Archive(p.Key(), e.Now())
	l.Release()
	if err := errors.Join(closeErr, archiveErr); err != nil {
		return nil, err
	}
	fresh, err := e.Store.Open(p.Key())
	if err != nil {
		return nil, err
	}
	p.Project = fresh
	if l, err = p.Lock(holder); err != nil {
		return nil, err
	}
	return l, nil
}

func (e *Engine) background(work func()) {
	e.runs.Go(work)
}

func (e *Engine) Wait() { e.runs.Wait() }

func payload(err error) domain.ErrorPayload {
	if e, ok := asDomain(err); ok {
		return e.Payload()
	}
	return domain.ErrorPayload{Code: domain.CodeInternal, Message: "getSpin failed unexpectedly: " + err.Error()}
}

func asDomain(err error) (*domain.Error, bool) {
	var e *domain.Error
	ok := errors.As(err, &e)
	return e, ok
}
