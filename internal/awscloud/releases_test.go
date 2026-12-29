package awscloud

import (
	"context"
	"encoding/json/v2"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"getspin/internal/domain"
)

const jsBody = "console.log(1)"

func TestUploadWritesSharedThenReleaseThenManifest(t *testing.T) {
	f := fakeS3(t)
	if err := (Releases{}).Upload(context.Background(), testSite, "rel_test01", testArtifact(t, jsBody), nil); err != nil {
		t.Fatal(err)
	}
	puts := f.puts
	if len(puts) != 4 || puts[0] != "shared/assets/index-DiwrgTda.js" || puts[3] != "manifests/rel_test01.json" {
		t.Fatalf("puts = %v", puts)
	}
	middle := slices.Sorted(slices.Values(puts[1:3]))
	if !slices.Equal(middle, []string{"releases/rel_test01/index.html", "releases/rel_test01/robots.txt"}) {
		t.Errorf("release files = %v", middle)
	}
}

func TestUploadSetsHeaders(t *testing.T) {
	f := fakeS3(t)
	files := testArtifact(t, jsBody)
	if err := (Releases{}).Upload(context.Background(), testSite, "rel_test01", files, nil); err != nil {
		t.Fatal(err)
	}
	shared, _ := f.object("shared/assets/index-DiwrgTda.js")
	if shared.cacheControl != "public, max-age=31536000, immutable" || shared.release != "" {
		t.Errorf("shared = %+v", shared)
	}
	entry, _ := f.object("releases/rel_test01/index.html")
	var want string
	for _, file := range files.Manifest.Files {
		if file.Path == "index.html" {
			want = file.ContentType
		}
	}
	if entry.cacheControl != "no-cache" || entry.contentType != want || entry.release != "rel_test01" {
		t.Errorf("entry = %+v, want type %q", entry, want)
	}
	manifest, _ := f.object("manifests/rel_test01.json")
	if manifest.contentType != "application/json" || manifest.cacheControl != "no-cache" {
		t.Errorf("manifest = %+v", manifest)
	}
}

func TestUploadReportsProgress(t *testing.T) {
	f := fakeS3(t)
	files := testArtifact(t, jsBody)
	var calls [][2]int64
	progress := func(uploaded, total int64) { calls = append(calls, [2]int64{uploaded, total}) }
	if err := (Releases{}).Upload(context.Background(), testSite, "rel_test01", files, progress); err != nil {
		t.Fatal(err)
	}
	manifest, _ := f.object("manifests/rel_test01.json")
	total := files.Manifest.TotalSize + int64(len(manifest.body))
	last := calls[len(calls)-1]
	if last != [2]int64{total, total} {
		t.Errorf("last progress = %v, want %d of %d", last, total, total)
	}
	for i := 1; i < len(calls); i++ {
		if calls[i][0] < calls[i-1][0] {
			t.Errorf("progress went down: %v", calls)
		}
	}
}

func TestUploadKeepsSharedFileFromEarlierRelease(t *testing.T) {
	f := fakeS3(t)
	files := testArtifact(t, jsBody)
	for _, id := range []domain.ReleaseID{"rel_test01", "rel_test02"} {
		if err := (Releases{}).Upload(context.Background(), testSite, id, files, nil); err != nil {
			t.Fatalf("%s: %v", id, err)
		}
	}
	if n := f.written["shared/assets/index-DiwrgTda.js"]; n != 1 {
		t.Errorf("the shared file was written %d times", n)
	}
}

func TestUploadRefusesDifferentContent(t *testing.T) {
	f := fakeS3(t)
	f.plant("shared/assets/index-DiwrgTda.js", []byte("other"), "text/javascript", "public, max-age=31536000, immutable")
	err := Releases{}.Upload(context.Background(), testSite, "rel_test01", testArtifact(t, jsBody), nil)
	if got := code(t, err); got != domain.CodeUploadFailed || !strings.Contains(err.Error(), "shared/assets/index-DiwrgTda.js") {
		t.Errorf("err = %v (%s)", err, got)
	}
	if _, ok := f.object("manifests/rel_test01.json"); ok {
		t.Error("the manifest was written")
	}
}

