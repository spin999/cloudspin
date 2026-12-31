package cli

import (
	"context"
	"slices"
	"sync"
	"time"

	"getspin/internal/domain"
	"getspin/internal/engine"
)

const (
	// Most commands have no work left when they end, so say nothing for this long.
	quietEnd     = 300 * time.Millisecond
	undecidedGap = time.Second
)

// followed remembers which deployments this process started. Tools of an agent can start
// them at the same time.
type followed struct {
	mu  sync.Mutex
	all []ownDeployment
}

type ownDeployment struct {
	root string
	id   domain.DeploymentID
}

func (f *followed) add(root string, id domain.DeploymentID) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if d := (ownDeployment{root, id}); !slices.Contains(f.all, d) {
		f.all = append(f.all, d)
	}
}

func (f *followed) list() []ownDeployment {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.all)
}

// finish waits for work that the engine does in the background, because ending the
// process in the middle of it can leave the site half changed. Nobody can answer a
// question any more, so a deployment that asks one is cancelled.
func (s *session) finish(ctx context.Context) {
	background, ok := s.engine.(interface{ Wait() })
	if !ok {
		return
	}
	done := make(chan struct{})
	go func() {
		background.Wait()
		close(done)
	}()
	select {
	case <-done:
		return
	case <-time.After(quietEnd):
	}
	s.info("getSpin finishes the running deployment before it ends. To end it at once, press Ctrl+C again, and run getspin unlock afterwards.")
	ctx = context.WithoutCancel(ctx)
	for {
		for _, d := range s.followed.list() {
			if status, err := s.engine.DeploymentStatus(ctx, d.root, d.id); err == nil && status.State == domain.StateAwaitingDecision {
				_, _ = s.engine.ResolveBranchMove(ctx, d.root, d.id, engine.CancelDeployment)
			}
		}
		select {
		case <-done:
			return
		case <-time.After(undecidedGap):
		}
	}
}
