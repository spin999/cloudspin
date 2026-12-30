package pullrequest_test

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"getspin/internal/approval"
	"getspin/internal/domain"
	"getspin/internal/engine"
	"getspin/internal/pullrequest"
	"getspin/internal/source"
)

func gitIn(t *testing.T, dir string, args ...string) string {
	t.Helper()
	out, err := tryGit(dir, args...)
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return out
}

func tryGit(dir string, args ...string) (string, error) {
	cmd := exec.Command("git", append([]string{"-c", "user.name=t", "-c", "user.email=t@example.invalid", "-c", "commit.gpgsign=false", "-c", "init.defaultBranch=main"}, args...)...)
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	return strings.TrimSpace(string(out)), err
}

// project is a developer's clone of a repository on the fake GitHub.
type project struct {
	t         *testing.T
	dir       string
	hub       *fakeGitHub
	service   *pullrequest.Service
	approvals *approval.Memory
	now       time.Time
	// asked holds what the developer was asked to approve.
	asked []domain.Subject
}

func newProject(t *testing.T) *project {
	t.Helper()
	t.Parallel()
	p := &project{t: t, dir: filepath.Join(t.TempDir(), "app"), now: time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)}
	remote := filepath.Join(t.TempDir(), "remote.git")
	p.hub = &fakeGitHub{t: t, remote: remote, permission: "WRITE", methods: []string{"merge", "squash", "rebase"}, mergeState: "CLEAN", reject: map[string]rejection{}}
	gitIn(t, "", "init", "-q", "--bare", remote)
	gitIn(t, "", "clone", "-q", remote, p.dir)
	for name, value := range map[string]string{
		"user.name": "Dev", "user.email": "dev@example.invalid", "commit.gpgsign": "false", "core.hooksPath": filepath.Join(p.dir, ".git", "hooks"),
		// The address is on GitHub, and the files are here.
		"remote.origin.url": "https://github.com/acme/app.git", "url." + remote + ".insteadOf": "https://github.com/acme/app.git",
	} {
		p.git("config", name, value)
	}
	p.git("checkout", "-q", "-B", "main")
	p.write("getspin.yaml", sampleConfig(t))
	p.write("page", "1\n2\n3\n4\n5\n6\n7\n8\n9\n")
	p.write("other", "other\n")
	p.git("add", "-A")
	p.git("commit", "-q", "-m", "first")
	p.git("push", "-q", "-u", "origin", "main")
	p.approvals = approval.New(func() time.Time { return p.now }, approval.RandomID)
	p.service = pullrequest.New(p.hub, source.Git{Stream: p.hub}, inMemory{p.approvals}, func() time.Time { return p.now })
	return p
}

type inMemory struct{ *approval.Memory }

func (m inMemory) Use(_ string, subject domain.Subject) error { return m.Memory.Use(subject) }

func sampleConfig(t *testing.T) string {
	t.Helper()
	files, _ := filepath.Glob(filepath.Join("..", "..", "testdata", "config", "valid", "*.yaml"))
	if len(files) == 0 {
		t.Fatal("no sample configuration")
	}
	text, err := os.ReadFile(files[0])
	if err != nil {
		t.Fatal(err)
	}
	return string(text)
}

func (p *project) git(args ...string) string { p.t.Helper(); return gitIn(p.t, p.dir, args...) }

func (p *project) write(name, body string) {
	p.t.Helper()
	name = filepath.Join(p.dir, name)
	if err := errors.Join(os.MkdirAll(filepath.Dir(name), 0o755), os.WriteFile(name, []byte(body), 0o644)); err != nil {
		p.t.Fatal(err)
	}
}

func (p *project) hook(name, script string) {
	p.t.Helper()
	p.write(".git/hooks/"+name, "#!/bin/sh\n"+script+"\n")
	if err := os.Chmod(filepath.Join(p.dir, ".git", "hooks", name), 0o755); err != nil {
		p.t.Fatal(err)
	}
}

// approve does what an interface does: ask, record the answer, and call again.
func approve[T any](p *project, run func() (T, error)) (T, error) {
	p.t.Helper()
	value, err := run()
	request, pending := domain.PendingApproval(err)
	if !pending {
		return value, err
	}
	p.asked = append(p.asked, request.Subject)
	if _, err := p.approvals.Approve(p.t.Context(), p.dir, request.RequestID, domain.ApprovedInTerminal); err != nil {
		p.t.Fatal(err)
	}
	return run()
}

