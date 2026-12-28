package cli

import (
	"cmp"
	"fmt"
	"strings"
	"time"

	"getspin/internal/doctor"
	"getspin/internal/domain"
	"getspin/internal/engine"
	"getspin/internal/terminal"
)

// page builds text for the developer. Its methods clean everything they add, so that
// untrusted text cannot reach the terminal by a forgotten call.
type page struct{ lines []string }

func (p *page) String() string { return strings.Join(p.lines, "\n") }

// line adds exactly one line, whatever the values contain.
func (p *page) line(format string, args ...any) {
	p.lines = append(p.lines, terminal.Clean(fmt.Sprintf(format, args...)))
}

func (p *page) row(label, format string, args ...any) {
	p.line("  %-13s%s", label, fmt.Sprintf(format, args...))
}

// list adds a titled list, or nothing when there are no items.
func (p *page) list(title string, items []string) {
	if len(items) == 0 {
		return
	}
	p.line("  %s", title)
	for _, item := range items {
		p.line("    %s", item)
	}
}

// block adds titled text that keeps its line breaks, or nothing when it is empty.
func (p *page) block(title, text string) {
	if text != "" {
		p.line("  %s", title)
		p.lines = append(p.lines, terminal.CleanBlock(text))
	}
}

func each[T any](values []T, format func(T) string) []string {
	items := make([]string, len(values))
	for i, v := range values {
		items[i] = format(v)
	}
	return items
}

func describeCommit(c domain.Commit) string { return c.SHA.Short() + " " + c.Subject }

func commitLines(commits []domain.Commit) []string {
	return each(commits, func(c domain.Commit) string { return "    " + terminal.Clean(describeCommit(c)) })
}

func describeChange(r domain.ResourceChange) string {
	return fmt.Sprintf("%-8s%s", r.Action, r.Address)
}

func formatTime(t time.Time) string { return t.UTC().Format("2006-01-02 15:04 UTC") }

func renderPlan(plan domain.DeploymentPlan) string {
	var p page
	source, artifact := plan.Source, plan.Artifact
	network := "allowed only while installing"
	if artifact.Network == domain.NetworkFull {
		network = "allowed during the whole build"
	}
	cost := "no estimate: " + plan.Cost.UnavailableReason
	if plan.Cost.Available {
		cost = fmt.Sprintf("about %.2f %s per month, assuming %s", plan.Cost.MonthlyAmount, plan.Cost.Currency, strings.Join(plan.Cost.Assumptions, "; "))
	}

	p.line("Deployment plan %s", plan.PlanID)
	p.row("Project", "%s (%s)", plan.Project, plan.Environment)
	p.row("Account", "%s in %s", plan.Target.AccountID, plan.Target.Region)
	p.row("Source", "%s, branch %s", source.Repository, source.Branch)
	p.row("Commit", "%s %s", source.Commit.SHA, source.Commit.Subject)
	p.row("Live now", "%s", cmp.Or(source.LiveCommitSHA.Short(), "nothing yet"))
	p.row("Build", "%d files, %s, network %s", artifact.FileCount, terminal.FormatBytes(artifact.TotalSize), network)
	p.row("Cost", "%s", cost)
	p.list("Commits since the live release", each(source.CommitsSinceLive, describeCommit))
	p.list("Local changes NOT included", source.ExcludedChanges)
	if len(plan.Resources) == 0 {
		p.line("  Infrastructure changes: none")
	}
	p.list("Infrastructure changes", each(plan.Resources, describeChange))
	p.list("WARNING: these resources will be deleted or replaced", each(plan.DestructiveChanges(), describeChange))
	p.list("Required permissions", plan.RequiredPermissions)
	p.list("WARNING: permissions that appear to be missing", plan.MissingPermissions)
	warnings := plan.Warnings
	if source.RedeploysRolledBackCommit {
		warnings = append([]string{"This commit was rolled back earlier."}, warnings...)
	}
	p.list("WARNING", warnings)
	return p.String()
}

// renderSubject shows everything the developer is agreeing to. Plans are shown
// separately, with renderPlan.
func renderSubject(subject domain.Subject) string {
	var p page
	switch s := subject.(type) {
	case domain.OpenPullRequestSubject:
		from := s.SourceBranch
		if s.CreatesBranch {
			from += " (new; you will be switched to it)"
		}
		will := "open the pull request"
		switch {
		case s.UpdatesPullRequest > 0:
			will = fmt.Sprintf("so add to pull request #%d", s.UpdatesPullRequest)
			p.line("Add to pull request #%d in %s", s.UpdatesPullRequest, s.Repository)
		case s.PushOnly:
			will = "stop there"
			p.line("Push a branch to %s", s.Repository)
		default:
			p.line("Open a pull request in %s", s.Repository)
		}
		p.row("Into", "%s", s.DeploymentBranch)
		p.row("From", "%s", from)
		p.row("Title", "%s", s.Title)
		p.block("Description", s.Body)
		if len(s.Files) > 0 {
			p.block("Commit message", s.CommitMessage)
		}
		p.list("Files to commit", s.Files)
		p.list("Existing commits to push", each(s.UnpushedCommits, describeCommit))
		if s.DiffSummary != "" {
			p.row("In total", "%s", s.DiffSummary)
		}
		p.list("WARNING: check this before it leaves your machine", s.Warnings)
		if len(s.Files) > 0 {
			p.line("  This will commit the files, push the branch and %s.", will)
		} else {
			p.line("  This will push the branch and %s.", will)
		}
		if s.UpdatesPullRequest > 0 {
			p.line("  The title and description of the pull request stay as they are.")
		}
		if s.PushOnly {
			p.line("  getSpin opens pull requests only on GitHub, so you then open it yourself.")
		}
	case domain.MergePullRequestSubject:
		p.line("Merge pull request #%d in %s", s.Number, s.Repository)
		p.row("Into", "%s", s.DeploymentBranch)
		p.row("Commit", "%s", s.HeadSHA)
		p.row("Method", "%s", s.Method)
	case domain.DeploySubject:
		p.line("Deploy plan %s", s.PlanID)
	case domain.BranchMovedSubject:
		p.line("Publish the build you already approved, although the branch has moved")
		p.row("Publishing", "%s", s.BuiltCommit)
		p.row("Branch is at", "%s", s.NewHead)
	case domain.RollbackSubject:
		p.line("Roll back %s in account %s, %s", s.Project, s.Target.AccountID, s.Target.Region)
		p.row("From", "%s", s.FromReleaseID)
		p.row("To", "%s", s.ToReleaseID)
	case domain.DestroySubject:
		p.line("PERMANENTLY DELETE %s in account %s, %s", s.Project, s.Target.AccountID, s.Target.Region)
		p.list("Resources", s.Resources)
		p.list("Releases", each(s.ReleaseIDs, func(id domain.ReleaseID) string { return string(id) }))
	default:
		// Never ask for approval of something that cannot be shown.
		panic(fmt.Sprintf("cli: no way to show %T", subject))
	}
	return p.String()
}

