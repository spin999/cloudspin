package orchestrator

import (
	"context"
	"fmt"
	"runtime/debug"

	"getspin/internal/domain"
	"getspin/internal/engine"
	"getspin/internal/state"
)

type run struct {
	e        *Engine
	p        project
	lock     *state.Lock
	d        state.Deployment
	target   engine.CloudTarget
	routing  domain.Routing
	switched bool
}

func (r *run) advance(to domain.State) error {
	if err := r.lock.Advance(r.d.ID, to, r.e.Now()); err != nil {
		return err
	}
	r.d.State = to
	return nil
}

func (r *run) log(text string) {
	_ = r.lock.AppendLog(r.d.ID, r.d.State, text, r.e.Now())
}

func (r *run) save() error { return r.lock.UpdateDeployment(r.d) }

func (r *run) end(to domain.State, err error) {
	if err != nil {
		r.d.Failure = &domain.Failure{Stage: r.d.State, Error: payload(err)}
		r.log("Failed: " + r.d.Failure.Error.Message)
		if saveErr := r.save(); saveErr != nil {
			r.log("The failure could not be recorded: " + saveErr.Error())
		}
	}
	if advanceErr := r.advance(to); advanceErr != nil {
		r.log(fmt.Sprintf("Could not move to %s: %v", to, advanceErr))
		_ = r.advance(domain.StateNeedsAttention)
	}
}

func (r *run) fail(err error) {
	if r.switched || r.d.State == domain.StateVerifying {
		r.end(domain.StateNeedsAttention, err)
		return
	}
	r.end(domain.StateFailed, err)
}

func (r *run) siteMayHaveChanged() bool {
	switch r.d.State {
	case domain.StatePublishing, domain.StateVerifying, domain.StateProvisioning:
		return true
	}
	return false
}

func (r *run) finish(work func(ctx context.Context) error) {
	defer r.lock.Release()
	defer r.p.Close()
	defer func() {
		if recovered := recover(); recovered != nil {
			err := &domain.Error{Code: domain.CodeInternal, Message: fmt.Sprintf("getSpin failed unexpectedly: %v", recovered), Details: string(debug.Stack())}
			if r.siteMayHaveChanged() {
				r.end(domain.StateNeedsAttention, err)
				return
			}
			r.end(domain.StateFailed, err)
		}
	}()
	if err := work(context.Background()); err != nil {
		r.fail(err)
	}
}
