package present_test

import (
	"context"
	"strings"
	"testing"

	"getspin/internal/domain"
	"getspin/internal/present"
	"getspin/internal/simulation"
)

type plans struct{ plan domain.DeploymentPlan }

func (p plans) Plan(context.Context, string, domain.PlanID) (domain.DeploymentPlan, error) {
	return p.plan, nil
}

func TestSummaryLeadsWithWhatIsRisky(t *testing.T) {
	plan := simulation.SamplePlan()
	plan.Resources = []domain.ResourceChange{{Address: "aws_s3_bucket.site", Action: "delete"}}
	plan.Warnings = []string{"careful"}
	target := domain.PlanTarget{AccountID: "123456789012", Region: "eu-west-1"}
	long := strings.Repeat("very-long/", 40)
	for _, c := range []struct {
		subject domain.Subject
		want    []string
	}{
		{domain.NewDeploySubject(plan), []string{"123456789012", "WARNING: DELETES OR REPLACES 1 resource", "1 WARNING"}},
		{domain.DestroySubject{Project: "shop", Target: target, Resources: []string{"a", "b"}, ReleaseIDs: []domain.ReleaseID{"rel_1"}}, []string{"PERMANENTLY DELETE shop", "123456789012", "2 resources and 1 release."}},
		{domain.OpenPullRequestSubject{Repository: "github.com/a/b", SourceBranch: "x", DeploymentBranch: "main", Files: []string{"k"}, Warnings: []string{"k seems to contain a GitHub token"}}, []string{"into main", "1 WARNING: k seems to contain a GitHub token"}},
		{domain.OpenPullRequestSubject{Repository: long, SourceBranch: "x\n\x1b[2Jfake", DeploymentBranch: "main"}, []string{"into main"}},
		{domain.MergePullRequestSubject{Number: 7, DeploymentBranch: "main", Method: "squash", HeadSHA: "abc"}, []string{"#7 into main (squash)", "abc"}},
		{domain.RollbackSubject{Project: "shop", Target: target, FromReleaseID: "rel_2", ToReleaseID: "rel_1"}, []string{"123456789012", "From rel_2 to rel_1"}},
		{domain.BranchMovedSubject{BuiltCommit: "aaaaaaaaaa", NewHead: "bbbbbbbbbb"}, []string{"aaaaaaa", "bbbbbbb"}},
	} {
		got, err := present.Summary(t.Context(), plans{plan}, "/x", domain.ApprovalRequest{Subject: c.subject})
		if err != nil {
			t.Fatal(err)
		}
		lines := strings.Split(got, "\n")
		if len(lines) != 2 || len(lines[0]) > 170 || len(lines[1]) > 170 || strings.Contains(got, "\x1b") {
			t.Errorf("%T: not two short, clean lines: %q", c.subject, got)
		}
		for _, want := range c.want {
			if !strings.Contains(got, want) {
				t.Errorf("%T: %q is missing in %q", c.subject, want, got)
			}
		}
	}
}
