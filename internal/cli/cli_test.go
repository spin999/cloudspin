package cli_test

import (
	"bytes"
	"context"
	"encoding/json/v2"
	"errors"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"getspin/internal/bootstrap"
	"getspin/internal/cli"
	"getspin/internal/command"
	"getspin/internal/config"
	"getspin/internal/domain"
	"getspin/internal/engine"
	"getspin/internal/terminal"
)

// answer is an expected question and the reply to it. "yes" confirms.
type answer struct{ question, reply string }

// script answers questions in order, and fails the test on any that was not expected.
type script struct {
	t    *testing.T
	left []answer
}

func (s *script) take(question string) (string, error) {
	s.t.Helper()
	if len(s.left) == 0 || !regexp.MustCompile(s.left[0].question).MatchString(question) {
		s.t.Fatalf("unexpected question: %s", question)
	}
	reply := s.left[0].reply
	s.left = s.left[1:]
	if reply == ctrlC {
		return "", terminal.ErrStopped
	}
	return reply, nil
}

const ctrlC = "\x03"

func (s *script) Confirm(_ context.Context, question string) (bool, error) {
	reply, err := s.take(question)
	return reply == "yes", err
}

func (s *script) Choose(_ context.Context, question string, choices []terminal.Choice) (string, error) {
	reply, err := s.take(question)
	if err == nil && !slices.ContainsFunc(choices, func(c terminal.Choice) bool { return c.Value == reply }) {
		s.t.Fatalf("%q is not a choice for: %s", reply, question)
	}
	return reply, err
}

func (s *script) Text(_ context.Context, question, initial string) (string, error) {
	reply, err := s.take(question)
	if reply == "" {
		reply = initial
	}
	return reply, err
}

func (s *script) Secret(_ context.Context, question string) (string, error) { return s.take(question) }

type fakeRunner map[string]func() (string, error)

func (r fakeRunner) Run(_ context.Context, _, program string, _ ...string) (string, error) {
	if reply, ok := r[program]; ok {
		return reply()
	}
	return "", nil
}

func says(text string, err error) func() (string, error) {
	return func() (string, error) { return text, err }
}

type setup struct {
	simulate string
	// answers makes the terminal interactive when it is not nil.
	answers []answer
	dir     string
	change  func(*cli.Environment)
	ctx     context.Context
}

type outcome struct {
	t        *testing.T
	code     domain.ExitCode
	out, err string
}

func run(t *testing.T, s setup, args ...string) outcome {
	t.Helper()
	if s.dir == "" {
		s.dir = t.TempDir()
	}
	if s.ctx == nil {
		s.ctx = t.Context()
	}
	var out, errs bytes.Buffer
	prompt := &script{t: t, left: s.answers}
	records := t.TempDir()
	env := cli.Environment{
		Version: "test", Connect: func() (engine.Engine, engine.ApprovalAuthority, error) {
			return bootstrap.New(bootstrap.Options{Scenario: s.simulate, Records: records, Version: "test"})
		},
		Prompt: prompt, Runner: fakeRunner{}, Stdout: &out, Stderr: &errs, Dir: s.dir, Platform: "darwin",
		Getenv: func(string) string { return "" }, Terminal: s.answers != nil, Simulated: s.simulate != "",
		Wait: func(ctx context.Context, _ time.Duration) error { return ctx.Err() },
	}
	if s.change != nil {
		s.change(&env)
	}
	code := cli.Run(s.ctx, env, args)
	if len(prompt.left) > 0 {
		t.Errorf("these questions were not asked: %v", prompt.left)
	}
	return outcome{t, code, out.String(), errs.String()}
}

func (o outcome) wantCode(code domain.ExitCode) outcome {
	o.t.Helper()
	if o.code != code {
		o.t.Fatalf("exit code %d, want %d\nstdout: %s\nstderr: %s", o.code, code, o.out, o.err)
	}
	return o
}

func (o outcome) wantOut(pattern string) outcome {
	o.t.Helper()
	return o.match("stdout", o.out, pattern)
}
func (o outcome) wantErr(pattern string) outcome {
	o.t.Helper()
	return o.match("stderr", o.err, pattern)
}
func (o outcome) match(name, text, pattern string) outcome {
	o.t.Helper()
	if !regexp.MustCompile(pattern).MatchString(text) {
		o.t.Errorf("%s does not match %q:\n%s", name, pattern, text)
	}
	return o
}

