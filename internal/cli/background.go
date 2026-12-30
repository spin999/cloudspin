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
	ids []domain.DeploymentID
}

func (f *followed) add(id domain.DeploymentID) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if !slices.Contains(f.ids, id) {
		f.ids = append(f.ids, id)
	}
}

func (f *followed) list() []domain.DeploymentID {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.ids)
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
		for _, id := range s.followed.list() {
			if status, err := s.engine.DeploymentStatus(ctx, s.root, id); err == nil && status.State == domain.StateAwaitingDecision {
				_, _ = s.engine.ResolveBranchMove(ctx, s.root, id, engine.CancelDeployment)
			}
		}
		select {
		case <-done:
			return
		case <-time.After(undecidedGap):
		}
	}
}
