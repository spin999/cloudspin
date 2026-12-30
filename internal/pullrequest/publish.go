package pullrequest

import (
	"bytes"
	"cmp"
	"context"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"getspin/internal/domain"
	"getspin/internal/git"
	"getspin/internal/secrets"
)

// publish creates the branch, commits and pushes. It returns the commit that was pushed.
func (p proposal) publish(ctx context.Context) (domain.CommitSHA, error) {
	branch := p.subject.SourceBranch
	moved := failed(domain.CodeApprovalMismatch, "The checked-out branch changed in the meantime. Nothing was committed or pushed.", "Run getspin deploy again.", "", nil)
	if now, err := p.repo.Run(ctx, "rev-parse", "HEAD"); err != nil || now != p.head {
		return "", cmp.Or(ctx.Err(), moved)
	}
	if p.subject.CreatesBranch {
		out, err := p.repo.Report(ctx, nil, "switch", "--quiet", "--no-track", "--create", branch)
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		// A post-checkout hook can fail after the switch, which then still happened.
		if err != nil && p.currentBranch(ctx) != branch {
			return "", failed(domain.CodeInvalidInput, "Branch "+branch+" could not be created. Nothing was changed.", "Choose another branch name, or see what Git reported.", out, err)
		}
	}
	if p.currentBranch(ctx) != branch {
		return "", cmp.Or(ctx.Err(), moved)
	}
	commit := p.head
	if len(p.subject.Files) > 0 {
		var err error
		if commit, err = p.commit(ctx); err != nil {
			return "", err
		}
	}
	return domain.CommitSHA(commit), p.push(ctx, commit)
}

func (p proposal) currentBranch(ctx context.Context) string {
	name, _, _ := p.repo.Ask(ctx, "symbolic-ref", "--quiet", "--short", "HEAD")
	return name
}

// commit commits only the chosen files. Anything else that is staged stays staged.
func (p proposal) commit(ctx context.Context) (string, error) {
	dir, err := os.MkdirTemp("", "getspin-")
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(dir)
	message := filepath.Join(dir, "message")
	if err := os.WriteFile(message, []byte(p.subject.CommitMessage+"\n"), 0o600); err != nil {
		return "", err
	}
	if err := p.addUntracked(ctx); err != nil {
		return "", err
	}
	out, err := p.repo.Report(ctx, zeroSeparated(exactPath, p.subject.Files), "commit", "--quiet", "--only", "--file="+message, "--pathspec-from-file=-", "--pathspec-file-nul")
	if err != nil {
		// Even after an error, a commit may exist: Ctrl+C can arrive just after it.
		if now, _ := p.repo.Run(context.WithoutCancel(ctx), "rev-parse", "HEAD"); now == p.head {
			p.forget(ctx)
		}
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		return "", failed(domain.CodeGitHookFailed, "Git did not make the commit. A hook, commit signing or a missing Git identity can be the reason.",
			p.stillThere()+"Fix what is reported above, then run getspin deploy again.", out, err)
	}
	return p.approvedCommit(ctx)
}

// exactPath makes Git take a path as it is, even when it contains pattern characters.
const exactPath = ":(top,literal)"

func (p proposal) stillThere() string {
	return "Your changes are still there, on branch " + p.subject.SourceBranch + ". "
}

// addUntracked tells Git about the new files. It commits a path directly only if it knows it.
func (p proposal) addUntracked(ctx context.Context) error {
	if len(p.untracked) == 0 {
		return nil
	}
	out, err := p.repo.Report(ctx, zeroSeparated(exactPath, p.untracked), "add", "--intent-to-add", "--pathspec-from-file=-", "--pathspec-file-nul")
	if err == nil {
		return nil
	}
	p.forget(ctx)
	if ctx.Err() != nil {
		return ctx.Err()
	}
	return failed(domain.CodeInvalidInput, "The new files could not be added.", p.stillThere()+"See what Git reported.", out, err)
}