type document struct {
	OK        bool
	Simulated bool
	Cancelled bool
	Data      map[string]any
	Error     domain.ErrorPayload
}

// json fails unless stdout is exactly one JSON document.
func (o outcome) json() document {
	o.t.Helper()
	var raw struct {
		document
		Data any
	}
	if err := json.Unmarshal([]byte(o.out), &raw, json.MatchCaseInsensitiveNames(true)); err != nil {
		o.t.Fatalf("not one JSON document: %v\n%s", err, o.out)
	}
	raw.document.Data, _ = raw.Data.(map[string]any)
	return raw.document
}

func (o outcome) wantError(exit domain.ExitCode, code domain.ErrorCode) domain.ErrorPayload {
	o.t.Helper()
	d := o.wantCode(exit).json()
	if d.OK || d.Error.Code != code {
		o.t.Errorf("got %+v, want %s", d, code)
	}
	return d.Error
}

func TestFirstDeployment(t *testing.T) {
	run(t, setup{simulate: "success", answers: []answer{{"Deploy this plan", "yes"}}}, "deploy").wantCode(0).
		wantErr("SIMULATION").wantErr(`(?s)123456789012 in ap-south-1.*create +module\.site\.aws_s3_bucket`).wantOut("^Deployed and verified: https:")
}

func TestDecliningOrInterruptingThePlanChangesNothing(t *testing.T) {
	for _, reply := range []string{"no", ctrlC} {
		o := run(t, setup{simulate: "success", answers: []answer{{"Deploy this plan", reply}}}, "deploy").wantCode(domain.ExitCancelled)
		if strings.Contains(o.err, "Publishing") || o.out != "" {
			t.Errorf("something happened: %s", o.err)
		}
	}
}

func TestScriptsApproveOnlyRoutineReleases(t *testing.T) {
	d := run(t, setup{simulate: "release"}, "deploy", "--json", "--approve-release").wantCode(0).json()
	if !d.OK || !d.Simulated || d.Data["result"] != "deployed" {
		t.Errorf("got %+v", d)
	}
	for scenario, args := range map[string][]string{"release": {"deploy", "--json"}, "success": {"deploy", "--json", "--approve-release"}} {
		e := run(t, setup{simulate: scenario}, args...).wantError(domain.ExitApproval, domain.CodeApprovalRequired)
		if !strings.Contains(e.NextStep, "getspin approve req_") {
			t.Errorf("%s: next step is %q", scenario, e.NextStep)
		}
	}
	// A terminal does not turn --json or --non-interactive into questions.
	run(t, setup{simulate: "success", answers: []answer{}}, "deploy", "--json").wantCode(domain.ExitApproval)
	run(t, setup{simulate: "success", answers: []answer{}}, "deploy", "--non-interactive").wantCode(domain.ExitApproval)
}

func TestLocalChangesThroughAPullRequest(t *testing.T) {
	o := run(t, setup{simulate: "local-changes", answers: []answer{
		{"What would you like", "open_pull_request"}, {"Which files", "some"}, {`App\.tsx`, "yes"}, {`Banner\.tsx`, "no"},
		{"Commit message", "Update app"}, {"title", ""}, {"Description", ""}, {"New branch", ""}, {"Continue", "yes"},
		{"ready to merge", "merge"}, {"How should", "squash"}, {"Continue", "yes"}, {"Deploy this plan", "yes"},
	}}, "deploy").wantCode(0)
	files := regexp.MustCompile(`(?s)Files to commit\n(.*?)\n  This will`).FindStringSubmatch(o.err)
	if files == nil || strings.TrimSpace(files[1]) != "src/App.tsx" {
		t.Errorf("the request shows other files: %v", files)
	}
}

