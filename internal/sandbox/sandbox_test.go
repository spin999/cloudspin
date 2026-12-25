package sandbox_test

import (
	"context"
	"encoding/json/v2"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"getspin/internal/command"
	"getspin/internal/domain"
	"getspin/internal/sandbox"
)

// These tests build in real containers and use the network, so they run only through
// make check-sandbox.
func needSandbox(t *testing.T) {
	t.Helper()
	if os.Getenv("GETSPIN_TEST_SANDBOX") == "" {
		t.Skip("needs a container runtime: run make check-sandbox")
	}
	t.Parallel()
}

func git(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-c", "user.name=t", "-c", "user.email=t@example.invalid", "-c", "commit.gpgsign=false"}, args...)...)
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

// job is one build in a repository that holds files.
type job struct {
	files  map[string]string
	change func(repository string, inputs *domain.BuildInputs)
	limits func(*sandbox.Limits)
	ctx    context.Context
	log    func(line string)
}

type outcome struct {
	t      *testing.T
	inputs domain.BuildInputs
	dir    string
	log    string
	err    error
}

func build(t *testing.T, j job) outcome {
	t.Helper()
	repository, dir := t.TempDir(), t.TempDir()
	git(t, repository, "init", "-q")
	for name, body := range j.files {
		write(t, repository, name, body)
	}
	git(t, repository, "add", "-A")
	git(t, repository, "commit", "-q", "--allow-empty", "-m", "x")
	inputs := domain.BuildInputs{
		CommitSHA: domain.CommitSHA(git(t, repository, "rev-parse", "HEAD")), ProjectRoot: ".", Runtime: "node@24",
		Output: "dist", Network: domain.NetworkInstallOnly, Env: map[string]string{},
	}
	limits := sandbox.DefaultLimits()
	limits.MemoryBytes, limits.CPUs = 512<<20, 1 // Several of these run at once.
	if j.change != nil {
		j.change(repository, &inputs)
	}
	if j.limits != nil {
		j.limits(&limits)
	}
	if j.ctx == nil {
		j.ctx = t.Context()
	}
	var mu sync.Mutex
	var log strings.Builder
	done, err := sandbox.New(command.Exec{}, limits).Build(j.ctx, sandbox.Request{
		Repository: repository, Inputs: inputs, OutputDir: dir,
		Log: func(_ sandbox.Stage, line string) {
			mu.Lock()
			defer mu.Unlock()
			log.WriteString(line + "\n")
			if j.log != nil {
				j.log(line)
			}
		},
	})
	return outcome{t, done, dir, log.String(), err}
}

func write(t *testing.T, dir, name, body string) {
	t.Helper()
	name = filepath.Join(dir, name)
	if err := errors.Join(os.MkdirAll(filepath.Dir(name), 0o755), os.WriteFile(name, []byte(body), 0o755)); err != nil {
		t.Fatal(err)
	}
}

func (o outcome) file(name string) string {
	o.t.Helper()
	if o.err != nil {
		o.t.Fatalf("build failed: %v\n%s", o.err, o.log)
	}
	body, err := os.ReadFile(filepath.Join(o.dir, name))
	if err != nil {
		o.t.Fatal(err)
	}
	return strings.TrimSpace(string(body))
}

func (o outcome) wantError(code domain.ErrorCode, text string) {
	o.t.Helper()
	var known *domain.Error
	if !errors.As(o.err, &known) || known.Code != code || !strings.Contains(known.Message+" "+known.NextStep, text) {
		o.t.Errorf("got %v, want %s with %q\n%s", o.err, code, text, o.log)
	}
}

func runs(line string) func(string, *domain.BuildInputs) {
	return func(_ string, in *domain.BuildInputs) { in.Command = line }
}

func TestBuildUsesTheCommitOnly(t *testing.T) {
	needSandbox(t)
	o := build(t, job{
		files: map[string]string{"web/page": "committed", "web/build.sh": "mkdir dist && cp page dist/index.html && printf %s \"$PUBLIC_NAME\" > dist/name"},
		change: func(repository string, in *domain.BuildInputs) {
			write(t, repository, "web/page", "changed later")
			write(t, repository, "web/untracked", "x")
			in.ProjectRoot, in.Command, in.Env["PUBLIC_NAME"] = "web", "test ! -e untracked && ./build.sh", "a b'$(id)"
		},
	})
	if got := o.file("index.html"); got != "committed" {
		t.Errorf("built %q", got)
	}
	if got := o.file("name"); got != "a b'$(id)" {
		t.Errorf("variable became %q", got)
	}
	if err := o.inputs.Validate(); len(err) > 0 {
		t.Errorf("returned inputs are incomplete: %v", err)
	}
}

const npmPackage = `{"name":"app","version":"1.0.0","private":true%s,"dependencies":{"ms":"2.1.3"}}`

func TestPackageManagers(t *testing.T) {
	script := `const ms=require("ms"),fs=require("fs");fs.mkdirSync("dist");fs.writeFileSync("dist/index.html",String(ms("2 days")))`
	tests := map[string]struct{ pin, install string }{
		"npm":  {"", "npm install"},
		"pnpm": {`,"packageManager":"pnpm@10.0.0"`, "pnpm install"},
		"yarn": {`,"packageManager":"yarn@1.22.22"`, "yarn install"},
		"bun":  {"", "bun install"},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			needSandbox(t)
			o := build(t, job{
				files:  map[string]string{"package.json": strings.Replace(npmPackage, "%s", tt.pin, 1), "b.js": script},
				change: func(_ string, in *domain.BuildInputs) { in.Install, in.Command = tt.install, "node b.js" },
			})
			if got := o.file("index.html"); got != "172800000" {
				t.Errorf("got %q", got)
			}
		})
	}
}