func describeLocalChange(c domain.LocalChange) string {
	text := fmt.Sprintf("%-11s%s", c.Status, c.Path)
	if c.From != "" {
		text += " (was " + c.From + ")"
	}
	return text
}

func renderLocalChanges(report domain.SourceReport) string {
	var p page
	p.line("You have local changes that are not on %s:", report.DeploymentBranch)
	p.list("Uncommitted", each(report.Changes, describeLocalChange))
	p.list("Unpushed", each(report.UnpushedCommits, describeCommit))
	switch report.Situation {
	case domain.BehindOrDiverged:
		p.line("  Your local %s is behind or has diverged, so a pull request may have conflicts.", report.DeploymentBranch)
	case domain.OnOtherBranch:
		p.line("  You are on %s.", cmp.Or(report.CurrentBranch, "another branch"))
	case domain.DetachedHead:
		p.line("  You are not on a branch, so a pull request cannot be opened from here.")
	case domain.OperationInProgress:
		p.line("  A merge or rebase is in progress, so a pull request cannot be opened yet.")
	}
	return p.String()
}

func renderSpec(spec domain.ProjectSpec) string {
	var p page
	p.line("Project %s", spec.Name)
	for _, row := range [][2]string{
		{"Directory", spec.Root},
		{"Framework", strings.TrimSpace(string(spec.Framework) + " " + spec.FrameworkVersion)},
		{"Type", string(spec.ApplicationType)},
		{"Runtime", spec.Runtime},
		{"Install", spec.Build.Install},
		{"Build", spec.Build.Command},
		{"Output", spec.Build.Output},
	} {
		p.row(row[0], "%s", cmp.Or(row[1], "not detected"))
	}
	p.row("Variables", "%s", cmp.Or(strings.Join(spec.ReferencedEnv, ", "), "none"))
	for _, a := range spec.Assumptions {
		p.line("  Assumed: %s", a.Reason)
	}
	for _, u := range spec.Unresolved {
		p.line("  Needs an answer: %s", u.Question)
	}
	return p.String()
}

func renderChecks(checks []doctor.Check) string {
	symbols := map[doctor.Status]string{doctor.OK: "ok", doctor.Warning: "warning", doctor.Failed: "FAILED"}
	var p page
	for _, c := range checks {
		p.line("%-9s%s: %s", symbols[c.Status], c.Name, c.Message)
		if c.Fix != "" {
			p.line("%-9s%s", "", c.Fix)
		}
	}
	return p.String()
}

func renderStatus(s statusData) string {
	var p page
	if s.Live == nil {
		p.line("%-13s%s", "Live", "nothing yet")
	} else {
		p.line("%-13s%s, commit %s from %s, published %s", "Live", s.Live.ReleaseID, s.Live.CommitSHA.Short(), s.Live.Branch, formatTime(s.Live.PublishedAt))
	}
	p.line("%-13s%s is at %s", "Branch", s.Branch, describeCommit(s.Head))
	switch {
	case s.Live == nil || s.UpToDate:
	case s.RolledBack:
		p.line("%-13s%s", "", "The live release is older because of a rollback.")
	default:
		p.line("%-13s%s", "", "The branch has changes that are not live.")
	}
	return p.String()
}

func renderReleases(releases []domain.Release) string {
	if len(releases) == 0 {
		return "No releases yet."
	}
	var p page
	for _, r := range releases {
		marker, notes := " ", ""
		if r.Live {
			marker = "*"
		}
		if r.RolledBack {
			notes += "  rolled back"
		}
		if !r.Retained {
			notes += "  files removed"
		}
		p.line("%s %s  %s  %s  %s%s", marker, r.ReleaseID, r.CommitSHA.Short(), formatTime(r.PublishedAt), r.Branch, notes)
	}
	return p.String()
}

func renderLogs(id domain.DeploymentID, logs engine.Logs) string {
	if len(logs.Lines) == 0 {
		return "No log lines."
	}
	var p page
	for _, l := range logs.Lines {
		p.line("%s %s | %s", l.At.UTC().Format(time.RFC3339), strings.ToLower(string(l.Stage)), l.Text)
	}
	if logs.NextCursor != "" {
		p.line("More: getspin logs %s --cursor %s", id, logs.NextCursor)
	}
	return p.String()
}
