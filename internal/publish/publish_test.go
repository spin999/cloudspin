package publish

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"

	"getspin/internal/domain"
	"getspin/internal/engine"
	"getspin/internal/verify"
)

type pointer struct {
	live     domain.ReleaseID
	version  int
	calls    []string
	writeErr []error
}

func (p *pointer) Read(context.Context, engine.Site) (engine.LiveRelease, error) {
	p.calls = append(p.calls, "read")
	return engine.LiveRelease{ReleaseID: p.live, Version: fmt.Sprint(p.version)}, nil
}

func (p *pointer) Write(_ context.Context, _ engine.Site, to domain.ReleaseID, ifVersion string) error {
	p.calls = append(p.calls, "write "+string(to))
	if len(p.writeErr) > 0 {
		err := p.writeErr[0]
		p.writeErr = p.writeErr[1:]
		if err != nil {
			return err
		}
	}
	if ifVersion != fmt.Sprint(p.version) {
		return &domain.Error{Code: domain.CodeLiveReleaseChanged, Message: "changed"}
	}
	p.live = to
	p.version++
	return nil
}

type verifier struct {
	failing []domain.ReleaseID
	calls   *[]string
	after   func()
}

func (v verifier) Release(_ context.Context, e verify.Expect) (verify.Result, error) {
	*v.calls = append(*v.calls, "verify "+string(e.Release))
	if v.after != nil {
		v.after()
	}
	if slices.Contains(v.failing, e.Release) {
		return verify.Result{}, &domain.Error{Code: domain.CodeVerificationFailed, Message: "did not serve " + string(e.Release)}
	}
	return verify.Result{Release: e.Release, Rounds: 3}, nil
}

func release(id domain.ReleaseID) Release { return Release{ID: id} }

func request(previous *Release) Request {
	return Request{Site: engine.Site{URL: "https://example.com"}, Routing: domain.RoutingSPA, New: release("rel_bbbbbb"), Previous: previous}
}

func code(err error) domain.ErrorCode {
	var e *domain.Error
	if errors.As(err, &e) {
		return e.Code
	}
	return ""
}

func setup(live domain.ReleaseID, failing ...domain.ReleaseID) (*pointer, verifier) {
	p := &pointer{live: live, version: 1}
	return p, verifier{failing: failing, calls: &p.calls}
}

var previous = new(release("rel_aaaaaa"))

func TestPublishSwitchesAndVerifies(t *testing.T) {
	p, v := setup("rel_aaaaaa")
	out, err := Publish(context.Background(), p, v, request(previous))
	if err != nil || out.Live != "rel_bbbbbb" || out.Restored || out.Verification.Release != "rel_bbbbbb" {
		t.Fatalf("out = %+v, %v", out, err)
	}
	if want := []string{"read", "write rel_bbbbbb", "verify rel_bbbbbb"}; !slices.Equal(p.calls, want) {
		t.Errorf("calls = %v", p.calls)
	}
}

func TestPublishFirstDeployment(t *testing.T) {
	p, v := setup("")
	if out, err := Publish(context.Background(), p, v, request(nil)); err != nil || out.Live != "rel_bbbbbb" {
		t.Errorf("out = %+v, %v", out, err)
	}
}

func TestPublishStopsWhenLiveChanged(t *testing.T) {
	for _, tc := range []struct {
		live     domain.ReleaseID
		previous *Release
	}{{"rel_xxxxxx", previous}, {"rel_xxxxxx", nil}, {"", previous}} {
		p, v := setup(tc.live)
		_, err := Publish(context.Background(), p, v, request(tc.previous))
		if code(err) != domain.CodeLiveReleaseChanged || !slices.Equal(p.calls, []string{"read"}) {
			t.Errorf("live %q: err = %v, calls = %v", tc.live, err, p.calls)
		}
	}
}

func TestPublishStaleWrite(t *testing.T) {
	p, v := setup("rel_aaaaaa")
	p.writeErr = []error{&domain.Error{Code: domain.CodeLiveReleaseChanged, Message: "changed"}}
	_, err := Publish(context.Background(), p, v, request(previous))
	if code(err) != domain.CodeLiveReleaseChanged || slices.Contains(p.calls, "verify rel_bbbbbb") {
		t.Errorf("err = %v, calls = %v", err, p.calls)
	}
}

type unclear struct {
	*pointer
	land domain.ReleaseID
}

func (u unclear) Write(ctx context.Context, site engine.Site, to domain.ReleaseID, ifVersion string) error {
	u.calls = append(u.calls, "write "+string(to))
	u.live = u.land
	u.version++
	return &domain.Error{Code: domain.CodePublishFailed, Message: "timed out"}
}

func TestPublishReadsAgainAfterUnclearWrite(t *testing.T) {
	for _, tc := range []struct {
		land domain.ReleaseID
		want domain.ErrorCode
	}{{"rel_bbbbbb", ""}, {"rel_aaaaaa", domain.CodePublishFailed}, {"rel_xxxxxx", domain.CodeLiveReleaseChanged}} {
		p, v := setup("rel_aaaaaa")
		out, err := Publish(context.Background(), unclear{p, tc.land}, v, request(previous))
		if code(err) != tc.want {
			t.Errorf("landed on %s: err = %v", tc.land, err)
		}
		if tc.want == "" && out.Live != "rel_bbbbbb" {
			t.Errorf("landed on %s: out = %+v", tc.land, out)
		}
		if tc.want != "" && slices.Contains(p.calls, "verify rel_bbbbbb") {
			t.Errorf("landed on %s: verified anyway: %v", tc.land, p.calls)
		}
	}
}

