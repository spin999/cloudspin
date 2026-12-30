package pullrequest

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"getspin/internal/domain"
	"getspin/internal/engine"
	"getspin/internal/git"
	"getspin/internal/secrets"
)

func itoa(n int) string { return strconv.Itoa(n) }

// proposal is what will happen if the developer agrees to subject.
type proposal struct {
	subject domain.OpenPullRequestSubject
	repo    git.Repo
	remote  string
	hub     github
	// head is the commit the work starts from, and tree what it will contain afterwards.
	head, tree string
	untracked  []string
}

// prepare works out what to do. It leaves files, branches and the index alone.
func (s *Service) prepare(ctx context.Context, in engine.OpenPullRequestInput, at engine.SourceLocation, report domain.SourceReport) (proposal, error) {
	p := proposal{remote: at.Remote}
	if err := checkPossible(at, report); err != nil {
		return p, err
	}
	files, untracked, err := chosenFiles(in.Files, report.Changes)
	if err != nil {
		return p, err
	}
	if len(files) == 0 && len(report.UnpushedCommits) == 0 {
		return p, domain.Errorf(domain.CodeInvalidInput, "Choose at least one file to include.")
	}
	p.untracked = untracked

	onGitHub, err := s.findRepository(ctx, &p, at)
	if err != nil {
		return p, err
	}
	p.subject = domain.OpenPullRequestSubject{
		Repository:       report.Repository,
		SourceBranch:     report.CurrentBranch,
		DeploymentBranch: at.Branch,
		Files:            files,
		UnpushedCommits:  report.UnpushedCommits,
		CommitMessage:    in.CommitMessage,
		Title:            in.Title,
		Body:             in.Body,
		PushOnly:         !onGitHub,
	}
	if err := p.chooseBranch(ctx, in, report.CurrentBranch); err != nil {
		return p, err
	}
	if onGitHub {
		p.subject.Repository = p.hub.String()
		// This also finds out, before anything is changed, whether the login works.
		existing, err := p.hub.findOpen(ctx, p.subject.SourceBranch, at.Branch)
		if err != nil {
			return p, err
		}
		if existing.Number > 0 {
			p.subject.UpdatesPullRequest = existing.Number
			p.subject.Title = existing.Title
			p.subject.Body = ""
		}
	}
	return p, p.describe(ctx, string(report.RemoteHead.SHA), report.Changes)
}

func checkPossible(at engine.SourceLocation, report domain.SourceReport) error {
	if !report.HasLocalChanges() {
		return domain.Errorf(domain.CodeInvalidInput, "There are no local changes that are missing from %s.", at.Branch)
	}
	if !slices.Contains(report.Actions(), domain.ActionOpenPullRequest) {
		return &domain.Error{
			Code: domain.CodeInvalidInput, Message: "A pull request cannot be opened from the current state of the repository.",
			NextStep: "Finish or abort the merge or rebase in progress, and check out a branch.",
		}
	}
	return nil
}

// findRepository fills in where p works, and reports whether that is on GitHub.
func (s *Service) findRepository(ctx context.Context, p *proposal, at engine.SourceLocation) (onGitHub bool, err error) {
	p.repo = git.Repo{Stream: s.stream, Dir: at.ProjectRoot}
	top, err := p.repo.Run(ctx, "rev-parse", "--show-toplevel")
	if err != nil {
		return false, gitFailed(ctx, err)
	}
	p.repo.Dir = top

	hub, sameRepository, found, err := s.identify(ctx, p.repo, at.Remote)
	if err != nil {
		return false, err
	}
	if !sameRepository {
		return false, &domain.Error{
			Code: domain.CodeInvalidInput, Message: "The remote " + at.Remote + " pushes to another repository than it fetches from.",
			NextStep: "Open the pull request yourself, or use a remote with one address.",
		}
	}
	p.hub = hub
	return found, nil
}

// chooseBranch picks a new branch when the developer is on the deployment branch itself.
func (p *proposal) chooseBranch(ctx context.Context, in engine.OpenPullRequestInput, current string) error {
	if current == p.subject.DeploymentBranch {
		name, err := p.freeBranch(ctx, in)
		if err != nil {
			return err
		}
		p.subject.SourceBranch, p.subject.CreatesBranch = name, true
		return nil
	}
	if in.SourceBranch != "" && in.SourceBranch != current {
		return domain.Errorf(domain.CodeInvalidInput, "You are on branch %s, so the pull request must come from it.", current)
	}
	return nil
}

