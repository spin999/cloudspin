package verify

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"getspin/internal/domain"
)

const jsPath = "assets/index-DiwrgTda.js"

type site struct {
	mu      sync.Mutex
	rounds  int
	serve   func(round int) domain.ReleaseID
	jsType  string
	routing domain.Routing
	spaMiss int
	txtHit  bool
	current domain.ReleaseID
	hits    int
}

func (s *site) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.hits++
	if r.URL.Path == "/" {
		s.rounds++
		s.current = s.serve(s.rounds)
	}
	page := func() {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("x-amz-meta-getspin-release", string(s.current))
		w.Write([]byte("<!doctype html>"))
	}
	path := r.URL.Path
	switch {
	case path == "/":
		page()
	case path == "/"+jsPath:
		w.Header().Set("Content-Type", s.jsType)
		w.Write([]byte("console.log(1)"))
	case s.routing == domain.RoutingMultiPage && path == "/about":
		page()
	case s.routing == domain.RoutingSPA && strings.HasSuffix(path, ".txt") && s.txtHit:
		page()
	case s.routing == domain.RoutingSPA && !strings.Contains(path[strings.LastIndex(path, "/"):], ".") && s.spaMiss == 0:
		page()
	default:
		http.NotFound(w, r)
	}
}

func newSite(t *testing.T, routing domain.Routing, serve func(int) domain.ReleaseID) (*site, Checker, string) {
	t.Helper()
	s := &site{serve: serve, jsType: "text/javascript; charset=utf-8", routing: routing}
	server := httptest.NewTLSServer(s)
	t.Cleanup(server.Close)
	client := server.Client()
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	return s, Checker{Client: client, Interval: 10 * time.Millisecond, Timeout: 2 * time.Second, Consecutive: 3}, server.URL
}

func always(id domain.ReleaseID) func(int) domain.ReleaseID {
	return func(int) domain.ReleaseID { return id }
}

func manifest(extra ...domain.ArtifactFile) domain.ArtifactManifest {
	files := []domain.ArtifactFile{
		{Path: "index.html", ContentType: "text/html; charset=utf-8"},
		{Path: jsPath, ContentType: "text/javascript; charset=utf-8", Immutable: true},
		{Path: "robots.txt", ContentType: "text/plain; charset=utf-8"},
	}
	return domain.ArtifactManifest{Entry: "index.html", Files: append(files, extra...)}
}

func expect(url string, routing domain.Routing, m domain.ArtifactManifest) Expect {
	return Expect{URL: url, Release: "rel_new", Manifest: m, Routing: routing}
}

func errorCode(err error) domain.ErrorCode {
	var e *domain.Error
	if errors.As(err, &e) {
		return e.Code
	}
	return ""
}

func TestVerifyPasses(t *testing.T) {
	_, c, url := newSite(t, domain.RoutingSPA, always("rel_new"))
	result, err := c.Release(context.Background(), expect(url, domain.RoutingSPA, manifest()))
	if err != nil {
		t.Fatal(err)
	}
	if result.Rounds != 3 || result.Release != "rel_new" || result.URL != url || len(result.Checks) == 0 {
		t.Errorf("result = %+v", result)
	}
}

func TestVerifyWaitsForPropagation(t *testing.T) {
	_, c, url := newSite(t, domain.RoutingSPA, func(round int) domain.ReleaseID {
		if round <= 4 {
			return "rel_old"
		}
		return "rel_new"
	})
	result, err := c.Release(context.Background(), expect(url, domain.RoutingSPA, manifest()))
	if err != nil || result.Rounds < 7 {
		t.Errorf("result = %+v, %v", result, err)
	}
}

func TestVerifyNeedsConsecutivePasses(t *testing.T) {
	_, c, url := newSite(t, domain.RoutingSPA, func(round int) domain.ReleaseID {
		if round <= 10 && round%2 == 0 {
			return "rel_old"
		}
		return "rel_new"
	})
	result, err := c.Release(context.Background(), expect(url, domain.RoutingSPA, manifest()))
	if err != nil || result.Rounds != 13 {
		t.Errorf("result = %+v, %v; want 13 rounds", result, err)
	}
}

