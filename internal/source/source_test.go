package source_test

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"getspin/internal/command"
	"getspin/internal/domain"
	"getspin/internal/engine"
	"getspin/internal/source"
)

// checkout is a clone of a remote repository. Both are real and temporary.
type checkout struct {
	t           *testing.T
	dir, remote string
}

var identity = []string{
	"-c", "user.name=t", "-c", "user.email=t@example.invalid", "-c", "commit.gpgsign=false", "-c", "init.defaultBranch=main",
	"-c", "advice.detachedHead=false", "-c", "protocol.file.allow=always", "-c", "merge.conflictStyle=merge",
}

func gitIn(t *testing.T, dir string, args ...string) string {
	t.Helper()
	out, err := tryGit(dir, args...)
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return out
}

func tryGit(dir string, args ...string) (string, error) {
	cmd := exec.Command("git", append(slices.Clone(identity), args...)...)
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	return strings.TrimSpace(string(out)), err
}

func newCheckout(t *testing.T) checkout {
	t.Helper()
	t.Parallel()
	c := checkout{t, filepath.Join(t.TempDir(), "app"), filepath.Join(t.TempDir(), "remote.git")}
	gitIn(t, "", "init", "-q", "--bare", c.remote)
	gitIn(t, "", "clone", "-q", c.remote, c.dir)
	gitIn(t, c.dir, "checkout", "-q", "-B", "main")
	c.commit("first", "page", "1\n2\n3\n4\n5\n6\n7\n8\n9\n")
	c.git("push", "-q", "-u", "origin", "main")
	return c
}

func (c checkout) git(args ...string) string { c.t.Helper(); return gitIn(c.t, c.dir, args...) }

func (c checkout) write(name, body string) {
	c.t.Helper()
	name = filepath.Join(c.dir, name)
	if err := errors.Join(os.MkdirAll(filepath.Dir(name), 0o755), os.WriteFile(name, []byte(body), 0o644)); err != nil {
		c.t.Fatal(err)
	}
}

func (c checkout) commit(subject, name, body string) domain.CommitSHA {
	c.t.Helper()
	c.write(name, body)
	c.git("add", "-A")
	c.git("commit", "-q", "-m", subject)
	return domain.CommitSHA(c.git("rev-parse", "HEAD"))
}

// colleague changes the remote branch from another clone.
func (c checkout) colleague(change func(other checkout)) {
	c.t.Helper()
	other := checkout{c.t, filepath.Join(c.t.TempDir(), "other"), c.remote}
	gitIn(c.t, "", "clone", "-q", "-b", "main", c.remote, other.dir)
	change(other)
	other.git("push", "-q", "--force", "origin", "main")
}

func (c checkout) at() engine.SourceLocation {
	return engine.SourceLocation{ProjectRoot: c.dir, Remote: "origin", Branch: "main"}
}

func (c checkout) inspect() domain.SourceReport {
	c.t.Helper()
	// Inspecting must leave the developer's work alone.
	state := func() string {
		return c.git("status", "--porcelain=v2") + c.git("for-each-ref", "--format=%(refname) %(objectname)", "refs/heads") + c.git("stash", "list")
	}
	before := state()
	report, err := source.Git{Stream: command.Exec{}}.Inspect(c.t.Context(), c.at())
	if err != nil {
		c.t.Fatal(err)
	}
	if after := state(); after != before {
		c.t.Errorf("the checkout was changed:\n%s\n%s", before, after)
	}
	return report
}

func subjects(commits []domain.Commit) string {
	var all []string
	for _, c := range commits {
		all = append(all, c.Subject)
	}
	return strings.Join(all, ", ")
}

func wantReport(t *testing.T, r domain.SourceReport, situation domain.Situation, changes int, unpushed string, offersPR bool) {
	t.Helper()
	if r.Situation != situation || len(r.Changes) != changes || subjects(r.UnpushedCommits) != unpushed {
		t.Errorf("got %s, %v, unpushed %q; want %s, %d changes, %q", r.Situation, r.Changes, subjects(r.UnpushedCommits), situation, changes, unpushed)
	}
	if got := slices.Contains(r.Actions(), domain.ActionOpenPullRequest); got != offersPR {
		t.Errorf("offers a pull request: %v", got)
	}
}

