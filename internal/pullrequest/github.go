package pullrequest

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json/v2"
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"getspin/internal/command"
	"getspin/internal/domain"
	"getspin/internal/engine"
	"getspin/internal/git"
	"getspin/internal/source"
)

const (
	githubHost  = "github.com"
	callTimeout = 30 * time.Second
)

// github is one repository, reached through the developer's GitHub CLI login. getSpin
// never sees the token.
type github struct {
	stream            command.Streamer
	host, owner, name string
}

func (g github) String() string { return g.host + "/" + g.owner + "/" + g.name }

func (g github) path(rest string) string { return "repos/" + g.owner + "/" + g.name + "/" + rest }

func (g github) pullRequestURL(number int) string {
	return "https://" + g.String() + "/pull/" + itoa(number)
}

var (
	hostName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9.-]*$`)
	repoPart = regexp.MustCompile(`^[A-Za-z0-9._-]+$`)
)

// identify finds the GitHub repository behind a remote. found is false for other hosts.
// samePush is false when the remote pushes somewhere else.
func (s *Service) identify(ctx context.Context, repo git.Repo, remote string) (hub github, samePush, found bool, err error) {
	// The address as written comes first: the developer's own settings can turn a GitHub
	// address into an alias that only their SSH configuration understands.
	written, err := repo.Run(ctx, "config", "--get", "remote."+remote+".url")
	if err != nil {
		return hub, false, false, gitFailed(ctx, err)
	}
	fetch, err := repo.Run(ctx, "remote", "get-url", remote)
	if err != nil {
		return hub, false, false, gitFailed(ctx, err)
	}
	push, err := repo.Run(ctx, "remote", "get-url", "--push", "--all", remote)
	if err != nil {
		return hub, false, false, gitFailed(ctx, err)
	}
	samePush = true
	for address := range strings.Lines(push) {
		address = strings.TrimSpace(address)
		samePush = samePush && (address == fetch || s.describe(ctx, address) == s.describe(ctx, fetch))
	}

	name := source.DescribeAddress(written)
	if !strings.HasPrefix(name, githubHost+"/") {
		name = s.describe(ctx, fetch)
	}
	parts := strings.Split(name, "/")
	if len(parts) != 3 || !hostName.MatchString(parts[0]) || !repoPart.MatchString(parts[1]) || !repoPart.MatchString(parts[2]) {
		return hub, samePush, false, ctx.Err()
	}
	hub = github{s.stream, parts[0], parts[1], parts[2]}
	if hub.host == githubHost {
		return hub, samePush, true, nil
	}
	// Another host is a GitHub server if the developer is signed in to it as one.
	err = s.stream.Stream(ctx, command.Cmd{Program: "gh", Args: []string{"auth", "status", "--hostname", hub.host}, Env: quietly})
	return hub, samePush, err == nil, ctx.Err()
}

// describe is source.DescribeAddress with SSH aliases resolved.
func (s *Service) describe(ctx context.Context, address string) string {
	name := source.DescribeAddress(address)
	host, rest, ok := strings.Cut(name, "/")
	overSSH := strings.HasPrefix(address, "ssh://") || !strings.Contains(address, "://")
	if !ok || !overSSH || host == githubHost || !hostName.MatchString(host) {
		return name
	}
	var out bytes.Buffer
	if s.stream.Stream(ctx, command.Cmd{Program: "ssh", Args: []string{"-G", host}, Stdout: &out}) != nil {
		return name
	}
	for line := range strings.Lines(out.String()) {
		if real, ok := strings.CutPrefix(strings.TrimSpace(line), "hostname "); ok {
			if real == "ssh."+githubHost { // GitHub's address for SSH through port 443.
				real = githubHost
			}
			return real + "/" + rest
		}
	}
	return name
}

var quietly = []string{"GH_PROMPT_DISABLED=1", "GH_NO_UPDATE_NOTIFIER=1", "NO_COLOR=1"}

// apiError is a request that GitHub refused, or did not answer when Status is 0.
type apiError struct {
	Status  int
	Message string
	// noPullRequest means that the repository exists, but not the pull request.
	noPullRequest bool
	cause         error
}

func (e *apiError) Error() string {
	return fmt.Sprintf("GitHub: %d %s: %v", e.Status, e.Message, e.cause)
}
func (e *apiError) Unwrap() error { return e.cause }

func unanswered(err error) bool {
	var refused *apiError
	return errors.As(err, &refused) && (refused.Status == 0 || refused.Status >= 500)
}

var httpStatus = regexp.MustCompile(`\(HTTP (\d{3})\)`)

// call sends one request. Its errors are *apiError, except for a missing program or login.
func (g github) call(ctx context.Context, method, path string, body, into any) error {
	limited, cancel := context.WithTimeout(ctx, callTimeout)
	defer cancel()
	cmd := command.Cmd{Program: "gh", Args: []string{"api", "--hostname", g.host, "--method", method, path}, Env: quietly}
	if body != nil {
		data, err := json.Marshal(body)
		if err != nil {
			return err
		}
		cmd.Args, cmd.Stdin = append(cmd.Args, "--input", "-"), bytes.NewReader(data)
	}
	var out, problem bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &problem
	err := g.stream.Stream(limited, cmd)
	switch {
	case ctx.Err() != nil:
		return ctx.Err()
	case errors.Is(err, command.ErrNotInstalled):
		return &domain.Error{
			Code: domain.CodePrerequisiteMissing, Message: "The GitHub CLI is needed to open pull requests, and is not installed.",
			NextStep: "Install it from https://cli.github.com and run gh auth login, or open the pull request yourself.", Err: err,
		}
	case err != nil:
		refused := &apiError{cause: err}
		if match := httpStatus.FindStringSubmatch(problem.String()); match != nil {
			refused.Status, _ = strconv.Atoi(match[1])
		}
		refused.explain(out.Bytes())
		const signedOut = 4
		if git.ExitCode(err) == signedOut || refused.Status == 401 {
			return &domain.Error{
				Code: domain.CodeAuthRequired, Message: "You are not signed in to " + g.host + " with the GitHub CLI.",
				NextStep: "Run gh auth login --hostname " + g.host + ", then try again.", Err: err,
			}
		}
		return refused
	}
	if into == nil {
		return nil
	}
	if err := json.Unmarshal(out.Bytes(), into); err != nil {
		return &apiError{Message: "unexpected answer", cause: err}
	}
	return nil
}

// explain adds what GitHub says about a refusal.
func (e *apiError) explain(answer []byte) {
	var refusal struct {
		Message string `json:"message"`
		Errors  []struct {
			Message string `json:"message"`
			// Type and Path are in GraphQL answers, which have no HTTP error status.
			Type string `json:"type"`
			Path []any  `json:"path"`
		} `json:"errors"`
	}
	if json.Unmarshal(answer, &refusal) != nil {
		return
	}
	messages := []string{}
	if refusal.Message != "" {
		messages = append(messages, refusal.Message)
	}
	for _, problem := range refusal.Errors {
		if problem.Message != "" {
			messages = append(messages, problem.Message)
		}
		if problem.Type == "NOT_FOUND" {
			e.Status, e.noPullRequest = 404, slices.Contains(problem.Path, any("pullRequest"))
		}
	}
	e.Message = strings.TrimRight(strings.Join(messages, ": "), ".")
}

// readError explains a failed read.
func (g github) readError(err error) error {
	var refused *apiError
	if !errors.As(err, &refused) {
		return err
	}
	if refused.Status == 404 || refused.Status == 403 {
		return &domain.Error{
			Code: domain.CodePermissionDenied, Message: "Your GitHub CLI login cannot use " + g.String() + ".",
			NextStep: "Check the account with gh auth status. Switch with gh auth switch if it is the wrong one.", Err: err,
		}
	}
	return &domain.Error{Code: domain.CodeRemoteUnreachable, Message: "GitHub could not be asked about " + g.String() + ".", NextStep: "Try again in a moment.", Err: err}
}

type openPullRequest struct {
	Number int    `json:"number"`
	Title  string `json:"title"`
}

// findOpen returns the open pull request between two branches, or a zero value.
func (g github) findOpen(ctx context.Context, from, into string) (openPullRequest, error) {
	query := url.Values{"state": {"open"}, "head": {g.owner + ":" + from}, "base": {into}}
	var all []openPullRequest
	if err := g.call(ctx, "GET", g.path("pulls?"+query.Encode()), nil, &all); err != nil {
		return openPullRequest{}, g.readError(err)
	}
	if len(all) == 0 {
		return openPullRequest{}, nil
	}
	return all[0], nil
}

// open returns the number of the new pull request.
func (g github) open(ctx context.Context, s domain.OpenPullRequestSubject) (int, error) {
	var opened openPullRequest
	err := g.call(ctx, "POST", g.path("pulls"), map[string]string{
		"title": s.Title, "body": s.Body, "head": s.SourceBranch, "base": s.DeploymentBranch,
	}, &opened)
	if err == nil && opened.Number > 0 {
		return opened.Number, nil
	}
	if ctx.Err() != nil {
		return 0, ctx.Err()
	}
	// The answer may have been lost after GitHub opened it.
	if existing, findErr := g.findOpen(ctx, s.SourceBranch, s.DeploymentBranch); findErr == nil && existing.Number > 0 {
		return existing.Number, nil
	}
	message := "Branch " + s.SourceBranch + " was pushed, but the pull request could not be opened."
	var refused *apiError
	if errors.As(err, &refused) && refused.Message != "" {
		message += " GitHub says: " + refused.Message + "."
	}
	return 0, &domain.Error{
		Code: domain.CodePullRequestFailed, Message: message,
		NextStep: "Open it yourself at https://" + g.String() + "/compare/" + url.PathEscape(s.DeploymentBranch) + "..." + url.PathEscape(s.SourceBranch) +
			"?expand=1\nAfter it is merged, run getspin deploy again.", Err: err,
	}
}

// merge names the approved commit, so GitHub refuses if there is a newer one.
func (g github) merge(ctx context.Context, in engine.MergePullRequestInput) error {
	return g.call(ctx, "PUT", g.path("pulls/"+itoa(in.Number)+"/merge"), map[string]string{
		"sha": string(in.HeadSHA), "merge_method": string(in.Method),
	}, nil)
}

func mergeError(number int, err error) error {
	var refused *apiError
	if !errors.As(err, &refused) {
		return err
	}
	if refused.Status == 409 {
		return changedHead(number)
	}
	return blocked(number, "GitHub says: "+cmp.Or(refused.Message, "nothing about the reason")+".")
}
