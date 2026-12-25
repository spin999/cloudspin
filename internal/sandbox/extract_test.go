package sandbox

import (
	"archive/tar"
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"getspin/internal/domain"
)

type entry struct {
	name, body, link string
	kind             byte
}

func archiveOf(t *testing.T, entries ...entry) *bytes.Buffer {
	t.Helper()
	var out bytes.Buffer
	w := tar.NewWriter(&out)
	for _, e := range entries {
		if e.kind == 0 {
			e.kind = tar.TypeReg
		}
		if err := w.WriteHeader(&tar.Header{Name: e.name, Typeflag: e.kind, Linkname: e.link, Size: int64(len(e.body)), Mode: 0o777}); err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write([]byte(e.body)); err != nil {
			t.Fatal(err)
		}
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	return &out
}

func TestExtract(t *testing.T) {
	into := t.TempDir()
	files, err := extract(archiveOf(t, entry{name: "dist/", kind: tar.TypeDir}, entry{name: "dist/index.html", body: "hi"},
		entry{name: "dist/a/b.js", body: "1"}), into, DefaultLimits())
	if err != nil || files != 2 {
		t.Fatalf("got %d files, %v", files, err)
	}
	if got, err := os.ReadFile(filepath.Join(into, "a", "b.js")); err != nil || string(got) != "1" {
		t.Errorf("got %q, %v", got, err)
	}
}

func TestExtractRejectsUnsafeArchives(t *testing.T) {
	small := DefaultLimits()
	small.OutputFiles, small.OutputBytes = 2, 10
	tests := map[string][]entry{
		"parent directory":  {{name: "dist/../../evil", body: "x"}},
		"absolute path":     {{name: "dist//etc/passwd", body: "x"}},
		"control character": {{name: "dist/a\nb", body: "x"}},
		"backslash":         {{name: `dist/..\evil`, body: "x"}},
		"output is a link":  {{name: "dist", kind: tar.TypeSymlink, link: "/etc"}},
		"symbolic link":     {{name: "dist/link", kind: tar.TypeSymlink, link: "/etc/passwd"}},
		"write via link":    {{name: "dist/link", kind: tar.TypeSymlink, link: "/tmp"}, {name: "dist/link/evil", body: "x"}},
		"hard link":         {{name: "dist/link", kind: tar.TypeLink, link: "dist/index.html"}},
		"device":            {{name: "dist/null", kind: tar.TypeChar}},
		"too many files":    {{name: "dist/1"}, {name: "dist/2"}, {name: "dist/3"}},
		"too many bytes":    {{name: "dist/1", body: "123456"}, {name: "dist/2", body: "123456"}},
	}
	for name, entries := range tests {
		parent := t.TempDir()
		into := filepath.Join(parent, "out")
		if err := os.Mkdir(into, 0o755); err != nil {
			t.Fatal(err)
		}
		_, err := extract(archiveOf(t, entries...), into, small)
		var known *domain.Error
		if !errors.As(err, &known) || known.Code != domain.CodeArtifactInvalid {
			t.Errorf("%s: got %v", name, err)
		}
		if left, _ := os.ReadDir(parent); len(left) != 1 {
			t.Errorf("%s: wrote outside the output directory", name)
		}
	}
	twice := archiveOf(t, entry{name: "dist/a", body: "1"}, entry{name: "dist/a", body: "2"})
	if _, err := extract(twice, t.TempDir(), small); err == nil {
		t.Error("a file was replaced by a later one with the same name")
	}
}

func TestLineWriter(t *testing.T) {
	var got []string
	w := newLineWriter(func(line string) { got = append(got, line) }, map[string]string{"T": "s3cret"})
	for _, part := range []string{"one\ntw", "o\r\n10%\r50%\r100%\n", strings.Repeat("x", 2*maxLineBytes) + "\n", "\xff", "end s3", "cret"} {
		if n, err := w.Write([]byte(part)); n != len(part) || err != nil {
			t.Fatalf("wrote %d of %d, %v", n, len(part), err)
		}
	}
	w.flush()
	want := []string{"one", "two", "100%", strings.Repeat("x", maxLineBytes), "\uFFFDend [hidden]"}
	if !slices.Equal(got, want) {
		t.Errorf("got %.60q", got)
	}
}

func TestBaseImage(t *testing.T) {
	for version, image := range pinnedBases {
		if got, err := baseImage("node@" + version); err != nil || got != image || !strings.Contains(got, "node:"+version+"-bookworm-slim@sha256:") {
			t.Errorf("node@%s: %s, %v", version, got, err)
		}
	}
	for _, bad := range []string{"python@3", "node@", "node@24 --privileged", "node@latest"} {
		if got, err := baseImage(bad); err == nil {
			t.Errorf("%q was accepted as %s", bad, got)
		}
	}
}
