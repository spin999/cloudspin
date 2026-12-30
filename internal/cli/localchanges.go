package cli

import (
	"context"
	"fmt"
	"slices"
	"time"

	"getspin/internal/domain"
	"getspin/internal/engine"
	"getspin/internal/terminal"
)

const (
	checksInterval = 5 * time.Second
	checksTimeout  = 10 * time.Minute
)

var whyNotMergeable = map[domain.Mergeability]string{
	domain.MergeChecksPending:  "Its checks are still running.",
	domain.MergeChecksFailed:   "Its checks failed.",
	domain.MergeReviewRequired: "It needs a review.",
	domain.MergeConflicts:      "It has conflicts.",
	domain.MergeNoPermission:   "You do not have permission to merge it.",
	domain.MergeBlocked:        "GitHub blocks it. It may be a draft or out of date, or a branch rule is not met yet.",
	domain.MergeUnknown:        "Its status could not be confirmed.",
}

// settleLocalChanges asks what to do with work that is not on the deployment branch. It
// returns a pull request only when the deployment must stop here and wait for a merge.
func (d *deployment) settleLocalChanges(ctx context.Context) (*domain.PullRequest, error) {
	source, err := d.engine.CheckSource(ctx, d.source)
	if err != nil {
		return nil, err
	}
	report := source.Report
	actions := report.Actions()
	if len(actions) == 0 || d.localChanges != domain.LocalChangesAsk {
		return nil, nil // The engine enforces "fail".
	}
	if !d.interactive {
		return nil, localChangesError(report)
	}

	branch := terminal.Clean(report.DeploymentBranch)
	labels := map[domain.LocalChangeAction]string{
		domain.ActionOpenPullRequest: fmt.Sprintf("Open a pull request to %s with these changes, then deploy once it is merged", branch),
		domain.ActionDeployRemote:    fmt.Sprintf("Deploy %s as it is, without these changes", branch),
		domain.ActionCancel:          "Cancel",
	}
	options := make([]option[domain.LocalChangeAction], len(actions))
	for i, a := range actions {
		options[i] = option[domain.LocalChangeAction]{a, labels[a]}
	}
	d.info(renderLocalChanges(report))
	action, err := choose(ctx, d.Prompt, "What would you like to do?", options)
	if err != nil {
		return nil, err
	}
	switch action {
	case domain.ActionDeployRemote:
		d.localChanges = domain.LocalChangesIgnore
		return nil, nil
	case domain.ActionOpenPullRequest:
		return d.includeChanges(ctx, report)
	default:
		return nil, errCancelled
	}
}

func localChangesError(report domain.SourceReport) error {
	paths, commits := []string{}, []domain.CommitSHA{}
	for _, c := range report.Changes {
		paths = append(paths, c.Path)
	}
	for _, c := range report.UnpushedCommits {
		commits = append(commits, c.SHA)
	}
	return &domain.Error{
		Code: domain.CodeLocalChanges, Message: fmt.Sprintf("There are local changes that are not on %s.", report.DeploymentBranch),
		NextStep: "Run interactively to include them, or use --local-changes=ignore to deploy without them.",
		Details:  map[string]any{"changes": paths, "unpushedCommits": commits},
	}
}

func (d *deployment) includeChanges(ctx context.Context, report domain.SourceReport) (*domain.PullRequest, error) {
	pr, err := d.openPullRequest(ctx, report)
	if err != nil {
		return nil, err
	}
	pr, err = d.offerMerge(ctx, pr)
	if err != nil {
		return nil, err
	}
	// Once merged, any files the developer left out stay out of this deployment.
	switch pr.State {
	case domain.PullRequestMerged:
		d.info(fmt.Sprintf("Pull request #%d is merged into %s.", pr.Number, terminal.Clean(pr.DeploymentBranch)))
	case domain.PullRequestClosed:
		why := fmt.Sprintf("Pull request #%d was closed without merging, so its changes are not on %s.", pr.Number, terminal.Clean(pr.DeploymentBranch))
		action, err := choose(ctx, d.Prompt, why, []option[domain.LocalChangeAction]{
			{domain.ActionDeployRemote, fmt.Sprintf("Deploy %s as it is, without these changes", terminal.Clean(pr.DeploymentBranch))},
			{domain.ActionCancel, "Cancel"},
		})
		if err != nil {
			return nil, err
		}
		if action != domain.ActionDeployRemote {
			return nil, errCancelled
		}
	default:
		return &pr, nil
	}
	d.localChanges = domain.LocalChangesIgnore
	return nil, nil
}

func (d *deployment) openPullRequest(ctx context.Context, report domain.SourceReport) (domain.PullRequest, error) {
	none := domain.PullRequest{}
	files, err := d.chooseFiles(ctx, report.Changes)
	if err != nil {
		return none, err
	}
	if len(files) == 0 && len(report.UnpushedCommits) == 0 {
		return none, cancelled{"No files were chosen. Nothing was changed."}
	}
	in := engine.OpenPullRequestInput{SourceInput: d.source, Files: files, CommitMessage: suggestedMessage(files, report.UnpushedCommits)}
	if len(files) > 0 {
		if in.CommitMessage, err = d.Prompt.Text(ctx, "Commit message", in.CommitMessage); err != nil {
			return none, err
		}
	}
	if in.Title, err = d.Prompt.Text(ctx, "Pull request title", in.CommitMessage); err != nil {
		return none, err
	}
	if in.Body, err = d.Prompt.Text(ctx, "Description (optional)", ""); err != nil {
		return none, err
	}
	if report.CurrentBranch == report.DeploymentBranch {
		if in.SourceBranch, err = d.askSourceBranch(ctx, report.DeploymentBranch, domain.SuggestBranch(in.Title)); err != nil {
			return none, err
		}
	}
	pr, err := withApproval(ctx, d.session, false, func() (domain.PullRequest, error) { return d.engine.OpenPullRequest(ctx, in) })
	if err == nil {
		d.info(fmt.Sprintf("Pull request #%d: %s\nYou are now on branch %s.", pr.Number, terminal.Clean(pr.URL), terminal.Clean(pr.SourceBranch)))
	}
	return pr, err
}

