// Package source finds out which commit to deploy, and what the developer has not yet
// put on the deployment branch. The remote decides what is deployed: a local branch, or a
// remembered state of the remote one, is never used instead.
package source

import (
	"cmp"
	"context"
	"errors"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"getspin/internal/command"
	"getspin/internal/config"
	"getspin/internal/domain"
	"getspin/internal/engine"
	"getspin/internal/git"
	"getspin/internal/workspace"
)

const fetchTimeout = 2 * time.Minute

// Git implements engine.SourceChecks with the developer's own Git and login.
type Git struct{ Stream command.Streamer }

var _ engine.SourceChecks = Git{}

// Locate returns the remote and branch that getspin.yaml in the checkout names, unless in
// names another branch.
func Locate(in engine.SourceInput) (engine.SourceLocation, error) {
	if err := in.Validate(); err != nil {
		return engine.SourceLocation{}, err
	}
	cfg, err := config.Load(workspace.ConfigPath(in.ProjectRoot))
	if err != nil {
		return engine.SourceLocation{}, err
	}
	return engine.SourceLocation{ProjectRoot: in.ProjectRoot, Remote: cfg.Source.Remote, Branch: cmp.Or(in.Branch, cfg.Source.Branch)}, nil
}

// Inspect fetches the deployment branch and compares the checkout with it.
func (g Git) Inspect(ctx context.Context, at engine.SourceLocation) (domain.SourceReport, error) {
	repo, head, err := g.fetch(ctx, at)
	if err != nil {
		return domain.SourceReport{}, err
	}
	report := domain.SourceReport{Remote: at.Remote, DeploymentBranch: at.Branch}
	if report.Repository, err = repo.displayName(ctx, at.Remote); err != nil {
		return report, err
	}
	if report.RemoteHead, err = repo.commit(ctx, head); err != nil {
		return report, err
	}
	if report.CurrentBranch, err = repo.currentBranch(ctx); err != nil {
		return report, err
	}
	if report.Situation, err = repo.situation(ctx, report.CurrentBranch, at.Branch, head); err != nil {
		return report, err
	}
	if report.Changes, err = repo.changes(ctx); err != nil {
		return report, err
	}
	if report.UnpushedCommits, err = repo.unpushed(ctx, head); err != nil {
		return report, err
	}
	return report, report.Validate().Err(domain.CodeInvalidInput, "The state of the repository")
}

// CheckBranch fetches the deployment branch and compares it with the commit that was built.
func (g Git) CheckBranch(ctx context.Context, at engine.SourceLocation, built domain.CommitSHA) (domain.BranchCheck, error) {
	if !built.Valid() {
		return domain.BranchCheck{}, domain.Errorf(domain.CodeInvalidInput, "The built commit is not a full commit SHA.")
	}
	repo, head, err := g.fetch(ctx, at)
	if err != nil {
		return domain.BranchCheck{}, err
	}
	check := domain.BranchCheck{BuiltCommit: built, Head: head}
	if check.Moved() {
		// After a force-push, these are the commits that the build did not include.
		check.NewCommits, err = repo.log(ctx, string(built)+".."+string(head))
	}
	return check, err
}

// Config reads the configuration in a commit, which is the one that applies when that
// commit is deployed. The commit must have been fetched.
func (g Git) Config(ctx context.Context, projectRoot string, commit domain.CommitSHA) (domain.Config, error) {
	if !commit.Valid() {
		return domain.Config{}, domain.Errorf(domain.CodeInvalidInput, "The commit is not a full commit SHA.")
	}
	repo := open(g.Stream, projectRoot)
	missing := &domain.Error{
		Code: domain.CodeConfigMissing, Message: "Commit " + commit.Short() + " has no " + domain.ConfigFile + ".",
		NextStep: "Run getspin init, then put " + domain.ConfigFile + " on the deployment branch.",
	}
	listed, err := repo.run(ctx, "ls-tree", "--full-tree", "--name-only", string(commit), "--", domain.ConfigFile)
	if err != nil {
		return domain.Config{}, unreadable(ctx, err)
	}
	if listed == "" {
		return domain.Config{}, missing
	}
	text, err := repo.run(ctx, "cat-file", "blob", string(commit)+":"+domain.ConfigFile)
	if err != nil {
		return domain.Config{}, unreadable(ctx, err)
	}
	return config.Parse([]byte(text))
}

