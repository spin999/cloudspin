package present

import (
	"context"
	"fmt"
	"strings"

	"getspin/internal/domain"
	"getspin/internal/terminal"
)

// summaryLine is short enough for two lines to fit where a client shows only three.
const summaryLine = 160

// Summary says in two lines what approving a request does, with everything risky, for
// clients that cut a long text. It never replaces the text of Request.
func Summary(ctx context.Context, plans Plans, projectRoot string, request domain.ApprovalRequest) (string, error) {
	first, second := "", ""
	switch s := request.Subject.(type) {
	case domain.OpenPullRequestSubject:
		first = fmt.Sprintf("Open a pull request into %s from %s, in %s", s.DeploymentBranch, s.SourceBranch, s.Repository)
		if s.UpdatesPullRequest > 0 {
			first = fmt.Sprintf("Add to pull request #%d into %s from %s, in %s", s.UpdatesPullRequest, s.DeploymentBranch, s.SourceBranch, s.Repository)
		} else if s.PushOnly {
			first = fmt.Sprintf("Push branch %s to %s", s.SourceBranch, s.Repository)
		}
		second = fmt.Sprintf("Commits %s and pushes %s made earlier.", count(len(s.Files), "file"), count(len(s.UnpushedCommits), "commit"))
		if len(s.Warnings) > 0 {
			second = count(len(s.Warnings), "WARNING") + ": " + strings.Join(s.Warnings, "; ")
		}
	case domain.MergePullRequestSubject:
		first = fmt.Sprintf("Merge pull request #%d into %s (%s), in %s", s.Number, s.DeploymentBranch, s.Method, s.Repository)
		second = "Commit " + string(s.HeadSHA)
	case domain.DeploySubject:
		plan, err := plans.Plan(ctx, projectRoot, s.PlanID)
		if err != nil {
			return "", err
		}
		first = fmt.Sprintf("Deploy %s to AWS account %s, %s: commit %s of %s", plan.Project, plan.Target.AccountID, plan.Target.Region, plan.Source.Commit.SHA.Short(), plan.Source.Branch)
		cost := "no cost estimate"
		if plan.Cost.Available {
			cost = fmt.Sprintf("about %.2f %s per month", plan.Cost.MonthlyAmount, plan.Cost.Currency)
		}
		second = fmt.Sprintf("%s, %s", count(len(plan.Resources), "infrastructure change"), cost)
		if n := len(plan.DestructiveChanges()); n > 0 {
			second = fmt.Sprintf("WARNING: DELETES OR REPLACES %s. %s", count(n, "resource"), second)
		}
		if n := len(plan.Warnings) + len(plan.MissingPermissions); n > 0 {
			second += ", " + count(n, "WARNING")
		}
		if plan.Source.RedeploysRolledBackCommit {
			second += ", WARNING: this commit was rolled back earlier"
		}
		if n := len(plan.Source.ExcludedChanges); n > 0 {
			second += ", " + count(n, "local change") + " not included"
		}
	case domain.BranchMovedSubject:
		first = "Publish the build you already approved, although the branch has moved"
		second = fmt.Sprintf("Publishes %s. The branch is at %s.", s.BuiltCommit.Short(), s.NewHead.Short())
	case domain.RollbackSubject:
		first = fmt.Sprintf("Roll back %s in AWS account %s, %s", s.Project, s.Target.AccountID, s.Target.Region)
		second = fmt.Sprintf("From %s to %s", s.FromReleaseID, s.ToReleaseID)
	case domain.DestroySubject:
		first = fmt.Sprintf("PERMANENTLY DELETE %s in AWS account %s, %s", s.Project, s.Target.AccountID, s.Target.Region)
		second = fmt.Sprintf("Deletes %s and %s. This cannot be undone.", count(len(s.Resources), "resource"), count(len(s.ReleaseIDs), "release"))
	default:
		panic(fmt.Sprintf("present: no way to summarize %T", s))
	}
	return shorten(first) + "\n" + shorten(second), nil
}

func count(n int, what string) string {
	if n != 1 {
		what += map[bool]string{true: "S", false: "s"}[what == "WARNING"]
	}
	return fmt.Sprintf("%d %s", n, what)
}

func shorten(line string) string {
	text := []rune(terminal.Clean(line))
	if len(text) > summaryLine {
		return string(text[:summaryLine]) + "..."
	}
	return string(text)
}
