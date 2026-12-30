package dashboard

import (
	"bytes"
	_ "embed"
	"io/fs"
	"net/http"
	"net/url"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"getspin/internal/domain"
)

//go:embed preview.html
var previewPage []byte

// preview shows the page with invented data. It is only for working on the page, and is
// not part of the getspin command.
type preview struct {
	dir       string
	scenarios []scenario

	mu sync.Mutex
	// loaded is when each scenario was last opened. Its deployment plays from then.
	loaded map[string]time.Time
}

// Preview serves the page from the files in dir, so that a change shows up without
// building getSpin again.
func Preview(dir string) http.Handler {
	p := &preview{dir: dir, scenarios: scenarios(), loaded: map[string]time.Time{}}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /{$}", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write(previewPage)
	})
	mux.HandleFunc("GET /preview/scenarios", func(w http.ResponseWriter, _ *http.Request) { writeJSON(w, http.StatusOK, p.scenarios) })
	mux.HandleFunc("GET /preview/version", func(w http.ResponseWriter, _ *http.Request) { writeJSON(w, http.StatusOK, p.version()) })
	mux.HandleFunc("GET /view/{scenario}/{file...}", p.file)
	mux.HandleFunc("GET /api/overview", p.overview)
	mux.HandleFunc("GET /api/deployment", p.deployment)
	mux.HandleFunc("POST /api/answer", func(w http.ResponseWriter, _ *http.Request) {
		time.Sleep(1500 * time.Millisecond) // About as long as Touch ID takes.
		writeJSON(w, http.StatusConflict, map[string]string{"message": "This is only a preview, so there is nothing to deploy."})
	})
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		mux.ServeHTTP(w, r)
	})
}

// version changes when a file of the page is saved.
func (p *preview) version() int64 {
	var newest int64
	_ = fs.WalkDir(os.DirFS(p.dir), ".", func(_ string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if info, err := entry.Info(); err == nil {
			newest = max(newest, info.ModTime().UnixNano()/int64(time.Millisecond))
		}
		return nil
	})
	return newest
}

func (p *preview) find(id string) (scenario, bool) {
	i := slices.IndexFunc(p.scenarios, func(s scenario) bool { return s.ID == id })
	if i < 0 {
		return scenario{}, false
	}
	return p.scenarios[i], true
}

func (p *preview) file(w http.ResponseWriter, r *http.Request) {
	s, ok := p.find(r.PathValue("scenario"))
	if !ok {
		http.NotFound(w, r)
		return
	}
	name := r.PathValue("file")
	if name == "" {
		name = "index.html"
		p.mu.Lock()
		p.loaded[s.ID] = time.Now()
		p.mu.Unlock()
	}
	root, err := os.OpenRoot(p.dir)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	defer root.Close()
	content, err := fs.ReadFile(root.FS(), name)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	// The rules of the real page, so that anything they block is noticed here.
	w.Header().Set("Content-Security-Policy", strings.Replace(contentPolicy, "frame-ancestors 'none'", "frame-ancestors 'self'", 1))
	http.ServeContent(w, r, name, time.Time{}, bytes.NewReader(content))
}

// asking returns the scenario of the page that sent a request, and when it was loaded.
func (p *preview) asking(r *http.Request) (scenario, time.Time, bool) {
	from, err := url.Parse(r.Referer())
	if err != nil {
		return scenario{}, time.Time{}, false
	}
	path, _ := strings.CutPrefix(from.Path, "/view/")
	id, _, _ := strings.Cut(path, "/")
	s, ok := p.find(id)
	p.mu.Lock()
	defer p.mu.Unlock()
	loaded := p.loaded[id]
	if loaded.IsZero() { // The preview was restarted while the page stayed open.
		loaded = time.Now()
		p.loaded[id] = loaded
	}
	return s, loaded, ok
}

func (p *preview) overview(w http.ResponseWriter, r *http.Request) {
	s, loaded, ok := p.asking(r)
	switch {
	case !ok:
		writeJSON(w, http.StatusNotFound, map[string]string{"message": "Open a scenario at the address of the preview."})
	case s.answer == answerNoKey:
		writeJSON(w, http.StatusUnauthorized, map[string]string{"message": "The key is missing or wrong."})
	case s.answer == answerStopped:
		panic(http.ErrAbortHandler)
	default:
		now := time.Now()
		writeJSON(w, http.StatusOK, overview{Now: now, Version: "preview", Projects: s.projects(loaded, now)})
	}
}

func (p *preview) deployment(w http.ResponseWriter, r *http.Request) {
	s, loaded, _ := p.asking(r)
	q := r.URL.Query()
	after, _ := strconv.ParseInt(q.Get("after"), 10, 64)
	d, err := s.details(q.Get("project"), domain.DeploymentID(q.Get("id")), after, loaded, time.Now())
	if err != nil {
		writeJSON(w, http.StatusNotFound, map[string]string{"message": explain(err)})
		return
	}
	writeJSON(w, http.StatusOK, d)
}