func (p *project) input(files ...string) engine.OpenPullRequestInput {
	return engine.OpenPullRequestInput{
		SourceInput: engine.SourceInput{ProjectRoot: p.dir, Branch: "main"}, Files: files, CommitMessage: "Change it", Title: "Change the page!", Body: "Why",
	}
}

func (p *project) open(files ...string) (domain.PullRequest, error) {
	p.t.Helper()
	return approve(p, func() (domain.PullRequest, error) { return p.service.OpenPullRequest(p.t.Context(), p.input(files...)) })
}

func (p *project) mustOpen(files ...string) domain.PullRequest {
	p.t.Helper()
	pr, err := p.open(files...)
	if err != nil {
		p.t.Fatalf("%v: %v", err, errors.Unwrap(err))
	}
	return pr
}

func (p *project) subject() domain.OpenPullRequestSubject {
	p.t.Helper()
	subject, ok := p.asked[len(p.asked)-1].(domain.OpenPullRequestSubject)
	if !ok {
		p.t.Fatalf("asked about %T", p.asked[len(p.asked)-1])
	}
	return subject
}

// ready lets GitHub's checks settle, and returns the state.
func (p *project) ready(number int) domain.PullRequest {
	p.t.Helper()
	p.now = p.now.Add(time.Minute)
	pr, err := p.service.PullRequestStatus(p.t.Context(), p.dir, number)
	if err != nil {
		p.t.Fatal(err)
	}
	return pr
}

func (p *project) merge(pr domain.PullRequest, method domain.MergeMethod) (domain.PullRequest, error) {
	p.t.Helper()
	return approve(p, func() (domain.PullRequest, error) {
		return p.service.MergePullRequest(p.t.Context(), engine.MergePullRequestInput{ProjectRoot: p.dir, Number: pr.Number, HeadSHA: pr.HeadSHA, Method: method})
	})
}

func (p *project) wantError(err error, code domain.ErrorCode, text string) {
	p.t.Helper()
	var e *domain.Error
	if !errors.As(err, &e) || e.Code != code || !strings.Contains(e.Message+"\n"+e.NextStep, text) {
		p.t.Fatalf("got %v (%v), want %s with %q", err, errors.Unwrap(err), code, text)
	}
}

func (p *project) remoteHas(branch string) bool {
	_, err := tryGit(p.hub.remote, "rev-parse", "--verify", "--quiet", "refs/heads/"+branch)
	return err == nil
}

func TestEveryWayToMerge(t *testing.T) {
	for _, method := range []domain.MergeMethod{domain.MergeCommit, domain.MergeSquash, domain.MergeRebase} {
		t.Run(string(method), func(t *testing.T) {
			p := newProject(t)
			mainBefore := p.git("rev-parse", "main")
			p.write("page", "one\n2\n3\n4\n5\n6\n7\n8\n9\n")
			p.write("new [file]*.txt", "new\n")
			p.write("other", "left out\n")
			p.write("staged", "left out, and staged\n")
			p.git("add", "staged")

			pr := p.mustOpen("page", "new [file]*.txt")
			if pr.State != domain.PullRequestOpen || pr.SourceBranch != "getspin/change-the-page" || pr.DeploymentBranch != "main" {
				t.Fatalf("got %+v", pr)
			}
			if got := p.git("show", "--name-only", "--format=%an|%s", "HEAD"); got != "Dev|Change it\n\nnew [file]*.txt\npage" {
				t.Errorf("the commit is %q", got)
			}
			if got := p.git("status", "--porcelain"); got != "M other\nA  staged" {
				t.Errorf("what was left out changed: %q", got)
			}
			if p.git("branch", "--show-current") != pr.SourceBranch || p.git("rev-parse", "main") != mainBefore {
				t.Error("the branches are not as expected")
			}
			if opened := p.hub.pulls[0]; opened.title != "Change the page!" || opened.body != "Why" {
				t.Errorf("got %+v", opened)
			}
			if p.hub.git("rev-parse", "main") != mainBefore {
				t.Fatal("something was pushed to the deployment branch")
			}

			merged, err := p.merge(p.ready(pr.Number), method)
			if err != nil || merged.State != domain.PullRequestMerged {
				t.Fatalf("got %+v, %v", merged, err)
			}
			if want := (domain.MergePullRequestSubject{Repository: "github.com/acme/app", Number: 1, DeploymentBranch: "main", HeadSHA: pr.HeadSHA, Method: method}); p.asked[1] != domain.Subject(want) {
				t.Errorf("asked about %+v", p.asked[1])
			}
			if p.hub.git("show", "main:page")[:3] != "one" || !p.remoteHas(pr.SourceBranch) {
				t.Error("it was not merged, or the branch was deleted")
			}
			// What was merged is not reported as undeployed again.
			at := engine.SourceLocation{ProjectRoot: p.dir, Remote: "origin", Branch: "main"}
			report, err := source.Git{Stream: p.hub}.Inspect(t.Context(), at)
			if err != nil || len(report.UnpushedCommits) != 0 || len(report.Changes) != 2 {
				t.Errorf("got %+v, %v", report, err)
			}
		})
	}
}