// fetch updates the remote-tracking branch, as git fetch does, and returns its commit.
func (g Git) fetch(ctx context.Context, at engine.SourceLocation) (repository, domain.CommitSHA, error) {
	repo := open(g.Stream, at.ProjectRoot)
	var is domain.Issues
	is.Check(filepath.IsAbs(at.ProjectRoot), "projectRoot", "must be an absolute path")
	is.Check(domain.ValidRemoteName(at.Remote), "remote", "must be a Git remote name")
	is.Check(domain.ValidBranchName(at.Branch), "branch", "must be a valid Git branch name")
	if err := is.Err(domain.CodeInvalidInput, "The source"); err != nil {
		return repo, "", err
	}
	if _, err := repo.run(ctx, "rev-parse", "--git-dir"); err != nil {
		return repo, "", unreadable(ctx, err)
	}
	if _, found, err := repo.ask(ctx, "config", "--get", "remote."+at.Remote+".url"); err != nil {
		return repo, "", unreadable(ctx, err)
	} else if !found {
		return repo, "", &domain.Error{
			Code: domain.CodeInvalidInput, Message: "This repository has no remote named " + at.Remote + ".",
			NextStep: "Add it with git remote add, or change source.remote in " + domain.ConfigFile + ".",
		}
	}

	limited, cancel := context.WithTimeout(ctx, fetchTimeout)
	defer cancel()
	remoteRef, trackingRef := "refs/heads/"+at.Branch, "refs/remotes/"+at.Remote+"/"+at.Branch
	_, err := repo.run(limited, "fetch", "--quiet", "--no-tags", "--no-recurse-submodules", "--no-write-fetch-head", at.Remote, "+"+remoteRef+":"+trackingRef)
	if err != nil {
		return repo, "", fetchError(ctx, limited, repo, at, err)
	}
	head, err := repo.run(ctx, "rev-parse", "--verify", trackingRef+"^{commit}")
	if err != nil {
		return repo, "", unreadable(ctx, err)
	}
	return repo, domain.CommitSHA(head), nil
}

