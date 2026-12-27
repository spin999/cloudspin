package simulation_test

import (
	"context"
	"slices"
	"strings"
	"testing"
	"time"

	"getspin/internal/domain"
	"getspin/internal/engine"
	"getspin/internal/simulation"
)

const root = "/work/my-frontend"

func wantCode(t *testing.T, err error, code domain.ErrorCode) {
	t.Helper()
	if !domain.HasCode(err, code) {
		t.Fatalf("got error %v, want %s", err, code)
	}
}

func must[T any](value T, err error) func(*testing.T) T {
	return func(t *testing.T) T {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
		return value
	}
}

// approved does what an interface does: try, show the request, record the answer, retry.
func approved[T any](t *testing.T, e *simulation.Engine, run func() (T, error)) T {
	t.Helper()
	_, err := run()
	wantCode(t, err, domain.CodeApprovalRequired)
	request, ok := domain.PendingApproval(err)
	if !ok {
		t.Fatal("the error carries no request")
	}
	must(e.Approvals.Approve(t.Context(), root, request.RequestID, domain.ApprovedInTerminal))(t)
	return must(run())(t)
}

func follow(t *testing.T, e *simulation.Engine, id domain.DeploymentID, until domain.State) []domain.State {
	t.Helper()
	var states []domain.State
	for range 12 {
		status := must(e.DeploymentStatus(t.Context(), root, id))(t)
		states = append(states, status.State)
		if status.State == until {
			return states
		}
	}
	t.Fatalf("never reached %s: %v", until, states)
	return nil
}

func started(t *testing.T, options simulation.Options) (*simulation.Engine, domain.DeploymentID) {
	t.Helper()
	e := simulation.New(options)
	id := must(e.CreatePlan(t.Context(), engine.CreatePlanInput{SourceInput: engine.SourceInput{ProjectRoot: root}}))(t)
	follow(t, e, id, domain.StatePlanned)
	approved(t, e, func() (domain.DeploymentID, error) {
		return e.StartDeployment(t.Context(), root, simulation.SamplePlanID)
	})
	return e, id
}

func liveRelease(t *testing.T, e *simulation.Engine) domain.ReleaseID {
	t.Helper()
	var live []domain.ReleaseID
	for _, r := range must(e.ListReleases(t.Context(), root))(t) {
		if r.Live {
			live = append(live, r.ReleaseID)
		}
	}
	if len(live) != 1 {
		t.Fatalf("live releases: %v", live)
	}
	return live[0]
}

func TestFirstDeployment(t *testing.T) {
	e, id := started(t, simulation.Options{})
	want := []domain.State{domain.StateProvisioning, domain.StateUploading, domain.StatePublishing, domain.StateVerifying, domain.StateSucceeded}
	if got := follow(t, e, id, domain.StateSucceeded); !slices.Equal(got, want) {
		t.Errorf("got %v, want %v", got, want)
	}
	if got := liveRelease(t, e); got != simulation.SampleReleaseID {
		t.Errorf("live release is %s", got)
	}
}

func TestMovedBranchWaitsForADecision(t *testing.T) {
	source := &simulation.Source{Report: simulation.SampleReport(), Moved: true}
	e, id := started(t, simulation.Options{Source: source})
	follow(t, e, id, domain.StateAwaitingDecision)
	status := approved(t, e, func() (domain.DeploymentStatus, error) {
		return e.ResolveBranchMove(t.Context(), root, id, engine.PublishApproved)
	})
	if status.State != domain.StatePublishing || status.BranchCheck != nil {
		t.Errorf("got %+v", status)
	}

	e, id = started(t, simulation.Options{Source: source})
	follow(t, e, id, domain.StateAwaitingDecision)
	if status := must(e.ResolveBranchMove(t.Context(), root, id, engine.Rebuild))(t); status.State != domain.StateCancelled {
		t.Errorf("got %s", status.State)
	}
}

func TestFailedVerificationRestoresThePreviousRelease(t *testing.T) {
	e, id := started(t, simulation.Options{VerificationFails: true})
	follow(t, e, id, domain.StateFailed)

	e, id = started(t, simulation.Options{VerificationFails: true, Plan: new(simulation.SampleReleasePlan())})
	follow(t, e, id, domain.StateReverted)
	if got := liveRelease(t, e); got != simulation.SamplePreviousRelease {
		t.Errorf("live release is %s", got)
	}
}

