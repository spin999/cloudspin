package orchestrator

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"getspin/internal/approval"
	"getspin/internal/domain"
	"getspin/internal/state"
)

const configYAML = `version: 1
project:
  name: shop
  root: .
  framework: vite
source:
  remote: origin
  branch: main
  local_changes: ask
build:
  runtime: node@24
  install: npm ci
  command: npm run build
  output: dist
  network: install_only
  env: {}
target:
  provider: aws
  account_id: "123456789012"
  region: ap-south-1
  service: s3-cloudfront
  routing: spa
releases:
  retain: 10
`

var t0 = time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)

type clock struct{ now atomic.Pointer[time.Time] }

func newClock() *clock {
	c := &clock{}
	c.set(t0)
	return c
}

func (c *clock) set(t time.Time)     { c.now.Store(&t) }
func (c *clock) Now() time.Time      { return *c.now.Load() }
func (c *clock) add(d time.Duration) { c.set(c.Now().Add(d)) }

func counter() func() string {
	var n atomic.Int64
	return func() string { return fmt.Sprintf("%08d", n.Add(1)) }
}

func projectRoot(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, domain.ConfigFile), []byte(configYAML), 0o600); err != nil {
		t.Fatal(err)
	}
	return root
}

func newStore(t *testing.T) state.Store {
	t.Helper()
	s, err := state.NewStore(filepath.Join(t.TempDir(), "state"))
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func newApprovals(store state.Store, c *clock) Approvals {
	return Approvals{Store: store, Memory: approval.New(c.Now, counter()), Now: c.Now, NewID: counter()}
}

func deploySubject(c string) domain.DeploySubject {
	return domain.DeploySubject{PlanID: "plan_abcdef12", PlanHash: strings.Repeat(c, 64)}
}

func requireOn(t *testing.T, a Approvals, root string, subject domain.Subject) (domain.ApprovalID, error) {
	t.Helper()
	p, err := a.open(root)
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close()
	return a.require(p, subject)
}

func code(err error) domain.ErrorCode {
	var d *domain.Error
	if errors.As(err, &d) {
		return d.Code
	}
	return ""
}

func pending(t *testing.T, err error) domain.ApprovalRequest {
	t.Helper()
	r, ok := domain.PendingApproval(err)
	if !ok {
		t.Fatalf("no approval request in %v", err)
	}
	return r
}

func TestApproveFromAnotherProcessIsSeen(t *testing.T) {
	store, c, root := newStore(t), newClock(), projectRoot(t)
	mcp, terminal := newApprovals(store, c), newApprovals(store, c)
	_, err := requireOn(t, mcp, root, deploySubject("a"))
	request := pending(t, err)
	shown, err := terminal.Request(context.Background(), root, request.RequestID)
	if err != nil || shown.SubjectHash != request.SubjectHash {
		t.Fatalf("Request = %+v, %v", shown, err)
	}
	if _, err := terminal.Approve(context.Background(), root, request.RequestID, domain.ApprovedInTerminal); err != nil {
		t.Fatal(err)
	}
	if id, err := requireOn(t, mcp, root, deploySubject("a")); err != nil || !id.Valid() {
		t.Errorf("require after approval = %q, %v", id, err)
	}
}

func TestApprovalForAnotherPlanIsRefused(t *testing.T) {
	store, c, root := newStore(t), newClock(), projectRoot(t)
	a := newApprovals(store, c)
	_, err := requireOn(t, a, root, deploySubject("a"))
	if _, err := a.Approve(context.Background(), root, pending(t, err).RequestID, domain.ApprovedInTerminal); err != nil {
		t.Fatal(err)
	}
	_, err = requireOn(t, a, root, deploySubject("b"))
	if code(err) != domain.CodeApprovalRequired {
		t.Errorf("err = %v", err)
	}
}

func TestApprovalUsedOnce(t *testing.T) {
	store, c, root := newStore(t), newClock(), projectRoot(t)
	a := newApprovals(store, c)
	_, err := requireOn(t, a, root, deploySubject("a"))
	if _, err := a.Approve(context.Background(), root, pending(t, err).RequestID, domain.ApprovedInTerminal); err != nil {
		t.Fatal(err)
	}
	p, _ := a.open(root)
	defer p.Close()
	id, err := a.require(p, deploySubject("a"))
	if err != nil {
		t.Fatal(err)
	}
	lock, err := p.Lock(state.Holder{PID: os.Getpid(), Purpose: state.PurposeDeploy, StartedAt: t0})
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Release()
	if err := lock.CreateDeployment(state.Deployment{ID: "dep_abcdef12", Operation: domain.OperationRollback, State: domain.StateApproved, ApprovalID: id, StartedAt: t0}); err != nil {
		t.Fatal(err)
	}
	if _, err := a.require(p, deploySubject("a")); code(err) != domain.CodeApprovalRequired {
		t.Errorf("second use: %v", err)
	}
}

func TestExpiredApprovalAsksAgain(t *testing.T) {
	store, c, root := newStore(t), newClock(), projectRoot(t)
	a := newApprovals(store, c)
	_, err := requireOn(t, a, root, deploySubject("a"))
	if _, err := a.Approve(context.Background(), root, pending(t, err).RequestID, domain.ApprovedInTerminal); err != nil {
		t.Fatal(err)
	}
	c.add(domain.ApprovalLifetime)
	_, err = requireOn(t, a, root, deploySubject("a"))
	if code(err) != domain.CodeApprovalExpired {
		t.Errorf("err = %v", err)
	}
	pending(t, err)
}

func TestFlagApprovesOnlyRoutine(t *testing.T) {
	store, c, root := newStore(t), newClock(), projectRoot(t)
	a := newApprovals(store, c)
	_, err := requireOn(t, a, root, deploySubject("a"))
	if _, err := a.Approve(context.Background(), root, pending(t, err).RequestID, domain.ApprovedByFlag); err != nil {
		t.Fatal(err)
	}
	if _, err := requireOn(t, a, root, deploySubject("a")); code(err) != domain.CodeApprovalMethodNotAllowed {
		t.Errorf("not routine: %v", err)
	}
	routine := deploySubject("c")
	routine.Routine = true
	_, err = requireOn(t, a, root, routine)
	if _, err := a.Approve(context.Background(), root, pending(t, err).RequestID, domain.ApprovedByFlag); err != nil {
		t.Fatal(err)
	}
	if _, err := requireOn(t, a, root, routine); err != nil {
		t.Errorf("routine: %v", err)
	}
}

func TestPullRequestApprovalsStillWork(t *testing.T) {
	store, c, root := newStore(t), newClock(), projectRoot(t)
	a := newApprovals(store, c)
	subject := domain.MergePullRequestSubject{Repository: "github.com/acme/shop", Number: 3, DeploymentBranch: "main", HeadSHA: domain.CommitSHA(strings.Repeat("a", 40)), Method: domain.MergeSquash}
	request := pending(t, a.Memory.Use(subject))
	if _, err := a.Request(context.Background(), root, request.RequestID); err != nil {
		t.Fatal(err)
	}
	if _, err := a.Approve(context.Background(), root, request.RequestID, domain.ApprovedInTerminal); err != nil {
		t.Fatal(err)
	}
	if err := a.Memory.Use(subject); err != nil {
		t.Errorf("Use after approval: %v", err)
	}
}

func TestUnknownRequest(t *testing.T) {
	store, c, root := newStore(t), newClock(), projectRoot(t)
	if _, err := newApprovals(store, c).Request(context.Background(), root, "req_missing1"); code(err) != domain.CodeNotFound {
		t.Errorf("err = %v", err)
	}
}

func TestPullRequestApprovedInAnotherProcess(t *testing.T) {
	store, c, root := newStore(t), newClock(), projectRoot(t)
	agent, terminal := newApprovals(store, c), newApprovals(store, c)
	subject := domain.MergePullRequestSubject{Repository: "github.com/acme/shop", Number: 3, DeploymentBranch: "main", HeadSHA: domain.CommitSHA(strings.Repeat("a", 40)), Method: domain.MergeSquash}
	request := pending(t, agent.Use(root, subject))
	if _, err := terminal.Request(context.Background(), root, request.RequestID); err != nil {
		t.Fatal(err)
	}
	if _, err := terminal.Approve(context.Background(), root, request.RequestID, domain.ApprovedInTerminal); err != nil {
		t.Fatal(err)
	}
	other := subject
	other.Number = 4
	pending(t, agent.Use(root, other))
	if err := agent.Use(root, subject); err != nil {
		t.Errorf("after the approval: %v", err)
	}
	pending(t, agent.Use(root, subject)) // Only once.

	// Without a configuration, only this process knows the request.
	empty := t.TempDir()
	request = pending(t, agent.Use(empty, subject))
	if _, err := agent.Approve(context.Background(), empty, request.RequestID, domain.ApprovedInTerminal); err != nil {
		t.Fatal(err)
	}
	if err := agent.Use(empty, subject); err != nil {
		t.Errorf("without a configuration: %v", err)
	}
}

func TestDashboardApprovesOnlyDeployments(t *testing.T) {
	h := newHarness(t)
	id, planID := h.plan()
	_, err := h.e.StartDeployment(context.Background(), h.root, planID)
	h.approve(err, domain.ApprovedOnDashboard)
	if _, err := h.e.StartDeployment(context.Background(), h.root, planID); err != nil {
		t.Fatal(err)
	}
	h.e.Wait()
	if s := h.status(id); s.State != domain.StateSucceeded {
		t.Fatalf("ended as %s: %+v", s.State, s.Failure)
	}
	p, err := h.e.open(h.root)
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close()
	if d, err := p.Deployment(id); err != nil || d.ApprovalMethod != domain.ApprovedOnDashboard {
		t.Errorf("recorded %q, %v", d.ApprovalMethod, err)
	}
	merge := domain.MergePullRequestSubject{Repository: "github.com/acme/shop", Number: 3, DeploymentBranch: "main", HeadSHA: domain.CommitSHA(strings.Repeat("a", 40)), Method: domain.MergeSquash}
	h.approve(h.e.Approvals.Use(h.root, merge), domain.ApprovedOnDashboard)
	if err := h.e.Approvals.Use(h.root, merge); !domain.HasCode(err, domain.CodeApprovalMethodNotAllowed) {
		t.Errorf("merge: %v", err)
	}
}
