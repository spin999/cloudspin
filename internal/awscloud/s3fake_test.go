package awscloud

import (
	"crypto/sha256"
	"encoding/base64"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"getspin/internal/artifact"
	"getspin/internal/domain"
	"getspin/internal/engine"
	"getspin/internal/simulation"
)

type s3Object struct {
	body         []byte
	checksum     string
	contentType  string
	cacheControl string
	release      string
}

type s3Fake struct {
	mu        sync.Mutex
	objects   map[string]s3Object
	puts      []string
	written   map[string]int
	failAfter int
	denyList  bool
}

func fakeS3(t *testing.T) *s3Fake {
	t.Helper()
	staticKeys(t)
	f := &s3Fake{objects: map[string]s3Object{}, written: map[string]int{}, failAfter: -1}
	server := httptest.NewServer(http.HandlerFunc(f.serve))
	t.Cleanup(server.Close)
	t.Setenv("AWS_ENDPOINT_URL", server.URL)
	t.Setenv("AWS_MAX_ATTEMPTS", "1")
	t.Setenv("AWS_EC2_METADATA_DISABLED", "true")
	pathStyle = true
	t.Cleanup(func() { pathStyle = false })
	return f
}

func (f *s3Fake) failPutAfter(n int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.failAfter = n
}

func (f *s3Fake) plant(key string, body []byte, contentType, cacheControl string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	sum := sha256.Sum256(body)
	f.objects[key] = s3Object{body: body, checksum: base64.StdEncoding.EncodeToString(sum[:]), contentType: contentType, cacheControl: cacheControl}
}

func (f *s3Fake) object(key string) (s3Object, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	o, ok := f.objects[key]
	return o, ok
}

func s3Error(w http.ResponseWriter, status int, code string) {
	w.Header().Set("Content-Type", "application/xml")
	w.WriteHeader(status)
	fmt.Fprintf(w, `<?xml version="1.0" encoding="UTF-8"?><Error><Code>%s</Code><Message>%s</Message><RequestId>1</RequestId></Error>`, code, code)
}