func TestOtherAnswersAboutLocalChanges(t *testing.T) {
	opened := []answer{{"What would you like", "open_pull_request"}, {"Which files", "all"}, {"Commit", ""}, {"title", ""}, {"Desc", ""}, {"New branch", ""}, {"Continue", "yes"}}
	with := func(more ...answer) setup {
		return setup{simulate: "local-changes", answers: slices.Concat(opened, more)}
	}
	run(t, with(answer{"ready to merge", "self"}), "deploy").wantCode(0).wantOut("Waiting for pull request #42")
	run(t, with(answer{"ready to merge", "cancel"}), "deploy").wantCode(domain.ExitCancelled).wantErr("#42 is still open")
	run(t, setup{simulate: "local-changes", answers: []answer{{"What", "deploy_remote"}, {"Deploy this", "yes"}}}, "deploy").wantCode(0)
	run(t, setup{simulate: "local-changes", answers: []answer{{"What", "cancel"}}}, "deploy").wantCode(domain.ExitCancelled)
	run(t, setup{simulate: "local-changes", answers: []answer{
		{"What", "open_pull_request"}, {"Which files", "some"}, {"App", "no"}, {"Banner", "no"},
	}}, "deploy").wantCode(domain.ExitCancelled).wantErr("No files were chosen")

	run(t, setup{simulate: "local-changes"}, "deploy", "--json").wantError(domain.ExitSource, domain.CodeLocalChanges)
	run(t, setup{simulate: "local-changes"}, "deploy", "--json", "--local-changes=fail").wantError(domain.ExitSource, domain.CodeLocalChanges)
	run(t, setup{simulate: "local-changes"}, "plan", "--json", "--local-changes=ignore").wantCode(0)
}

// stubborn makes the simulated engine behave like a pull request that others change.
type stubborn struct {
	engine.Engine
	closed bool
	// moved makes the first merge fail because of a new commit.
	moved bool
}

func (s *stubborn) OpenPullRequest(ctx context.Context, in engine.OpenPullRequestInput) (domain.PullRequest, error) {
	pr, err := s.Engine.OpenPullRequest(ctx, in)
	if s.closed {
		pr.State = domain.PullRequestClosed
	}
	return pr, err
}

func (s *stubborn) MergePullRequest(ctx context.Context, in engine.MergePullRequestInput) (domain.PullRequest, error) {
	if s.moved {
		s.moved = false
		return domain.PullRequest{}, domain.Errorf(domain.CodeApprovalMismatch, "It has new commits.")
	}
	return s.Engine.MergePullRequest(ctx, in)
}

func TestPullRequestThatOthersChange(t *testing.T) {
	with := func(other stubborn, more ...answer) setup {
		opened := []answer{{"What would you like", "open_pull_request"}, {"Which files", "all"}, {"Commit", ""}, {"title", ""}, {"Desc", ""}, {"New branch", "main"}, {"New branch", "x"}, {"Continue", "yes"}}
		return setup{simulate: "local-changes", answers: slices.Concat(opened, more), change: func(env *cli.Environment) {
			env.Connect = func() (engine.Engine, engine.ApprovalAuthority, error) {
				e, approvals, err := bootstrap.New(bootstrap.Options{Scenario: "local-changes"})
				other.Engine = e
				return &other, approvals, err
			}
		}}
	}
	run(t, with(stubborn{closed: true}, answer{"closed without merging", "deploy_remote"}, answer{"Deploy this plan", "yes"}), "deploy").wantCode(0)
	run(t, with(stubborn{closed: true}, answer{"closed without merging", "cancel"}), "deploy").wantCode(domain.ExitCancelled)
	// A new commit needs a new answer, not only a second attempt.
	run(t, with(stubborn{moved: true}, answer{"ready to merge", "merge"}, answer{"How should", "squash"},
		answer{"ready to merge", "merge"}, answer{"How should", "squash"}, answer{"Continue", "yes"}, answer{"Deploy this plan", "yes"}), "deploy").
		wantCode(0).wantErr("has new commits")
}