// approvedCommit returns the commit just made, if it is exactly what was approved.
func (p proposal) approvedCommit(ctx context.Context) (string, error) {
	made, err := p.repo.Run(ctx, "show", "--no-patch", "--format=%H %T %P", "HEAD")
	if err != nil {
		return "", gitFailed(ctx, err)
	}
	commit, treeAndParent, _ := strings.Cut(made, " ")
	if treeAndParent != p.tree+" "+p.head {
		return "", failed(domain.CodeApprovalMismatch, "The commit is not what you approved, because a hook or another program changed the files. It was not pushed.",
			"Look at the commit on branch "+p.subject.SourceBranch+", then run getspin deploy again.", "", nil)
	}
	return commit, nil
}

// forget removes the new files from the index again, as they were before.
func (p proposal) forget(ctx context.Context) {
	if len(p.untracked) > 0 {
		_, _ = p.repo.Feed(context.WithoutCancel(ctx), zeroSeparated("", p.untracked), "update-index", "--force-remove", "-z", "--stdin")
	}
}

func (p proposal) push(ctx context.Context, commit string) error {
	branch := p.subject.SourceBranch
	// The exact commit, so that nothing that was added since is pushed with it.
	out, err := p.repo.Report(ctx, nil, "push", "--porcelain", "--no-follow-tags", "--recurse-submodules=check", p.remote, commit+":refs/heads/"+branch)
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if err != nil {
		return p.pushError(out, err)
	}
	if p.subject.CreatesBranch {
		// A convenience for later git pull and git push. The pull request does not need it.
		_, _ = p.repo.Run(ctx, "branch", "--quiet", "--set-upstream-to="+p.remote+"/"+branch, branch)
	}
	return nil
}

func (p proposal) pushError(out string, err error) error {
	branch := p.subject.SourceBranch
	local := "Your work is committed only on this machine, on branch " + branch + ". "
	refused := strings.HasPrefix(out, "!\t") || strings.Contains(out, "\n!\t")
	switch {
	case refused:
		return failed(domain.CodePushRejected, "The push of branch "+branch+" was rejected.",
			local+"If the branch has newer commits on "+p.remote+", pull them first. Then run getspin deploy again.", out, err)
	case git.ExitCode(err) == 1:
		return failed(domain.CodeGitHookFailed, "A hook or a submodule check stopped the push.", local+"Fix what is reported above, then run getspin deploy again.", out, err)
	default:
		return failed(domain.CodePushRejected, "Branch "+branch+" could not be pushed.",
			local+"Check your connection, and that you may push to "+p.subject.Repository+". Then run getspin deploy again.", out, err)
	}
}

func failed(code domain.ErrorCode, message, next, output string, cause error) error {
	e := &domain.Error{Code: code, Message: message, NextStep: next, Err: cause}
	if output = redact(output); output != "" {
		e.Details = domain.ProgramOutput{Output: output}
	}
	return e
}

var addressLogin = regexp.MustCompile(`://[^/@\s]+@`)

// redact prepares what Git and hooks printed for display.
func redact(output string) string {
	const maxLines = 60
	lines := strings.Split(strings.TrimSpace(output), "\n")
	if extra := len(lines) - maxLines; extra > 0 {
		lines = append([]string{"..."}, lines[extra:]...)
	}
	for i, line := range lines {
		// A program that redraws a line leaves all versions of it. Show the last one.
		line = strings.TrimRight(line, "\r")
		line = line[strings.LastIndexByte(line, '\r')+1:]
		scanner := secrets.NewScanner(nil)
		_, _ = scanner.Write([]byte(line))
		if len(scanner.Found()) > 0 {
			line = "(a line that seems to contain a secret was removed)"
		}
		lines[i] = addressLogin.ReplaceAllString(line, "://")
	}
	return string(bytes.ToValidUTF8([]byte(strings.TrimSpace(strings.Join(lines, "\n"))), []byte("?")))
}
