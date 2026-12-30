// Package pullrequest puts local work on the deployment branch, only ever through a pull
// request. It commits, pushes, opens and merges exactly what the developer approved.
//
// It uses the developer's own Git identity, hooks, signing and login, and never forces a
// push, rewrites a commit, skips a hook or merges locally.
package pullrequest

import (
	"context"
	"slices"
	"sync"
	"time"

	"getspin/internal/command"
	"getspin/internal/domain"
	"getspin/internal/engine"
	"getspin/internal/git"
	"getspin/internal/source"
)

// settleTime is how long GitHub gets to notice a push and to start its checks. Until
// then, a pull request without checks could be one whose checks have not started.
const settleTime = 20 * time.Second

// Approvals tells whether the developer agreed to something.
type Approvals interface {
	// Use uses up an approval of subject. Without one, it returns an error that carries a
	// request for it.
	Use(projectRoot string, subject domain.Subject) error
}

// Service implements the pull request operations of engine.PullRequests.
type Service struct {
	stream    command.Streamer
	source    engine.SourceChecks
	approvals Approvals
	now       func() time.Time

	mu sync.Mutex
	// ours holds what this process opened or updated: nothing else may be merged.
	ours map[pullRequestKey]pushed
}

type pullRequestKey struct {
	repository string
	number     int
}

type pushed struct {
	head             domain.CommitSHA
	at               time.Time
	deploymentBranch string
}

// New returns a service that runs git and gh through stream.
func New(stream command.Streamer, checks engine.SourceChecks, approvals Approvals, now func() time.Time) *Service {
	return &Service{stream: stream, source: checks, approvals: approvals, now: now, ours: map[pullRequestKey]pushed{}}
}

// OpenPullRequest commits the chosen files, pushes the source branch and opens a pull
// request, or adds to the one that is already open for that branch.
func (s *Service) OpenPullRequest(ctx context.Context, in engine.OpenPullRequestInput) (domain.PullRequest, error) {
	none := domain.PullRequest{}
	if err := in.Validate(); err != nil {
		return none, err
	}
	at, err := source.Locate(in.SourceInput)
	if err != nil {
		return none, err
	}
	report, err := s.source.Inspect(ctx, at)
	if err != nil {
		return none, err
	}
	p, err := s.prepare(ctx, in, at, report)
	if err != nil {
		return none, err
	}
	if err := s.approvals.Use(in.ProjectRoot, p.subject); err != nil {
		return none, err
	}
	head, err := p.publish(ctx)
	if err != nil {
		return none, err
	}
	if p.subject.PushOnly {
		return none, &domain.Error{
			Code:     domain.CodePullRequestFailed,
			Message:  "Branch " + p.subject.SourceBranch + " was pushed, but getSpin can only open pull requests on GitHub.",
			NextStep: "Open a pull request from " + p.subject.SourceBranch + " into " + at.Branch + " yourself. After it is merged, run getspin deploy again.",
		}
	}

	number := p.subject.UpdatesPullRequest
	if number == 0 {
		if number, err = p.hub.open(ctx, p.subject); err != nil {
			return none, err
		}
	}
	s.mu.Lock()
	s.ours[pullRequestKey{p.hub.String(), number}] = pushed{head, s.now(), at.Branch}
	s.mu.Unlock()
	pr, err := s.status(ctx, p.hub, number)
	if err != nil {
		if ctx.Err() != nil {
			return none, ctx.Err()
		}
		// It is open, so do not report a failure. The status can be asked for again.
		return domain.PullRequest{
			Number: number, URL: p.hub.pullRequestURL(number), SourceBranch: p.subject.SourceBranch, DeploymentBranch: at.Branch,
			HeadSHA: head, State: domain.PullRequestOpen, Mergeability: domain.MergeUnknown, MergeMethods: []domain.MergeMethod{},
		}, nil
	}
	return pr, nil
}

// PullRequestStatus asks GitHub for the current state.
func (s *Service) PullRequestStatus(ctx context.Context, projectRoot string, number int) (domain.PullRequest, error) {
	if number <= 0 {
		return domain.PullRequest{}, domain.Errorf(domain.CodeInvalidInput, "The pull request number must be positive.")
	}
	hub, err := s.locate(ctx, projectRoot)
	if err != nil {
		return domain.PullRequest{}, err
	}
	return s.status(ctx, hub, number)
}

