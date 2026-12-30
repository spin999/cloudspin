package simulation

import (
	"cmp"
	"context"
	"fmt"
	"slices"
	"sync"
	"time"

	"getspin/internal/approval"
	"getspin/internal/domain"
	"getspin/internal/engine"
)

// Options configures a simulation. The zero value simulates a first deployment that
// succeeds.
type Options struct {
	Source            *Source
	Plan              *domain.DeploymentPlan
	VerificationFails bool
	Now               func() time.Time
	// NewID returns the part after the prefix of plan, deployment and release IDs. When
	// nil, they are the same in every simulation.
	NewID func() string
}

// Engine implements engine.Engine in memory. Each status call moves a running
// deployment forward by one stage.
type Engine struct {
	Approvals *approval.Memory

	source            *Source
	verificationFails bool
	now               func() time.Time
	newID             func() string

	mu          sync.Mutex
	plan        domain.DeploymentPlan
	deployments []*domain.DeploymentStatus
	releases    []domain.Release
	pullRequest *domain.PullRequest
}

var _ engine.Engine = (*Engine)(nil)

// New returns an engine with its own, empty state.
func New(options Options) *Engine {
	e := &Engine{
		source: cmp.Or(options.Source, &Source{Report: SampleReport()}), verificationFails: options.VerificationFails,
		now: options.Now, newID: options.NewID, plan: SamplePlan(),
	}
	if e.now == nil {
		e.now = time.Now
	}
	if options.Plan != nil {
		e.plan = *options.Plan
	}
	if e.newID != nil {
		e.plan.PlanID = domain.PlanID("plan_" + e.newID())
	}
	next := 0
	e.Approvals = approval.New(e.now, func() string { next++; return fmt.Sprintf("%08d", next) })
	if live := e.plan.BasedOnReleaseID; live != "" {
		e.releases = []domain.Release{
			e.release(live, e.plan.Source.LiveCommitSHA, true),
			e.release(SampleOldestRelease, sampleCommit("d", "").SHA, false),
		}
	}
	return e
}

func (e *Engine) release(id domain.ReleaseID, sha domain.CommitSHA, live bool) domain.Release {
	return domain.Release{
		ReleaseID: id, DeploymentID: sampleDeploymentID, Branch: e.plan.Source.Branch, CommitSHA: sha,
		PublishedAt: e.now(), Live: live, Retained: true,
	}
}

func (e *Engine) AnalyzeProject(_ context.Context, projectRoot string) (domain.ProjectSpec, error) {
	return domain.ProjectSpec{
		Name: "my-frontend", Root: ".", Framework: domain.FrameworkVite, FrameworkVersion: "7.0.0", Language: "typescript",
		PackageManager: domain.PNPM, LockFile: "pnpm-lock.yaml", Runtime: "node@22",
		ApplicationType: domain.ApplicationStatic, Routing: domain.RoutingSPA,
		Build:         domain.BuildCommands{Install: "pnpm install --frozen-lockfile", Command: "pnpm build", Output: "dist"},
		ReferencedEnv: []string{"VITE_API_URL"},
	}, engine.ValidateRoot(projectRoot)
}

func (e *Engine) ListCloudProviders(context.Context) ([]engine.CloudProvider, error) {
	return []engine.CloudProvider{
		{Provider: "aws", Available: true, Services: []string{domain.ServiceS3CloudFront}},
		{Provider: "gcp"},
		{Provider: "azure"},
	}, nil
}

func (e *Engine) CheckCloudAuth(_ context.Context, projectRoot string) (engine.CloudAuth, error) {
	target := e.plan.Target
	return engine.CloudAuth{
		Provider: target.Provider, AccountID: target.AccountID, Region: target.Region,
		Identity:  fmt.Sprintf("arn:aws:sts::%s:assumed-role/Developer/sample", target.AccountID),
		ExpiresAt: e.now().Add(time.Hour),
	}, engine.ValidateRoot(projectRoot)
}