func (d *deployment) askSourceBranch(ctx context.Context, deployment, suggested string) (string, error) {
	for {
		name, err := d.Prompt.Text(ctx, "New branch for these changes", suggested)
		if err != nil || domain.ValidBranchName(name) && name != deployment {
			return name, err
		}
		d.info("That is not a usable name for a new branch.")
	}
}

func (d *deployment) chooseFiles(ctx context.Context, changes []domain.LocalChange) ([]string, error) {
	if len(changes) == 0 {
		return nil, nil
	}
	const all, some = "all", "some"
	which, err := choose(ctx, d.Prompt, "Which files should be included?", []option[string]{{all, "All of them"}, {some, "Let me choose"}})
	if err != nil {
		return nil, err
	}
	var files []string
	seen := map[string]bool{} // A file can have staged and unstaged changes.
	for _, c := range changes {
		if seen[c.Path] {
			continue
		}
		seen[c.Path] = true
		include := which == all
		if !include {
			if include, err = d.Prompt.Confirm(ctx, fmt.Sprintf("Include %s?", terminal.Clean(c.Path))); err != nil {
				return nil, err
			}
		}
		if include {
			files = append(files, c.Path)
		}
	}
	return files, nil
}

func suggestedMessage(files []string, unpushed []domain.Commit) string {
	switch {
	case len(unpushed) > 0:
		return terminal.Clean(unpushed[0].Subject)
	case len(files) == 1:
		return terminal.Clean("Update " + files[0])
	default:
		return fmt.Sprintf("Update %d files", len(files))
	}
}

// offerMerge asks whether to merge. Opening a pull request never implies merging it, so
// this is a separate question with its own approval.
func (d *deployment) offerMerge(ctx context.Context, pr domain.PullRequest) (domain.PullRequest, error) {
	for {
		merged, err := d.offerMergeOnce(ctx, pr)
		if !domain.HasCode(err, domain.CodeApprovalMismatch) {
			return merged, err
		}
		// Someone pushed to it. The developer has to agree to the new commit.
		d.info(fmt.Sprintf("Pull request #%d has new commits, so it was not merged.", pr.Number))
		if pr, err = d.engine.PullRequestStatus(ctx, d.root, pr.Number); err != nil {
			return pr, err
		}
	}
}

func (d *deployment) offerMergeOnce(ctx context.Context, pr domain.PullRequest) (domain.PullRequest, error) {
	pr, err := d.awaitChecks(ctx, pr)
	if err != nil || pr.State != domain.PullRequestOpen {
		return pr, err
	}
	if pr.Mergeability != domain.MergeReady || len(pr.MergeMethods) == 0 {
		why, ok := whyNotMergeable[pr.Mergeability]
		if !ok {
			why = "The repository allows no merge method."
		}
		d.info(fmt.Sprintf("Pull request #%d cannot be merged yet. %s", pr.Number, why))
		return pr, nil
	}

	const mergeNow, mergeSelf, stop = "merge", "self", "cancel"
	question := fmt.Sprintf("Pull request #%d is ready to merge into %s.\n%s", pr.Number, terminal.Clean(pr.DeploymentBranch), terminal.Clean(pr.URL))
	answer, err := choose(ctx, d.Prompt, question, []option[string]{
		{mergeNow, "Merge it now and continue deploying"},
		{mergeSelf, "I'll review and merge it myself"},
		{stop, "Cancel the deployment and leave the pull request open"},
	})
	if err != nil {
		return pr, err
	}
	switch answer {
	case mergeSelf:
		return pr, nil
	case stop:
		return pr, cancelled{fmt.Sprintf("Cancelled. Pull request #%d is still open.", pr.Number)}
	}
	method, err := d.askMergeMethod(ctx, pr.MergeMethods)
	if err != nil {
		return pr, err
	}
	in := engine.MergePullRequestInput{ProjectRoot: d.root, Number: pr.Number, HeadSHA: pr.HeadSHA, Method: method}
	return withApproval(ctx, d.session, false, func() (domain.PullRequest, error) { return d.engine.MergePullRequest(ctx, in) })
}

// askMergeMethod asks only when the repository allows more than one method.
func (d *deployment) askMergeMethod(ctx context.Context, methods []domain.MergeMethod) (domain.MergeMethod, error) {
	if len(methods) == 1 {
		return methods[0], nil
	}
	options := make([]option[domain.MergeMethod], len(methods))
	for i, m := range methods {
		options[i] = option[domain.MergeMethod]{m, string(m)}
	}
	return choose(ctx, d.Prompt, "How should it be merged?", options)
}

func (d *deployment) awaitChecks(ctx context.Context, pr domain.PullRequest) (domain.PullRequest, error) {
	unsettled := []domain.Mergeability{domain.MergeChecksPending, domain.MergeUnknown}
	for waited := time.Duration(0); waited < checksTimeout; waited += checksInterval {
		if pr.State != domain.PullRequestOpen || !slices.Contains(unsettled, pr.Mergeability) {
			break
		}
		if waited == 0 {
			d.info("Waiting for the pull request's checks...")
		}
		if err := d.Wait(ctx, checksInterval); err != nil {
			return pr, err
		}
		var err error
		if pr, err = d.engine.PullRequestStatus(ctx, d.root, pr.Number); err != nil {
			return pr, err
		}
	}
	return pr, nil
}
