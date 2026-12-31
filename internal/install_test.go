package internal_test

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

const version = "0.1.0"

// release is a folder with the files of a release, signed with a new key.
type release struct {
	t                        *testing.T
	dir, tools, keys, script string
}

func newRelease(t *testing.T) release {
	t.Helper()
	if _, err := exec.LookPath("ssh-keygen"); err != nil {
		t.Skip("ssh-keygen is not installed")
	}
	r := release{t: t, dir: t.TempDir(), tools: t.TempDir(), keys: t.TempDir()}
	// A curl that answers from the folder.
	r.write(filepath.Join(r.tools, "curl"), "#!/bin/sh\nwhile [ $# -gt 1 ]; do [ \"$1\" = -o ] && to=$2; shift; done\nexec cp \"$RELEASE/${1##*/}\" \"$to\"\n", 0o755)
	r.write(filepath.Join(r.dir, "getspin"), "#!/bin/sh\necho getspin version "+version+"\n", 0o755)
	r.sh(`for name in darwin_arm64 darwin_amd64 linux_arm64 linux_amd64; do tar -czf getspin_$name.tar.gz ./getspin; done`)
	r.sh(`ssh-keygen -q -t ed25519 -N "" -C "" -f "` + r.keys + `/key"`)
	r.sum()
	r.sign()

	public, err := os.ReadFile(filepath.Join(r.keys, "key.pub"))
	if err != nil {
		t.Fatal(err)
	}
	script, err := os.ReadFile("../install.sh")
	if err != nil {
		t.Fatal(err)
	}
	signers := `releases@getspin namespaces="getspin-release" ` + strings.TrimSpace(string(public))
	r.script = filepath.Join(r.keys, "install.sh")
	r.write(r.script, strings.Replace(string(script), "@SIGNERS@", signers, 1), 0o644)
	return r
}

func (r release) write(name, text string, mode os.FileMode) {
	r.t.Helper()
	if err := os.WriteFile(name, []byte(text), mode); err != nil {
		r.t.Fatal(err)
	}
}

func (r release) sh(command string) {
	r.t.Helper()
	cmd := exec.CommandContext(r.t.Context(), "sh", "-c", command)
	cmd.Dir = r.dir
	if out, err := cmd.CombinedOutput(); err != nil {
		r.t.Fatalf("%v: %s", err, out)
	}
}

func (r release) sum() {
	r.t.Helper()
	r.sh(`if command -v sha256sum >/dev/null; then sha256sum getspin_*; else shasum -a 256 getspin_*; fi > SHA256SUMS`)
}

func (r release) sign() {
	r.t.Helper()
	r.sh(`rm -f SHA256SUMS.sig; ssh-keygen -q -Y sign -f "` + r.keys + `/key" -n getspin-release SHA256SUMS`)
}

func (r release) install(wanted string) (program, out string, err error) {
	r.t.Helper()
	to := filepath.Join(r.t.TempDir(), "a folder")
	cmd := exec.CommandContext(r.t.Context(), "sh", r.script)
	cmd.Env = append(os.Environ(), "PATH="+r.tools+":"+os.Getenv("PATH"), "RELEASE="+r.dir, "GETSPIN_INSTALL_DIR="+to, "GETSPIN_VERSION="+wanted)
	text, err := cmd.CombinedOutput()
	return filepath.Join(to, "getspin"), string(text), err
}

func TestInstaller(t *testing.T) {
	r := newRelease(t)
	for _, wanted := range []string{"", version, "v" + version} {
		program, out, err := r.install(wanted)
		if err != nil || !strings.Contains(out, "Installed getspin version "+version) {
			t.Fatalf("%q: %v: %s", wanted, err, out)
		}
		if info, err := os.Stat(program); err != nil || info.Mode().Perm() != 0o755 {
			t.Errorf("%v, %v", info, err)
		}
	}
}

func TestInstallerRefuses(t *testing.T) {
	damage := `for name in getspin_*.tar.gz; do echo changed >> $name; done`
	for name, test := range map[string]struct {
		change       func(r release)
		wanted, says string
	}{
		"a changed download":              {func(r release) { r.sh(damage) }, "", "checksum is wrong"},
		"a changed download and checksum": {func(r release) { r.sh(damage); r.sum() }, "", "signature is wrong"},
		"another key": {func(r release) {
			r.sh(`rm "` + r.keys + `"/key*; ssh-keygen -q -t ed25519 -N "" -f "` + r.keys + `/key"`)
			r.sign()
		}, "", "signature is wrong"},
		"no signature":               {func(r release) { r.sh(`rm SHA256SUMS.sig`) }, "", "cannot download"},
		"an older, signed version":   {func(release) {}, "0.2.0", "not version 0.2.0"},
		"an installer without a key": {func(r release) { r.sh(`cp "` + mustAbs(t, "../install.sh") + `" "` + r.script + `"`) }, "", "signature is wrong"},
	} {
		t.Run(name, func(t *testing.T) {
			r := newRelease(t)
			test.change(r)
			program, out, err := r.install(test.wanted)
			if _, missing := os.Stat(program); err == nil || missing == nil || !strings.Contains(out, test.says) {
				t.Errorf("%v: %s", err, out)
			}
		})
	}
}

func mustAbs(t *testing.T, path string) string {
	t.Helper()
	path, err := filepath.Abs(path)
	if err != nil {
		t.Fatal(err)
	}
	return path
}