func (e *Engine) CheckSource(_ context.Context, in engine.SourceInput) (engine.SourceStatus, error) {
	if err := in.Validate(); err != nil {
		return engine.SourceStatus{}, err
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	status := engine.SourceStatus{Report: e.source.Report}
	if live := e.live(); live != nil {
		status.LiveCommitSHA = live.CommitSHA
	}
	return status, nil
}

func (e *Engine) OpenPullRequest(_ context.Context, in engine.OpenPullRequestInput) (domain.PullRequest, error) {
	if err := in.Validate(); err != nil {
		return domain.PullRequest{}, err
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	report := e.source.Report
	subject := domain.OpenPullRequestSubject{
		Repository: report.Repository, SourceBranch: cmp.Or(in.SourceBranch, "getspin/sample-change"), CreatesBranch: true,
		DeploymentBranch: cmp.Or(in.Branch, report.DeploymentBranch), Files: in.Files, DiffHash: domain.HashValue(report.Changes),
		UnpushedCommits: report.UnpushedCommits, CommitMessage: in.CommitMessage, Title: in.Title, Body: in.Body,
	}
	if err := e.Approvals.Use(subject); err != nil {
		return domain.PullRequest{}, err
	}
	e.pullRequest = &domain.PullRequest{
		Number: pullRequestID, URL: fmt.Sprintf("https://%s/pull/%d", report.Repository, pullRequestID),
		SourceBranch: subject.SourceBranch, DeploymentBranch: subject.DeploymentBranch, HeadSHA: NewerCommit().SHA,
		State: domain.PullRequestOpen, Mergeability: domain.MergeReady,
		MergeMethods: []domain.MergeMethod{domain.MergeCommit, domain.MergeSquash},
	}
	return *e.pullRequest, nil
}

func (e *Engine) PullRequestStatus(_ context.Context, projectRoot string, number int) (domain.PullRequest, error) {
	if err := engine.ValidateRoot(projectRoot); err != nil {
		return domain.PullRequest{}, err
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	pr, err := e.findPullRequest(number)
	if err != nil {
		return domain.PullRequest{}, err
	}
	return *pr, nil
}

func (e *Engine) findPullRequest(number int) (*domain.PullRequest, error) {
	if e.pullRequest == nil || e.pullRequest.Number != number {
		return nil, domain.Errorf(domain.CodeNotFound, "No pull request #%d.", number)
	}
	return e.pullRequest, nil
}

func (e *Engine) MergePullRequest(_ context.Context, in engine.MergePullRequestInput) (domain.PullRequest, error) {
	if err := in.Validate(); err != nil {
		return domain.PullRequest{}, err
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	pr, err := e.findPullRequest(in.Number)
	if err != nil {
		return domain.PullRequest{}, err
	}
	if pr.State != domain.PullRequestOpen || pr.Mergeability != domain.MergeReady || !slices.Contains(pr.MergeMethods, in.Method) {
		return domain.PullRequest{}, domain.Errorf(domain.CodePullRequestBlocked, "Pull request #%d cannot be merged this way.", pr.Number)
	}
	if pr.HeadSHA != in.HeadSHA {
		return domain.PullRequest{}, domain.Errorf(domain.CodeApprovalMismatch, "The pull request changed. Review it again.")
	}
	if err := e.Approvals.Use(domain.MergePullRequestSubject{
		Repository: e.source.Report.Repository, Number: pr.Number, DeploymentBranch: pr.DeploymentBranch, HeadSHA: in.HeadSHA, Method: in.Method,
	}); err != nil {
		return domain.PullRequest{}, err
	}
	pr.State = domain.PullRequestMerged
	e.source.Report.Changes, e.source.Report.UnpushedCommits = nil, nil
	return *pr, nil
}

func (e *Engine) CreatePlan(_ context.Context, in engine.CreatePlanInput) (domain.DeploymentID, error) {
	if err := in.Validate(); err != nil {
		return "", err
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if !in.IgnoreLocalChanges && e.source.Report.HasLocalChanges() {
		return "", &domain.Error{
			Code: domain.CodeLocalChanges, Message: "There are local changes that are not on the deployment branch.",
			NextStep: "Open a pull request with the changes, or deploy without them.",
		}
	}
	return e.begin(domain.OperationDeploy, "").DeploymentID, nil
}

func (e *Engine) Plan(_ context.Context, projectRoot string, id domain.PlanID) (domain.DeploymentPlan, error) {
	if err := engine.ValidateRoot(projectRoot); err != nil {
		return domain.DeploymentPlan{}, err
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	known := slices.ContainsFunc(e.deployments, func(d *domain.DeploymentStatus) bool { return d.PlanID == id })
	if id == "" || !known {
		return domain.DeploymentPlan{}, domain.Errorf(domain.CodeNotFound, "No plan %s.", id)
	}
	return e.plan, nil
}

func (e *Engine) StartDeployment(_ context.Context, projectRoot string, id domain.PlanID) (domain.DeploymentID, error) {
	if err := engine.ValidateRoot(projectRoot); err != nil {
		return "", err
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	for _, d := range e.deployments {
		if d.PlanID != id || d.State != domain.StatePlanned {
			continue
		}
		if err := e.Approvals.Use(domain.NewDeploySubject(e.plan)); err != nil {
			return "", err
		}
		return d.DeploymentID, e.move(d, domain.StateApproved)
	}
	return "", domain.Errorf(domain.CodeNotFound, "No deployment is waiting for plan %s.", id)
}

func (e *Engine) ResolveBranchMove(_ context.Context, projectRoot string, id domain.DeploymentID, decision engine.BranchDecision) (domain.DeploymentStatus, error) {
	if err := engine.ValidateRoot(projectRoot); err != nil {
		return domain.DeploymentStatus{}, err
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	d, err := e.find(id)
	if err != nil {
		return domain.DeploymentStatus{}, err
	}
	if d.State != domain.StateAwaitingDecision {
		return domain.DeploymentStatus{}, domain.Errorf(domain.CodeInvalidInput, "This deployment is not waiting for a decision.")
	}
	next := domain.StateCancelled
	switch decision {
	case engine.Rebuild, engine.CancelDeployment:
	case engine.PublishApproved:
		next = domain.StatePublishing
		if err := e.Approvals.Use(domain.BranchMovedSubject{
			DeploymentID: id, PlanHash: e.plan.Hash(), BuiltCommit: d.BranchCheck.BuiltCommit, NewHead: d.BranchCheck.Head,
		}); err != nil {
			return domain.DeploymentStatus{}, err
		}
	default:
		return domain.DeploymentStatus{}, domain.Errorf(domain.CodeInvalidInput, "The decision is not known.")
	}
	d.BranchCheck = nil
	if err := e.move(d, next); err != nil {
		return domain.DeploymentStatus{}, err
	}
	return *d, nil
}

func (e *Engine) DeploymentStatus(ctx context.Context, projectRoot string, id domain.DeploymentID) (domain.DeploymentStatus, error) {
	if err := engine.ValidateRoot(projectRoot); err != nil {
		return domain.DeploymentStatus{}, err
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	d, err := e.find(id)
	if err != nil {
		return domain.DeploymentStatus{}, err
	}
	if err := e.advance(ctx, d); err != nil {
		return domain.DeploymentStatus{}, err
	}
	return *d, nil
}

func (e *Engine) DeploymentLogs(_ context.Context, in engine.LogsInput) (engine.Logs, error) {
	if err := in.Validate(); err != nil {
		return engine.Logs{}, err
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	d, err := e.find(in.DeploymentID)
	if err != nil {
		return engine.Logs{}, err
	}
	return engine.Logs{Lines: []engine.LogLine{{At: d.UpdatedAt, Stage: d.State, Text: "Sample log line"}}}, nil
}

func (e *Engine) ListReleases(_ context.Context, projectRoot string) ([]domain.Release, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	return slices.Clone(e.releases), engine.ValidateRoot(projectRoot)
}

func (e *Engine) Rollback(_ context.Context, projectRoot string, releaseID domain.ReleaseID) (domain.DeploymentID, error) {
	if err := engine.ValidateRoot(projectRoot); err != nil {
		return "", err
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	live := e.live()
	target := slices.IndexFunc(e.releases, func(r domain.Release) bool {
		if releaseID != "" {
			return r.ReleaseID == releaseID
		}
		return !r.Live && !r.RolledBack
	})
	if live == nil || target < 0 || e.releases[target].Live || !e.releases[target].Retained {
		return "", domain.Errorf(domain.CodeNotFound, "There is no earlier release to restore.")
	}
	to := e.releases[target].ReleaseID
	if err := e.Approvals.Use(domain.RollbackSubject{
		Project: e.plan.Project, Target: e.plan.Target, FromReleaseID: live.ReleaseID, ToReleaseID: to,
	}); err != nil {
		return "", err
	}
	return e.begin(domain.OperationRollback, to).DeploymentID, nil
}

func (e *Engine) Destroy(_ context.Context, projectRoot string) (domain.DeploymentID, error) {
	if err := engine.ValidateRoot(projectRoot); err != nil {
		return "", err
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	subject := domain.DestroySubject{
		Project: e.plan.Project, Target: e.plan.Target,
		Resources:              []string{"module.site.aws_s3_bucket.site", "module.site.aws_cloudfront_distribution.site"},
		InfrastructurePlanHash: domain.HashBytes([]byte("sample destroy plan")),
	}
	for _, r := range e.releases {
		subject.ReleaseIDs = append(subject.ReleaseIDs, r.ReleaseID)
	}
	if err := e.Approvals.Use(subject); err != nil {
		return "", err
	}
	return e.begin(domain.OperationDestroy, "").DeploymentID, nil
}

func (e *Engine) ClearStaleLock(_ context.Context, projectRoot string) (bool, error) {
	return false, engine.ValidateRoot(projectRoot)
}

func (e *Engine) ExportState(_ context.Context, in engine.BackupInput) error { return in.Validate() }

func (e *Engine) ImportState(_ context.Context, in engine.BackupInput) ([]string, error) {
	return nil, in.Validate()
}