func TestWhatTheDeveloperIsAsked(t *testing.T) {
	p := newProject(t)
	p.write("before", "x\n")
	p.git("add", "-A")
	p.git("commit", "-q", "-m", "Earlier work")
	p.git("mv", "other", "renamed")
	p.write(".env.local", "A=1\n")
	p.write("config.js", "const key = 'ghp_"+strings.Repeat("a1B2", 9)+"'\n")
	before := p.git("status", "--porcelain") + p.git("for-each-ref") + p.git("ls-files", "--stage")

	_, err := p.service.OpenPullRequest(t.Context(), p.input("renamed", ".env.local", "config.js"))
	request, pending := domain.PendingApproval(err)
	if !pending {
		t.Fatal(err)
	}
	if after := p.git("status", "--porcelain") + p.git("for-each-ref") + p.git("ls-files", "--stage"); after != before || len(p.hub.pulls) > 0 {
		t.Errorf("something changed before the approval:\n%s\n%s", before, after)
	}
	s := request.Subject.(domain.OpenPullRequestSubject)
	if !slices.Equal(s.Files, []string{".env.local", "config.js", "other", "renamed"}) || len(s.UnpushedCommits) != 1 || !s.CreatesBranch || s.Repository != "github.com/acme/app" {
		t.Errorf("got %+v", s)
	}
	if want := []string{"config.js seems to contain a GitHub token", ".env.local looks like a file for credentials"}; !slices.Equal(s.Warnings, want) {
		t.Errorf("got %q", s.Warnings)
	}
	if !strings.HasPrefix(s.DiffSummary, "4 files changed") {
		t.Errorf("got %q", s.DiffSummary)
	}

	// Approving this does not approve anything else.
	if _, err := p.approvals.Approve(t.Context(), p.dir, request.RequestID, domain.ApprovedInTerminal); err != nil {
		t.Fatal(err)
	}
	p.write("config.js", "const key = 'other'\n")
	_, err = p.service.OpenPullRequest(t.Context(), p.input("renamed", ".env.local", "config.js"))
	if again, pending := domain.PendingApproval(err); !pending || again.SubjectHash == request.SubjectHash {
		t.Errorf("a changed file did not need a new approval: %v", err)
	}
	if p.git("branch", "--show-current") != "main" {
		t.Error("the branch was switched")
	}
}

func TestSecretInAnEarlierCommitIsReported(t *testing.T) {
	p := newProject(t)
	for _, body := range []string{"token = ghp_" + strings.Repeat("a1B2", 9), "nothing"} {
		p.write("notes", body+"\n")
		p.git("add", "-A")
		p.git("commit", "-q", "-m", "notes")
	}
	p.mustOpen()
	if s := p.subject(); !slices.Equal(s.Warnings, []string{"notes seems to contain a GitHub token"}) {
		t.Errorf("got %q", s.Warnings)
	}
}