func TestPolicyComesFromTheConfiguration(t *testing.T) {
	dir := project(t)
	valid, err := os.ReadFile("../../testdata/config/valid/static-minimal.yaml")
	if err != nil {
		t.Fatal(err)
	}
	write := func(text string) {
		if err := os.WriteFile(filepath.Join(dir, domain.ConfigFile), []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write(string(valid) + "source: { local_changes: ignore }\n")
	run(t, setup{simulate: "local-changes", dir: dir}, "plan", "--json").wantCode(0)
	write("version: 9")
	run(t, setup{simulate: "local-changes", dir: dir}, "plan", "--json").wantError(domain.ExitConfig, domain.CodeConfigInvalid)
}

func TestMovedBranch(t *testing.T) {
	deploy := answer{"Deploy this plan", "yes"}
	with := func(more ...answer) setup {
		return setup{simulate: "branch-moved", answers: slices.Concat([]answer{deploy}, more)}
	}
	run(t, with(answer{"What", "publish_approved"}, answer{"Continue", "yes"}), "deploy").wantCode(0).wantErr("Update footer")
	for _, more := range [][]answer{
		{{"What", "publish_approved"}, {"Continue", "no"}}, {{"What", "publish_approved"}, {"Continue", ctrlC}}, {{"What", "cancel"}}, {{"What", ctrlC}},
	} {
		if o := run(t, with(more...), "deploy").wantCode(domain.ExitCancelled); strings.Contains(o.err, "Publishing...") {
			t.Errorf("%v: published anyway", more)
		}
	}
	run(t, with(answer{"What", "rebuild"}, deploy, answer{"What", "cancel"}), "deploy").wantCode(domain.ExitCancelled).wantErr("Starting again")
}

// abandoned wraps an engine to see what happens to a deployment nobody decides about.
type abandoned struct {
	engine.Engine
	decisions *[]engine.BranchDecision
}

func (a abandoned) ResolveBranchMove(ctx context.Context, projectRoot string, id domain.DeploymentID, d engine.BranchDecision) (domain.DeploymentStatus, error) {
	if err := ctx.Err(); err != nil {
		return domain.DeploymentStatus{}, err
	}
	*a.decisions = append(*a.decisions, d)
	return a.Engine.ResolveBranchMove(ctx, projectRoot, id, d)
}

func TestStoppingAtAMovedBranchCancelsTheDeployment(t *testing.T) {
	var decisions []engine.BranchDecision
	run(t, setup{simulate: "branch-moved", answers: []answer{{"Deploy", "yes"}, {"What", ctrlC}}, change: func(env *cli.Environment) {
		env.Connect = func() (engine.Engine, engine.ApprovalAuthority, error) {
			e, approvals, err := bootstrap.New(bootstrap.Options{Scenario: "branch-moved"})
			return abandoned{e, &decisions}, approvals, err
		}
	}}, "deploy").wantCode(domain.ExitCancelled)
	if !slices.Equal(decisions, []engine.BranchDecision{engine.CancelDeployment}) {
		t.Errorf("got %v", decisions)
	}
}

func TestInterruptedDeploymentDoesNotClaimNothingChanged(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	o := run(t, setup{simulate: "success", ctx: ctx, answers: []answer{{"Deploy", "yes"}}, change: func(env *cli.Environment) {
		waits := 0
		env.Wait = func(ctx context.Context, _ time.Duration) error {
			if waits++; waits == 4 {
				cancel()
			}
			return ctx.Err()
		}
	}}, "deploy").wantCode(domain.ExitCancelled).wantErr("Interrupted. Run getspin status")
	if strings.Contains(o.err, "Nothing") {
		t.Error(o.err)
	}
}

func TestFailedVerificationSaysWhatIsLive(t *testing.T) {
	e := run(t, setup{simulate: "verification-fails"}, "deploy", "--json", "--approve-release").wantError(domain.ExitDeployment, domain.CodeVerificationFailed)
	if !strings.Contains(e.Message, "previous release was restored") {
		t.Error(e.Message)
	}
}

func TestRollbackAndDestroy(t *testing.T) {
	run(t, setup{simulate: "release", answers: []answer{{"Continue", "yes"}}}, "rollback").wantCode(0).wantOut("Rolled back to rel_sample0000")
	run(t, setup{simulate: "release", answers: []answer{{"Type my-frontend", "yes"}}}, "destroy").wantCode(domain.ExitCancelled)
	run(t, setup{simulate: "release", answers: []answer{{"Type", "my-frontend"}}}, "destroy").wantCode(0).wantErr("PERMANENTLY DELETE")
	run(t, setup{simulate: "release"}, "destroy", "--json", "--approve-release=true").wantCode(domain.ExitConfig)
	run(t, setup{simulate: "release"}, "destroy", "--json").wantError(domain.ExitApproval, domain.CodeApprovalRequired)
}

func TestReadCommandsPrintOneDocument(t *testing.T) {
	for _, args := range [][]string{{"status"}, {"history"}, {"connect", "aws"}, {"unlock"}} {
		if d := run(t, setup{simulate: "release"}, append(args, "--json")...).wantCode(0).json(); !d.OK {
			t.Errorf("%v: %+v", args, d)
		}
		run(t, setup{simulate: "release"}, args...).wantCode(0).wantOut(`\S`)
	}
	run(t, setup{simulate: "success"}, "history").wantOut("No releases yet")
}

func TestRealCommandsStartWithTheConfiguration(t *testing.T) {
	for _, args := range [][]string{{"status"}, {"history"}, {"rollback"}, {"destroy"}, {"unlock"}} {
		run(t, setup{}, append(args, "--json")...).wantError(domain.ExitConfig, domain.CodeConfigMissing)
	}
	run(t, setup{}, "approve", "req_12345678", "--json").wantError(domain.ExitState, domain.CodeNotFound)
	run(t, setup{}, "deploy", "--json").wantError(domain.ExitConfig, domain.CodeConfigMissing)
	run(t, setup{}, "connect", "aws", "--json").wantError(domain.ExitConfig, domain.CodeConfigMissing)
	run(t, setup{simulate: "typo"}, "status", "--json").wantError(domain.ExitConfig, domain.CodeInvalidInput)
}

func TestUsageErrors(t *testing.T) {
	for _, args := range [][]string{
		{"nope"}, {"deploy", "--wat"}, {"deploy", "extra"}, {"logs"}, {"logs", "x"}, {"logs", "dep_00000001", "--limit", "501"}, {"connect", "gcp"}, {"state"}, {"state", "nope"},
		{"deploy", "--plan", "plan_x", "--branch", "main"}, {"deploy", "--plan", "plan_x", "--local-changes=ask"}, {"deploy", "--local-changes=maybe"},
		{"analyze", "--project", "missing"},
	} {
		if o := run(t, setup{}, append(args, "--json")...); o.wantError(domain.ExitConfig, domain.CodeInvalidInput).Message == "" || o.err != "" {
			t.Errorf("%v: stderr is %q", args, o.err)
		}
	}
	run(t, setup{}, "logs").wantCode(domain.ExitConfig).wantErr("Error: .*arg.*\nNext: Run getspin --help")
	run(t, setup{}, "--help").wantCode(0).wantOut("deploy")
	run(t, setup{}, "--version").wantCode(0).wantOut("test")
}

type broken struct{ engine.Engine }

func (broken) ListReleases(context.Context, string) ([]domain.Release, error) {
	return nil, errors.New("password=hunter2")
}

func TestUnexpectedErrorsDoNotLeak(t *testing.T) {
	connect := func(env *cli.Environment) {
		env.Connect = func() (engine.Engine, engine.ApprovalAuthority, error) { return broken{}, nil, nil }
	}
	for _, args := range [][]string{{"history"}, {"history", "--json"}} {
		if o := run(t, setup{change: connect}, args...).wantCode(domain.ExitInternal); strings.Contains(o.out+o.err, "hunter2") {
			t.Error("the cause was shown")
		}
	}
	run(t, setup{change: func(env *cli.Environment) { connect(env); env.Debug = true }}, "history").wantErr("hunter2")
}

func project(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	if err := os.Mkdir(filepath.Join(dir, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	for name, text := range map[string]string{
		"package.json":      `{"name":"shop","scripts":{"build":"vite build"},"devDependencies":{"vite":"7"}}`,
		"package-lock.json": "{}", "main.js": "import.meta.env.VITE_API_URL",
	} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

func loadConfig(t *testing.T, dir string) domain.Config {
	t.Helper()
	cfg, err := config.Load(filepath.Join(dir, domain.ConfigFile))
	if err != nil {
		t.Fatal(err)
	}
	return cfg
}

func TestInitInAScript(t *testing.T) {
	dir := project(t)
	e := run(t, setup{dir: dir}, "init", "--json").wantError(domain.ExitConfig, domain.CodeInvalidInput)
	if missing := e.Details.(map[string]any)["missing"].([]any); len(missing) != 3 {
		t.Errorf("missing: %v", missing)
	}
	args := []string{"init", "--json", "--account-id", "012345678901", "--region", "ap-south-1"}
	with := func(more ...string) []string { return slices.Concat(args, more) }

	o := run(t, setup{dir: dir}, with("--env", "VITE_API_URL=https://u:hunter2@x.test")...)
	o.wantError(domain.ExitSource, domain.CodeSecretDetected)
	if strings.Contains(o.out+o.err, "hunter2") {
		t.Error("the value was repeated")
	}
	if _, err := os.Stat(filepath.Join(dir, domain.ConfigFile)); err == nil {
		t.Fatal("a file was written")
	}

	// A comma or "=" in a value must survive.
	run(t, setup{dir: dir}, with("--env", "VITE_API_URL=https://x.test?a=b,c")...).wantCode(0)
	if got := loadConfig(t, dir).Build.Env["VITE_API_URL"].Value; got == nil || *got != "https://x.test?a=b,c" {
		t.Errorf("got %v", got)
	}
	run(t, setup{dir: dir}, with("--env-from", "VITE_API_URL=API")...).wantError(domain.ExitConfig, domain.CodeConfigInvalid)
	run(t, setup{dir: dir}, with("--env-from", "VITE_API_URL=API", "--force")...).wantCode(0)
	if got := loadConfig(t, dir).Build.Env["VITE_API_URL"]; got.FromEnv != "API" || got.Value != nil {
		t.Errorf("got %+v", got)
	}
	if entries, _ := filepath.Glob(filepath.Join(dir, ".getspin*")); len(entries) > 0 {
		t.Errorf("temporary files were left: %v", entries)
	}
}

func TestInitInATerminalAsksOnlyWhatItCannotDetect(t *testing.T) {
	dir := project(t)
	run(t, setup{dir: dir, answers: []answer{
		{"account ID", "123"}, {"account ID", "123456789012"}, {"region", "us-east-1"}, {"Branch", "release"},
		{"VITE_API_URL come from", "value"}, {"Public value", "https://x.test"}, {"Write", "yes"},
	}}, "init").wantCode(0)
	if got := loadConfig(t, dir); got.Source.Branch != "release" || got.Build.Output != "dist" {
		t.Errorf("got %+v", got)
	}
	run(t, setup{dir: dir, answers: []answer{{"Replace", "no"}}}, "init").wantCode(domain.ExitCancelled)
}

func TestDoctorExplainsEachProblem(t *testing.T) {
	runner := fakeRunner{
		"git": says("origin", nil), "docker": says("", errors.New("exit status 1")),
		"gh": says("", command.ErrNotInstalled), "aws": says("123456789012\n", nil),
	}
	s := setup{dir: project(t), change: func(env *cli.Environment) { env.Runner = runner }}
	e := run(t, s, "doctor", "--json").wantError(domain.ExitPrerequisite, domain.CodePrerequisiteMissing)
	if e.Message != "Not ready: Build sandbox." {
		t.Error(e.Message)
	}
	runner["docker"] = says("28.0", nil)
	run(t, s, "doctor").wantCode(0).wantOut(`warning +GitHub CLI: Not installed`)
	s.change = func(env *cli.Environment) { env.Runner, env.Platform = runner, "windows" }
	run(t, s, "doctor").wantCode(domain.ExitPrerequisite).wantErr("WSL2")
}

func TestStateBackupPassphrase(t *testing.T) {
	const good = "correct horse battery"
	run(t, setup{simulate: "success"}, "state", "export", "x", "--json").wantError(domain.ExitConfig, domain.CodeInvalidInput)
	run(t, setup{simulate: "success", answers: []answer{{"Passphrase", good}, {"Repeat", good}}}, "state", "export", "x").wantCode(0).wantOut("Saved /")
	run(t, setup{simulate: "success", answers: []answer{{"Passphrase", good}, {"Repeat", "other"}}}, "state", "export", "x").wantCode(domain.ExitConfig)
	run(t, setup{simulate: "success", answers: []answer{{"Passphrase", "short"}}}, "state", "import", "x").wantCode(domain.ExitConfig)
	env := setup{simulate: "success", change: func(env *cli.Environment) { env.Getenv = func(string) string { return good } }}
	if o := run(t, env, "state", "import", "x", "--json").wantCode(0); strings.Contains(o.out+o.err, good) {
		t.Error("the passphrase was shown")
	}
}

// fakeStreamer records the steps that ran.
type fakeStreamer struct {
	ran []string
	err error
	do  func()
}

func (f *fakeStreamer) Stream(_ context.Context, c command.Cmd) error {
	f.ran = append(f.ran, strings.Join(append([]string{c.Program}, c.Args...), " "))
	if f.do != nil {
		f.do()
	}
	return f.err
}

func TestSetupRunsNothingWithoutAgreement(t *testing.T) {
	stopped := errors.New("not running")
	runner := fakeRunner{"docker": says("", stopped), "colima": says("1", nil)}
	steps := &fakeStreamer{}
	with := func(answers []answer) setup {
		return setup{answers: answers, change: func(env *cli.Environment) {
			env.Runner, env.Streamer, env.Platform = runner, steps, "darwin"
		}}
	}
	run(t, with(nil), "setup", "--json").wantError(domain.ExitPrerequisite, domain.CodeSandboxUnavailable)
	run(t, with([]answer{{"Continue", "no"}}), "setup").wantCode(domain.ExitCancelled).wantErr("Nothing was installed or started")
	if len(steps.ran) > 0 {
		t.Fatalf("ran without agreement: %v", steps.ran)
	}
	steps.err = &command.ExitError{Program: "colima", Code: 1}
	run(t, with([]answer{{"Continue", "yes"}}), "setup").wantCode(domain.ExitPrerequisite).wantErr("This step failed: ")

	steps.err, steps.do = nil, func() { runner["docker"] = says("29", nil) }
	run(t, with([]answer{{"Continue", "yes"}}), "setup").wantCode(0).wantOut("Ready to build")
	run(t, with([]answer{}), "setup").wantCode(0).wantOut("Ready to build")
	windows := with(nil)
	windows.change = func(env *cli.Environment) {
		env.Runner, env.Platform = fakeRunner{"docker": says("", stopped)}, "windows"
	}
	run(t, windows, "setup").wantCode(domain.ExitPrerequisite).wantErr("Next: Open PowerShell").wantErr("\n      Restart")
}

type waiting struct {
	engine.Engine
	waited *bool
}

func (w waiting) Wait() { *w.waited = true }

func TestBackgroundWorkFinishesBeforeExit(t *testing.T) {
	waited := false
	run(t, setup{simulate: "success", change: func(env *cli.Environment) {
		env.Connect = func() (engine.Engine, engine.ApprovalAuthority, error) {
			e, approvals, err := bootstrap.New(bootstrap.Options{Scenario: "success"})
			return waiting{e, &waited}, approvals, err
		}
	}}, "history").wantCode(0)
	if !waited {
		t.Error("the command exited without waiting for background work")
	}
}

// undecided is an engine whose deployment waits for a decision in the background.
type undecided struct {
	engine.Engine
	decided chan struct{}
}

func (u undecided) Wait() { <-u.decided }

func (undecided) DeploymentStatus(_ context.Context, _ string, id domain.DeploymentID) (domain.DeploymentStatus, error) {
	return domain.DeploymentStatus{DeploymentID: id, Operation: domain.OperationDeploy, State: domain.StateAwaitingDecision}, nil
}

func (u undecided) Rollback(context.Context, string, domain.ReleaseID) (domain.DeploymentID, error) {
	return "dep_12345678", nil
}

func (u undecided) ResolveBranchMove(_ context.Context, _ string, id domain.DeploymentID, d engine.BranchDecision) (domain.DeploymentStatus, error) {
	if d == engine.CancelDeployment {
		close(u.decided)
	}
	return domain.DeploymentStatus{DeploymentID: id, State: domain.StateCancelled}, nil
}

func TestNothingWaitsForADecisionAfterTheCommandWasStopped(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	u := undecided{decided: make(chan struct{})}
	run(t, setup{simulate: "success", ctx: ctx, change: func(env *cli.Environment) {
		env.Connect = func() (engine.Engine, engine.ApprovalAuthority, error) {
			e, approvals, err := bootstrap.New(bootstrap.Options{Scenario: "success"})
			u.Engine = e
			return u, approvals, err
		}
		env.Wait = func(ctx context.Context, _ time.Duration) error { cancel(); return ctx.Err() }
	}}, "rollback").wantCode(domain.ExitCancelled).wantErr("finishes the running deployment.*getspin unlock")
	select {
	case <-u.decided:
	default:
		t.Error("the deployment still waits for a decision")
	}
}

func TestServerWaitsForWorkThatIsStillRunning(t *testing.T) {
	waited := false
	run(t, setup{simulate: "success", change: func(env *cli.Environment) {
		env.Stdin = io.NopCloser(strings.NewReader(""))
		env.Connect = func() (engine.Engine, engine.ApprovalAuthority, error) {
			e, approvals, err := bootstrap.New(bootstrap.Options{Scenario: "success"})
			return waiting{e, &waited}, approvals, err
		}
	}}, "mcp", "start").wantCode(0)
	if !waited {
		t.Error("the server ended without waiting for background work")
	}
}