func TestFailedVerificationRestores(t *testing.T) {
	p, v := setup("rel_aaaaaa", "rel_bbbbbb")
	out, err := Publish(context.Background(), p, v, request(previous))
	if code(err) != domain.CodeVerificationFailed || out.Live != "rel_aaaaaa" || !out.Restored || p.live != "rel_aaaaaa" {
		t.Fatalf("out = %+v, err = %v, live = %s", out, err, p.live)
	}
	if !strings.Contains(err.Error(), "rel_aaaaaa") || !slices.Equal(p.calls[len(p.calls)-2:], []string{"write rel_aaaaaa", "verify rel_aaaaaa"}) {
		t.Errorf("err = %v, calls = %v", err, p.calls)
	}
}

func TestRestoreFailureIsOutcomeUnknown(t *testing.T) {
	p, v := setup("rel_aaaaaa", "rel_bbbbbb", "rel_aaaaaa")
	if _, err := Publish(context.Background(), p, v, request(previous)); code(err) != domain.CodeOutcomeUnknown || !strings.Contains(err.Error(), "rel_aaaaaa") || !strings.Contains(err.Error(), "rel_bbbbbb") {
		t.Errorf("restore not verified: %v", err)
	}

	p, v = setup("rel_aaaaaa", "rel_bbbbbb")
	p.writeErr = []error{nil, &domain.Error{Code: domain.CodePublishFailed, Message: "down"}}
	if _, err := Publish(context.Background(), p, v, request(previous)); code(err) != domain.CodeOutcomeUnknown {
		t.Errorf("restore write failed: %v", err)
	}

	p, v = setup("rel_aaaaaa", "rel_bbbbbb")
	v.after = func() { p.live, p.version = "rel_xxxxxx", p.version+1 }
	if _, err := Publish(context.Background(), p, v, request(previous)); code(err) != domain.CodeOutcomeUnknown || slices.Contains(p.calls, "write rel_aaaaaa") {
		t.Errorf("changed before restore: err = %v, calls = %v", err, p.calls)
	}
}

func TestFirstDeploymentFailureStaysLive(t *testing.T) {
	p, v := setup("", "rel_bbbbbb")
	out, err := Publish(context.Background(), p, v, request(nil))
	if code(err) != domain.CodeVerificationFailed || out.Live != "rel_bbbbbb" || out.Restored {
		t.Errorf("out = %+v, err = %v", out, err)
	}
}

func TestPublishCannotBeCancelledOnceSwitched(t *testing.T) {
	p, v := setup("rel_aaaaaa", "rel_bbbbbb")
	ctx, cancel := context.WithCancel(context.Background())
	v.after = cancel
	out, err := Publish(ctx, p, v, request(previous))
	if code(err) != domain.CodeVerificationFailed || !out.Restored || p.live != "rel_aaaaaa" {
		t.Errorf("out = %+v, err = %v, live = %s", out, err, p.live)
	}
}

func TestPublishCancelledBeforeSwitch(t *testing.T) {
	p, v := setup("rel_aaaaaa")
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := Publish(ctx, p, v, request(previous)); !errors.Is(err, context.Canceled) || slices.Contains(p.calls, "write rel_bbbbbb") {
		t.Errorf("err = %v, calls = %v", err, p.calls)
	}
}

func TestPublishResumesAfterSwitchAlreadyDone(t *testing.T) {
	p, v := setup("rel_bbbbbb")
	out, err := Publish(context.Background(), p, v, request(previous))
	if err != nil || out.Live != "rel_bbbbbb" || slices.Contains(p.calls, "write rel_bbbbbb") {
		t.Errorf("out = %+v, err = %v, calls = %v", out, err, p.calls)
	}
}

func TestPublishRefusesBadURLBeforeSwitch(t *testing.T) {
	p, v := setup("rel_aaaaaa")
	r := request(previous)
	r.Site.URL = "http://example.com"
	if _, err := Publish(context.Background(), p, v, r); code(err) != domain.CodeInvalidInput || len(p.calls) != 0 {
		t.Errorf("err = %v, calls = %v", err, p.calls)
	}
}

func TestSwitchedIsCalledBeforeVerifying(t *testing.T) {
	p, v := setup("rel_aaaaaa")
	r := request(previous)
	r.Switched = func() { p.calls = append(p.calls, "switched") }
	if _, err := Publish(context.Background(), p, v, r); err != nil {
		t.Fatal(err)
	}
	if want := []string{"read", "write rel_bbbbbb", "switched", "verify rel_bbbbbb"}; !slices.Equal(p.calls, want) {
		t.Errorf("calls = %v", p.calls)
	}
	p, v = setup("rel_aaaaaa")
	p.writeErr = []error{&domain.Error{Code: domain.CodeLiveReleaseChanged, Message: "changed"}}
	r.Switched = func() { t.Error("called without a switch") }
	Publish(context.Background(), p, v, r)
}
