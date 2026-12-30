package sandbox

import (
	"archive/tar"
	"errors"
	"io"
	"os"
	"path"
	"strings"

	"getspin/internal/domain"
)

// extract unpacks a build's output into the directory into, and returns the number of
// files. The archive is untrusted: it may hold only plain files and directories, with
// paths that stay inside. The first element of each path, which is the name of the
// output directory, is dropped.
func extract(archive io.Reader, into string, limits Limits) (files int, err error) {
	root, err := os.OpenRoot(into)
	if err != nil {
		return 0, err
	}
	defer root.Close()

	var total int64
	reader := tar.NewReader(archive)
	for {
		header, err := reader.Next()
		if errors.Is(err, io.EOF) {
			return files, nil
		}
		if err != nil {
			return files, err
		}
		if header.Typeflag == tar.TypeReg {
			files++
			total += header.Size
		}
		if files > limits.OutputFiles || total > limits.OutputBytes {
			return files, domain.Errorf(domain.CodeArtifactInvalid, "The build output is too large. The limits are %d files and %d MB.", limits.OutputFiles, limits.OutputBytes>>20)
		}
		if err := extractEntry(root, header, reader); err != nil {
			return files, err
		}
	}
}

func extractEntry(root *os.Root, header *tar.Header, content io.Reader) error {
	_, name, _ := strings.Cut(strings.TrimSuffix(header.Name, "/"), "/")
	if name == "" && header.Typeflag == tar.TypeDir {
		return nil // The output directory itself.
	}
	if !domain.ValidRelativePath(name) {
		return rejected(header.Name, "is not a usable file name")
	}
	switch header.Typeflag {
	case tar.TypeDir:
		return root.MkdirAll(name, 0o755)
	case tar.TypeReg:
		return writeFile(root, name, content)
	case tar.TypeSymlink, tar.TypeLink:
		return rejected(name, "is a link")
	default:
		return rejected(name, "is not a regular file")
	}
}

func rejected(name, why string) error {
	return domain.Errorf(domain.CodeArtifactInvalid, "The build output cannot be published: %s %s.", name, why)
}

func writeFile(root *os.Root, name string, from io.Reader) error {
	if err := root.MkdirAll(path.Dir(name), 0o755); err != nil {
		return err
	}
	// O_EXCL refuses an archive that names a file twice.
	file, err := root.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
	if err != nil {
		return err
	}
	_, err = io.Copy(file, from)
	return errors.Join(err, file.Close())
}