func TestEveryKindOfChangeIsCommitted(t *testing.T) {
	p := newProject(t)
	for _, name := range []string{"gone", "gone-staged", "partly"} {
		p.write(name, "1\n")
	}
	p.git("add", "-A")
	p.git("commit", "-q", "-m", "more")
	p.git("push", "-q")
	p.write("partly", "2\n")
	p.git("add", "partly")
	p.write("partly", "3\n")
	p.git("rm", "-q", "gone-staged")
	if err := os.Remove(filepath.Join(p.dir, "gone")); err != nil {
		t.Fatal(err)
	}
	p.write("sub/é new", "x\n")
	p.mustOpen("partly", "gone-staged", "gone", "sub/é new")
	if got := p.git("status", "--porcelain"); got != "" {
		t.Errorf("left over: %q", got)
	}
	if got := p.hub.git("show", "getspin/change-the-page:partly"); got != "3" {
		t.Errorf("got %q", got)
	}
}

func TestExistingPullRequestIsUpdated(t *testing.T) {
	p := newProject(t)
	p.git("switch", "-q", "-c", "feature")
	p.write("page", "x\n")
	first := p.mustOpen("page")
	if s := p.subject(); s.CreatesBranch || s.SourceBranch != "feature" || s.UpdatesPullRequest != 0 {
		t.Errorf("got %+v", s)
	}
	p.write("page", "y\n")
	in := p.input("page")
	in.Title, in.Body = "Another title", "Another body"
	second, err := approve(p, func() (domain.PullRequest, error) { return p.service.OpenPullRequest(t.Context(), in) })
	if err != nil || second.Number != first.Number || second.HeadSHA == first.HeadSHA || len(p.hub.pulls) != 1 {
		t.Fatalf("got %+v, %v", second, err)
	}
	if s := p.subject(); s.UpdatesPullRequest != first.Number || s.Title != "Change the page!" || s.Body != "" {
		t.Errorf("got %+v", s)
	}
	if p.hub.pulls[0].title != "Change the page!" || p.hub.pulls[0].body != "Why" {
		t.Error("the title or description was replaced")
	}
	in.SourceBranch = "elsewhere"
	p.write("page", "z\n")
	_, err = p.service.OpenPullRequest(t.Context(), in)
	p.wantError(err, domain.CodeInvalidInput, "You are on branch feature")
}

func TestTakenBranchNameGetsASuffix(t *testing.T) {
	p := newProject(t)
	p.git("branch", "getspin/change-the-page")
	p.git("push", "-q", "origin", "main:refs/heads/getspin/change-the-page-2")
	p.write("page", "x\n")
	if pr := p.mustOpen("page"); pr.SourceBranch != "getspin/change-the-page-3" {
		t.Errorf("got %s", pr.SourceBranch)
	}
}

func TestStatesWithoutAPullRequest(t *testing.T) {
	for name, c := range map[string]struct {
		change func(p *project)
		files  []string
		text   string
	}{
		"nothing changed": {func(*project) {}, nil, "no local changes"},
		"no file chosen":  {func(p *project) { p.write("page", "x\n") }, nil, "at least one file"},
		"unchanged file":  {func(p *project) { p.write("page", "x\n") }, []string{"other"}, "other has no local changes"},
		"detached":        {func(p *project) { p.git("switch", "-q", "--detach"); p.write("page", "x\n") }, []string{"page"}, "cannot be opened from the current state"},
		"another push site": {func(p *project) {
			p.write("page", "x\n")
			p.git("remote", "set-url", "--push", "origin", "https://github.com/someone/else.git")
		}, []string{"page"}, "pushes to another repository"},
	} {
		t.Run(name, func(t *testing.T) {
			p := newProject(t)
			c.change(p)
			_, err := p.open(c.files...)
			p.wantError(err, domain.CodeInvalidInput, c.text)
			if len(p.asked) > 0 {
				t.Error("the developer was asked")
			}
		})
	}
}

