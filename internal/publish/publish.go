package publish

import (
	"context"
	"errors"
	"net/url"

	"getspin/internal/domain"
	"getspin/internal/engine"
	"getspin/internal/verify"
)

type Verifier interface {
	Release(ctx context.Context, e verify.Expect) (verify.Result, error)
}

type Release struct {
	ID       domain.ReleaseID
	Manifest domain.ArtifactManifest
}

type Request struct {
	Site     engine.Site
	Routing  domain.Routing
	New      Release
	Previous *Release
	Switched func()
}

type Outcome struct {
	Live         domain.ReleaseID
	Verification verify.Result
	Restored     bool
}

func Publish(ctx context.Context, pointer engine.LivePointer, verifier Verifier, r Request) (Outcome, error) {
	expected := domain.ReleaseID("")
	if r.Previous != nil {
		expected = r.Previous.ID
	}
	if site, err := url.Parse(r.Site.URL); err != nil || site.Scheme != "https" || site.Host == "" {
		return Outcome{}, domain.Errorf(domain.CodeInvalidInput, "The site address must start with https://.")
	}
	live, err := pointer.Read(ctx, r.Site)
	if err != nil {
		return Outcome{}, err
	}
	if live.ReleaseID != expected && live.ReleaseID != r.New.ID {
		return Outcome{}, changedElsewhere(live.ReleaseID, expected)
	}
	if err := ctx.Err(); err != nil {
		return Outcome{}, err
	}
	ctx = context.WithoutCancel(ctx)

	if live.ReleaseID != r.New.ID {
		if err := switchTo(ctx, pointer, r.Site, r.New.ID, expected, live.Version); err != nil {
			return Outcome{}, err
		}
	}
	if r.Switched != nil {
		r.Switched()
	}
	result, failure := verifier.Release(ctx, expect(r, r.New))
	if failure == nil {
		return Outcome{Live: r.New.ID, Verification: result}, nil
	}
	if r.Previous == nil {
		return Outcome{Live: r.New.ID}, &domain.Error{
			Code:     domain.CodeVerificationFailed,
			Message:  "Release " + string(r.New.ID) + " did not pass verification. It is live, because there was no earlier release.",
			NextStep: "Fix the site and deploy again.",
			Details:  map[string]any{"failure": payload(failure)},
			Err:      failure,
		}
	}
	return restore(ctx, pointer, verifier, r, failure)
}

func restore(ctx context.Context, pointer engine.LivePointer, verifier Verifier, r Request, failure error) (Outcome, error) {
	unknown := func(cause error) (Outcome, error) {
		return Outcome{}, &domain.Error{
			Code:     domain.CodeOutcomeUnknown,
			Message:  "Release " + string(r.New.ID) + " failed verification and putting back " + string(r.Previous.ID) + " did not finish. The site may be broken.",
			NextStep: "Run getspin status, then getspin rollback.",
			Details:  map[string]any{"release": r.New.ID, "previous": r.Previous.ID, "failure": payload(failure)},
			Err:      errors.Join(failure, cause),
		}
	}
	live, err := pointer.Read(ctx, r.Site)
	if err != nil {
		return unknown(err)
	}
	if live.ReleaseID != r.New.ID {
		return unknown(changedElsewhere(live.ReleaseID, r.New.ID))
	}
	if err := pointer.Write(ctx, r.Site, r.Previous.ID, live.Version); err != nil {
		return unknown(err)
	}
	result, err := verifier.Release(ctx, expect(r, *r.Previous))
	if err != nil {
		return unknown(err)
	}
	return Outcome{Live: r.Previous.ID, Verification: result, Restored: true}, &domain.Error{
		Code:     domain.CodeVerificationFailed,
		Message:  "Release " + string(r.New.ID) + " did not pass verification, so " + string(r.Previous.ID) + " was put back.",
		NextStep: "Fix the site and deploy again.",
		Details:  map[string]any{"restored": r.Previous.ID, "failure": payload(failure)},
		Err:      failure,
	}
}

func switchTo(ctx context.Context, pointer engine.LivePointer, site engine.Site, to, from domain.ReleaseID, version string) error {
	err := pointer.Write(ctx, site, to, version)
	var e *domain.Error
	if err == nil || errors.As(err, &e) && e.Code == domain.CodeLiveReleaseChanged {
		return err
	}
	live, readErr := pointer.Read(ctx, site)
	switch {
	case readErr != nil:
		return &domain.Error{
			Code:     domain.CodeOutcomeUnknown,
			Message:  "getSpin could not tell whether release " + string(to) + " went live.",
			NextStep: "Run getspin status to see what is live now.",
			Err:      errors.Join(err, readErr),
		}
	case live.ReleaseID == to:
		return nil
	case live.ReleaseID == from:
		return err
	}
	return changedElsewhere(live.ReleaseID, from)
}

func changedElsewhere(live, expected domain.ReleaseID) error {
	ours := string(expected)
	if ours == "" {
		ours = "nothing"
	}
	theirs := string(live)
	if theirs == "" {
		theirs = "nothing"
	}
	return &domain.Error{
		Code:     domain.CodeLiveReleaseChanged,
		Message:  "The live release is " + theirs + ", but this machine last published " + ours + ". Another machine may have deployed.",
		NextStep: "Run getspin status to see what is live now.",
	}
}

func expect(r Request, release Release) verify.Expect {
	return verify.Expect{URL: r.Site.URL, Release: release.ID, Manifest: release.Manifest, Routing: r.Routing}
}

func payload(err error) any {
	var e *domain.Error
	if errors.As(err, &e) {
		return e.Payload()
	}
	return err.Error()
}
