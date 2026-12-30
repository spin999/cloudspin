package pullrequest_test

import (
	"context"
	"encoding/json/v2"
	"fmt"
	"net/url"
	"slices"
	"strings"
	"testing"

	"getspin/internal/command"
)

// fakeGitHub answers gh like GitHub does, for one repository whose content is a real bare
// repository. It passes every other program on.
type fakeGitHub struct {
	t      *testing.T
	remote string
	pulls  []*pull

	permission string
	methods    []string
	review     string
	mergeState string
	draft      bool
	// checks are the check runs and statuses of the newest commit.
	checks []map[string]any
	// reject answers the next matching request, such as "PUT", with a status and message.
	reject map[string]rejection
	// signedOut makes gh fail as it does without a login, and missing as if it is absent.
	signedOut, missing bool
	// beforeMerge runs after the checks and right before the merge.
	beforeMerge func()
	calls       []string
}

type rejection struct {
	status  int
	message string
	// after means that GitHub did what was asked, but the answer was lost.
	after bool
}

type pull struct {
	number                  int
	title, body, head, base string
	state                   string
	closedHead              string
}

func (g *fakeGitHub) git(args ...string) string { return gitIn(g.t, g.remote, args...) }

func (g *fakeGitHub) head(p *pull) string {
	if p.state != "OPEN" {
		return p.closedHead
	}
	return g.git("rev-parse", "refs/heads/"+p.head)
}

func (g *fakeGitHub) Stream(ctx context.Context, cmd command.Cmd) error {
	if cmd.Program != "gh" {
		return command.Exec{}.Stream(ctx, cmd)
	}
	switch {
	case g.missing:
		return command.ErrNotInstalled
	case g.signedOut:
		return &command.ExitError{Program: "gh", Code: 4}
	case cmd.Args[0] == "auth":
		return &command.ExitError{Program: "gh", Code: 1}
	}
	if !slices.Equal(cmd.Args[:4], []string{"api", "--hostname", "github.com", "--method"}) {
		g.t.Errorf("unexpected gh command: %v", cmd.Args)
	}
	method, address := cmd.Args[4], cmd.Args[5]
	g.calls = append(g.calls, method+" "+address)
	var body map[string]any
	if cmd.Stdin != nil {
		if err := json.UnmarshalRead(cmd.Stdin, &body); err != nil {
			g.t.Error(err)
		}
	}
	key := method
	if address == "graphql" {
		key = address
	}
	r, rejected := g.reject[key]
	delete(g.reject, key)
	if rejected && !r.after {
		return refuse(cmd, r.status, r.message)
	}
	answer, status, message := g.answer(method, address, body)
	if rejected {
		return refuse(cmd, r.status, r.message)
	}
	if status != 0 {
		return refuse(cmd, status, message)
	}
	return json.MarshalWrite(cmd.Stdout, answer)
}

func refuse(cmd command.Cmd, status int, message string) error {
	if status > 0 {
		fmt.Fprintf(cmd.Stdout, `{"message":%q,"status":"%d"}`, message, status)
		fmt.Fprintf(cmd.Stderr, "gh: %s (HTTP %d)\n", message, status)
	}
	return &command.ExitError{Program: "gh", Code: 1}
}

