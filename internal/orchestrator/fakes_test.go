package orchestrator

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"getspin/internal/artifact"
	"getspin/internal/build"
	"getspin/internal/config"
	"getspin/internal/domain"
	"getspin/internal/engine"
	"getspin/internal/simulation"
	"getspin/internal/state"
	"getspin/internal/verify"
)

func commit(c, subject string) domain.Commit {
	return domain.Commit{SHA: domain.CommitSHA(strings.Repeat(c, 40)), Subject: subject}
}

type fakeSource struct {
	config  string
	mu      sync.Mutex
	report  domain.SourceReport
	moved   *domain.Commit
	commits []domain.Commit
}

func newSource(head domain.Commit) *fakeSource {
	return &fakeSource{report: domain.SourceReport{
		Repository: "github.com/acme/shop", Remote: "origin", DeploymentBranch: "main", RemoteHead: head,
		CurrentBranch: "main", Situation: domain.OnDeploymentBranch, Changes: []domain.LocalChange{}, UnpushedCommits: []domain.Commit{},
	}}
}

func (s *fakeSource) setHead(c domain.Commit) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.report.RemoteHead = c
}

func (s *fakeSource) Inspect(context.Context, engine.SourceLocation) (domain.SourceReport, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.report, nil
}

func (s *fakeSource) CheckBranch(_ context.Context, _ engine.SourceLocation, built domain.CommitSHA) (domain.BranchCheck, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.moved != nil {
		return domain.BranchCheck{BuiltCommit: built, Head: s.moved.SHA, NewCommits: []domain.Commit{*s.moved}}, nil
	}
	return domain.BranchCheck{BuiltCommit: built, Head: built}, nil
}

func (s *fakeSource) Config(context.Context, string, domain.CommitSHA) (domain.Config, error) {
	if s.config != "" {
		return config.Parse([]byte(s.config))
	}
	return config.Parse([]byte(configYAML))
}

func (s *fakeSource) Commits(context.Context, string, domain.CommitSHA, domain.CommitSHA) ([]domain.Commit, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.commits, nil
}

type fakeBuilder struct {
	mu     sync.Mutex
	builds int
	fail   error
}

func (b *fakeBuilder) Build(_ context.Context, req build.Request) (build.Result, error) {
	b.mu.Lock()
	b.builds++
	fail := b.fail
	b.mu.Unlock()
	if fail != nil {
		return build.Result{}, fail
	}
	dir, err := os.MkdirTemp("", "getspin-fake-build-*")
	if err != nil {
		return build.Result{}, err
	}
	defer os.RemoveAll(dir)
	js := "assets/index-B4" + string(req.Commit[:6]) + ".js"
	files := map[string]string{"index.html": `<!doctype html><script src="/` + js + `"></script>`, js: "console.log('" + string(req.Commit) + "')"}
	for name, body := range files {
		path := filepath.Join(dir, name)
		os.MkdirAll(filepath.Dir(path), 0o700)
		if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
			return build.Result{}, err
		}
	}
	inputs := domain.BuildInputs{
		CommitSHA: req.Commit, ProjectRoot: ".", Runtime: "node@24", Output: "dist", Network: domain.NetworkInstallOnly,
		Env: map[string]string{}, BuilderImageDigest: "sha256:" + strings.Repeat("0", 64),
	}
	inspected, err := artifact.Inspect(dir, artifact.Spec{ProjectName: req.Config.Project.Name, Framework: req.Config.Project.Framework, Inputs: inputs, CreatedAt: t0})
	if err != nil {
		return build.Result{}, err
	}
	stored, err := req.Store.Save(dir, inspected.Manifest)
	return build.Result{Artifact: stored, Inputs: inputs}, err
}

type fakeIdentity struct{ missing []string }

func (f fakeIdentity) Identify(context.Context, engine.CloudTarget) (engine.CloudAuth, error) {
	return engine.CloudAuth{Provider: domain.ProviderAWS, AccountID: "123456789012", Region: "ap-south-1", Identity: "arn:aws:iam::123456789012:user/dev"}, nil
}

func (f fakeIdentity) MissingPermissions(context.Context, engine.CloudTarget, []string) ([]string, error) {
	return f.missing, nil
}

type fakeModule struct{}

func (fakeModule) Module(engine.CloudTarget) (engine.Module, error) {
	return engine.Module{Version: "3", SetupPermissions: []string{"s3:CreateBucket"}, ReleasePermissions: []string{"s3:PutObject"}}, nil
}

