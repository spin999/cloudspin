package infrastructure

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"

	"getspin/internal/domain"
)

const platform = runtime.GOOS + "_" + runtime.GOARCH

func fakeRelease(t *testing.T) []byte {
	t.Helper()
	var buf bytes.Buffer
	w := zip.NewWriter(&buf)
	for name, body := range map[string]string{"tofu": "#!/bin/sh\necho fake\n", "LICENSE": "license"} {
		f, err := w.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		f.Write([]byte(body))
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func checksum(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

type release struct {
	tofu     Tofu
	requests *atomic.Int32
}

func serveRelease(t *testing.T, status int) release {
	t.Helper()
	data := fakeRelease(t)
	var requests atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		if r.URL.Path != "/v1.2.3/tofu_1.2.3_"+platform+".zip" {
			http.NotFound(w, r)
			return
		}
		w.WriteHeader(status)
		w.Write(data)
	}))
	t.Cleanup(server.Close)
	return release{
		tofu: Tofu{
			Dir: filepath.Join(t.TempDir(), "tools", "tofu", "1.2.3"), Version: "1.2.3", BaseURL: server.URL,
			Checksums: map[string]string{platform: checksum(data)}, Client: server.Client(),
		},
		requests: &requests,
	}
}

func errorCode(t *testing.T, err error) domain.ErrorCode {
	t.Helper()
	e, ok := err.(*domain.Error)
	if !ok {
		t.Fatalf("err = %v (%T), want a *domain.Error", err, err)
	}
	return e.Code
}

func TestTofuDownloadsAndVerifies(t *testing.T) {
	r := serveRelease(t, http.StatusOK)
	path, err := r.tofu.Path(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if path != filepath.Join(r.tofu.Dir, "tofu") {
		t.Errorf("path = %s", path)
	}
	out, err := exec.Command(path).Output()
	if err != nil || strings.TrimSpace(string(out)) != "fake" {
		t.Errorf("running it gave %q, %v", out, err)
	}
	if info, err := os.Stat(path); err != nil || info.Mode().Perm() != 0o700 {
		t.Errorf("mode = %v, %v", info.Mode(), err)
	}
	if info, err := os.Stat(r.tofu.Dir); err != nil || info.Mode().Perm() != 0o700 {
		t.Errorf("folder mode = %v, %v", info.Mode(), err)
	}
}

func TestTofuReusesTheVerifiedCopy(t *testing.T) {
	r := serveRelease(t, http.StatusOK)
	if _, err := r.tofu.Path(context.Background()); err != nil {
		t.Fatal(err)
	}
	if _, err := r.tofu.Path(context.Background()); err != nil {
		t.Fatal(err)
	}
	if n := r.requests.Load(); n != 1 {
		t.Errorf("%d downloads, want 1", n)
	}
}

func TestTofuRefusesWrongChecksum(t *testing.T) {
	r := serveRelease(t, http.StatusOK)
	r.tofu.Checksums = map[string]string{platform: strings.Repeat("0", 64)}
	_, err := r.tofu.Path(context.Background())
	if got := errorCode(t, err); got != domain.CodePrerequisiteMissing {
		t.Fatalf("code = %s, want PREREQUISITE_MISSING", got)
	}
	entries, _ := os.ReadDir(r.tofu.Dir)
	for _, e := range entries {
		t.Errorf("%s was left behind", e.Name())
	}
}

func TestTofuUnsupportedPlatform(t *testing.T) {
	r := serveRelease(t, http.StatusOK)
	r.tofu.Checksums = nil
	_, err := r.tofu.Path(context.Background())
	if got := errorCode(t, err); got != domain.CodePrerequisiteMissing {
		t.Errorf("code = %s, want PREREQUISITE_MISSING", got)
	}
	if n := r.requests.Load(); n != 0 {
		t.Errorf("%d downloads, want none", n)
	}
}

func TestTofuUnreachable(t *testing.T) {
	r := serveRelease(t, http.StatusServiceUnavailable)
	_, err := r.tofu.Path(context.Background())
	if got := errorCode(t, err); got != domain.CodeRemoteUnreachable || !got.Retryable() {
		t.Errorf("code = %s, want retryable REMOTE_UNREACHABLE", got)
	}
}

func TestTofuRefusesSharedFolder(t *testing.T) {
	r := serveRelease(t, http.StatusOK)
	if err := os.MkdirAll(r.tofu.Dir, 0o755); err != nil {
		t.Fatal(err)
	}
	os.Chmod(r.tofu.Dir, 0o755)
	planted := filepath.Join(r.tofu.Dir, "tofu")
	if err := os.WriteFile(planted, []byte("#!/bin/sh\necho planted\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	path, err := r.tofu.Path(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	out, _ := exec.Command(path).Output()
	if strings.TrimSpace(string(out)) != "fake" {
		t.Errorf("ran %q, want the verified download", out)
	}
	if info, err := os.Stat(filepath.Dir(path)); err != nil || info.Mode().Perm() != 0o700 {
		t.Errorf("folder mode = %v, %v", info.Mode(), err)
	}
	if r.requests.Load() != 1 {
		t.Errorf("the planted copy was not replaced by a download")
	}
}

func TestPinnedTofu(t *testing.T) {
	tofu := PinnedTofu("/home/dev/.getspin/tools")
	if tofu.Dir != "/home/dev/.getspin/tools/opentofu/1.13.13" {
		t.Errorf("dir = %s", tofu.Dir)
	}
	if got := tofu.url("darwin_arm64"); got != "https://github.com/opentofu/opentofu/releases/download/v1.13.13/tofu_1.13.13_darwin_arm64.zip" {
		t.Errorf("url = %s", got)
	}
	if tofu.Checksums["darwin_arm64"] != "d39cfabd01ff768439b70e4fe8b69f10ae4dd79f8ef97d4c05f0023a43e93588" {
		t.Errorf("checksum = %s", tofu.Checksums["darwin_arm64"])
	}
	if len(tofu.Checksums) != 4 {
		t.Errorf("%d platforms, want 4", len(tofu.Checksums))
	}
}
