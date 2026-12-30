package infrastructure

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"syscall"

	"getspin/internal/domain"
)

const (
	tofuVersion     = "1.13.13"
	maxTofuDownload = 200 << 20
)

var tofuChecksums = map[string]string{
	"darwin_amd64": "29af1ac8edae4e0a2ec9d04a115de371bde4fa03f104d31992547c0507c13e49",
	"darwin_arm64": "d39cfabd01ff768439b70e4fe8b69f10ae4dd79f8ef97d4c05f0023a43e93588",
	"linux_amd64":  "fd5382d25a14f19fd03c6190407bd1e940492b81cbf72c00a6d0743a0eba7068",
	"linux_arm64":  "166c14e6ac6f13425a17f6167a2871f319ce6064c010d80b20138cc9047da235",
}

type Tofu struct {
	Dir       string
	Version   string
	BaseURL   string
	Checksums map[string]string
	Client    *http.Client
}

func PinnedTofu(toolsDir string) Tofu {
	return Tofu{
		Dir:       filepath.Join(toolsDir, "opentofu", tofuVersion),
		Version:   tofuVersion,
		BaseURL:   "https://github.com/opentofu/opentofu/releases/download",
		Checksums: tofuChecksums,
		Client:    http.DefaultClient,
	}
}

func (t Tofu) url(platform string) string {
	return fmt.Sprintf("%s/v%s/tofu_%s_%s.zip", t.BaseURL, t.Version, t.Version, platform)
}

func (t Tofu) Path(ctx context.Context) (string, error) {
	path := filepath.Join(t.Dir, "tofu")
	if t.verified(path) {
		return path, nil
	}
	platform := runtime.GOOS + "_" + runtime.GOARCH
	want, ok := t.Checksums[platform]
	if !ok {
		return "", &domain.Error{
			Code:     domain.CodePrerequisiteMissing,
			Message:  fmt.Sprintf("OpenTofu %s is not available for %s/%s.", t.Version, runtime.GOOS, runtime.GOARCH),
			NextStep: "Use macOS or Linux on amd64 or arm64, or WSL2 on Windows.",
		}
	}
	data, err := t.download(ctx, t.url(platform))
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(data)
	if hex.EncodeToString(sum[:]) != want {
		return "", &domain.Error{
			Code:     domain.CodePrerequisiteMissing,
			Message:  "The downloaded OpenTofu did not match its pinned checksum.",
			NextStep: "Try again. If it keeps failing, report it: the download may have been tampered with.",
		}
	}
	binary, err := extractTofu(data)
	if err != nil {
		return "", err
	}
	if err := t.install(path, binary); err != nil {
		return "", &domain.Error{Code: domain.CodePrerequisiteMissing, Message: "Could not install OpenTofu in " + t.Dir + ".", Err: err}
	}
	return path, nil
}

func (t Tofu) verified(path string) bool {
	dir, err := os.Lstat(t.Dir)
	if err != nil || !private(dir, 0o700) {
		return false
	}
	file, err := os.Lstat(path)
	return err == nil && file.Mode().IsRegular() && private(file, 0o700)
}

func private(info os.FileInfo, mode os.FileMode) bool {
	stat, ok := info.Sys().(*syscall.Stat_t)
	return ok && int(stat.Uid) == os.Getuid() && info.Mode().Perm() == mode
}

func (t Tofu) download(ctx context.Context, url string) ([]byte, error) {
	unreachable := func(err error) error {
		return &domain.Error{
			Code:     domain.CodeRemoteUnreachable,
			Message:  "Could not download OpenTofu " + t.Version + ".",
			NextStep: "Check the internet connection and try again.",
			Err:      err,
		}
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	resp, err := t.Client.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, unreachable(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, unreachable(fmt.Errorf("status %d", resp.StatusCode))
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxTofuDownload+1))
	if err != nil {
		return nil, unreachable(err)
	}
	if len(data) > maxTofuDownload {
		return nil, unreachable(errors.New("download too large"))
	}
	return data, nil
}

func extractTofu(data []byte) ([]byte, error) {
	invalid := func(err error) error {
		return &domain.Error{Code: domain.CodePrerequisiteMissing, Message: "The OpenTofu download is not a valid release.", Err: err}
	}
	archive, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return nil, invalid(err)
	}
	for _, f := range archive.File {
		if f.Name != "tofu" {
			continue
		}
		r, err := f.Open()
		if err != nil {
			return nil, invalid(err)
		}
		defer r.Close()
		binary, err := io.ReadAll(io.LimitReader(r, maxTofuDownload))
		if err != nil {
			return nil, invalid(err)
		}
		return binary, nil
	}
	return nil, invalid(errors.New("no tofu file in the archive"))
}

func (t Tofu) install(path string, binary []byte) error {
	if err := os.MkdirAll(filepath.Dir(t.Dir), 0o700); err != nil {
		return err
	}
	if info, err := os.Lstat(t.Dir); err == nil && !(info.IsDir() && private(info, 0o700)) {
		if err := os.RemoveAll(t.Dir); err != nil {
			return err
		}
	}
	if err := os.Mkdir(t.Dir, 0o700); err != nil && !errors.Is(err, os.ErrExist) {
		return err
	}
	temp := filepath.Join(t.Dir, ".tofu-"+rand.Text())
	f, err := os.OpenFile(temp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o700)
	if err != nil {
		return err
	}
	defer os.Remove(temp)
	if _, err := f.Write(binary); err != nil {
		f.Close()
		return err
	}
	if err := f.Sync(); err != nil {
		f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	if err := os.Chmod(temp, 0o700); err != nil {
		return err
	}
	return os.Rename(temp, path)
}
