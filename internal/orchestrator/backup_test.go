package orchestrator

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"getspin/internal/domain"
	"getspin/internal/engine"
)

const passphrase = "correct horse battery"

func backupPath(t *testing.T) string {
	t.Helper()
	return filepath.Join(t.TempDir(), "shop.getspin-backup")
}

func (h *harness) export(path string) {
	h.t.Helper()
	p, _ := h.e.open(h.root)
	os.MkdirAll(p.TofuDir(), 0o700)
	os.WriteFile(filepath.Join(p.TofuDir(), "terraform.tfstate"), []byte(tfstate), 0o600)
	p.Close()
	if err := h.e.ExportState(context.Background(), engine.BackupInput{ProjectRoot: h.root, Path: path, Passphrase: passphrase}); err != nil {
		h.t.Fatal(err)
	}
}

const tfstate = `{"version":4,"resources":[
 {"mode":"managed","type":"aws_s3_bucket","name":"site","instances":[{"attributes":{"id":"shop-123456789012"}}]},
 {"mode":"managed","type":"aws_s3_bucket_policy","name":"site","instances":[{"attributes":{"id":"shop-123456789012"}}]},
 {"mode":"managed","type":"aws_cloudfront_function","name":"router","instances":[{"attributes":{"id":"shop-router"}}]},
 {"mode":"data","type":"aws_caller_identity","name":"me","instances":[{"attributes":{"id":"123456789012"}}]}
]}`

func TestExportImportRoundTrip(t *testing.T) {
	h := newHarness(t)
	first := h.deployCommit("a")
	path := backupPath(t)
	h.export(path)
	info, err := os.Stat(path)
	if err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("backup = %v, %v", info, err)
	}
	data, _ := os.ReadFile(path)
	if !strings.HasPrefix(string(data), "GETSPIN-BACKUP-1\n") || strings.Contains(string(data), "shop-123456789012") {
		t.Error("the backup is not encrypted")
	}

	other := newHarness(t)
	other.root = h.root
	other.e.Cloud.Finder = fakeFinder{found: []engine.CloudResource{{Type: "aws_s3_bucket", ID: "shop-123456789012"}, {Type: "aws_cloudfront_function", ID: "shop-router"}}}
	notes, err := other.e.ImportState(context.Background(), engine.BackupInput{ProjectRoot: h.root, Path: path, Passphrase: passphrase})
	if err != nil {
		t.Fatal(err)
	}
	if len(notes) != 1 || !strings.Contains(notes[0], "old machine") {
		t.Errorf("notes = %v", notes)
	}
	rels := other.releaseMap()
	if !rels[first.ReleaseID].Live {
		t.Errorf("releases = %+v", rels)
	}
	p, _ := other.e.open(h.root)
	defer p.Close()
	if data, _ := os.ReadFile(filepath.Join(p.TofuDir(), "terraform.tfstate")); string(data) != tfstate {
		t.Error("tfstate not restored")
	}
	src, _ := h.e.open(h.root)
	defer src.Close()
	if r, _ := src.Record(); r.LastExportAt.IsZero() {
		t.Error("last export not recorded")
	}
}

func TestWrongPassphrase(t *testing.T) {
	h := newHarness(t)
	h.deployCommit("a")
	path := backupPath(t)
	h.export(path)
	other := newHarness(t)
	_, err := other.e.ImportState(context.Background(), engine.BackupInput{ProjectRoot: h.root, Path: path, Passphrase: "wrong passphrase!"})
	if !domain.HasCode(err, domain.CodeInvalidInput) {
		t.Errorf("err = %v", err)
	}
	data, _ := os.ReadFile(path)
	data[len(data)-1] ^= 1
	damaged := backupPath(t)
	os.WriteFile(damaged, data, 0o600)
	if _, err := other.e.ImportState(context.Background(), engine.BackupInput{ProjectRoot: h.root, Path: damaged, Passphrase: passphrase}); !domain.HasCode(err, domain.CodeInvalidInput) {
		t.Errorf("damaged: %v", err)
	}
}

func TestExportRefusedInsideRepository(t *testing.T) {
	h := newHarness(t)
	h.deployCommit("a")
	repo := t.TempDir()
	os.Mkdir(filepath.Join(repo, ".git"), 0o700)
	err := h.e.ExportState(context.Background(), engine.BackupInput{ProjectRoot: h.root, Path: filepath.Join(repo, "backup"), Passphrase: passphrase})
	if !domain.HasCode(err, domain.CodeInvalidInput) {
		t.Errorf("err = %v", err)
	}
	path := backupPath(t)
	h.export(path)
	if err := h.e.ExportState(context.Background(), engine.BackupInput{ProjectRoot: h.root, Path: path, Passphrase: passphrase}); !domain.HasCode(err, domain.CodeInvalidInput) {
		t.Errorf("overwrite: %v", err)
	}
}

func TestImportRefusesExistingRecords(t *testing.T) {
	h := newHarness(t)
	h.deployCommit("a")
	path := backupPath(t)
	h.export(path)
	if _, err := h.e.ImportState(context.Background(), engine.BackupInput{ProjectRoot: h.root, Path: path, Passphrase: passphrase}); !domain.HasCode(err, domain.CodeStateInvalid) {
		t.Errorf("err = %v", err)
	}
}

func TestImportReportsDifferences(t *testing.T) {
	h := newHarness(t)
	h.deployCommit("a")
	path := backupPath(t)
	h.export(path)
	other := newHarness(t)
	other.e.Cloud.Finder = fakeFinder{found: []engine.CloudResource{{Type: "aws_s3_bucket", ID: "shop-123456789012"}, {Type: "aws_cloudfront_distribution", ID: "EXTRA"}}}
	notes, err := other.e.ImportState(context.Background(), engine.BackupInput{ProjectRoot: h.root, Path: path, Passphrase: passphrase})
	if err != nil {
		t.Fatal(err)
	}
	joined := strings.Join(notes, "\n")
	if !strings.Contains(joined, "aws_cloudfront_function shop-router") || !strings.Contains(joined, "aws_cloudfront_distribution EXTRA") || strings.Contains(joined, "aws_caller_identity") || strings.Contains(joined, "aws_s3_bucket_policy") {
		t.Errorf("notes = %v", notes)
	}
}