// chosenFiles returns the paths to commit. A renamed file brings its old path with it,
// because otherwise both would exist.
func chosenFiles(chosen []string, changes []domain.LocalChange) (files, untracked []string, err error) {
	all, fresh := map[string]bool{}, map[string]bool{}
	for _, name := range chosen {
		known := false
		for _, c := range changes {
			if c.Path != name {
				continue
			}
			known, all[name] = true, true
			if c.From != "" {
				all[c.From] = true
			}
			if c.Status == domain.ChangeUntracked {
				fresh[name] = true
			}
		}
		if !known {
			return nil, nil, domain.Errorf(domain.CodeInvalidInput, "%s has no local changes.", name)
		}
	}
	return slices.Sorted(maps.Keys(all)), slices.Sorted(maps.Keys(fresh)), nil
}

// freeBranch returns a branch name that exists neither here nor on the remote.
func (p proposal) freeBranch(ctx context.Context, in engine.OpenPullRequestInput) (string, error) {
	wanted := in.SourceBranch
	if wanted == "" {
		wanted = domain.SuggestBranch(in.Title)
	}
	const attempts = 50
	for i := 1; i <= attempts; i++ {
		name := wanted
		if i > 1 {
			name += "-" + itoa(i)
		}
		taken, err := p.branchExists(ctx, name)
		if err != nil {
			return "", err
		}
		if !taken {
			return name, nil
		}
	}
	return "", domain.Errorf(domain.CodeInvalidInput, "Branch %s already exists. Choose another name.", wanted)
}

func (p proposal) branchExists(ctx context.Context, name string) (bool, error) {
	_, local, err := p.repo.Ask(ctx, "show-ref", "--verify", "--quiet", "refs/heads/"+name)
	if err != nil {
		return false, gitFailed(ctx, err)
	}
	if local {
		return true, nil
	}
	remote, err := p.repo.Run(ctx, "ls-remote", "--heads", p.remote, "refs/heads/"+name)
	if ctx.Err() != nil && err != nil {
		return false, ctx.Err()
	}
	if err != nil {
		return false, &domain.Error{Code: domain.CodeRemoteUnreachable, Message: "The branches of " + p.remote + " could not be read.", NextStep: "Check your connection.", Err: err}
	}
	return remote != "", nil
}

// describe computes the exact content of the commit, and what the developer should know
// about it. The approval covers the content through DiffHash.
func (p *proposal) describe(ctx context.Context, remoteHead string, changes []domain.LocalChange) error {
	if err := p.readHead(ctx); err != nil {
		return err
	}
	base, related, err := p.repo.Ask(ctx, "merge-base", remoteHead, p.head)
	if err != nil {
		return gitFailed(ctx, err)
	}
	if !related {
		return domain.Errorf(domain.CodeInvalidInput, "Your branch shares no history with %s, so a pull request is not possible.", p.subject.DeploymentBranch)
	}
	if err := p.readTree(ctx); err != nil {
		return err
	}
	p.subject.DiffHash = domain.HashValue(struct {
		Head string `json:"head"`
		Tree string `json:"tree"`
	}{p.head, p.tree})

	summary, err := p.repo.Run(ctx, "diff-tree", "-M", "--shortstat", base, p.tree)
	if err != nil {
		return gitFailed(ctx, err)
	}
	p.subject.DiffSummary = strings.TrimSpace(summary)
	p.subject.Warnings, err = p.findWarnings(ctx, remoteHead, changes)
	return err
}