func TestCleanCheckout(t *testing.T) {
	c := newCheckout(t)
	r := c.inspect()
	wantReport(t, r, domain.OnDeploymentBranch, 0, "", false)
	if r.Repository != "remote" || r.CurrentBranch != "main" || r.RemoteHead.Subject != "first" || string(r.RemoteHead.SHA) != c.git("rev-parse", "HEAD") {
		t.Errorf("got %+v", r)
	}
}

func TestEveryKindOfChange(t *testing.T) {
	c := newCheckout(t)
	for _, name := range []string{"modified", "deleted", "staged-delete", "old name", "both"} {
		c.write(name, name+strings.Repeat("\nline", 20))
	}
	c.write(".gitignore", "ignored\n")
	c.git("add", "-A")
	c.git("commit", "-q", "-m", "files")
	c.git("push", "-q")

	c.write("modified", "x")
	c.write("both", "staged")
	c.git("add", "both")
	c.write("both", "staged and changed again")
	c.git("rm", "-q", "staged-delete")
	c.git("mv", "old name", "new name é")
	c.write("added", "x")
	c.git("add", "added")
	c.write("dir/un tracked", "x")
	c.write("ignored", "x")
	if err := os.Remove(filepath.Join(c.dir, "deleted")); err != nil {
		t.Fatal(err)
	}
	got := map[string]domain.LocalChange{}
	for _, change := range c.inspect().Changes {
		got[change.Path] = change
	}
	want := []domain.LocalChange{
		{Path: "modified", Status: domain.ChangeModified}, {Path: "both", Status: domain.ChangeModified, Staged: true},
		{Path: "deleted", Status: domain.ChangeDeleted}, {Path: "staged-delete", Status: domain.ChangeDeleted, Staged: true},
		{Path: "new name é", From: "old name", Status: domain.ChangeRenamed, Staged: true}, {Path: "added", Status: domain.ChangeAdded, Staged: true},
		{Path: "dir/un tracked", Status: domain.ChangeUntracked},
	}
	for _, w := range want {
		if got[w.Path] != w {
			t.Errorf("%s: got %+v", w.Path, got[w.Path])
		}
	}
	if len(got) != len(want) {
		t.Errorf("got %v", got)
	}
}