// probe reports what a hostile dependency could reach while the network is on.
const probe = `
const fs=require("fs"),net=require("net"),os=require("os");
const reach=(host,port)=>new Promise(r=>{const s=net.connect({host,port,timeout:4000});
  s.on("connect",()=>{s.destroy();r("open")});s.on("error",e=>r(e.code));s.on("timeout",()=>{s.destroy();r("timeout")})});
const status=fs.readFileSync("/proc/self/status","utf8");
const field=n=>status.match(new RegExp(n+":\\s*(\\S+)"))[1];
const route=fs.readFileSync("/proc/net/route","utf8").split("\n").map(l=>l.split("\t")).find(l=>l[1]==="00000000");
const gateway=route&&route[2].match(/../g).reverse().map(h=>parseInt(h,16)).join(".");
(async()=>{
  const r={uid:process.getuid(),caps:field("CapEff"),bounding:field("CapBnd"),noNewPrivs:field("NoNewPrivs"),
    socket:fs.existsSync("/var/run/docker.sock"),env:Object.keys(process.env).sort(),home:fs.readdirSync("/home"),
    mounts:fs.readFileSync("/proc/mounts","utf8").split("\n").filter(l=>/virtiofs|9p|sshfs|Users/.test(l)),
    gateway:gateway?await reach(gateway,22):"no route",lan:await reach("192.168.5.2",22),metadata:await reach("169.254.169.254",80),
    v6:await reach("fd00:ec2::254",80),registry:await reach("registry.npmjs.org",443)};
  let firewall="kept";try{require("child_process").execSync("nft flush ruleset",{stdio:"pipe"});firewall="removed"}catch{}
  r.firewall=firewall;
  fs.mkdirSync("dist",{recursive:true});fs.writeFileSync("dist/"+process.argv[2],JSON.stringify(r));
})()`

func TestViteReactApplication(t *testing.T) {
	needSandbox(t)
	o := build(t, job{
		files: map[string]string{
			"package.json":   `{"name":"app","private":true,"type":"module","scripts":{"build":"vite build"},"dependencies":{"react":"^19","react-dom":"^19"},"devDependencies":{"vite":"^7","@vitejs/plugin-react":"^5"}}`,
			"vite.config.js": `import react from "@vitejs/plugin-react"; export default {plugins:[react()]}`,
			"index.html":     `<div id="root"></div><script type="module" src="/main.jsx"></script>`,
			"main.jsx":       `import {createRoot} from "react-dom/client"; createRoot(document.getElementById("root")).render(<h1>{import.meta.env.VITE_TITLE}</h1>)`,
		},
		change: func(_ string, in *domain.BuildInputs) {
			in.Install, in.Command, in.Env["VITE_TITLE"] = "npm install", "npm run build", "Hello from the sandbox"
		},
		limits: func(l *sandbox.Limits) { l.MemoryBytes = 1 << 30 },
	})
	if got := o.file("index.html"); !strings.Contains(got, "/assets/index-") {
		t.Errorf("got %s", got)
	}
	scripts, _ := filepath.Glob(filepath.Join(o.dir, "assets", "*.js"))
	if len(scripts) != 1 || !strings.Contains(o.file("assets/"+filepath.Base(scripts[0])), "Hello from the sandbox") {
		t.Errorf("the variable is not in the output: %v", scripts)
	}
}

func TestIsolation(t *testing.T) {
	needSandbox(t)
	o := build(t, job{
		files: map[string]string{"probe.js": probe},
		change: func(_ string, in *domain.BuildInputs) {
			in.Install, in.Command = "node probe.js install", "node probe.js build"
		},
	})
	type report struct {
		UID                                  int
		Caps, Bounding, NoNewPrivs           string
		Socket                               bool
		Env, Home, Mounts                    []string
		Gateway, LAN, Metadata, V6, Registry string
		Firewall                             string
	}
	for _, stage := range []string{"install", "build"} {
		var r report
		if err := json.Unmarshal([]byte(o.file(stage)), &r, json.MatchCaseInsensitiveNames(true)); err != nil {
			t.Fatal(err)
		}
		if r.UID != 1000 || strings.Trim(r.Caps+r.Bounding, "0") != "" || r.NoNewPrivs != "1" || r.Socket || r.Firewall != "kept" {
			t.Errorf("%s: too many rights: %+v", stage, r)
		}
		if strings.Join(r.Home, " ") != "node" || len(r.Mounts) > 0 {
			t.Errorf("%s: host files are visible: %+v", stage, r)
		}
		for _, name := range r.Env {
			if strings.HasPrefix(name, "AWS") || strings.HasPrefix(name, "GETSPIN") || strings.HasPrefix(name, "GITHUB") || strings.HasPrefix(name, "SSH") {
				t.Errorf("%s: the host's variable %s leaked", stage, name)
			}
		}
		for target, result := range map[string]string{"gateway": r.Gateway, "lan": r.LAN, "metadata": r.Metadata, "metadata v6": r.V6} {
			if result == "open" || result == "timeout" {
				t.Errorf("%s: %s is %s", stage, target, result)
			}
		}
		if (r.Registry == "open") != (stage == "install") {
			t.Errorf("%s: the package registry is %s", stage, r.Registry)
		}
		t.Logf("%s: %+v", stage, r)
	}
}