func TestHooks(t *testing.T) {
	t.Run("refuses the commit", func(t *testing.T) {
		p := newProject(t)
		p.hook("pre-commit", "echo 'lint: line 3 is wrong'; echo https://user:hunter2@example.com; exit 1")
		p.write("page", "x\n")
		p.write("new", "x\n")
		_, err := p.open("page", "new")
		p.wantError(err, domain.CodeGitHookFailed, "on branch getspin/change-the-page")
		var e *domain.Error
		errors.As(err, &e)
		if out := e.Details.(domain.ProgramOutput).Output; !strings.Contains(out, "line 3 is wrong") || strings.Contains(out, "hunter2") {
			t.Errorf("got %q", out)
		}
		if got := p.git("status", "--porcelain"); got != "M page\n?? new" {
			t.Errorf("the changes are not as before: %q", got)
		}
		if p.remoteHas("getspin/change-the-page") {
			t.Error("something was pushed")
		}
	})
	t.Run("changes the commit", func(t *testing.T) {
		p := newProject(t)
		p.hook("pre-commit", "echo formatted > page; git add page")
		p.write("page", "x\n")
		_, err := p.open("page")
		p.wantError(err, domain.CodeApprovalMismatch, "not what you approved")
		if p.remoteHas("getspin/change-the-page") {
			t.Fatal("something that was not approved was pushed")
		}
		// The next attempt shows the new content, and can continue from there.
		pr := p.mustOpen()
		if s := p.subject(); s.CreatesBranch || len(s.UnpushedCommits) != 1 || pr.SourceBranch != "getspin/change-the-page" {
			t.Errorf("got %+v", s)
		}
	})
	t.Run("refuses the push", func(t *testing.T) {
		p := newProject(t)
		p.hook("pre-push", "echo 'tests failed' >&2; exit 1")
		p.write("page", "x\n")
		_, err := p.open("page")
		p.wantError(err, domain.CodeGitHookFailed, "committed only on this machine, on branch getspin/change-the-page")
	})
	t.Run("fails after the switch", func(t *testing.T) {
		p := newProject(t)
		p.hook("post-checkout", "exit 1")
		p.write("page", "x\n")
		p.mustOpen("page")
	})
}

func TestRejectedPush(t *testing.T) {
	p := newProject(t)
	p.git("switch", "-q", "-c", "feature")
	p.write("page", "x\n")
	// Someone else pushed to the same branch.
	tree := p.hub.git("rev-parse", "main^{tree}")
	theirs := p.hub.git("commit-tree", tree, "-p", "main", "-m", "theirs")
	p.hub.git("update-ref", "refs/heads/feature", theirs)
	_, err := p.open("page")
	p.wantError(err, domain.CodePushRejected, "committed only on this machine")
	if p.hub.git("rev-parse", "feature") != theirs {
		t.Error("their work was overwritten")
	}
}

func TestPushedButNotOpened(t *testing.T) {
	p := newProject(t)
	p.write("page", "x\n")
	p.hub.reject["POST"] = rejection{status: 422, message: "Validation Failed"}
	_, err := p.open("page")
	p.wantError(err, domain.CodePullRequestFailed, "https://github.com/acme/app/compare/main...getspin%2Fchange-the-page?expand=1")
	if !p.remoteHas("getspin/change-the-page") {
		t.Error("the branch was not pushed")
	}

	p = &project{t: t, dir: p.dir, hub: p.hub, service: p.service, approvals: p.approvals, now: p.now}
	p.hub.reject["POST"] = rejection{status: 0, after: true}
	if pr := p.mustOpen(); pr.Number != 1 || len(p.hub.pulls) != 1 {
		t.Errorf("a lost answer opened it twice: %+v", pr)
	}
}

func TestLoginProblemsStopBeforeAnyChange(t *testing.T) {
	for name, c := range map[string]struct {
		change func(*fakeGitHub)
		code   domain.ErrorCode
	}{
		"signed out": {func(g *fakeGitHub) { g.signedOut = true }, domain.CodeAuthRequired},
		"no gh":      {func(g *fakeGitHub) { g.missing = true }, domain.CodePrerequisiteMissing},
		"wrong user": {func(g *fakeGitHub) { g.reject["GET"] = rejection{status: 404, message: "Not Found"} }, domain.CodePermissionDenied},
		"offline":    {func(g *fakeGitHub) { g.reject["GET"] = rejection{} }, domain.CodeRemoteUnreachable},
	} {
		t.Run(name, func(t *testing.T) {
			p := newProject(t)
			p.write("page", "x\n")
			c.change(p.hub)
			_, err := p.open("page")
			p.wantError(err, c.code, "")
			if p.git("branch", "--show-current") != "main" || len(p.asked) > 0 {
				t.Error("something was changed or asked")
			}
		})
	}
}