func (p *proposal) readHead(ctx context.Context) error {
	head, err := p.repo.Run(ctx, "rev-parse", "--verify", "--quiet", "HEAD^{commit}")
	if err == nil {
		p.head = head
		return nil
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	return &domain.Error{
		Code: domain.CodeInvalidInput, Message: "Your local branch has no commits yet.",
		NextStep: "Check out " + p.subject.DeploymentBranch + " from " + p.remote + " first.", Err: err,
	}
}

// readTree works out what the repository will contain with the chosen files committed.
func (p *proposal) readTree(ctx context.Context) error {
	before, err := p.repo.Run(ctx, "rev-parse", p.head+"^{tree}")
	if err != nil {
		return gitFailed(ctx, err)
	}
	p.tree = before
	if len(p.subject.Files) == 0 {
		return nil
	}
	if p.tree, err = p.plannedTree(ctx); err != nil {
		return err
	}
	if p.tree == before {
		return domain.Errorf(domain.CodeInvalidInput, "The chosen files contain no changes.")
	}
	return nil
}

// findWarnings looks for secrets, credential files and very large files in everything
// that would be pushed.
func (p *proposal) findWarnings(ctx context.Context, remoteHead string, changes []domain.LocalChange) ([]string, error) {
	var found findings
	if err := found.scan(ctx, p.repo, "diff-tree", "-r", p.head, p.tree); err != nil {
		return nil, err
	}
	// Every commit is published, so a secret that a later commit removed still counts.
	commits := remoteHead + ".." + p.head
	if err := found.scan(ctx, p.repo, "log", "--format=", commits); err != nil {
		return nil, err
	}
	committed, err := p.repo.Run(ctx, "log", "--format=", "--name-only", "-z", "--diff-filter=AMR", commits)
	if err != nil {
		return nil, gitFailed(ctx, err)
	}
	for name := range strings.SplitSeq(strings.ReplaceAll(committed, "\n", "\x00"), "\x00") {
		found.checkName(name)
	}
	for _, c := range changes {
		if c.Status != domain.ChangeDeleted && slices.Contains(p.subject.Files, c.Path) {
			found.checkName(c.Path)
			found.checkSize(p.repo.Dir, c.Path)
		}
	}
	return found.list, nil
}

// plannedTree returns what the repository will contain after committing the files. It
// uses an index of its own, so what the developer has staged stays as it is.
func (p proposal) plannedTree(ctx context.Context) (string, error) {
	dir, err := os.MkdirTemp("", "getspin-")
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(dir)
	private := p.repo.With("GIT_INDEX_FILE=" + filepath.Join(dir, "index"))
	if _, err := private.Run(ctx, "read-tree", p.head); err != nil {
		return "", gitFailed(ctx, err)
	}
	if _, err := private.Feed(ctx, zeroSeparated("", p.subject.Files), "update-index", "--add", "--remove", "--replace", "-z", "--stdin"); err != nil {
		return "", gitFailed(ctx, err)
	}
	tree, err := private.Run(ctx, "write-tree")
	if err != nil {
		return "", gitFailed(ctx, err)
	}
	return tree, nil
}

func zeroSeparated(prefix string, names []string) io.Reader {
	var all strings.Builder
	for _, name := range names {
		all.WriteString(prefix + name + "\x00")
	}
	return strings.NewReader(all.String())
}

func gitFailed(ctx context.Context, cause error) error {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	return &domain.Error{
		Code: domain.CodeInvalidInput, Message: "Git could not prepare the pull request. Nothing was changed.",
		NextStep: "Check that git status works in this directory.", Err: cause,
	}
}

// findings collects each warning once.
type findings struct{ list []string }

func (f *findings) add(format string, args ...any) {
	if warning := fmt.Sprintf(format, args...); !slices.Contains(f.list, warning) {
		f.list = append(f.list, warning)
	}
}

// scan looks for secrets in the lines that a diff adds.
func (f *findings) scan(ctx context.Context, repo git.Repo, args ...string) error {
	args = append([]string{args[0], "--patch", "--unified=0", "--no-ext-diff", "--no-textconv", "--no-color", "--src-prefix=a/", "--dst-prefix=b/"}, args[1:]...)
	reader, writer := io.Pipe()
	done := make(chan error, 1)
	go func() {
		err := repo.Read(ctx, nil, writer, args...)
		writer.Close()
		done <- err
	}()
	readErr := f.readDiff(reader)
	reader.Close()
	if err := errors.Join(<-done, readErr); err != nil {
		return gitFailed(ctx, err)
	}
	return nil
}

func (f *findings) readDiff(diff io.Reader) error {
	file, scanner := "", secrets.NewScanner(nil)
	report := func() {
		for _, kind := range scanner.Found() {
			f.add("%s seems to contain %s", file, kind)
		}
	}
	lines := bufio.NewReaderSize(diff, 64<<10)
	added, lineStart := false, true
	for {
		// A long line arrives in parts, and only its first part has the + or -.
		part, more, err := lines.ReadLine()
		if errors.Is(err, io.EOF) {
			report()
			return nil
		}
		if err != nil {
			return err
		}
		if lineStart {
			if header, ok := bytes.CutPrefix(part, []byte("+++ b/")); ok {
				report()
				file, scanner = strings.TrimRight(string(header), "\t"), secrets.NewScanner(nil)
			}
			added = bytes.HasPrefix(part, []byte("+"))
		}
		if added {
			_, _ = scanner.Write(part)
			if !more {
				_, _ = scanner.Write([]byte("\n"))
			}
		}
		lineStart = !more
	}
}

var (
	credentialFile = regexp.MustCompile(`(?i)^(?:\.env(?:\..+)?|\.netrc|\.pypirc|\.git-credentials|credentials|id_(?:rsa|dsa|ecdsa|ed25519)|.+\.(?:pem|key|p12|pfx|jks|keystore|tfstate|tfvars))$`)
	exampleFile    = regexp.MustCompile(`(?i)\.(?:example|sample|template|dist)$`)
)

func (f *findings) checkName(name string) {
	base := path.Base(name)
	if credentialFile.MatchString(base) && !exampleFile.MatchString(base) {
		f.add("%s looks like a file for credentials", name)
	}
}

func (f *findings) checkSize(dir, name string) {
	const large = 5 << 20
	if info, err := os.Lstat(filepath.Join(dir, filepath.FromSlash(name))); err == nil && info.Mode().IsRegular() && info.Size() > large {
		f.add("%s is unusually large: %d MB", name, info.Size()>>20)
	}
}