func TestFullNetworkStaysOnWhenAsked(t *testing.T) {
	needSandbox(t)
	o := build(t, job{files: map[string]string{"probe.js": probe}, change: func(_ string, in *domain.BuildInputs) {
		in.Command, in.Network = "node probe.js r", domain.NetworkFull
	}})
	if got := o.file("r"); !strings.Contains(got, `"registry":"open"`) || !strings.Contains(got, `"metadata":"ECONNREFUSED"`) {
		t.Error(got)
	}
}

func TestBuildFailures(t *testing.T) {
	const fetch = `node -e 'fetch("https://registry.npmjs.org").catch(e=>{console.error(e.cause.code);process.exit(1)})'`
	tests := map[string]struct {
		command string
		limits  func(*sandbox.Limits)
		code    domain.ErrorCode
		text    string
	}{
		"exit code":        {"echo broken >&2; exit 7", nil, domain.CodeBuildFailed, "exit code 7"},
		"needs network":    {fetch, nil, domain.CodeBuildFailed, "build.network to full"},
		"no output":        {"true", nil, domain.CodeArtifactInvalid, "did not create dist"},
		"empty output":     {"mkdir dist", nil, domain.CodeArtifactInvalid, "dist is empty"},
		"link in output":   {"mkdir dist; ln -s /etc/passwd dist/x", nil, domain.CodeArtifactInvalid, "x is a link"},
		"output is a link": {"ln -s /etc dist", nil, domain.CodeArtifactInvalid, "dist"},
		"memory": {`node --max-old-space-size=4000 -e 'const a=[];for(;;)a.push(Buffer.alloc(1e7,1))'`, func(l *sandbox.Limits) {
			l.MemoryBytes = 128 << 20
		}, domain.CodeBuildFailed, "ran out of memory"},
		"time":        {"sleep 60", func(l *sandbox.Limits) { l.BuildTimeout = 2 * time.Second }, domain.CodeBuildFailed, "took longer than 2s"},
		"disk":        {"dd if=/dev/zero of=big bs=1M count=80 && sleep 60", func(l *sandbox.Limits) { l.DiskBytes = 50 << 20 }, domain.CodeBuildFailed, "of disk"},
		"output size": {"mkdir dist; dd if=/dev/zero of=dist/x bs=1M count=3", func(l *sandbox.Limits) { l.OutputBytes = 1 << 20 }, domain.CodeArtifactInvalid, "too large"},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			needSandbox(t)
			build(t, job{change: runs(tt.command), limits: tt.limits}).wantError(tt.code, tt.text)
		})
	}
}

func TestInterruptedBuildLeavesNothingBehind(t *testing.T) {
	needSandbox(t)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	var container string
	o := build(t, job{ctx: ctx, change: runs("echo started; sleep 60"), log: func(line string) {
		if line == "started" {
			out, _ := exec.Command("docker", "ps", "--filter", "label=getspin.build", "--format", "{{.Names}}").Output()
			container = string(out)
			cancel()
		}
	}})
	if !errors.Is(o.err, context.Canceled) {
		t.Errorf("got %v", o.err)
	}
	if container == "" {
		t.Error("the test did not see its container")
	}
}

func TestCheckoutProblems(t *testing.T) {
	needSandbox(t)
	lfs := "version https://git-lfs.github.com/spec/v1\noid sha256:0\nsize 1\n"
	build(t, job{files: map[string]string{"logo.png": lfs}, change: runs("true")}).wantError(domain.CodeUnsupportedProject, "Git LFS")
	build(t, job{files: map[string]string{".gitmodules": ""}, change: runs("true")}).wantError(domain.CodeUnsupportedProject, "submodules")
	build(t, job{change: func(_ string, in *domain.BuildInputs) {
		in.CommitSHA = domain.CommitSHA(strings.Repeat("a", 40))
	}}).wantError(domain.CodeInvalidInput, "could not be checked out")
	build(t, job{change: func(_ string, in *domain.BuildInputs) { in.ProjectRoot = "missing" }}).wantError(domain.CodeInvalidInput, "no directory missing")
}
