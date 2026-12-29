// Package artifact checks the output of a build and stores it until it is published.
package artifact

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"slices"
	"strings"
	"time"

	"getspin/internal/domain"
	"getspin/internal/secrets"
)

// EntryPage is the page that a visitor of the site's address receives.
const EntryPage = "index.html"

const maxReported = 10

// Spec says what the files are.
type Spec struct {
	ProjectName string
	Framework   domain.Framework
	Inputs      domain.BuildInputs
	CreatedAt   time.Time
	// Secrets must not appear in any file. The names are used in messages.
	Secrets map[string]string
}

// Result is an artifact that may be published.
type Result struct {
	Manifest domain.ArtifactManifest
	// Omitted lists files that are not part of the artifact, because visitors do not
	// need them and they may reveal more than intended. The caller should show them.
	Omitted []string
	// Warnings should be shown before the artifact is published.
	Warnings []string
}

// Inspect checks the files in dir. It changes nothing. It returns ARTIFACT_INVALID when
// the files cannot be a website and SECRET_DETECTED when one seems to hold a secret.
func Inspect(dir string, spec Spec) (Result, error) {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return Result{}, err
	}
	defer root.Close()

	var result Result
	var files []domain.ArtifactFile
	var leaks []string
	err = fs.WalkDir(root.FS(), ".", func(name string, entry fs.DirEntry, err error) error {
		if err != nil || name == "." {
			return err
		}
		if omitted(name) {
			result.Omitted = append(result.Omitted, name)
			if entry.IsDir() {
				return fs.SkipDir
			}
			return nil
		}
		if entry.IsDir() {
			return nil
		}
		if !entry.Type().IsRegular() || !domain.ValidRelativePath(name) {
			return domain.Errorf(domain.CodeArtifactInvalid, "The build output cannot be published: %s is not a regular file with a usable name.", name)
		}
		if private(name) {
			leaks = append(leaks, name+" is a private file")
			return nil
		}
		scanner, inlineMap := secrets.NewScanner(spec.Secrets), &finder{text: inlineSourceMap}
		file, err := describe(root, name, scanner, inlineMap)
		if err != nil {
			return err
		}
		for _, kind := range scanner.Found() {
			leaks = append(leaks, name+" contains "+kind)
		}
		if inlineMap.found && isCode(name) {
			result.Warnings = append(result.Warnings, name+" contains a source map, so visitors can read your original source code.")
		}
		file.Immutable = HasContentHash(spec.Framework, name)
		files = append(files, file)
		return nil
	})
	if err != nil {
		return Result{}, err
	}
	if len(leaks) > 0 {
		return Result{}, secretError(leaks)
	}
	if !slices.ContainsFunc(files, func(f domain.ArtifactFile) bool { return f.Path == EntryPage && f.Size > 0 }) {
		return Result{}, &domain.Error{
			Code: domain.CodeArtifactInvalid, Message: "The build output has no " + EntryPage + ", or it is empty.",
			NextStep: "Check build.output in " + domain.ConfigFile + ".",
		}
	}
	slices.SortFunc(files, func(a, b domain.ArtifactFile) int { return strings.Compare(a.Path, b.Path) })
	result.Manifest = domain.ArtifactManifest{
		SchemaVersion: 1, ProjectName: spec.ProjectName, CommitSHA: spec.Inputs.CommitSHA,
		BuildFingerprint: spec.Inputs.Fingerprint(), CreatedAt: spec.CreatedAt.UTC(), Entry: EntryPage,
		Files: files, TotalSize: domain.TotalSize(files), Checksum: domain.ArtifactChecksum(files),
	}
	return result, result.Manifest.Validate().Err(domain.CodeArtifactInvalid, "The build artifact")
}

func secretError(leaks []string) error {
	shown := leaks[:min(len(leaks), maxReported)]
	more := ""
	if len(leaks) > len(shown) {
		more = fmt.Sprintf(" (and %d more)", len(leaks)-len(shown))
	}
	return &domain.Error{
		Code: domain.CodeSecretDetected, Message: "The build output seems to contain a secret, and everything in it would be public: " + strings.Join(shown, "; ") + more + ".",
		NextStep: "Remove it from the code or build variables. If it was ever published or shared, also replace it with a new one.",
		Details:  map[string]any{"found": leaks},
	}
}

// describe reads a file once, for its checksum and for the other readers.
func describe(root *os.Root, name string, also ...io.Writer) (domain.ArtifactFile, error) {
	file, err := root.Open(name)
	if err != nil {
		return domain.ArtifactFile{}, err
	}
	defer file.Close()
	hash := sha256.New()
	size, err := io.Copy(io.MultiWriter(append(also, hash)...), file)
	return domain.ArtifactFile{Path: name, Size: size, SHA256: hex.EncodeToString(hash.Sum(nil)), ContentType: contentType(name)}, err
}

// omitted reports whether a file is left out. These are mostly found in plain HTML sites,
// where the output is the repository itself.
func omitted(name string) bool {
	switch base := path.Base(name); base {
	case ".DS_Store", ".gitignore", ".gitattributes", ".gitmodules", ".gitkeep", ".github", ".git":
		return true
	case domain.ConfigFile:
		return name == base
	default:
		return path.Ext(base) == ".map"
	}
}

// private reports whether a file should never be on a website, whatever it contains.
func private(name string) bool {
	base := path.Base(name)
	switch base {
	case ".npmrc", ".yarnrc.yml", ".netrc", ".htpasswd", "id_rsa", "id_ed25519", "id_ecdsa":
		return true
	}
	if base == ".env.example" || base == ".env.sample" || base == ".env.template" {
		return false
	}
	return base == ".env" || strings.HasPrefix(base, ".env.") || strings.HasSuffix(base, ".tfstate")
}

const inlineSourceMap = "sourceMappingURL=data:"

func isCode(name string) bool {
	return slices.Contains([]string{".js", ".mjs", ".css"}, path.Ext(name))
}

// finder looks for text in what is written to it.
type finder struct {
	text  string
	end   string
	found bool
}

func (f *finder) Write(p []byte) (int, error) {
	if !f.found {
		// The end of the previous write may hold the beginning of the text.
		start := f.end + string(p[:min(len(p), len(f.text))])
		f.found = strings.Contains(start, f.text) || strings.Contains(string(p), f.text)
		joined := f.end + string(p[max(0, len(p)-len(f.text)):])
		f.end = joined[max(0, len(joined)-len(f.text)):]
	}
	return len(p), nil
}

var errChanged = errors.New("the stored files do not match their checksums")
