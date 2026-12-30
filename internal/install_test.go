package internal_test

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// The installer runs with a curl that answers from a folder.
func TestInstaller(t *testing.T) {
	release, tools := t.TempDir(), t.TempDir()
	write := func(name, text string, mode os.FileMode) {
		t.Helper()
		if err := os.WriteFile(name, []byte(text), mode); err != nil {
			t.Fatal(err)
		}
	}
	write(filepath.Join(tools, "curl"), "#!/bin/sh\nwhile [ $# -gt 1 ]; do [ \"$1\" = -o ] && to=$2; shift; done\nexec cp \"$RELEASE/${1##*/}\" \"$to\"\n", 0o755)
	write(filepath.Join(release, "getspin"), "#!/bin/sh\necho getspin version 0.1.0\n", 0o755)
	sh := func(command string) {
		t.Helper()
		cmd := exec.CommandContext(t.Context(), "sh", "-c", command)
		cmd.Dir = release
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("%v: %s", err, out)
		}
	}
	sh(`for name in darwin_arm64 darwin_amd64 linux_arm64 linux_amd64; do tar -czf getspin_$name.tar.gz ./getspin; done
		if command -v sha256sum >/dev/null; then sha256sum getspin_*; else shasum -a 256 getspin_*; fi > SHA256SUMS`)
	install := func() (program, out string, err error) {
		t.Helper()
		to := filepath.Join(t.TempDir(), "a folder")
		cmd := exec.CommandContext(t.Context(), "sh", "../install.sh")
		cmd.Env = append(os.Environ(), "PATH="+tools+":"+os.Getenv("PATH"), "RELEASE="+release, "GETSPIN_INSTALL_DIR="+to)
		text, err := cmd.CombinedOutput()
		return filepath.Join(to, "getspin"), string(text), err
	}
	program, out, err := install()
	if err != nil || !strings.Contains(out, "Installed getspin version 0.1.0") {
		t.Fatalf("%v: %s", err, out)
	}
	if info, err := os.Stat(program); err != nil || info.Mode().Perm() != 0o755 {
		t.Errorf("%v, %v", info, err)
	}

	sh(`for name in getspin_*.tar.gz; do echo changed >> $name; done`)
	program, out, err = install()
	if _, missing := os.Stat(program); err == nil || missing == nil || !strings.Contains(out, "checksum is wrong") {
		t.Errorf("a changed download was installed: %v: %s", err, out)
	}
}
