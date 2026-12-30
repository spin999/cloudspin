package artifact

import (
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"getspin/internal/domain"
)

func siteWith(t *testing.T, files map[string]string) string {
	t.Helper()
	dir := t.TempDir()
	for name, body := range files {
		name = filepath.Join(dir, name)
		if err := errors.Join(os.MkdirAll(filepath.Dir(name), 0o755), os.WriteFile(name, []byte(body), 0o644)); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

func spec() Spec {
	return Spec{
		ProjectName: "app", Framework: domain.FrameworkVite, CreatedAt: time.Unix(1, 0),
		Inputs: domain.BuildInputs{CommitSHA: domain.CommitSHA(strings.Repeat("a", 40))}, Secrets: map[string]string{"NPM_TOKEN": "hunter2222"},
	}
}

func TestInspect(t *testing.T) {
	result, err := Inspect(siteWith(t, map[string]string{
		"index.html": "<p>", "assets/index-DiwrgTda.js": "1", "assets/index-DiwrgTda.js.map": "{}", ".well-known/security.txt": "x",
		"getspin.yaml": "x", ".gitignore": "x", ".github/a.yml": "x", "docs/getspin.yaml": "x", ".env.example": "A=",
		"inline.js": "x\n//# sourceMappingURL=data:application/json;base64,e30=", "data.bin": "\x00",
	}), spec())
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, f := range result.Manifest.Files {
		names = append(names, f.Path)
		if f.Immutable != (f.Path == "assets/index-DiwrgTda.js") {
			t.Errorf("%s: immutable is %v", f.Path, f.Immutable)
		}
	}
	if want := []string{".env.example", ".well-known/security.txt", "assets/index-DiwrgTda.js", "data.bin", "docs/getspin.yaml", "index.html", "inline.js"}; !slices.Equal(names, want) {
		t.Errorf("files are %v", names)
	}
	if want := []string{".github", ".gitignore", "assets/index-DiwrgTda.js.map", "getspin.yaml"}; !slices.Equal(result.Omitted, want) {
		t.Errorf("omitted %v", result.Omitted)
	}
	if len(result.Warnings) != 1 || !strings.Contains(result.Warnings[0], "inline.js") {
		t.Errorf("warnings are %v", result.Warnings)
	}
}

func TestInspectRejects(t *testing.T) {
	tests := map[string]struct {
		files map[string]string
		code  domain.ErrorCode
		text  string
	}{
		"no entry page":    {map[string]string{"app/index.html": "x"}, domain.CodeArtifactInvalid, "no index.html"},
		"empty entry page": {map[string]string{"index.html": ""}, domain.CodeArtifactInvalid, "empty"},
		"secret":           {map[string]string{"index.html": "x", "a.js": `"AKIA` + `QWERTYUIOPASDFGH"`}, domain.CodeSecretDetected, "a.js contains an AWS access key"},
		"known secret":     {map[string]string{"index.html": "x hunter2222"}, domain.CodeSecretDetected, "the value of NPM_TOKEN"},
		"private file":     {map[string]string{"index.html": "x", "sub/.env.production": "A=1"}, domain.CodeSecretDetected, ".env.production is a private file"},
	}
	for name, tt := range tests {
		_, err := Inspect(siteWith(t, tt.files), spec())
		if !domain.HasCode(err, tt.code) || !strings.Contains(err.Error(), tt.text) {
			t.Errorf("%s: got %v", name, err)
		}
		if err != nil && (strings.Contains(err.Error(), "hunter2222") || strings.Contains(err.Error(), "QWERTY")) {
			t.Errorf("%s: the message shows the secret", name)
		}
	}
	dir := siteWith(t, map[string]string{"index.html": "x"})
	if err := os.Symlink("/etc/passwd", filepath.Join(dir, "link")); err != nil {
		t.Fatal(err)
	}
	if _, err := Inspect(dir, spec()); !domain.HasCode(err, domain.CodeArtifactInvalid) {
		t.Errorf("a link was accepted: %v", err)
	}
}

var contentHashCases = []struct {
	framework domain.Framework
	name      string
	want      bool
}{
	{domain.FrameworkVite, "assets/index-DiwrgTda.js", true},
	{domain.FrameworkVite, "assets/logo-3f9a1c2b.svg", true},
	{domain.FrameworkVite, "assets/a-b_-x9Q_z.css", true},
	{domain.FrameworkVite, "assets/my-document.pdf", false},
	{domain.FrameworkVite, "assets/logo-version2.png", false},
	{domain.FrameworkVite, "assets/photo-IMG12345.jpg", false},
	{domain.FrameworkVite, "assets/report-20240101.pdf", false},
	{domain.FrameworkVite, "index-DiwrgTda.js", false},
	{domain.FrameworkVue, "js/app.3f9a1c2b.js", true},
	{domain.FrameworkVue, "js/app.js", false},
	{domain.FrameworkAngular, "main-ABCDEFGH.js", true},
	{domain.FrameworkAngular, "chunk-5NWK3LQ7.js", true},
	{domain.FrameworkAngular, "logo-ABCDEFGH.png", false},
	{domain.FrameworkNext, "_next/static/chunks/main-0a1b2c3d4e5f6071.js", true},
	{domain.FrameworkNext, "_next/static/build/_buildManifest.js", false},
	{domain.FrameworkStatic, "assets/index-DiwrgTda.js", false},
	{domain.FrameworkVite, "assets/page-DiwrgTda.html", false},
}

func TestContentHashes(t *testing.T) {
	for _, tt := range contentHashCases {
		if got := HasContentHash(tt.framework, tt.name); got != tt.want {
			t.Errorf("%s %s: got %v", tt.framework, tt.name, got)
		}
	}
}

func TestContentHashRuleMatchesHasContentHash(t *testing.T) {
	for _, tt := range contentHashCases {
		rule := ContentHashRule(tt.framework)
		got := false
		switch {
		case strings.HasSuffix(tt.name, ".html"):
		case rule.Bundle != "" && regexp.MustCompile(rule.Bundle).MatchString(tt.name):
			got = true
		case rule.Pattern != "":
			match := regexp.MustCompile(rule.Pattern).FindStringSubmatch(tt.name)
			got = match != nil && !regexp.MustCompile(rule.Ordinary).MatchString(match[1])
		}
		if got != tt.want {
			t.Errorf("%s %s: the rule gives %v", tt.framework, tt.name, got)
		}
	}
	if rule := ContentHashRule(domain.FrameworkStatic); rule.Pattern != "" || rule.Bundle != "" || rule.Ordinary == "" {
		t.Errorf("static rule = %+v", rule)
	}
}

func TestFinderAcrossWrites(t *testing.T) {
	for size := 1; size < 40; size++ {
		f := &finder{text: inlineSourceMap}
		for part := range slices.Chunk([]byte("some code //# "+inlineSourceMap+"application/json"), size) {
			_, _ = f.Write(part)
		}
		if !f.found {
			t.Errorf("missed with writes of %d bytes", size)
		}
	}
}

func TestStore(t *testing.T) {
	dir := siteWith(t, map[string]string{"index.html": "one", "a/b.js": "two", "a/b.js.map": "map"})
	inspected, err := Inspect(dir, spec())
	if err != nil {
		t.Fatal(err)
	}
	store := NewStore(filepath.Join(t.TempDir(), "artifacts"))
	fingerprint := inspected.Manifest.BuildFingerprint
	if _, err := store.Load(fingerprint); !domain.HasCode(err, domain.CodeNotFound) {
		t.Errorf("got %v", err)
	}
	for range 2 { // Saving again replaces it.
		if _, err := store.Save(dir, inspected.Manifest); err != nil {
			t.Fatal(err)
		}
	}
	stored, err := store.Load(fingerprint)
	if err != nil || stored.Manifest.Checksum != inspected.Manifest.Checksum {
		t.Fatalf("got %+v, %v", stored.Manifest, err)
	}
	if _, err := os.Stat(filepath.Join(stored.Dir, "a", "b.js.map")); err == nil {
		t.Error("an omitted file was stored")
	}
	entries, _ := os.ReadDir(store.dir)
	if info, err := os.Stat(store.dir); err != nil || info.Mode().Perm() != 0o700 || len(entries) != 1 {
		t.Errorf("others can read the store, or it holds leftovers: %v %v", info.Mode(), entries)
	}

	index := filepath.Join(stored.Dir, "index.html")
	for _, step := range []struct { // In this order: each starts from the damage before it.
		name   string
		damage func() error
	}{
		{"changed", func() error { return os.WriteFile(index, []byte("0ne"), 0o600) }},
		{"missing", func() error { return os.Remove(index) }},
		{"replaced by a link", func() error { return os.Symlink("/etc/hosts", index) }},
	} {
		if err := step.damage(); err != nil {
			t.Fatal(err)
		}
		if _, err := store.Load(fingerprint); !domain.HasCode(err, domain.CodeArtifactInvalid) {
			t.Errorf("%s: got %v", step.name, err)
		}
	}
	if _, err := store.Save(siteWith(t, map[string]string{"index.html": "other", "a/b.js": "two"}), inspected.Manifest); err == nil {
		t.Error("files that differ from the manifest were stored")
	}
	if err := store.Remove("../x"); err == nil {
		t.Error("removed something outside the store")
	}
	if err := store.Remove(fingerprint); err != nil {
		t.Fatal(err)
	}
	if _, err := store.Load(fingerprint); !domain.HasCode(err, domain.CodeNotFound) {
		t.Errorf("got %v", err)
	}
}

// The publisher is developed against this sample.
func TestSampleArtifactOpens(t *testing.T) {
	if _, err := Open(filepath.Join("..", "..", "testdata", "artifact")); err != nil {
		t.Error(err)
	}
}
