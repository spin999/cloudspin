package pullrequest

import (
	"context"
	"errors"
	"slices"

	"getspin/internal/domain"
)

const statusQuery = `query($owner:String!,$name:String!,$number:Int!){
  repository(owner:$owner,name:$name){
    viewerPermission mergeCommitAllowed squashMergeAllowed rebaseMergeAllowed
    pullRequest(number:$number){
      number url state isDraft headRefName headRefOid baseRefName mergeable mergeStateStatus reviewDecision
      commits(last:1){nodes{commit{statusCheckRollup{state contexts(first:100){
        pageInfo{hasNextPage}
        nodes{
          __typename
          ... on CheckRun{status conclusion isRequired(pullRequestNumber:$number)}
          ... on StatusContext{state isRequired(pullRequestNumber:$number)}
        }
      }}}}}
    }
  }
}`

type statusAnswer struct {
	Data struct {
		Repository struct {
			ViewerPermission   string `json:"viewerPermission"`
			MergeCommitAllowed bool   `json:"mergeCommitAllowed"`
			SquashMergeAllowed bool   `json:"squashMergeAllowed"`
			RebaseMergeAllowed bool   `json:"rebaseMergeAllowed"`
			PullRequest        *hubPR `json:"pullRequest"`
		} `json:"repository"`
	} `json:"data"`
}

type hubPR struct {
	Number           int              `json:"number"`
	URL              string           `json:"url"`
	State            string           `json:"state"`
	IsDraft          bool             `json:"isDraft"`
	HeadRefName      string           `json:"headRefName"`
	HeadRefOid       domain.CommitSHA `json:"headRefOid"`
	BaseRefName      string           `json:"baseRefName"`
	Mergeable        string           `json:"mergeable"`
	MergeStateStatus string           `json:"mergeStateStatus"`
	ReviewDecision   string           `json:"reviewDecision"`
	Commits          struct {
		Nodes []struct {
			Commit struct {
				Rollup *rollup `json:"statusCheckRollup"`
			} `json:"commit"`
		} `json:"nodes"`
	} `json:"commits"`
}

type rollup struct {
	State    string `json:"state"`
	Contexts struct {
		PageInfo struct {
			HasNextPage bool `json:"hasNextPage"`
		} `json:"pageInfo"`
		Nodes []check `json:"nodes"`
	} `json:"contexts"`
}

// check is a check run, with a status and conclusion, or an older commit status, with a
// state.
type check struct {
	Type       string `json:"__typename"`
	Status     string `json:"status"`
	Conclusion string `json:"conclusion"`
	State      string `json:"state"`
	IsRequired bool   `json:"isRequired"`
}

func (s *Service) status(ctx context.Context, hub github, number int) (domain.PullRequest, error) {
	none := domain.PullRequest{}
	var answer statusAnswer
	err := hub.call(ctx, "POST", "graphql", map[string]any{
		"query": statusQuery, "variables": map[string]any{"owner": hub.owner, "name": hub.name, "number": number},
	}, &answer)
	if err != nil {
		if refused := (*apiError)(nil); errors.As(err, &refused) && refused.noPullRequest {
			return none, domain.Errorf(domain.CodeNotFound, "There is no pull request #%d in %s.", number, hub)
		}
		return none, hub.readError(err)
	}
	repo, found := answer.Data.Repository, answer.Data.Repository.PullRequest
	if found == nil {
		return none, domain.Errorf(domain.CodeNotFound, "There is no pull request #%d in %s.", number, hub)
	}
	pr := domain.PullRequest{
		Number: found.Number, URL: found.URL, SourceBranch: found.HeadRefName, DeploymentBranch: found.BaseRefName,
		HeadSHA: found.HeadRefOid, Mergeability: domain.MergeUnknown, MergeMethods: []domain.MergeMethod{},
	}
	if repo.MergeCommitAllowed {
		pr.MergeMethods = append(pr.MergeMethods, domain.MergeCommit)
	}
	if repo.SquashMergeAllowed {
		pr.MergeMethods = append(pr.MergeMethods, domain.MergeSquash)
	}
	if repo.RebaseMergeAllowed {
		pr.MergeMethods = append(pr.MergeMethods, domain.MergeRebase)
	}
	switch found.State {
	case "MERGED":
		pr.State = domain.PullRequestMerged
	case "CLOSED":
		pr.State = domain.PullRequestClosed
	default:
		pr.State = domain.PullRequestOpen
		s.mu.Lock()
		push, known := s.ours[pullRequestKey{hub.String(), number}]
		s.mu.Unlock()
		recent := known && s.now().Sub(push.at) < settleTime
		if recent && push.head != found.HeadRefOid {
			break // GitHub still shows the pull request as it was before the push.
		}
		pr.Mergeability = mergeability(repo.ViewerPermission, *found, recent)
	}
	return pr, nil
}

// mergeability decides whether merging may be offered. It is ready only when GitHub says
// so and nothing that was checked has failed. recent means that checks may not have
// started yet.
func mergeability(permission string, pr hubPR, recent bool) domain.Mergeability {
	checks, checked := domain.MergeReady, false
	if nodes := pr.Commits.Nodes; len(nodes) > 0 && nodes[0].Commit.Rollup != nil {
		checks, checked = nodes[0].Commit.Rollup.result(), true
	}
	switch {
	case permission != "WRITE" && permission != "MAINTAIN" && permission != "ADMIN":
		return domain.MergeNoPermission
	case pr.Mergeable == "CONFLICTING" || pr.MergeStateStatus == "DIRTY":
		return domain.MergeConflicts
	case pr.IsDraft || pr.MergeStateStatus == "DRAFT":
		return domain.MergeBlocked
	case checks == domain.MergeChecksFailed:
		return checks
	case pr.ReviewDecision == "REVIEW_REQUIRED" || pr.ReviewDecision == "CHANGES_REQUESTED":
		return domain.MergeReviewRequired
	case checks == domain.MergeChecksPending, recent && !checked:
		return domain.MergeChecksPending
	case pr.Mergeable != "MERGEABLE":
		return domain.MergeUnknown
	}
	switch pr.MergeStateStatus {
	case "CLEAN", "HAS_HOOKS", "UNSTABLE": // Unstable: only checks that are not required failed.
		return domain.MergeReady
	case "BLOCKED", "BEHIND":
		return domain.MergeBlocked
	}
	return domain.MergeUnknown
}

// result considers only the required checks, or all of them when none is required.
func (r rollup) result() domain.Mergeability {
	if r.Contexts.PageInfo.HasNextPage {
		return outcome(r.State)
	}
	anyRequired := slices.ContainsFunc(r.Contexts.Nodes, func(c check) bool { return c.IsRequired })
	result := domain.MergeReady
	for _, c := range r.Contexts.Nodes {
		if anyRequired && !c.IsRequired {
			continue
		}
		switch outcome(c.currentState()) {
		case domain.MergeChecksFailed:
			return domain.MergeChecksFailed
		case domain.MergeChecksPending:
			result = domain.MergeChecksPending
		}
	}
	return result
}

func (c check) currentState() string {
	switch {
	case c.Type != "CheckRun":
		return c.State
	case c.Status != "COMPLETED":
		return "PENDING"
	default:
		return c.Conclusion
	}
}

func outcome(state string) domain.Mergeability {
	switch state {
	case "SUCCESS", "NEUTRAL", "SKIPPED":
		return domain.MergeReady
	case "PENDING", "EXPECTED":
		return domain.MergeChecksPending
	}
	return domain.MergeChecksFailed
}