func TestOtherGitHostsGetThePushOnly(t *testing.T) {
	p := newProject(t)
	p.git("config", "url."+p.hub.remote+".insteadOf", "https://git.example.com/acme/app.git")
	p.git("config", "remote.origin.url", "https://git.example.com/acme/app.git")
	p.write("page", "x\n")
	_, err := p.open("page")
	p.wantError(err, domain.CodePullRequestFailed, "Open a pull request from getspin/change-the-page into main yourself")
	if !p.subject().PushOnly || !p.remoteHas("getspin/change-the-page") || len(p.hub.calls) > 0 {
		t.Errorf("got %+v, %v", p.subject(), p.hub.calls)
	}
}

func TestMergeIsOfferedOnlyWhenReady(t *testing.T) {
	p := newProject(t)
	p.write("page", "x\n")
	pr := p.mustOpen("page")
	if pr.Mergeability != domain.MergeChecksPending {
		t.Errorf("checks had no time to start: %s", pr.Mergeability)
	}
	statusContext := func(state string) map[string]any {
		return map[string]any{"__typename": "StatusContext", "state": state, "isRequired": false}
	}
	for name, c := range map[string]struct {
		change func(*fakeGitHub)
		want   domain.Mergeability
	}{
		"ready": {func(*fakeGitHub) {}, domain.MergeReady},
		"passed": {func(g *fakeGitHub) {
			g.checks = []map[string]any{checkRun("COMPLETED", "SUCCESS", true), statusContext("SUCCESS")}
		}, domain.MergeReady},
		"running": {func(g *fakeGitHub) {
			g.checks = []map[string]any{checkRun("IN_PROGRESS", "", true)}
			g.mergeState = "BLOCKED"
		}, domain.MergeChecksPending},
		"failed": {func(g *fakeGitHub) {
			g.checks = []map[string]any{checkRun("COMPLETED", "FAILURE", false)}
			g.mergeState = "UNSTABLE"
		}, domain.MergeChecksFailed},
		"failed, but not required": {func(g *fakeGitHub) {
			g.checks = []map[string]any{checkRun("COMPLETED", "FAILURE", false), checkRun("COMPLETED", "SUCCESS", true)}
			g.mergeState = "UNSTABLE"
		}, domain.MergeReady},
		"old status failed": {func(g *fakeGitHub) { g.checks = []map[string]any{statusContext("ERROR")} }, domain.MergeChecksFailed},
		"review required":   {func(g *fakeGitHub) { g.review, g.mergeState = "REVIEW_REQUIRED", "BLOCKED" }, domain.MergeReviewRequired},
		"changes requested": {func(g *fakeGitHub) { g.review = "CHANGES_REQUESTED" }, domain.MergeReviewRequired},
		"no permission":     {func(g *fakeGitHub) { g.permission = "READ" }, domain.MergeNoPermission},
		"administrator":     {func(g *fakeGitHub) { g.permission, g.mergeState = "ADMIN", "BLOCKED" }, domain.MergeBlocked},
		"draft":             {func(g *fakeGitHub) { g.draft, g.mergeState = true, "DRAFT" }, domain.MergeBlocked},
		"still computing":   {func(g *fakeGitHub) { g.mergeState = "UNKNOWN" }, domain.MergeUnknown},
	} {
		before := *p.hub
		c.change(p.hub)
		got := p.ready(pr.Number)
		if got.Mergeability != c.want {
			t.Errorf("%s: got %s, want %s", name, got.Mergeability, c.want)
		}
		if c.want != domain.MergeReady {
			asked := len(p.asked)
			_, err := p.merge(got, domain.MergeSquash)
			if !domain.HasCode(err, domain.CodePullRequestBlocked) || len(p.asked) > asked {
				t.Errorf("%s: merging gave %v", name, err)
			}
		}
		*p.hub = before
	}
	if slices.ContainsFunc(p.hub.calls, func(call string) bool { return strings.HasPrefix(call, "PUT") }) {
		t.Error("a merge was requested")
	}
}