func TestSituations(t *testing.T) {
	t.Run("unpushed", func(t *testing.T) {
		c := newCheckout(t)
		c.commit("second", "a", "x")
		c.commit("third", "b", "x")
		wantReport(t, c.inspect(), domain.OnDeploymentBranch, 0, "third, second", true)
	})
	t.Run("behind", func(t *testing.T) {
		c := newCheckout(t)
		c.colleague(func(o checkout) { o.commit("theirs", "b", "x") })
		c.write("page", "changed")
		r := c.inspect()
		wantReport(t, r, domain.BehindOrDiverged, 1, "", true)
		if r.RemoteHead.Subject != "theirs" {
			t.Errorf("used a stale commit: %+v", r.RemoteHead)
		}
	})
	t.Run("diverged", func(t *testing.T) {
		c := newCheckout(t)
		c.colleague(func(o checkout) { o.commit("theirs", "b", "x") })
		c.commit("mine", "a", "x")
		wantReport(t, c.inspect(), domain.BehindOrDiverged, 0, "mine", true)
	})
	t.Run("other branch", func(t *testing.T) {
		c := newCheckout(t)
		c.git("checkout", "-q", "-b", "feature/x")
		c.commit("mine", "a", "x")
		r := c.inspect()
		wantReport(t, r, domain.OnOtherBranch, 0, "mine", true)
		if r.CurrentBranch != "feature/x" {
			t.Errorf("on %q", r.CurrentBranch)
		}
	})
	t.Run("detached", func(t *testing.T) {
		c := newCheckout(t)
		c.git("checkout", "-q", "--detach")
		c.write("a", "x")
		wantReport(t, c.inspect(), domain.DetachedHead, 1, "", false)
	})
	for name, args := range map[string][]string{"merge": {"merge", "feature"}, "rebase": {"rebase", "feature"}, "cherry-pick": {"cherry-pick", "feature"}} {
		t.Run(name+" in progress", func(t *testing.T) {
			c := newCheckout(t)
			c.git("checkout", "-q", "-b", "feature")
			c.commit("theirs", "page", "theirs")
			c.git("checkout", "-q", "main")
			c.commit("mine", "page", "mine")
			if out, err := tryGit(c.dir, args...); err == nil {
				t.Fatalf("expected a conflict: %s", out)
			}
			r := c.inspect()
			if r.Situation != domain.OperationInProgress || len(r.Changes) != 1 || r.Changes[0].Status != domain.ChangeConflicted || slices.Contains(r.Actions(), domain.ActionOpenPullRequest) {
				t.Errorf("got %+v", r)
			}
		})
	}
	t.Run("nothing committed yet", func(t *testing.T) {
		c := newCheckout(t)
		empty := checkout{t, filepath.Join(t.TempDir(), "new"), c.remote}
		gitIn(t, "", "init", "-q", empty.dir)
		empty.git("remote", "add", "origin", c.remote)
		empty.write("a", "x")
		if r := empty.inspect(); len(r.Changes) != 1 || len(r.UnpushedCommits) != 0 || r.RemoteHead.Subject != "first" {
			t.Errorf("got %+v", r)
		}
	})
	t.Run("in a linked worktree", func(t *testing.T) {
		c := newCheckout(t)
		linked := checkout{t, filepath.Join(t.TempDir(), "linked"), c.remote}
		c.git("worktree", "add", "-q", "-b", "feature", linked.dir)
		linked.commit("mine", "a", "x")
		wantReport(t, linked.inspect(), domain.OnOtherBranch, 0, "mine", true)
	})
}

// After a pull request is merged, by any method, its changes must not be reported again.
func TestMergedWorkIsNotReported(t *testing.T) {
	merges := map[string]func(o checkout){
		"merge": func(o checkout) { o.git("merge", "-q", "--no-ff", "-m", "merged", "origin/feature") },
		"squash": func(o checkout) {
			o.git("merge", "-q", "--squash", "origin/feature")
			o.git("commit", "-q", "-m", "squashed")
		},
		"rebase": func(o checkout) { o.git("cherry-pick", "origin/main..origin/feature") },
	}
	later := map[string]func(o checkout){
		"": func(checkout) {}, ", then another file changed": func(o checkout) { o.commit("later", "z", "x") },
		", then the same lines changed": func(o checkout) { o.commit("later", "page", "1\nLATER\n3\n4\n5\n6\n7\nLATER\n9\n") },
	}
	for name, merge := range merges {
		for suffix, change := range later {
			t.Run(name+suffix, func(t *testing.T) {
				c := newCheckout(t)
				c.git("checkout", "-q", "-b", "feature")
				c.commit("one", "page", "1\nMINE\n3\n4\n5\n6\n7\n8\n9\n")
				c.commit("two", "page", "1\nMINE\n3\n4\n5\n6\n7\nMINE\n9\n")
				c.git("push", "-q", "origin", "feature")
				c.colleague(func(o checkout) {
					o.commit("unrelated", "y", "x") // So that a rebase creates new commits.
					merge(o)
					change(o)
				})
				wantReport(t, c.inspect(), domain.OnOtherBranch, 0, "", false)
				c.commit("three", "new", "x")
				wantReport(t, c.inspect(), domain.OnOtherBranch, 0, "three", true)
			})
		}
	}
}