func (g *fakeGitHub) answer(method, address string, body map[string]any) (answer any, status int, message string) {
	path, query, _ := strings.Cut(address, "?")
	switch {
	case address == "graphql":
		return g.status(body["variables"].(map[string]any)), 0, ""
	case method == "GET" && path == "repos/acme/app/pulls":
		want, _ := url.ParseQuery(query)
		found := []map[string]any{}
		for _, p := range g.pulls {
			if p.state == "OPEN" && want.Get("head") == "acme:"+p.head && want.Get("base") == p.base {
				found = append(found, map[string]any{"number": p.number, "title": p.title})
			}
		}
		return found, 0, ""
	case method == "POST" && path == "repos/acme/app/pulls":
		text := func(name string) string { s, _ := body[name].(string); return s }
		return map[string]any{"number": g.open(text("title"), text("body"), text("head"), text("base")).number}, 0, ""
	case method == "PUT":
		var number int
		if _, err := fmt.Sscanf(path, "repos/acme/app/pulls/%d/merge", &number); err != nil {
			g.t.Error(err)
		}
		if g.beforeMerge != nil {
			g.beforeMerge()
		}
		p := g.pulls[number-1]
		if body["sha"] != g.head(p) {
			return nil, 409, "Head branch was modified. Review and try the merge again."
		}
		g.merge(p, body["merge_method"].(string))
		return map[string]any{"merged": true}, 0, ""
	}
	g.t.Errorf("unexpected request: %s %s", method, address)
	return nil, 500, ""
}

func (g *fakeGitHub) open(title, body, head, base string) *pull {
	p := &pull{number: len(g.pulls) + 1, title: title, body: body, head: head, base: base, state: "OPEN"}
	g.pulls = append(g.pulls, p)
	return p
}

// merge does on the server what the button on GitHub does.
func (g *fakeGitHub) merge(p *pull, method string) {
	head, base := g.head(p), "refs/heads/"+p.base
	p.closedHead = head
	tree, err := tryGit(g.remote, "merge-tree", "--write-tree", base, head)
	if err != nil {
		g.t.Fatalf("merging: %v %s", err, tree)
	}
	parents := []string{"-p", g.git("rev-parse", base)}
	switch method {
	case "merge":
		parents = append(parents, "-p", head)
	case "rebase":
		// The test has one commit, for which rebase and squash make the same tree.
	}
	commit := g.git(append([]string{"commit-tree", tree, "-m", p.title + " by " + method}, parents...)...)
	g.git("update-ref", base, commit)
	p.state = "MERGED"
}

func (g *fakeGitHub) status(variables map[string]any) any {
	repository := map[string]any{
		"viewerPermission": g.permission, "mergeCommitAllowed": slices.Contains(g.methods, "merge"),
		"squashMergeAllowed": slices.Contains(g.methods, "squash"), "rebaseMergeAllowed": slices.Contains(g.methods, "rebase"), "pullRequest": nil,
	}
	number := int(variables["number"].(float64))
	if variables["owner"] == "acme" && variables["name"] == "app" && number <= len(g.pulls) {
		p := g.pulls[number-1]
		mergeable, state := "MERGEABLE", g.mergeState
		if p.state == "OPEN" {
			if _, err := tryGit(g.remote, "merge-tree", "--write-tree", "refs/heads/"+p.base, g.head(p)); err != nil {
				mergeable, state = "CONFLICTING", "DIRTY"
			}
		}
		var rollup, review any
		if len(g.checks) > 0 {
			rollup = map[string]any{"state": "PENDING", "contexts": map[string]any{"pageInfo": map[string]any{"hasNextPage": false}, "nodes": g.checks}}
		}
		if g.review != "" {
			review = g.review
		}
		repository["pullRequest"] = map[string]any{
			"number": p.number, "url": fmt.Sprintf("https://github.com/acme/app/pull/%d", p.number), "state": p.state, "isDraft": g.draft,
			"headRefName": p.head, "headRefOid": g.head(p), "baseRefName": p.base, "mergeable": mergeable, "mergeStateStatus": state, "reviewDecision": review,
			"commits": map[string]any{"nodes": []any{map[string]any{"commit": map[string]any{"statusCheckRollup": rollup}}}},
		}
	}
	return map[string]any{"data": map[string]any{"repository": repository}}
}

func checkRun(status, conclusion string, required bool) map[string]any {
	var result any
	if conclusion != "" {
		result = conclusion
	}
	return map[string]any{"__typename": "CheckRun", "status": status, "conclusion": result, "isRequired": required}
}
