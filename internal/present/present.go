// Package present describes plans and approvals in words. The terminal and the MCP client
// show the same text, so the developer always sees everything they agree to.
package present

import (
	"cmp"
	"context"
	"fmt"
	"strings"
	"time"

	"getspin/internal/domain"
	"getspin/internal/terminal"
)

// Page builds text for the developer. Its methods clean everything they add, so that
// untrusted text cannot reach the terminal by a forgotten call.
type Page struct{ lines []string }

func (p *Page) String() string { return strings.Join(p.lines, "\n") }

// Line adds exactly one line, whatever the values contain.
func (p *Page) Line(format string, args ...any) {
	p.lines = append(p.lines, terminal.Clean(fmt.Sprintf(format, args...)))
}

func (p *Page) Row(label, format string, args ...any) {
	p.Line("  %-13s%s", label, fmt.Sprintf(format, args...))
}

// List adds a titled list, or nothing when there are no items.
func (p *Page) List(title string, items []string) {
	if len(items) == 0 {
		return
	}
	p.Line("  %s", title)
	for _, item := range items {
		p.Line("    %s", item)
	}
}

// Block adds titled text that keeps its line breaks, or nothing when it is empty.
func (p *Page) Block(title, text string) {
	if text != "" {
		p.Line("  %s", title)
		p.lines = append(p.lines, terminal.CleanBlock(text))
	}
}

func Each[T any](values []T, format func(T) string) []string {
	items := make([]string, len(values))
	for i, v := range values {
		items[i] = format(v)
	}
	return items
}

func Commit(c domain.Commit) string { return c.SHA.Short() + " " + c.Subject }

func describeChange(r domain.ResourceChange) string {
	return fmt.Sprintf("%-8s%s", r.Action, r.Address)
}

func Time(t time.Time) string { return t.UTC().Format("2006-01-02 15:04 UTC") }

func Plan(plan domain.DeploymentPlan) string {
	var p Page
	source, artifact := plan.Source, plan.Artifact
	network := "allowed only while installing"
	if artifact.Network == domain.NetworkFull {
		network = "allowed during the whole build"
	}
	cost := "no estimate: " + plan.Cost.UnavailableReason
	if plan.Cost.Available {
		cost = fmt.Sprintf("about %.2f %s per month, assuming %s", plan.Cost.MonthlyAmount, plan.Cost.Currency, strings.Join(plan.Cost.Assumptions, "; "))
	}

	p.Line("Deployment plan %s", plan.PlanID)
	p.Row("Project", "%s (%s)", plan.Project, plan.Environment)
	p.Row("Account", "%s in %s", plan.Target.AccountID, plan.Target.Region)
	p.Row("Source", "%s, branch %s", source.Repository, source.Branch)
	p.Row("Commit", "%s %s", source.Commit.SHA, source.Commit.Subject)
	p.Row("Live now", "%s", cmp.Or(source.LiveCommitSHA.Short(), "nothing yet"))
	p.Row("Build", "%d files, %s, network %s", artifact.FileCount, terminal.FormatBytes(artifact.TotalSize), network)
	p.Row("Cost", "%s", cost)
	p.List("Commits since the live release", Each(source.CommitsSinceLive, Commit))
	p.List("Local changes NOT included", source.ExcludedChanges)
	if len(plan.Resources) == 0 {
		p.Line("  Infrastructure changes: none")
	}
	p.List("Infrastructure changes", Each(plan.Resources, describeChange))
	p.List("WARNING: these resources will be deleted or replaced", Each(plan.DestructiveChanges(), describeChange))
	p.List("Required permissions", plan.RequiredPermissions)
	p.List("WARNING: permissions that appear to be missing", plan.MissingPermissions)
	warnings := plan.Warnings
	if source.RedeploysRolledBackCommit {
		warnings = append([]string{"This commit was rolled back earlier."}, warnings...)
	}
	p.List("WARNING", warnings)
	return p.String()
}

