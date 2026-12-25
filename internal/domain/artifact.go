package domain

import (
	"cmp"
	"slices"
	"time"
)

// BuildInputs is everything that determines the content of a build.
type BuildInputs struct {
	CommitSHA   CommitSHA   `json:"commitSha"`
	ProjectRoot string      `json:"projectRoot"`
	Runtime     string      `json:"runtime"`
	Install     string      `json:"install,omitzero"`
	Command     string      `json:"command,omitzero"`
	Output      string      `json:"output"`
	Network     NetworkMode `json:"network"`
	// Env holds resolved build variables. In a static site these are public.
	Env                map[string]string `json:"env"`
	BuilderImageDigest string            `json:"builderImageDigest"`
}

func (b BuildInputs) Validate() Issues {
	var is Issues
	is.Check(b.CommitSHA.Valid(), "commitSha", "must be a full commit SHA")
	is.Check(ValidRelativeDirectory(b.ProjectRoot), "projectRoot", "must be a directory inside the repository")
	is.Check(ValidRuntime(b.Runtime), "runtime", "must look like node@24")
	is.Check(ValidRelativeDirectory(b.Output), "output", "must be a directory inside the project")
	is.Check(b.Network.Valid(), "network", "must be install_only or full")
	is.Check(imagePattern.MatchString(b.BuilderImageDigest), "builderImageDigest", "must be an image digest")
	for name := range b.Env {
		is.Check(ValidEnvName(name), "env."+name, "must be a variable name")
	}
	return is
}

// Fingerprint identifies the build. Builds with equal fingerprints are treated as the
// same release content.
func (b BuildInputs) Fingerprint() string { return HashValue(b) }

// ArtifactFile is one file of a finished build.
type ArtifactFile struct {
	Path        string `json:"path"`
	Size        int64  `json:"size"`
	SHA256      string `json:"sha256"`
	ContentType string `json:"contentType"`
	// Immutable is true only when the file name contains a content hash, which allows
	// long-term caching.
	Immutable bool `json:"immutable"`
}

// ArtifactManifest describes a finished build. With the directory of files it lists, it
// is what the sandbox hands to the publisher.
type ArtifactManifest struct {
	SchemaVersion    int            `json:"schemaVersion"`
	ProjectName      string         `json:"projectName"`
	CommitSHA        CommitSHA      `json:"commitSha"`
	BuildFingerprint string         `json:"buildFingerprint"`
	CreatedAt        time.Time      `json:"createdAt"`
	Entry            string         `json:"entry"`
	Files            []ArtifactFile `json:"files"`
	TotalSize        int64          `json:"totalSize"`
	Checksum         string         `json:"checksum"`
}

// ArtifactChecksum covers every file's path, content and metadata, in any order.
func ArtifactChecksum(files []ArtifactFile) string {
	return HashValue(slices.SortedFunc(slices.Values(files), func(a, b ArtifactFile) int {
		return cmp.Compare(a.Path, b.Path)
	}))
}

// TotalSize returns the combined size of files in bytes.
func TotalSize(files []ArtifactFile) int64 {
	var total int64
	for _, f := range files {
		total += f.Size
	}
	return total
}

// Validate checks the manifest against itself. It does not read the files.
func (m ArtifactManifest) Validate() Issues {
	var is Issues
	is.Check(m.SchemaVersion == 1, "schemaVersion", "must be 1")
	is.Check(ValidProjectName(m.ProjectName), "projectName", "must be a project name")
	is.Check(m.CommitSHA.Valid(), "commitSha", "must be a full commit SHA")
	is.Check(ValidSHA256(m.BuildFingerprint), "buildFingerprint", "must be a SHA-256 hex digest")
	is.Check(!m.CreatedAt.IsZero(), "createdAt", "is required")
	is.Check(len(m.Files) > 0, "files", "must not be empty")

	seen := make(map[string]bool, len(m.Files))
	for _, f := range m.Files {
		is.Check(ValidRelativePath(f.Path), "files", "contains an invalid path")
		is.Check(!seen[f.Path], "files", "contains duplicate paths")
		is.Check(f.Size >= 0, "files", "contains a negative size")
		is.Check(ValidSHA256(f.SHA256), "files", "contains an invalid checksum")
		is.Check(f.ContentType != "", "files", "contains a file without a content type")
		seen[f.Path] = true
	}
	is.Check(seen[m.Entry], "entry", "is not in the file list")
	is.Check(m.TotalSize == TotalSize(m.Files), "totalSize", "does not match the files")
	is.Check(m.Checksum == ArtifactChecksum(m.Files), "checksum", "does not match the files")
	return is
}