func TestConflict(t *testing.T) {
	p := newProject(t)
	p.write("page", "mine\n")
	pr := p.mustOpen("page")
	p.git("switch", "-q", "main")
	p.write("page", "theirs\n")
	p.git("commit", "-q", "-am", "theirs")
	p.git("push", "-q", "origin", "main")
	if got := p.ready(pr.Number); got.Mergeability != domain.MergeConflicts {
		t.Errorf("got %s", got.Mergeability)
	}
}

func TestMergeCoversOnlyTheApprovedCommit(t *testing.T) {
	p := newProject(t)
	p.write("page", "x\n")
	pr := p.ready(p.mustOpen("page").Number)
	push := func() {
		tree := p.hub.git("rev-parse", pr.SourceBranch+"^{tree}")
		p.hub.git("update-ref", "refs/heads/"+pr.SourceBranch, p.hub.git("commit-tree", tree, "-p", pr.SourceBranch, "-m", "sneaked in"))
	}
	p.hub.beforeMerge = push // After the last check, so only GitHub can notice.
	_, err := p.merge(pr, domain.MergeSquash)
	p.wantError(err, domain.CodeApprovalMismatch, "new commits")
	p.hub.beforeMerge = nil
	_, err = p.merge(pr, domain.MergeSquash)
	p.wantError(err, domain.CodeApprovalMismatch, "new commits")
	if p.hub.pulls[0].state != "OPEN" {
		t.Fatal("it was merged")
	}
	if merged, err := p.merge(p.ready(pr.Number), domain.MergeSquash); err != nil || merged.State != domain.PullRequestMerged {
		t.Errorf("got %+v, %v", merged, err)
	}
}

func TestMergeProblems(t *testing.T) {
	start := func(t *testing.T) (*project, domain.PullRequest) {
		p := newProject(t)
		p.write("page", "x\n")
		return p, p.ready(p.mustOpen("page").Number)
	}
	t.Run("lost answer", func(t *testing.T) {
		p, pr := start(t)
		p.hub.reject["PUT"] = rejection{after: true}
		if merged, err := p.merge(pr, domain.MergeSquash); err != nil || merged.State != domain.PullRequestMerged {
			t.Errorf("got %+v, %v", merged, err)
		}
	})
	t.Run("refused", func(t *testing.T) {
		p, pr := start(t)
		p.hub.reject["PUT"] = rejection{status: 405, message: "Repository rule violations found"}
		_, err := p.merge(pr, domain.MergeSquash)
		p.wantError(err, domain.CodePullRequestBlocked, "Repository rule violations found")
	})
	t.Run("closed", func(t *testing.T) {
		p, pr := start(t)
		p.hub.pulls[0].closedHead, p.hub.pulls[0].state = string(pr.HeadSHA), "CLOSED"
		if got := p.ready(pr.Number); got.State != domain.PullRequestClosed {
			t.Errorf("got %+v", got)
		}
		_, err := p.merge(pr, domain.MergeSquash)
		p.wantError(err, domain.CodePullRequestBlocked, "closed")
	})
	t.Run("other base", func(t *testing.T) {
		p, pr := start(t)
		p.hub.git("branch", "develop", "main")
		p.hub.pulls[0].base = "develop"
		_, err := p.merge(pr, domain.MergeSquash)
		p.wantError(err, domain.CodePullRequestBlocked, "no longer targets main")
	})
	t.Run("method not allowed", func(t *testing.T) {
		p, pr := start(t)
		p.hub.methods = []string{"squash"}
		_, err := p.merge(pr, domain.MergeRebase)
		p.wantError(err, domain.CodePullRequestBlocked, "rebase")
	})
	t.Run("not opened here", func(t *testing.T) {
		p, _ := start(t)
		p.hub.git("branch", "theirs", "getspin/change-the-page")
		theirs := p.hub.open("Theirs", "", "theirs", "main")
		_, err := p.merge(p.ready(theirs.number), domain.MergeSquash)
		p.wantError(err, domain.CodePullRequestBlocked, "only pull requests that it has just opened")
	})
	t.Run("no such number", func(t *testing.T) {
		p, _ := start(t)
		_, err := p.service.PullRequestStatus(t.Context(), p.dir, 99)
		p.wantError(err, domain.CodeNotFound, "#99")
	})
}
