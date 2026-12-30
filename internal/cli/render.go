package cli

import (
	"cmp"
	"fmt"
	"strings"
	"time"

	"getspin/internal/doctor"
	"getspin/internal/domain"
	"getspin/internal/engine"
	"getspin/internal/present"
	"getspin/internal/terminal"
)

func commitLines(commits []domain.Commit) []string {
	return present.Each(commits, func(c domain.Commit) string { return "    " + terminal.Clean(present.Commit(c)) })
}

func describeLocalChange(c domain.LocalChange) string {
	text := fmt.Sprintf("%-11s%s", c.Status, c.Path)
	if c.From != "" {
		text += " (was " + c.From + ")"
	}
	return text
}

func renderLocalChanges(report domain.SourceReport) string {
	var p present.Page
	p.Line("You have local changes that are not on %s:", report.DeploymentBranch)
	p.List("Uncommitted", present.Each(report.Changes, describeLocalChange))
	p.List("Unpushed", present.Each(report.UnpushedCommits, present.Commit))
	switch report.Situation {
	case domain.BehindOrDiverged:
		p.Line("  Your local %s is behind or has diverged, so a pull request may have conflicts.", report.DeploymentBranch)
	case domain.OnOtherBranch:
		p.Line("  You are on %s.", cmp.Or(report.CurrentBranch, "another branch"))
	case domain.DetachedHead:
		p.Line("  You are not on a branch, so a pull request cannot be opened from here.")
	case domain.OperationInProgress:
		p.Line("  A merge or rebase is in progress, so a pull request cannot be opened yet.")
	}
	return p.String()
}

func renderSpec(spec domain.ProjectSpec) string {
	var p present.Page
	p.Line("Project %s", spec.Name)
	for _, row := range [][2]string{
		{"Directory", spec.Root},
		{"Framework", strings.TrimSpace(string(spec.Framework) + " " + spec.FrameworkVersion)},
		{"Type", string(spec.ApplicationType)},
		{"Runtime", spec.Runtime},
		{"Install", spec.Build.Install},
		{"Build", spec.Build.Command},
		{"Output", spec.Build.Output},
	} {
		p.Row(row[0], "%s", cmp.Or(row[1], "not detected"))
	}
	p.Row("Variables", "%s", cmp.Or(strings.Join(spec.ReferencedEnv, ", "), "none"))
	for _, a := range spec.Assumptions {
		p.Line("  Assumed: %s", a.Reason)
	}
	for _, u := range spec.Unresolved {
		p.Line("  Needs an answer: %s", u.Question)
	}
	return p.String()
}

func renderChecks(checks []doctor.Check) string {
	symbols := map[doctor.Status]string{doctor.OK: "ok", doctor.Warning: "warning", doctor.Failed: "FAILED"}
	var p present.Page
	for _, c := range checks {
		p.Line("%-9s%s: %s", symbols[c.Status], c.Name, c.Message)
		if c.Fix != "" {
			p.Line("%-9s%s", "", c.Fix)
		}
	}
	return p.String()
}

func renderStatus(s statusData) string {
	var p present.Page
	if s.Live == nil {
		p.Line("%-13s%s", "Live", "nothing yet")
	} else {
		p.Line("%-13s%s, commit %s from %s, published %s", "Live", s.Live.ReleaseID, s.Live.CommitSHA.Short(), s.Live.Branch, present.Time(s.Live.PublishedAt))
	}
	p.Line("%-13s%s is at %s", "Branch", s.Branch, present.Commit(s.Head))
	switch {
	case s.Live == nil || s.UpToDate:
	case s.RolledBack:
		p.Line("%-13s%s", "", "The live release is older because of a rollback.")
	default:
		p.Line("%-13s%s", "", "The branch has changes that are not live.")
	}
	return p.String()
}

func renderReleases(releases []domain.Release) string {
	if len(releases) == 0 {
		return "No releases yet."
	}
	var p present.Page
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
		p.Line("%s %s  %s  %s  %s%s", marker, r.ReleaseID, r.CommitSHA.Short(), present.Time(r.PublishedAt), r.Branch, notes)
	}
	return p.String()
}

func renderLogs(id domain.DeploymentID, logs engine.Logs) string {
	if len(logs.Lines) == 0 {
		return "No log lines."
	}
	var p present.Page
	for _, l := range logs.Lines {
		p.Line("%s %s | %s", l.At.UTC().Format(time.RFC3339), strings.ToLower(string(l.Stage)), l.Text)
	}
	if logs.NextCursor != "" {
		p.Line("More: getspin logs %s --cursor %s", id, logs.NextCursor)
	}
	return p.String()
}
