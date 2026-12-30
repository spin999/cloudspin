package verify

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"net/url"
	"path"
	"strings"
	"time"

	"getspin/internal/domain"
)

const (
	releaseHeader = "x-amz-meta-getspin-release"
	maxBody       = 1 << 20
	maxAssets     = 3
)

type Checker struct {
	Client      *http.Client
	Interval    time.Duration
	Timeout     time.Duration
	Consecutive int
}

func Default() Checker {
	return Checker{
		Client: &http.Client{
			Timeout:       15 * time.Second,
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		},
		Interval:    2 * time.Second,
		Timeout:     3 * time.Minute,
		Consecutive: 3,
	}
}

type Expect struct {
	URL      string
	Release  domain.ReleaseID
	Manifest domain.ArtifactManifest
	Routing  domain.Routing
}

type Result struct {
	Release  domain.ReleaseID `json:"release"`
	URL      string           `json:"url"`
	Rounds   int              `json:"rounds"`
	Duration time.Duration    `json:"duration"`
	Checks   []string         `json:"checks"`
}

func (c Checker) Release(ctx context.Context, e Expect) (Result, error) {
	base, err := url.Parse(e.URL)
	if err != nil || base.Scheme != "https" || base.Host == "" {
		return Result{}, domain.Errorf(domain.CodeInvalidInput, "The site address must start with https://.")
	}
	e.URL = strings.TrimSuffix(e.URL, "/")
	start := time.Now()
	limited, cancel := context.WithTimeout(ctx, c.Timeout)
	defer cancel()

	result := Result{Release: e.Release, URL: e.URL}
	var last string
	passes := 0
	for {
		result.Rounds++
		checks, failure := c.round(limited, e)
		if ctx.Err() != nil {
			return Result{}, ctx.Err()
		}
		if failure == "" {
			passes++
			if passes >= c.Consecutive {
				result.Duration, result.Checks = time.Since(start), checks
				return result, nil
			}
		} else if limited.Err() == nil || last == "" {
			passes, last = 0, failure
		}
		select {
		case <-ctx.Done():
			return Result{}, ctx.Err()
		case <-limited.Done():
			return Result{}, &domain.Error{
				Code:     domain.CodeVerificationFailed,
				Message:  fmt.Sprintf("The site did not serve release %s within %s.", e.Release, c.Timeout),
				NextStep: "Open the site to check it, then deploy again or run getspin rollback.",
				Details:  map[string]any{"lastFailure": last, "rounds": result.Rounds},
			}
		case <-time.After(c.Interval):
		}
	}
}

type response struct {
	status  int
	release string
	media   string
}

func (c Checker) get(ctx context.Context, e Expect, p string) (response, error) {
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, e.URL+p, nil)
	if err != nil {
		return response{}, err
	}
	request.Header.Set("Cache-Control", "no-cache")
	answer, err := c.Client.Do(request)
	if err != nil {
		return response{}, err
	}
	defer answer.Body.Close()
	io.Copy(io.Discard, io.LimitReader(answer.Body, maxBody))
	return response{status: answer.StatusCode, release: answer.Header.Get(releaseHeader), media: mediaType(answer.Header.Get("Content-Type"))}, nil
}

func mediaType(contentType string) string {
	media, _, err := mime.ParseMediaType(contentType)
	if err != nil {
		return strings.ToLower(strings.TrimSpace(contentType))
	}
	return media
}

func (c Checker) round(ctx context.Context, e Expect) ([]string, string) {
	var checks []string
	page := func(p, what string) string {
		r, err := c.get(ctx, e, p)
		switch {
		case err != nil:
			return fmt.Sprintf("%s did not answer: %v", p, errors.Unwrap(err))
		case r.status != http.StatusOK:
			return fmt.Sprintf("%s answered %d, expected %s", p, r.status, what)
		case r.release != string(e.Release):
			return fmt.Sprintf("%s served release %q, expected %s", p, r.release, e.Release)
		}
		return ""
	}
	missing := func(p string) string {
		r, err := c.get(ctx, e, p)
		switch {
		case err != nil:
			return fmt.Sprintf("%s did not answer: %v", p, errors.Unwrap(err))
		case r.status != http.StatusNotFound:
			return fmt.Sprintf("%s answered %d, expected 404 for a file that does not exist", p, r.status)
		}
		return ""
	}

	entry, err := c.get(ctx, e, "/")
	switch {
	case err != nil:
		return nil, fmt.Sprintf("the site did not answer over HTTPS: %v", errors.Unwrap(err))
	case entry.status != http.StatusOK:
		return nil, fmt.Sprintf("/ answered %d", entry.status)
	case entry.release != string(e.Release):
		return nil, fmt.Sprintf("/ served release %q, expected %s", entry.release, e.Release)
	case entry.media != mediaType(entryType(e.Manifest)):
		return nil, fmt.Sprintf("/ has content type %s, expected %s", entry.media, mediaType(entryType(e.Manifest)))
	}
	checks = append(checks, "the entry page is served over HTTPS from release "+string(e.Release))

	for _, f := range assets(e.Manifest) {
		r, err := c.get(ctx, e, "/"+f.Path)
		switch {
		case err != nil:
			return nil, fmt.Sprintf("/%s did not answer: %v", f.Path, errors.Unwrap(err))
		case r.status != http.StatusOK:
			return nil, fmt.Sprintf("/%s answered %d", f.Path, r.status)
		case r.media != mediaType(f.ContentType):
			return nil, fmt.Sprintf("/%s has content type %s, expected %s", f.Path, r.media, mediaType(f.ContentType))
		}
		checks = append(checks, "/"+f.Path+" loads as "+r.media)
	}

	probe := "/getspin-check-" + strings.ToLower(rand.Text())
	if e.Routing == domain.RoutingSPA {
		if failure := page(probe, "the entry page for an unknown page path"); failure != "" {
			return nil, failure
		}
		if failure := missing(probe + ".txt"); failure != "" {
			return nil, failure
		}
		return append(checks, "unknown page paths get the entry page", "missing files get 404"), ""
	}
	if failure := missing(probe); failure != "" {
		return nil, failure
	}
	checks = append(checks, "unknown pages get 404")
	if dir := subpage(e.Manifest); dir != "" {
		if failure := page("/"+dir, "the page "+dir+"/index.html"); failure != "" {
			return nil, failure
		}
		checks = append(checks, "/"+dir+" serves "+dir+"/index.html")
	}
	return checks, ""
}

func entryType(m domain.ArtifactManifest) string {
	for _, f := range m.Files {
		if f.Path == m.Entry {
			return f.ContentType
		}
	}
	return "text/html"
}

func assets(m domain.ArtifactManifest) []domain.ArtifactFile {
	var found []domain.ArtifactFile
	for _, f := range m.Files {
		media := mediaType(f.ContentType)
		if f.Immutable && (media == "text/javascript" || media == "application/javascript" || media == "text/css") {
			found = append(found, f)
		}
		if len(found) == maxAssets {
			break
		}
	}
	return found
}

func subpage(m domain.ArtifactManifest) string {
	for _, f := range m.Files {
		if f.Path != m.Entry && path.Base(f.Path) == "index.html" {
			return path.Dir(f.Path)
		}
	}
	return ""
}