var testSite = engine.Site{URL: "https://d111.example.net", Outputs: map[string]string{"bucket": "shop-123456789012"}}

type fakeTofu struct {
	mu        sync.Mutex
	applied   bool
	applies   int
	destroyed bool
	plans     map[domain.PlanID]engine.PlanPurpose
	next      int
	applyErr  error
	drift     []domain.ResourceChange
}

func (f *fakeTofu) Plan(_ context.Context, _ engine.CloudTarget, purpose engine.PlanPurpose) (engine.InfrastructurePlan, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.next++
	id := domain.PlanID("plan_tofu" + strings.Repeat("0", 4) + string(rune('a'+f.next)))
	if f.plans == nil {
		f.plans = map[domain.PlanID]engine.PlanPurpose{}
	}
	f.plans[id] = purpose
	plan := engine.InfrastructurePlan{PlanID: id, Hash: domain.HashBytes([]byte(id)), Drift: f.drift}
	switch {
	case purpose == engine.PlanToDestroy && f.applied:
		plan.Changes = []domain.ResourceChange{{Address: "aws_s3_bucket.site", Type: "aws_s3_bucket", Action: domain.ChangeDelete}}
	case purpose == engine.PlanToApply && !f.applied:
		plan.Changes = []domain.ResourceChange{{Address: "aws_s3_bucket.site", Type: "aws_s3_bucket", Action: domain.ChangeCreate}}
	}
	return plan, nil
}

func (f *fakeTofu) Apply(_ context.Context, _ engine.CloudTarget, plan engine.InfrastructurePlan) (engine.Site, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	purpose, ok := f.plans[plan.PlanID]
	if !ok || plan.Hash != domain.HashBytes([]byte(plan.PlanID)) {
		return engine.Site{}, domain.Errorf(domain.CodeApprovalMismatch, "unknown plan %s", plan.PlanID)
	}
	f.applies++
	if f.applyErr != nil {
		return engine.Site{}, f.applyErr
	}
	if purpose == engine.PlanToDestroy {
		f.applied, f.destroyed = false, true
		return engine.Site{}, nil
	}
	f.applied = true
	return testSite, nil
}

func (f *fakeTofu) Site(context.Context, engine.CloudTarget) (engine.Site, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if !f.applied {
		return engine.Site{}, domain.Errorf(domain.CodeNotFound, "no site")
	}
	return testSite, nil
}

type fakeVerifier struct {
	mu      sync.Mutex
	failNew bool
	passed  []domain.ReleaseID
	checked []domain.ReleaseID
}

func (v *fakeVerifier) Release(_ context.Context, e verify.Expect) (verify.Result, error) {
	v.mu.Lock()
	defer v.mu.Unlock()
	v.checked = append(v.checked, e.Release)
	if v.failNew && !slices.Contains(v.passed, e.Release) {
		return verify.Result{}, domain.Errorf(domain.CodeVerificationFailed, "Release %s did not load.", e.Release)
	}
	v.passed = append(v.passed, e.Release)
	return verify.Result{Release: e.Release, URL: e.URL, Rounds: 3, Duration: time.Second, Checks: []string{"ok"}}, nil
}

func (v *fakeVerifier) failNewReleases() {
	v.mu.Lock()
	defer v.mu.Unlock()
	v.failNew = true
}

type fakeFinder struct{ found []engine.CloudResource }

func (fakeFinder) Types() []string {
	return []string{"aws_s3_bucket", "aws_cloudfront_distribution", "aws_cloudfront_function"}
}

func (f fakeFinder) Managed(context.Context, engine.CloudTarget) ([]engine.CloudResource, error) {
	return f.found, nil
}

type harness struct {
	t        *testing.T
	e        *Engine
	root     string
	clock    *clock
	source   *fakeSource
	builder  *fakeBuilder
	tofu     *fakeTofu
	releases *simulation.Releases
	pointer  *simulation.Pointer
	verifier *fakeVerifier
}