func fetchError(ctx, limited context.Context, repo repository, at engine.SourceLocation, cause error) error {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	// ls-remote has an exit code of its own for a missing branch.
	const noMatch = 2
	if _, err := repo.run(limited, "ls-remote", "--exit-code", "--heads", at.Remote, "refs/heads/"+at.Branch); git.ExitCode(err) == noMatch {
		return &domain.Error{
			Code: domain.CodeBranchNotFound, Message: "There is no branch " + at.Branch + " on " + at.Remote + ".",
			NextStep: "Push it, or choose another branch with --branch or source.branch in " + domain.ConfigFile + ".", Err: cause,
		}
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	return &domain.Error{
		Code: domain.CodeRemoteUnreachable, Message: "The branch " + at.Branch + " could not be fetched from " + at.Remote + ".",
		NextStep: "Check your connection, and that git fetch works for you.", Err: cause,
	}
}

func unreadable(ctx context.Context, cause error) error {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if errors.Is(cause, command.ErrNotInstalled) {
		return &domain.Error{Code: domain.CodePrerequisiteMissing, Message: "Git is not installed.", NextStep: "Run getspin doctor.", Err: cause}
	}
	return &domain.Error{Code: domain.CodeInvalidInput, Message: "The Git repository could not be read.", NextStep: "Check that git status works in this directory.", Err: cause}
}

// scpAddress matches the short form of an SSH address, such as git@github.com:owner/repo.
var scpAddress = regexp.MustCompile(`^(?:[^/@:]+@)?([^/:@]+):([^/].*)$`)

// displayName describes the remote without any login in its address.
func (r repository) displayName(ctx context.Context, remote string) (string, error) {
	address, err := r.run(ctx, "remote", "get-url", remote)
	if err != nil {
		return "", unreadable(ctx, err)
	}
	return DescribeAddress(address), nil
}

// DescribeAddress turns the address of a remote into a name such as github.com/owner/repo,
// without any login.
func DescribeAddress(address string) string {
	name := ""
	if parsed, err := url.Parse(address); err == nil && parsed.Scheme != "" && strings.Contains(address, "://") {
		name = parsed.Hostname() + "/" + strings.Trim(parsed.Path, "/")
	} else if match := scpAddress.FindStringSubmatch(address); match != nil {
		name = match[1] + "/" + match[2]
	} else {
		name = filepath.Base(address)
	}
	name = strings.Trim(strings.TrimSuffix(strings.TrimRight(name, "/"), ".git"), "/")
	if name == "" || strings.Contains(name, "@") {
		return "remote repository"
	}
	return name
}

// currentBranch returns "" when no branch is checked out.
func (r repository) currentBranch(ctx context.Context) (string, error) {
	ref, onBranch, err := r.ask(ctx, "symbolic-ref", "--quiet", "HEAD")
	if err != nil {
		return "", unreadable(ctx, err)
	}
	if !onBranch {
		return "", nil
	}
	return strings.TrimPrefix(ref, "refs/heads/"), nil
}

// inProgress lists what Git keeps while an operation waits for the developer.
var inProgress = []string{"MERGE_HEAD", "CHERRY_PICK_HEAD", "REVERT_HEAD", "BISECT_LOG", "rebase-merge", "rebase-apply"}

func (r repository) situation(ctx context.Context, current, deployment string, head domain.CommitSHA) (domain.Situation, error) {
	args := []string{"rev-parse"}
	for _, name := range inProgress {
		args = append(args, "--git-path", name)
	}
	paths, err := r.run(ctx, args...)
	if err != nil {
		return "", unreadable(ctx, err)
	}
	for _, path := range strings.Split(paths, "\n") {
		if !filepath.IsAbs(path) {
			path = filepath.Join(r.Dir, path)
		}
		if _, err := os.Lstat(path); err == nil {
			return domain.OperationInProgress, nil
		}
	}
	switch current {
	case "":
		return domain.DetachedHead, nil
	case deployment:
	default:
		return domain.OnOtherBranch, nil
	}
	if born, err := r.hasCommits(ctx); err != nil || !born {
		return domain.BehindOrDiverged, err
	}
	_, upToDate, err := r.ask(ctx, "merge-base", "--is-ancestor", string(head), "HEAD")
	if err != nil {
		return "", unreadable(ctx, err)
	}
	if upToDate {
		return domain.OnDeploymentBranch, nil
	}
	return domain.BehindOrDiverged, nil
}

// hasCommits is false in a new repository in which nothing was committed or checked out.
func (r repository) hasCommits(ctx context.Context) (bool, error) {
	_, found, err := r.ask(ctx, "rev-parse", "--quiet", "--verify", "HEAD^{commit}")
	if err != nil {
		err = unreadable(ctx, err)
	}
	return found, err
}

func (g Git) Commits(ctx context.Context, projectRoot string, from, to domain.CommitSHA) ([]domain.Commit, error) {
	if !from.Valid() || !to.Valid() {
		return nil, domain.Errorf(domain.CodeInvalidInput, "The commits are not full commit SHAs.")
	}
	return open(g.Stream, projectRoot).log(ctx, "--max-count="+strconv.Itoa(maxCommits), string(from)+".."+string(to))
}