func TestVerifyTimesOut(t *testing.T) {
	_, c, url := newSite(t, domain.RoutingSPA, always("rel_old"))
	c.Timeout = 200 * time.Millisecond
	_, err := c.Release(context.Background(), expect(url, domain.RoutingSPA, manifest()))
	var e *domain.Error
	if !errors.As(err, &e) || e.Code != domain.CodeVerificationFailed {
		t.Fatalf("err = %v", err)
	}
	details, _ := e.Details.(map[string]any)
	last, _ := details["lastFailure"].(string)
	if !strings.Contains(last, "rel_old") || !strings.Contains(last, "rel_new") {
		t.Errorf("lastFailure = %q", last)
	}
}

func TestVerifyWrongContentType(t *testing.T) {
	s, c, url := newSite(t, domain.RoutingSPA, always("rel_new"))
	s.jsType = "text/plain"
	c.Timeout = 200 * time.Millisecond
	_, err := c.Release(context.Background(), expect(url, domain.RoutingSPA, manifest()))
	if errorCode(err) != domain.CodeVerificationFailed || !strings.Contains(lastFailure(err), jsPath) {
		t.Errorf("err = %v, last = %q", err, lastFailure(err))
	}
}

func lastFailure(err error) string {
	var e *domain.Error
	if !errors.As(err, &e) {
		return ""
	}
	details, _ := e.Details.(map[string]any)
	last, _ := details["lastFailure"].(string)
	return last
}

func TestVerifySPARouting(t *testing.T) {
	s, c, url := newSite(t, domain.RoutingSPA, always("rel_new"))
	s.spaMiss = 1
	c.Timeout = 200 * time.Millisecond
	if _, err := c.Release(context.Background(), expect(url, domain.RoutingSPA, manifest())); errorCode(err) != domain.CodeVerificationFailed {
		t.Errorf("unknown page 404: %v", err)
	}
	s, c, url = newSite(t, domain.RoutingSPA, always("rel_new"))
	s.txtHit = true
	c.Timeout = 200 * time.Millisecond
	if _, err := c.Release(context.Background(), expect(url, domain.RoutingSPA, manifest())); errorCode(err) != domain.CodeVerificationFailed {
		t.Errorf("missing file 200: %v", err)
	}
}

func TestVerifyMultiPageRouting(t *testing.T) {
	about := domain.ArtifactFile{Path: "about/index.html", ContentType: "text/html; charset=utf-8"}
	_, c, url := newSite(t, domain.RoutingMultiPage, always("rel_new"))
	if _, err := c.Release(context.Background(), expect(url, domain.RoutingMultiPage, manifest(about))); err != nil {
		t.Errorf("multi-page: %v", err)
	}
	_, c, url = newSite(t, domain.RoutingSPA, always("rel_new"))
	c.Timeout = 200 * time.Millisecond
	if _, err := c.Release(context.Background(), expect(url, domain.RoutingMultiPage, manifest(about))); errorCode(err) != domain.CodeVerificationFailed {
		t.Errorf("a site that answers every page with the entry passed multi-page checks: %v", err)
	}
}

func TestVerifyRefusesHTTP(t *testing.T) {
	s, c, url := newSite(t, domain.RoutingSPA, always("rel_new"))
	_, err := c.Release(context.Background(), expect(strings.Replace(url, "https://", "http://", 1), domain.RoutingSPA, manifest()))
	if errorCode(err) != domain.CodeInvalidInput || s.hits != 0 {
		t.Errorf("err = %v, hits = %d", err, s.hits)
	}
}

func TestVerifyCancelled(t *testing.T) {
	_, c, url := newSite(t, domain.RoutingSPA, always("rel_old"))
	ctx, cancel := context.WithCancel(context.Background())
	time.AfterFunc(50*time.Millisecond, cancel)
	if _, err := c.Release(ctx, expect(url, domain.RoutingSPA, manifest())); !errors.Is(err, context.Canceled) {
		t.Errorf("err = %v", err)
	}
}

func TestDefault(t *testing.T) {
	c := Default()
	if c.Interval != 2*time.Second || c.Timeout != 3*time.Minute || c.Consecutive != 3 || c.Client.Timeout != 15*time.Second || c.Client.CheckRedirect == nil {
		t.Errorf("Default = %+v", c)
	}
}