func newHarness(t *testing.T) *harness {
	t.Helper()
	c := newClock()
	h := &harness{
		t: t, root: projectRoot(t), clock: c, source: newSource(commit("a", "First")), builder: &fakeBuilder{},
		tofu: &fakeTofu{}, releases: simulation.NewReleases(), pointer: simulation.NewPointer(), verifier: &fakeVerifier{},
	}
	store := newStore(t)
	h.e = &Engine{
		Store: store, Source: h.source, Builder: h.builder,
		Cloud: engine.CloudAdapter{
			Provider: domain.ProviderAWS, Services: []string{domain.ServiceS3CloudFront}, Identity: fakeIdentity{}, Module: fakeModule{},
			Releases: h.releases, Pointer: h.pointer, Finder: fakeFinder{},
		},
		Tofu: func(string) engine.Infrastructure { return h.tofu }, Verifier: h.verifier,
		Approvals: newApprovals(store, c), Now: c.Now, NewID: counter(), Version: "test", OpenTofu: "1.13.13",
	}
	t.Cleanup(h.e.Wait)
	return h
}

func (h *harness) status(id domain.DeploymentID) domain.DeploymentStatus {
	h.t.Helper()
	s, err := h.e.DeploymentStatus(context.Background(), h.root, id)
	if err != nil {
		h.t.Fatal(err)
	}
	return s
}

func (h *harness) plan() (domain.DeploymentID, domain.PlanID) {
	h.t.Helper()
	id, err := h.e.CreatePlan(context.Background(), engine.CreatePlanInput{SourceInput: engine.SourceInput{ProjectRoot: h.root}})
	if err != nil {
		h.t.Fatal(err)
	}
	h.e.Wait()
	s := h.status(id)
	if s.State != domain.StatePlanned && s.State != domain.StateNoChange {
		h.t.Fatalf("plan ended as %s: %+v", s.State, s.Failure)
	}
	return id, s.PlanID
}

func (h *harness) approve(err error, method domain.ApprovalMethod) {
	h.t.Helper()
	request, ok := domain.PendingApproval(err)
	if !ok {
		h.t.Fatalf("expected an approval request, got %v", err)
	}
	if _, err := h.e.Approvals.Approve(context.Background(), h.root, request.RequestID, method); err != nil {
		h.t.Fatal(err)
	}
}

func (h *harness) start(planID domain.PlanID) domain.DeploymentID {
	h.t.Helper()
	_, err := h.e.StartDeployment(context.Background(), h.root, planID)
	h.approve(err, domain.ApprovedInTerminal)
	id, err := h.e.StartDeployment(context.Background(), h.root, planID)
	if err != nil {
		h.t.Fatal(err)
	}
	return id
}

func (h *harness) deploy() domain.DeploymentStatus {
	h.t.Helper()
	_, planID := h.plan()
	id := h.start(planID)
	h.e.Wait()
	return h.status(id)
}

func (h *harness) waitFor(id domain.DeploymentID, state domain.State) domain.DeploymentStatus {
	h.t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if s := h.status(id); s.State == state {
			return s
		}
		time.Sleep(10 * time.Millisecond)
	}
	h.t.Fatalf("deployment %s never reached %s; it is %s", id, state, h.status(id).State)
	return domain.DeploymentStatus{}
}

func seedInterrupted(t *testing.T, p *state.Project, lock *state.Lock, at domain.State) domain.DeploymentID {
	t.Helper()
	id := domain.DeploymentID("dep_crashed1")
	if err := lock.CreateDeployment(state.Deployment{ID: id, Operation: domain.OperationDeploy, State: domain.StateCheckingSource, StartedAt: t0}); err != nil {
		t.Fatal(err)
	}
	step := 0
	next := func(s domain.State) {
		step++
		if err := lock.Advance(id, s, t0.Add(time.Duration(step)*time.Second)); err != nil {
			t.Fatal(err)
		}
	}
	next(domain.StateBuilding)
	next(domain.StatePlanned)
	subject := deploySubject("e")
	request := domain.ApprovalRequest{RequestID: "req_crashed1", Subject: subject, SubjectHash: domain.HashSubject(subject), CreatedAt: t0}
	approved := domain.Approval{ApprovalID: "apr_crashed1", SubjectHash: request.SubjectHash, Method: domain.ApprovedInTerminal, ApprovedAt: t0, ExpiresAt: t0.Add(domain.ApprovalLifetime)}
	if err := p.SaveApprovalRequest(request); err != nil {
		t.Fatal(err)
	}
	if err := p.RecordApproval(request.RequestID, approved); err != nil {
		t.Fatal(err)
	}
	if err := lock.Approve(id, approved.ApprovalID, t0.Add(3*time.Second)); err != nil {
		t.Fatal(err)
	}
	step = 3
	for _, s := range []domain.State{domain.StateProvisioning, domain.StateUploading, domain.StatePublishing, domain.StateVerifying} {
		next(s)
		if s == at {
			break
		}
	}
	return id
}