func TestCheckBranch(t *testing.T) {
	c := newCheckout(t)
	built := domain.CommitSHA(c.git("rev-parse", "HEAD"))
	check := func() domain.BranchCheck {
		t.Helper()
		got, err := source.Git{Stream: command.Exec{}}.CheckBranch(t.Context(), c.at(), built)
		if err != nil {
			t.Fatal(err)
		}
		return got
	}
	c.commit("local only", "a", "x")
	if got := check(); got.Moved() || len(got.NewCommits) != 0 {
		t.Errorf("a local commit moved the branch: %+v", got)
	}
	c.colleague(func(o checkout) { o.commit("one", "b", "x"); o.commit("two", "b", "y") })
	if got := check(); !got.Moved() || subjects(got.NewCommits) != "two, one" {
		t.Errorf("got %+v", got)
	}
	c.colleague(func(o checkout) { o.git("commit", "-q", "--amend", "-m", "replaced") })
	if got := check(); !got.Moved() || subjects(got.NewCommits) != "replaced, one" {
		t.Errorf("after a force-push: %+v", got)
	}
}

func TestProblemsStopInsteadOfUsingStaleData(t *testing.T) {
	c := newCheckout(t)
	git := source.Git{Stream: command.Exec{}}
	want := func(name string, at engine.SourceLocation, code domain.ErrorCode) {
		t.Helper()
		_, err := git.Inspect(t.Context(), at)
		if !domain.HasCode(err, code) {
			t.Errorf("%s: got %v", name, err)
		}
		if _, err := git.CheckBranch(t.Context(), at, domain.CommitSHA(strings.Repeat("a", 40))); !domain.HasCode(err, code) {
			t.Errorf("%s, final check: got %v", name, err)
		}
	}
	at := c.at()
	at.Branch = "missing"
	want("missing branch", at, domain.CodeBranchNotFound)
	c.git("branch", "missing") // A local branch is no substitute.
	want("local branch", at, domain.CodeBranchNotFound)
	at.Branch = "--upload-pack=touch x"
	want("option as a branch", at, domain.CodeInvalidInput)
	at = c.at()
	at.Remote = "upstream"
	want("missing remote", at, domain.CodeInvalidInput)
	want("not a repository", engine.SourceLocation{ProjectRoot: t.TempDir(), Remote: "origin", Branch: "main"}, domain.CodeInvalidInput)
	if err := os.Rename(c.remote, c.remote+".gone"); err != nil {
		t.Fatal(err)
	}
	want("unreachable", c.at(), domain.CodeRemoteUnreachable)
}

func TestConfigComesFromTheCommit(t *testing.T) {
	c := newCheckout(t)
	git := source.Git{Stream: command.Exec{}}
	without := domain.CommitSHA(c.git("rev-parse", "HEAD"))
	if _, err := git.Config(t.Context(), c.dir, without); !domain.HasCode(err, domain.CodeConfigMissing) {
		t.Errorf("got %v", err)
	}
	text, err := os.ReadFile(filepath.Join("..", "..", "testdata", "config", "valid", "vite.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	with := c.commit("config", domain.ConfigFile, string(text))
	c.write(domain.ConfigFile, "broken: [")
	if err := os.Mkdir(filepath.Join(c.dir, "web"), 0o755); err != nil {
		t.Fatal(err)
	}
	for _, dir := range []string{c.dir, filepath.Join(c.dir, "web")} {
		if cfg, err := git.Config(t.Context(), dir, with); err != nil || cfg.Project.Name != "my-frontend" {
			t.Errorf("got %+v, %v", cfg, err)
		}
	}
}

func TestCommitsBetween(t *testing.T) {
	c := newCheckout(t)
	git := source.Git{Stream: command.Exec{}}
	from := domain.CommitSHA(c.git("rev-parse", "HEAD"))
	second := c.commit("Second", "a.txt", "a")
	third := c.commit("Third", "b.txt", "b")
	commits, err := git.Commits(t.Context(), c.dir, from, third)
	if err != nil || len(commits) != 2 || commits[0].SHA != third || commits[1].SHA != second || commits[0].Subject != "Third" {
		t.Errorf("got %+v, %v", commits, err)
	}
	if _, err := git.Commits(t.Context(), c.dir, "nope", third); !domain.HasCode(err, domain.CodeInvalidInput) {
		t.Errorf("bad commit: %v", err)
	}
}