// MergePullRequest merges a pull request that this process opened or updated, if GitHub
// allows it without any override.
func (s *Service) MergePullRequest(ctx context.Context, in engine.MergePullRequestInput) (domain.PullRequest, error) {
	none := domain.PullRequest{}
	if err := in.Validate(); err != nil {
		return none, err
	}
	hub, err := s.locate(ctx, in.ProjectRoot)
	if err != nil {
		return none, err
	}
	s.mu.Lock()
	push, known := s.ours[pullRequestKey{hub.String(), in.Number}]
	s.mu.Unlock()
	if !known {
		return none, blocked(in.Number, "getSpin merges only pull requests that it has just opened or updated.")
	}
	// GitHub lets an administrator merge past branch protection without saying so. This
	// check, right before merging, is what prevents that.
	pr, err := s.status(ctx, hub, in.Number)
	if err != nil {
		return none, err
	}
	switch {
	case pr.State == domain.PullRequestMerged:
		return pr, nil
	case pr.State != domain.PullRequestOpen:
		return none, blocked(in.Number, "It was closed.")
	case pr.DeploymentBranch != push.deploymentBranch:
		return none, blocked(in.Number, "It no longer targets "+push.deploymentBranch+".")
	case pr.HeadSHA != in.HeadSHA:
		return none, changedHead(in.Number)
	case pr.Mergeability != domain.MergeReady:
		return none, blocked(in.Number, "GitHub does not report it as ready: "+string(pr.Mergeability)+".")
	case !slices.Contains(pr.MergeMethods, in.Method):
		return none, blocked(in.Number, "The repository does not allow the method "+string(in.Method)+".")
	}
	if err := s.approvals.Use(in.ProjectRoot, domain.MergePullRequestSubject{
		Repository: hub.String(), Number: in.Number, DeploymentBranch: pr.DeploymentBranch, HeadSHA: in.HeadSHA, Method: in.Method,
	}); err != nil {
		return none, err
	}

	mergeErr := hub.merge(ctx, in)
	if ctx.Err() != nil {
		return none, ctx.Err()
	}
	after, err := s.status(ctx, hub, in.Number)
	switch {
	case err == nil && after.State == domain.PullRequestMerged:
		return after, nil // Also when the answer to the merge request was lost.
	case mergeErr == nil:
		pr.State = domain.PullRequestMerged
		return pr, nil
	case err != nil && unanswered(mergeErr):
		return none, &domain.Error{
			Code: domain.CodeOutcomeUnknown, Message: "GitHub did not say whether pull request #" + itoa(in.Number) + " was merged.",
			NextStep: "Look at " + pr.URL + ", then run getspin deploy again.", Err: mergeErr,
		}
	}
	return none, mergeError(in.Number, mergeErr)
}

// locate finds the GitHub repository of a project.
func (s *Service) locate(ctx context.Context, projectRoot string) (github, error) {
	at, err := source.Locate(engine.SourceInput{ProjectRoot: projectRoot})
	if err != nil {
		return github{}, err
	}
	hub, _, found, err := s.identify(ctx, git.Repo{Stream: s.stream, Dir: projectRoot}, at.Remote)
	if err == nil && !found {
		err = domain.Errorf(domain.CodeInvalidInput, "The remote %s is not a GitHub repository that getSpin can use.", at.Remote)
	}
	return hub, err
}

func blocked(number int, why string) error {
	return &domain.Error{
		Code: domain.CodePullRequestBlocked, Message: "Pull request #" + itoa(number) + " was not merged. " + why,
		NextStep: "Merge it on GitHub when it is ready, then run getspin deploy again.",
	}
}

func changedHead(number int) error {
	return &domain.Error{
		Code: domain.CodeApprovalMismatch, Message: "Pull request #" + itoa(number) + " has new commits since you looked at it, so it was not merged.",
		NextStep: "Review it again.",
	}
}