// Subject shows everything the developer is agreeing to. Plans are shown
// separately, with Plan.
func Subject(subject domain.Subject) string {
	var p Page
	switch s := subject.(type) {
	case domain.OpenPullRequestSubject:
		p.pullRequest(s)
	case domain.MergePullRequestSubject:
		p.Line("Merge pull request #%d in %s", s.Number, s.Repository)
		p.Row("Into", "%s", s.DeploymentBranch)
		p.Row("Commit", "%s", s.HeadSHA)
		p.Row("Method", "%s", s.Method)
	case domain.DeploySubject:
		p.Line("Deploy plan %s", s.PlanID)
	case domain.BranchMovedSubject:
		p.Line("Publish the build you already approved, although the branch has moved")
		p.Row("Publishing", "%s", s.BuiltCommit)
		p.Row("Branch is at", "%s", s.NewHead)
	case domain.RollbackSubject:
		p.Line("Roll back %s in account %s, %s", s.Project, s.Target.AccountID, s.Target.Region)
		p.Row("From", "%s", s.FromReleaseID)
		p.Row("To", "%s", s.ToReleaseID)
	case domain.DestroySubject:
		p.Line("PERMANENTLY DELETE %s in account %s, %s", s.Project, s.Target.AccountID, s.Target.Region)
		p.List("Resources", s.Resources)
		p.List("Releases", Each(s.ReleaseIDs, func(id domain.ReleaseID) string { return string(id) }))
	default:
		// Never ask for approval of something that cannot be shown.
		panic(fmt.Sprintf("present: no way to show %T", subject))
	}
	return p.String()
}

func (p *Page) pullRequest(s domain.OpenPullRequestSubject) {
	var then string
	switch {
	case s.UpdatesPullRequest > 0:
		p.Line("Add to pull request #%d in %s", s.UpdatesPullRequest, s.Repository)
		then = fmt.Sprintf("so add to pull request #%d", s.UpdatesPullRequest)
	case s.PushOnly:
		p.Line("Push a branch to %s", s.Repository)
		then = "stop there"
	default:
		p.Line("Open a pull request in %s", s.Repository)
		then = "open the pull request"
	}
	from := s.SourceBranch
	if s.CreatesBranch {
		from += " (new; you will be switched to it)"
	}
	p.Row("Into", "%s", s.DeploymentBranch)
	p.Row("From", "%s", from)
	p.Row("Title", "%s", s.Title)
	p.Block("Description", s.Body)
	if len(s.Files) > 0 {
		p.Block("Commit message", s.CommitMessage)
	}
	p.List("Files to commit", s.Files)
	p.List("Existing commits to push", Each(s.UnpushedCommits, Commit))
	if s.DiffSummary != "" {
		p.Row("In total", "%s", s.DiffSummary)
	}
	p.List("WARNING: check this before it leaves your machine", s.Warnings)

	if len(s.Files) > 0 {
		p.Line("  This will commit the files, push the branch and %s.", then)
	} else {
		p.Line("  This will push the branch and %s.", then)
	}
	if s.UpdatesPullRequest > 0 {
		p.Line("  The title and description of the pull request stay as they are.")
	}
	if s.PushOnly {
		p.Line("  getSpin opens pull requests only on GitHub, so you then open it yourself.")
	}
}

// Plans finds a plan by its ID.
type Plans interface {
	Plan(ctx context.Context, projectRoot string, id domain.PlanID) (domain.DeploymentPlan, error)
}

// Request describes everything that approving a request allows.
func Request(ctx context.Context, plans Plans, projectRoot string, request domain.ApprovalRequest) (string, error) {
	if err := request.Validate().Err(domain.CodeApprovalMismatch, "The approval request"); err != nil {
		return "", err
	}
	deploy, ok := request.Subject.(domain.DeploySubject)
	if !ok {
		return Subject(request.Subject), nil
	}
	plan, err := plans.Plan(ctx, projectRoot, deploy.PlanID)
	if err != nil {
		return "", err
	}
	if plan.Hash() != deploy.PlanHash {
		return "", &domain.Error{
			Code: domain.CodeApprovalMismatch, Message: "The plan no longer matches the approval request.", NextStep: "Create a new plan.",
		}
	}
	return Plan(plan), nil
}
