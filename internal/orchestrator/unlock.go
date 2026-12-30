package orchestrator

import (
	"context"
	"fmt"
	"os"
	"time"

	"getspin/internal/domain"
	"getspin/internal/engine"
	"getspin/internal/state"
	"getspin/internal/verify"
)

func (e *Engine) ClearStaleLock(ctx context.Context, projectRoot string) (bool, error) {
	p, err := e.open(projectRoot)
	if err != nil {
		return false, err
	}
	lock, err := p.Lock(state.Holder{PID: os.Getpid(), Purpose: state.PurposeUnlock, StartedAt: e.Now(), Version: e.Version})
	if err != nil {
		p.Close()
		return false, err
	}
	defer p.Close()
	defer lock.Release()
	blocking, err := lock.Interrupted(e.Now())
	for _, d := range blocking {
		if err != nil {
			break
		}
		r := &run{e: e, p: p, lock: lock, d: d, target: engine.NewCloudTarget(p.config), routing: p.config.Target.Routing}
		err = r.settle(ctx)
	}
	return len(blocking) > 0, err
}

func (r *run) stage() domain.State {
	if r.d.State == domain.StateNeedsAttention && r.d.Failure != nil {
		return r.d.Failure.Stage
	}
	return r.d.State
}

func (r *run) settle(ctx context.Context) error {
	stage := r.stage()
	r.log(fmt.Sprintf("getspin unlock is settling this deployment, which stopped in %s.", stage))
	if r.d.Operation == domain.OperationDestroy {
		return r.settleDestroy(ctx)
	}
	if r.d.ReleaseID == "" || stage == domain.StateProvisioning {
		r.end(domain.StateFailed, domain.Errorf(domain.CodeProvisioningFailed, "getSpin stopped before it published anything. The next deploy plans the remaining changes."))
		return nil
	}
	site, err := r.e.Tofu(r.p.TofuDir()).Site(ctx, r.target)
	if err != nil {
		return err
	}
	live, err := r.e.Cloud.Pointer.Read(ctx, site)
	if err != nil {
		return err
	}
	switch live.ReleaseID {
	case r.d.ReleaseID:
		return r.settleSwitched(ctx, site)
	case r.d.PreviousReleaseID:
		if stage == domain.StatePublishing {
			r.end(domain.StateFailed, domain.Errorf(domain.CodePublishFailed, "getSpin stopped before the live release changed."))
			return nil
		}
		r.end(domain.StateReverted, domain.Errorf(domain.CodeVerificationFailed, "getSpin stopped while checking the new release, and %s is live again.", orNothing(live.ReleaseID)))
		return nil
	}
	return r.attention(changedElsewhere(live.ReleaseID, r.d.ReleaseID))
}

func (r *run) settleSwitched(ctx context.Context, site engine.Site) error {
	manifest, err := r.e.Cloud.Releases.Manifest(ctx, site, r.d.ReleaseID)
	if err != nil {
		return err
	}
	if r.d.State == domain.StatePublishing {
		if err := r.advance(domain.StateVerifying); err != nil {
			return err
		}
	}
	result, failure := r.e.Verifier.Release(ctx, verify.Expect{URL: site.URL, Release: r.d.ReleaseID, Manifest: manifest, Routing: r.routing})
	if verification, err := encode(result); err == nil && result.Rounds > 0 {
		r.d.Verification = verification
	}
	if failure != nil {
		if r.d.Operation == domain.OperationDeploy {
			if err := r.saveRelease(manifest, time.Time{}); err != nil {
				return err
			}
		}
		if err := r.lock.SetLive(r.d.ReleaseID); err != nil {
			return err
		}
		return r.attention(failure)
	}
	if r.d.Operation == domain.OperationRollback {
		return r.succeedRollback()
	}
	return r.succeed(manifest)
}

func (r *run) attention(err error) error {
	if r.d.State != domain.StateNeedsAttention {
		r.end(domain.StateNeedsAttention, err)
	} else {
		r.d.Failure = &domain.Failure{Stage: r.d.State, Error: payload(err)}
		if saveErr := r.save(); saveErr != nil {
			return saveErr
		}
	}
	r.log("This needs a person: " + payload(err).Message + " Roll back or deploy again once the site is fixed.")
	return r.lock.MarkSettled(r.d.ID)
}

func (r *run) settleDestroy(ctx context.Context) error {
	found, err := r.e.Cloud.Finder.Managed(ctx, r.target)
	if err != nil {
		return err
	}
	if len(found) > 0 {
		r.end(domain.StateFailed, domain.Errorf(domain.CodeProvisioningFailed, "getSpin stopped while deleting, and %d resources remain. Run getspin destroy again.", len(found)))
		return nil
	}
	return r.finishDestroy()
}
