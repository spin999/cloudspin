// Package dashboard shows deployments on a page that only this computer can open. It
// reads the saved records in a process of its own, and cannot start, stop or approve a
// deployment. It only passes the developer's answer on to the process that waits for it.
package dashboard

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"crypto/subtle"
	"embed"
	"encoding/hex"
	"encoding/json/v2"
	"errors"
	"io/fs"
	"net"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"getspin/internal/domain"
)

//go:embed page
var page embed.FS

const (
	maxNonce      = 64
	maxAnswer     = 4096
	shutdownLimit = 3 * time.Second
	// The page may load only its own files, and no other page may show it.
	contentPolicy = "default-src 'none'; script-src 'self'; style-src 'self'; font-src 'self'; img-src 'self' data:; connect-src 'self'; base-uri 'none'; form-action 'none'; frame-ancestors 'none'"
)

type server struct {
	key     string
	build   string
	version string
	port    int
	records *records
	stop    context.CancelFunc
	// seen is when somebody last looked, in Unix seconds.
	seen atomic.Int64
}

func (s *server) handler() http.Handler {
	files, err := fs.Sub(page, "page")
	if err != nil {
		panic(err)
	}
	mux := http.NewServeMux()
	mux.Handle("GET /", http.FileServerFS(files))
	mux.HandleFunc("GET /api/health", s.health)
	mux.HandleFunc("GET /api/overview", s.private(func(w http.ResponseWriter, _ *http.Request) (any, error) {
		projects, err := s.records.overview()
		return overview{Now: time.Now(), Version: s.version, Projects: projects}, err
	}))
	mux.HandleFunc("GET /api/deployment", s.private(func(w http.ResponseWriter, r *http.Request) (any, error) {
		q := r.URL.Query()
		after, _ := strconv.ParseInt(q.Get("after"), 10, 64)
		d, err := s.records.details(q.Get("project"), domain.DeploymentID(q.Get("id")), after)
		d.Now = time.Now()
		return d, err
	}))
	mux.HandleFunc("POST /api/answer", s.private(func(w http.ResponseWriter, r *http.Request) (any, error) {
		var in givenAnswer
		if err := json.UnmarshalRead(http.MaxBytesReader(w, r.Body, maxAnswer), &in, json.RejectUnknownMembers(true)); err != nil {
			return nil, domain.Errorf(domain.CodeInvalidInput, "The answer cannot be read.")
		}
		return struct{}{}, s.records.answer(r.Context(), in)
	}))
	mux.HandleFunc("POST /api/stop", s.private(func(http.ResponseWriter, *http.Request) (any, error) {
		// Shutdown waits for this answer to be sent.
		s.stop()
		return struct{}{}, nil
	}))
	return s.guard(mux)
}

// guard refuses requests under another host name, which a hostile website could point at
// this computer.
func (s *server) guard(next http.Handler) http.Handler {
	port := strconv.Itoa(s.port)
	hosts := []string{net.JoinHostPort("localhost", port), net.JoinHostPort("127.0.0.1", port), net.JoinHostPort("::1", port)}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !slices.Contains(hosts, r.Host) {
			http.Error(w, "Open the dashboard at localhost.", http.StatusForbidden)
			return
		}
		h := w.Header()
		h.Set("Content-Security-Policy", contentPolicy)
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Referrer-Policy", "no-referrer")
		h.Set("Cross-Origin-Resource-Policy", "same-origin")
		h.Set("Cache-Control", "no-store")
		next.ServeHTTP(w, r)
	})
}

// private answers only requests that carry the key. Other users of this computer can
// reach the port too, but cannot read the key.
func (s *server) private(answer func(http.ResponseWriter, *http.Request) (any, error)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		key, _ := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
		if subtle.ConstantTimeCompare([]byte(key), []byte(s.key)) != 1 {
			writeJSON(w, http.StatusUnauthorized, map[string]string{"message": "The key is missing or wrong."})
			return
		}
		s.seen.Store(time.Now().Unix())
		data, err := answer(w, r)
		if err != nil {
			status := http.StatusInternalServerError
			switch _, ok := domainError(err); {
			case domain.HasCode(err, domain.CodeNotFound):
				status = http.StatusNotFound
			case ok && r.Method == http.MethodPost:
				status = http.StatusConflict
			}
			writeJSON(w, status, map[string]string{"message": explain(err)})
			return
		}
		writeJSON(w, http.StatusOK, data)
	}
}

type healthAnswer struct {
	Proof string `json:"proof"`
	Build string `json:"build"`
}

// health proves that this server knows the key, without revealing it. So the getspin
// command never sends the key to another program that took over the port.
func (s *server) health(w http.ResponseWriter, r *http.Request) {
	nonce := r.URL.Query().Get("nonce")
	if len(nonce) == 0 || len(nonce) > maxNonce {
		writeJSON(w, http.StatusBadRequest, map[string]string{"message": "The nonce is missing."})
		return
	}
	writeJSON(w, http.StatusOK, healthAnswer{Proof: proof(s.key, nonce), Build: s.build})
}

func proof(key, nonce string) string {
	mac := hmac.New(sha256.New, []byte(key))
	mac.Write([]byte("getspin dashboard " + nonce))
	return hex.EncodeToString(mac.Sum(nil))
}

func writeJSON(w http.ResponseWriter, status int, data any) {
	body, err := json.Marshal(data)
	if err != nil {
		status, body = http.StatusInternalServerError, []byte(`{"message":"The answer cannot be written."}`)
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_, _ = w.Write(body)
}

// serve answers until ctx ends, a stop request arrives, or nobody has looked for idle.
func (s *server) serve(ctx context.Context, listeners []net.Listener, idle time.Duration) error {
	ctx, s.stop = context.WithCancel(ctx)
	defer s.stop()
	s.seen.Store(time.Now().Unix())
	defer s.records.close()

	web := &http.Server{Handler: s.handler(), ReadHeaderTimeout: 5 * time.Second, IdleTimeout: time.Minute}
	failed := make(chan error, len(listeners))
	for _, l := range listeners {
		go func() { failed <- web.Serve(l) }()
	}
	check := time.NewTicker(max(min(idle/4, time.Minute), time.Millisecond))
	defer check.Stop()
	for {
		select {
		case err := <-failed:
			web.Close()
			return err
		case <-check.C:
			if time.Since(time.Unix(s.seen.Load(), 0)) < idle {
				continue
			}
		case <-ctx.Done():
		}
		stopping, cancel := context.WithTimeout(context.WithoutCancel(ctx), shutdownLimit)
		defer cancel()
		return web.Shutdown(stopping)
	}
}

func domainError(err error) (*domain.Error, bool) {
	var known *domain.Error
	ok := errors.As(err, &known)
	return known, ok
}
