package source

import (
	"context"
	"errors"
	"strconv"
	"strings"

	"getspin/internal/domain"
)

// changes lists every file that differs from the last commit, including untracked ones.
func (r repository) changes(ctx context.Context) ([]domain.LocalChange, error) {
	out, err := r.run(ctx, "status", "--porcelain=v2", "-z", "--untracked-files=all", "--find-renames")
	if err != nil {
		return nil, unreadable(ctx, err)
	}
	changes, err := parseStatus(out)
	if err != nil {
		return nil, unreadable(ctx, err)
	}
	return changes, nil
}

var errStatus = errors.New("unexpected output from git status")

// parseStatus reads git status --porcelain=v2 -z. Paths are relative to the repository.
func parseStatus(out string) ([]domain.LocalChange, error) {
	changes := []domain.LocalChange{}
	records := strings.Split(out, "\x00")
	for i := 0; i < len(records); i++ {
		record := records[i]
		if record == "" || !strings.ContainsRune("12u?", rune(record[0])) {
			continue // A header, or an ignored file.
		}
		change, err := parseChange(record)
		if err != nil {
			return nil, err
		}
		if record[0] == '2' {
			// The next record is the old name. A copy leaves the original alone.
			i++
			if change.Status == domain.ChangeRenamed && i < len(records) {
				change.From = records[i]
			}
		}
		changes = append(changes, change)
	}
	return changes, nil
}

func parseChange(record string) (domain.LocalChange, error) {
	// The number of fields before the path, which may itself contain spaces.
	fields := map[byte]int{'1': 8, '2': 9, 'u': 10, '?': 1}[record[0]]
	parts := strings.SplitN(record, " ", fields+1)
	if len(parts) != fields+1 {
		return domain.LocalChange{}, errStatus
	}
	change := domain.LocalChange{Path: strings.TrimSuffix(parts[fields], "/")}
	switch record[0] {
	case '?':
		change.Status = domain.ChangeUntracked
	case 'u':
		change.Status = domain.ChangeConflicted
	default:
		states := parts[1]
		if len(states) != 2 {
			return domain.LocalChange{}, errStatus
		}
		change.Status = changeStatus(states[0], states[1])
		change.Staged = states[0] != '.'
	}
	return change, nil
}

// changeStatus combines the state in the index with the state in the working directory.
func changeStatus(index, working byte) domain.ChangeStatus {
	switch {
	case working == 'D' || index == 'D' && working == '.':
		return domain.ChangeDeleted
	case index == 'R' || working == 'R':
		return domain.ChangeRenamed
	case index == 'A' || index == 'C' || working == 'A' || working == 'C':
		return domain.ChangeAdded
	default:
		return domain.ChangeModified
	}
}

const (
	maxCommits = 1000
	// maxLandedChecks bounds the search for the newest commit that was already merged.
	maxLandedChecks = 50
)

func (r repository) commit(ctx context.Context, sha domain.CommitSHA) (domain.Commit, error) {
	commits, err := r.log(ctx, "--max-count=1", string(sha))
	if err != nil || len(commits) != 1 {
		return domain.Commit{}, errors.Join(err, ctx.Err())
	}
	return commits[0], nil
}

// log returns commits, newest first.
func (r repository) log(ctx context.Context, args ...string) ([]domain.Commit, error) {
	all := append([]string{"log", "--no-show-signature", "--no-decorate", "-z", "--format=%H %s"}, args...)
	out, err := r.run(ctx, append(all, "--")...)
	if err != nil {
		return nil, unreadable(ctx, err)
	}
	commits := []domain.Commit{}
	for record := range strings.SplitSeq(out, "\x00") {
		if sha, subject, ok := strings.Cut(record, " "); ok {
			commits = append(commits, domain.Commit{SHA: domain.CommitSHA(sha), Subject: subject})
		}
	}
	return commits, nil
}

// unpushed returns the commits of the checkout whose content is not on the deployment
// branch. A pull request that was squashed or rebased put the content there under other
// commit IDs, so comparing IDs is not enough.
func (r repository) unpushed(ctx context.Context, head domain.CommitSHA) ([]domain.Commit, error) {
	none := []domain.Commit{}
	if born, err := r.hasCommits(ctx); err != nil || !born {
		return none, err
	}
	ahead, err := r.log(ctx, "--first-parent", "--max-count="+strconv.Itoa(maxLandedChecks), string(head)+"..HEAD")
	if err != nil || len(ahead) == 0 {
		return none, err
	}
	exclude := []string{}
	for i, c := range ahead {
		landed, err := r.landed(ctx, c.SHA, head)
		if err != nil {
			return none, err
		}
		if landed {
			if i == 0 {
				return none, nil
			}
			exclude = append(exclude, "^"+string(c.SHA))
			break
		}
	}
	args := append([]string{"--no-merges", "--cherry-pick", "--right-only", "--max-count=" + strconv.Itoa(maxCommits)}, string(head)+"...HEAD")
	return r.log(ctx, append(args, exclude...)...)
}

// landed reports whether everything up to commit is already in head.
func (r repository) landed(ctx context.Context, commit, head domain.CommitSHA) (bool, error) {
	// Would merging it change anything? This also recognizes work that was undone again.
	// An error means that the histories are unrelated, or that Git is older than 2.38.
	merged, clean, err := r.ask(ctx, "merge-tree", "--write-tree", "--no-messages", string(head), string(commit))
	if ctx.Err() != nil {
		return false, ctx.Err()
	}
	if err == nil && clean {
		tree, err := r.run(ctx, "rev-parse", string(head)+"^{tree}")
		if err != nil {
			return false, unreadable(ctx, err)
		}
		if merged == tree {
			return true, nil
		}
	}
	// The branch may have changed the same lines since. Then look for one commit on it
	// that makes the same change as all of these together, as a squash merge does.
	base, related, err := r.ask(ctx, "merge-base", string(head), string(commit))
	if err != nil {
		return false, unreadable(ctx, err)
	}
	if !related {
		return false, nil
	}
	squashed, err := r.run(ctx, "commit-tree", string(commit)+"^{tree}", "-p", base, "-m", "getspin")
	if err != nil {
		return false, unreadable(ctx, err)
	}
	found, err := r.run(ctx, "cherry", string(head), squashed)
	if err != nil {
		return false, unreadable(ctx, err)
	}
	return strings.HasPrefix(found, "- "), nil
}