func TestUploadResumes(t *testing.T) {
	f := fakeS3(t)
	files := testArtifact(t, jsBody)
	f.failPutAfter(2)
	if err := (Releases{}).Upload(context.Background(), testSite, "rel_test01", files, nil); code(t, err) != domain.CodeUploadFailed {
		t.Fatalf("first upload: %v", err)
	}
	if _, ok := f.object("manifests/rel_test01.json"); ok {
		t.Fatal("the manifest was written after a failure")
	}
	if err := (Releases{}).Upload(context.Background(), testSite, "rel_test01", files, nil); err != nil {
		t.Fatal(err)
	}
	for key, n := range f.written {
		if n != 1 {
			t.Errorf("%s written %d times", key, n)
		}
	}
	if len(f.written) != 4 {
		t.Errorf("%d keys written, want 4", len(f.written))
	}
}

func TestUploadRefusesInvalidInput(t *testing.T) {
	f := fakeS3(t)
	files := testArtifact(t, jsBody)
	if err := (Releases{}).Upload(context.Background(), testSite, "nope", files, nil); code(t, err) != domain.CodeInvalidInput {
		t.Errorf("bad id: %v", err)
	}
	files.Manifest.Checksum = strings.Repeat("0", 64)
	if err := (Releases{}).Upload(context.Background(), testSite, "rel_test01", files, nil); code(t, err) != domain.CodeInvalidInput {
		t.Errorf("bad manifest: %v", err)
	}
	if len(f.puts) != 0 {
		t.Errorf("puts = %v", f.puts)
	}
}

func TestUploadRefusesSizeMismatch(t *testing.T) {
	fakeS3(t)
	files := testArtifact(t, jsBody)
	os.WriteFile(filepath.Join(files.Dir, "robots.txt"), []byte("changed after the build\n"), 0o600)
	if err := (Releases{}).Upload(context.Background(), testSite, "rel_test01", files, nil); code(t, err) != domain.CodeUploadFailed {
		t.Errorf("err = %v", err)
	}
}

func TestManifestRoundTrip(t *testing.T) {
	fakeS3(t)
	files := testArtifact(t, jsBody)
	if err := (Releases{}).Upload(context.Background(), testSite, "rel_test01", files, nil); err != nil {
		t.Fatal(err)
	}
	got, err := Releases{}.Manifest(context.Background(), testSite, "rel_test01")
	if err != nil || !reflect.DeepEqual(got, files.Manifest) {
		t.Errorf("Manifest = %+v, %v", got, err)
	}
}

func TestManifestMissing(t *testing.T) {
	fakeS3(t)
	_, err := Releases{}.Manifest(context.Background(), testSite, "rel_test01")
	if got := code(t, err); got != domain.CodeNotFound {
		t.Errorf("code = %s, want NOT_FOUND", got)
	}
}

func TestManifestCorrupt(t *testing.T) {
	f := fakeS3(t)
	data, _ := json.Marshal(testArtifact(t, jsBody).Manifest)
	data = append([]byte(`{"surprise":1,`), data[1:]...)
	f.plant("manifests/rel_test01.json", data, "application/json", "no-cache")
	_, err := Releases{}.Manifest(context.Background(), testSite, "rel_test01")
	if got := code(t, err); got != domain.CodeStateInvalid {
		t.Errorf("code = %s, want STATE_INVALID", got)
	}
}

func TestReleasesListsCompleteReleases(t *testing.T) {
	f := fakeS3(t)
	files := testArtifact(t, jsBody)
	for _, id := range []domain.ReleaseID{"rel_test02", "rel_test01"} {
		if err := (Releases{}).Upload(context.Background(), testSite, id, files, nil); err != nil {
			t.Fatal(err)
		}
	}
	f.failPutAfter(1)
	Releases{}.Upload(context.Background(), testSite, "rel_test03", files, nil)
	f.plant("manifests/notes.txt", []byte("x"), "text/plain", "no-cache")
	listPage = 1
	t.Cleanup(func() { listPage = 0 })
	got, err := Releases{}.Releases(context.Background(), testSite)
	if err != nil || !slices.Equal(got, []domain.ReleaseID{"rel_test01", "rel_test02"}) {
		t.Errorf("Releases = %v, %v", got, err)
	}
}

func TestReleasesAccessDenied(t *testing.T) {
	f := fakeS3(t)
	f.denyList = true
	_, err := Releases{}.Releases(context.Background(), testSite)
	if got := code(t, err); got != domain.CodePermissionDenied {
		t.Errorf("code = %s, want PERMISSION_DENIED", got)
	}
}