func (f *s3Fake) serve(w http.ResponseWriter, r *http.Request) {
	bucket, key, _ := strings.Cut(strings.TrimPrefix(r.URL.Path, "/"), "/")
	if bucket != "shop-123456789012" {
		s3Error(w, http.StatusNotFound, "NoSuchBucket")
		return
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	switch {
	case r.Method == http.MethodGet && key == "" && r.URL.Query().Get("list-type") == "2":
		f.list(w, r)
	case r.Method == http.MethodPut:
		f.put(w, r, key)
	case r.Method == http.MethodDelete:
		delete(f.objects, key)
		w.WriteHeader(http.StatusNoContent)
	case r.Method == http.MethodHead || r.Method == http.MethodGet:
		o, ok := f.objects[key]
		if !ok {
			if r.Method == http.MethodHead {
				w.WriteHeader(http.StatusNotFound)
				return
			}
			s3Error(w, http.StatusNotFound, "NoSuchKey")
			return
		}
		w.Header().Set("Content-Type", o.contentType)
		w.Header().Set("Cache-Control", o.cacheControl)
		w.Header().Set("Content-Length", strconv.Itoa(len(o.body)))
		w.Header().Set("ETag", `"`+o.checksum[:8]+`"`)
		w.Header().Set("Last-Modified", time.Now().UTC().Format(http.TimeFormat))
		if o.release != "" {
			w.Header().Set("x-amz-meta-getspin-release", o.release)
		}
		if r.Header.Get("x-amz-checksum-mode") == "ENABLED" {
			w.Header().Set("x-amz-checksum-sha256", o.checksum)
		}
		if r.Method == http.MethodGet {
			w.Write(o.body)
		}
	default:
		s3Error(w, http.StatusMethodNotAllowed, "MethodNotAllowed")
	}
}

func (f *s3Fake) put(w http.ResponseWriter, r *http.Request, key string) {
	body, err := io.ReadAll(r.Body)
	if err != nil {
		s3Error(w, http.StatusBadRequest, "IncompleteBody")
		return
	}
	f.puts = append(f.puts, key)
	if f.failAfter == 0 {
		f.failAfter = -1
		s3Error(w, http.StatusInternalServerError, "InternalError")
		return
	}
	if f.failAfter > 0 {
		f.failAfter--
	}
	if _, exists := f.objects[key]; exists && r.Header.Get("If-None-Match") == "*" {
		s3Error(w, http.StatusPreconditionFailed, "PreconditionFailed")
		return
	}
	sum := sha256.Sum256(body)
	checksum := base64.StdEncoding.EncodeToString(sum[:])
	if sent := r.Header.Get("x-amz-checksum-sha256"); sent != checksum {
		s3Error(w, http.StatusBadRequest, "BadDigest")
		return
	}
	f.objects[key] = s3Object{body: body, checksum: checksum, contentType: r.Header.Get("Content-Type"), cacheControl: r.Header.Get("Cache-Control"), release: r.Header.Get("x-amz-meta-getspin-release")}
	f.written[key]++
	w.Header().Set("ETag", `"`+checksum[:8]+`"`)
	w.Header().Set("x-amz-checksum-sha256", checksum)
	w.WriteHeader(http.StatusOK)
}

func (f *s3Fake) list(w http.ResponseWriter, r *http.Request) {
	if f.denyList {
		s3Error(w, http.StatusForbidden, "AccessDenied")
		return
	}
	prefix, after := r.URL.Query().Get("prefix"), r.URL.Query().Get("continuation-token")
	limit, _ := strconv.Atoi(r.URL.Query().Get("max-keys"))
	if limit <= 0 || limit > 1000 {
		limit = 1000
	}
	var keys []string
	for key := range f.objects {
		if strings.HasPrefix(key, prefix) && key > after {
			keys = append(keys, key)
		}
	}
	slices.Sort(keys)
	truncated := len(keys) > limit
	if truncated {
		keys = keys[:limit]
	}
	var b strings.Builder
	b.WriteString(`<?xml version="1.0" encoding="UTF-8"?><ListBucketResult><Name>shop-123456789012</Name><Prefix>` + prefix + `</Prefix>`)
	for _, key := range keys {
		b.WriteString(`<Contents><Key>` + key + `</Key><Size>1</Size></Contents>`)
	}
	fmt.Fprintf(&b, `<KeyCount>%d</KeyCount><MaxKeys>%d</MaxKeys><IsTruncated>%t</IsTruncated>`, len(keys), limit, truncated)
	if truncated {
		b.WriteString(`<NextContinuationToken>` + keys[len(keys)-1] + `</NextContinuationToken>`)
	}
	b.WriteString(`</ListBucketResult>`)
	w.Header().Set("Content-Type", "application/xml")
	w.Write([]byte(b.String()))
}

var testSite = engine.Site{URL: "https://d123.cloudfront.net", Outputs: map[string]string{
	"bucket": "shop-123456789012", "region": "us-east-1", "kvs_arn": "arn:aws:cloudfront::123456789012:key-value-store/kvs-1",
}}

func testArtifact(t *testing.T, js string) engine.ArtifactFiles {
	t.Helper()
	dir := t.TempDir()
	files := map[string]string{
		"index.html":               `<!doctype html><script src="/assets/index-DiwrgTda.js"></script>`,
		"assets/index-DiwrgTda.js": js,
		"robots.txt":               "User-agent: *\n",
	}
	for name, body := range files {
		path := filepath.Join(dir, name)
		os.MkdirAll(filepath.Dir(path), 0o700)
		if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	result, err := artifact.Inspect(dir, artifact.Spec{ProjectName: "shop", Framework: domain.FrameworkVite, Inputs: simulation.SampleBuild(), CreatedAt: simulation.SampleTime()})
	if err != nil {
		t.Fatal(err)
	}
	return engine.ArtifactFiles{Dir: dir, Manifest: result.Manifest}
}
