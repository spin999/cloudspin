package simulation_test

import (
	"encoding/json/jsontext"
	"encoding/json/v2"
	"flag"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"getspin/internal/domain"
	"getspin/internal/simulation"
)

var update = flag.Bool("update", false, "rewrite the sample files in testdata")

// The samples in testdata are what the two halves of getSpin are built against before
// they meet. This test fails when a contract changes, so that the change is deliberate.
func TestSampleFilesAreCurrent(t *testing.T) {
	const testdata = "../../testdata"
	dist := filepath.Join(testdata, "artifact/dist")
	contentTypes := map[string]string{
		".html": "text/html; charset=utf-8", ".js": "text/javascript; charset=utf-8",
		".css": "text/css; charset=utf-8", ".txt": "text/plain; charset=utf-8",
	}
	var files []domain.ArtifactFile
	err := filepath.WalkDir(dist, func(name string, entry fs.DirEntry, err error) error {
		if err != nil || entry.IsDir() {
			return err
		}
		data, err := os.ReadFile(name)
		if err != nil {
			return err
		}
		relative, err := filepath.Rel(dist, name)
		files = append(files, domain.ArtifactFile{
			Path: filepath.ToSlash(relative), Size: int64(len(data)), SHA256: domain.HashBytes(data),
			ContentType: contentTypes[filepath.Ext(name)], Immutable: strings.HasPrefix(relative, "assets"),
		})
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	build := simulation.SampleBuild()
	manifest := domain.ArtifactManifest{
		SchemaVersion: 1, ProjectName: "my-frontend", CommitSHA: build.CommitSHA, BuildFingerprint: build.Fingerprint(),
		CreatedAt: simulation.SampleTime(), Entry: "index.html", Files: files, TotalSize: domain.TotalSize(files), Checksum: domain.ArtifactChecksum(files),
	}
	plan := simulation.SamplePlan()
	plan.Artifact.Checksum, plan.Artifact.FileCount, plan.Artifact.TotalSize = manifest.Checksum, len(files), manifest.TotalSize
	approval := domain.Approval{
		ApprovalID: "apr_sample0001", SubjectHash: domain.HashSubject(domain.NewDeploySubject(plan)), Method: domain.ApprovedInTerminal,
		ApprovedAt: simulation.SampleTime(), ExpiresAt: simulation.SampleTime().Add(domain.ApprovalLifetime),
	}
	if issues := append(manifest.Validate(), plan.Validate()...); len(issues) > 0 {
		t.Fatal(issues)
	}

	for name, value := range map[string]any{"artifact/manifest.json": manifest, "plan.json": plan, "approval.json": approval} {
		want, err := json.Marshal(value, jsontext.WithIndent("  "))
		if err != nil {
			t.Fatal(err)
		}
		want = append(want, '\n')
		path := filepath.Join(testdata, name)
		if *update {
			if err := os.WriteFile(path, want, 0o644); err != nil {
				t.Fatal(err)
			}
			continue
		}
		if got, err := os.ReadFile(path); err != nil || string(got) != string(want) {
			t.Errorf("%s is out of date. Review the change, then run: make samples", name)
		}
	}
}