func TestLocalChangesNeedSeparateApprovalsToOpenAndMerge(t *testing.T) {
	report := simulation.SampleReport()
	report.Changes = []domain.LocalChange{{Path: "src/App.tsx", Status: domain.ChangeModified}}
	e := simulation.New(simulation.Options{Source: &simulation.Source{Report: report}})
	at := engine.SourceInput{ProjectRoot: root}
	_, err := e.CreatePlan(t.Context(), engine.CreatePlanInput{SourceInput: at})
	wantCode(t, err, domain.CodeLocalChanges)

	open := engine.OpenPullRequestInput{SourceInput: at, Files: []string{"src/App.tsx"}, CommitMessage: "Update app", Title: "Update app"}
	pr := approved(t, e, func() (domain.PullRequest, error) { return e.OpenPullRequest(t.Context(), open) })
	merge := engine.MergePullRequestInput{ProjectRoot: root, Number: pr.Number, HeadSHA: domain.CommitSHA(strings.Repeat("f", 40)), Method: domain.MergeSquash}
	_, err = e.MergePullRequest(t.Context(), merge)
	wantCode(t, err, domain.CodeApprovalMismatch)
	merge.HeadSHA = pr.HeadSHA
	pr = approved(t, e, func() (domain.PullRequest, error) { return e.MergePullRequest(t.Context(), merge) })
	if pr.State != domain.PullRequestMerged {
		t.Errorf("got %s", pr.State)
	}
	must(e.CreatePlan(t.Context(), engine.CreatePlanInput{SourceInput: at}))(t)
}

func TestRollbackMarksTheReplacedRelease(t *testing.T) {
	e := simulation.New(simulation.Options{Plan: new(simulation.SampleReleasePlan())})
	id := approved(t, e, func() (domain.DeploymentID, error) { return e.Rollback(t.Context(), root, "") })
	follow(t, e, id, domain.StateSucceeded)
	if got := liveRelease(t, e); got != simulation.SampleOldestRelease {
		t.Errorf("live release is %s", got)
	}
	for _, r := range must(e.ListReleases(t.Context(), root))(t) {
		if r.RolledBack != (r.ReleaseID == simulation.SamplePreviousRelease) {
			t.Errorf("%s: rolled back = %v", r.ReleaseID, r.RolledBack)
		}
	}
}

func TestApprovalsAreUsedOnceAndExpire(t *testing.T) {
	now := simulation.SampleTime()
	e := simulation.New(simulation.Options{Now: func() time.Time { return now }})
	destroy := func() (domain.DeploymentID, error) { return e.Destroy(t.Context(), root) }
	approved(t, e, destroy)
	_, err := destroy()
	wantCode(t, err, domain.CodeApprovalUsed)

	request, _ := domain.PendingApproval(err)
	must(e.Approvals.Approve(t.Context(), root, request.RequestID, domain.ApprovedInTerminal))(t)
	now = now.Add(domain.ApprovalLifetime)
	_, err = destroy()
	wantCode(t, err, domain.CodeApprovalExpired)
}

func TestInputsAreValidated(t *testing.T) {
	e, ctx := simulation.New(simulation.Options{}), context.Background()
	calls := map[string]func() error{
		"relative root": func() error { _, err := e.CheckSource(ctx, engine.SourceInput{ProjectRoot: "relative"}); return err },
		"branch": func() error {
			_, err := e.CheckSource(ctx, engine.SourceInput{ProjectRoot: root, Branch: "-x"})
			return err
		},
		"file": func() error {
			_, err := e.OpenPullRequest(ctx, engine.OpenPullRequestInput{SourceInput: engine.SourceInput{ProjectRoot: root}, Files: []string{"../x"}, CommitMessage: "m", Title: "t"})
			return err
		},
		"log limit": func() error {
			_, err := e.DeploymentLogs(ctx, engine.LogsInput{ProjectRoot: root, DeploymentID: "dep_00000001"})
			return err
		},
		"logs root": func() error {
			_, err := e.DeploymentLogs(ctx, engine.LogsInput{ProjectRoot: "relative", DeploymentID: "dep_00000001", Limit: 1})
			return err
		},
		"plan root":   func() error { _, err := e.Plan(ctx, "relative", simulation.SamplePlanID); return err },
		"start root":  func() error { _, err := e.StartDeployment(ctx, "relative", simulation.SamplePlanID); return err },
		"status root": func() error { _, err := e.DeploymentStatus(ctx, "relative", "dep_00000001"); return err },
		"branch move root": func() error {
			_, err := e.ResolveBranchMove(ctx, "relative", "dep_00000001", engine.Rebuild)
			return err
		},
		"request root": func() error { _, err := e.Approvals.Request(ctx, "relative", "req_000001"); return err },
		"approve root": func() error {
			_, err := e.Approvals.Approve(ctx, "relative", "req_000001", domain.ApprovedInTerminal)
			return err
		},
		"passphrase": func() error {
			return e.ExportState(ctx, engine.BackupInput{ProjectRoot: root, Path: "/x", Passphrase: "short"})
		},
	}
	for name, call := range calls {
		if err := call(); !domain.HasCode(err, domain.CodeInvalidInput) {
			t.Errorf("%s: got %v", name, err)
		}
	}
}
