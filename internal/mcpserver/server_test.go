package mcpserver_test

import (
	"context"
	"encoding/json/v2"
	"fmt"
	"io"
	"os"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"getspin/internal/answer"
	"getspin/internal/domain"
	"getspin/internal/engine"
	"getspin/internal/mcpserver"
	"getspin/internal/simulation"
)

const root = "/work/app"

// developer answers the questions of the client.
type developer struct {
	answer func(p *mcp.ElicitParams) *mcp.ElicitResult
	asked  []string
	// files are the full texts that the questions pointed to.
	files []string
}

func says(action, field string, value any) func(*mcp.ElicitParams) *mcp.ElicitResult {
	return func(*mcp.ElicitParams) *mcp.ElicitResult {
		result := &mcp.ElicitResult{Action: action}
		if field != "" {
			result.Content = map[string]any{field: value}
		}
		return result
	}
}

var yes = says("accept", "approve", true)

type client struct {
	t       *testing.T
	session *mcp.ClientSession
	dev     *developer
}

// connect joins a client to a server. Without dev, the client cannot ask questions.
func connect(t *testing.T, version string, dev *developer, change func(*mcpserver.Options)) client {
	t.Helper()
	sim := simulation.New(simulation.Options{})
	options := mcpserver.Options{Version: "test", Engine: sim, Approvals: sim.Approvals, Root: root}
	if change != nil {
		change(&options)
	}
	details := t.TempDir()
	toClient, toServer := mcp.NewInMemoryTransports()
	if _, err := mcpserver.New(options, details).Connect(t.Context(), toServer, nil); err != nil {
		t.Fatal(err)
	}
	features := &mcp.ClientOptions{}
	if dev != nil {
		features.ElicitationHandler = func(_ context.Context, r *mcp.ElicitRequest) (*mcp.ElicitResult, error) {
			dev.asked = append(dev.asked, r.Params.Message)
			for _, field := range r.Params.RequestedSchema.(map[string]any)["properties"].(map[string]any) {
				name := strings.TrimPrefix(field.(map[string]any)["description"].(string), "Full details: ")
				text, err := os.ReadFile(name)
				if err != nil {
					t.Error(err)
				}
				dev.files = append(dev.files, string(text))
			}
			return dev.answer(r.Params), nil
		}
	}
	session, err := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "1"}, features).Connect(t.Context(), toClient, &mcp.ClientSessionOptions{ProtocolVersion: version})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { session.Close() })
	return client{t, session, dev}
}

// call returns the result as JSON, and whether the tool reported an error.
func (c client) call(tool string, arguments map[string]any) (map[string]any, bool) {
	c.t.Helper()
	if arguments == nil {
		arguments = map[string]any{}
	}
	result, err := c.session.CallTool(c.t.Context(), &mcp.CallToolParams{Name: tool, Arguments: arguments})
	if err != nil {
		c.t.Fatalf("%s: %v", tool, err)
	}
	text := result.Content[0].(*mcp.TextContent).Text
	var data map[string]any
	if err := json.Unmarshal([]byte(text), &data); err != nil {
		data = map[string]any{"text": text}
	}
	return data, result.IsError
}

func (c client) ok(tool string, arguments map[string]any) map[string]any {
	c.t.Helper()
	data, failed := c.call(tool, arguments)
	if failed {
		c.t.Fatalf("%s: %v", tool, data)
	}
	return data
}

func (c client) refused(code domain.ErrorCode, tool string, arguments map[string]any) map[string]any {
	c.t.Helper()
	data, failed := c.call(tool, arguments)
	if !failed || data["code"] != string(code) {
		c.t.Fatalf("%s: got %v, want %s", tool, data, code)
	}
	return data
}

func (c client) until(id any, states ...string) map[string]any {
	c.t.Helper()
	for range 50 {
		status := c.ok("get_deployment_status", map[string]any{"deploymentId": id})
		for _, state := range states {
			if status["state"] == state {
				return status
			}
		}
	}
	c.t.Fatalf("%v never reached %v", id, states)
	return nil
}

func (c client) plan() map[string]any {
	c.t.Helper()
	id := c.ok("create_deployment_plan", nil)["deploymentId"]
	return map[string]any{"planId": c.until(id, "PLANNED")["planId"]}
}

func TestDeployWithApprovalInTheClient(t *testing.T) {
	for _, version := range []string{"2025-06-18", "2025-11-25", "2026-07-28"} {
		t.Run(version, func(t *testing.T) {
			c := connect(t, version, &developer{answer: yes}, nil)
			plan := c.plan()
			c.ok("get_deployment_plan", plan)
			if len(c.dev.asked) > 0 {
				t.Fatal("planning asked for approval")
			}
			started := c.ok("start_deployment", plan)
			c.until(started["deploymentId"], "SUCCEEDED")
			if len(c.dev.asked) != 1 {
				t.Fatalf("asked %d times", len(c.dev.asked))
			}
			// Claude Code shows only the first lines.
			top := strings.Join(strings.SplitN(c.dev.asked[0], "\n", 3)[:2], "\n")
			if want := "Deploy my-frontend to AWS account 123456789012, ap-south-1: commit aaaaaaa of main\n2 infrastructure changes, no cost estimate"; !strings.HasPrefix(top, want) {
				t.Errorf("the first lines are:\n%s", top)
			}
			if !strings.Contains(c.dev.asked[0], strings.TrimSpace(c.dev.files[0])) {
				t.Errorf("the file differs from the question:\n%s", c.dev.files[0])
			}
			for _, part := range []string{"123456789012", "ap-south-1", "aws_s3_bucket"} {
				if !strings.Contains(c.dev.asked[0], part) {
					t.Errorf("the question does not show %q:\n%s", part, c.dev.asked[0])
				}
			}
		})
	}
}

func TestOnlyAClearYesApproves(t *testing.T) {
	for name, answer := range map[string]func(*mcp.ElicitParams) *mcp.ElicitResult{
		"decline": says("decline", "", nil), "cancel": says("cancel", "", nil), "unticked": says("accept", "approve", false),
	} {
		t.Run(name, func(t *testing.T) {
			c := connect(t, "", &developer{answer: answer}, nil)
			plan := c.plan()
			c.refused(domain.CodeApprovalDeclined, "start_deployment", plan)
			// Nothing was recorded that a later call could use.
			c.refused(domain.CodeApprovalDeclined, "start_deployment", plan)
			if len(c.dev.asked) != 2 {
				t.Errorf("asked %d times", len(c.dev.asked))
			}
		})
	}
}

func TestDestroyNeedsTheProjectName(t *testing.T) {
	live := func(o *mcpserver.Options) {
		sim := simulation.New(simulation.Options{Plan: new(simulation.SampleReleasePlan())})
		o.Engine, o.Approvals = sim, sim.Approvals
	}
	for value, code := range map[string]domain.ErrorCode{"yes": domain.CodeApprovalDeclined, "my-frontend": ""} {
		c := connect(t, "", &developer{answer: says("accept", "project", value)}, live)
		if code != "" {
			c.refused(code, "destroy_project_resources", nil)
		} else {
			c.ok("destroy_project_resources", nil)
		}
		if !strings.Contains(c.dev.asked[0], "PERMANENTLY DELETE my-frontend") {
			t.Errorf("got %s", c.dev.asked[0])
		}
	}
}

func TestClientThatCannotAsk(t *testing.T) {
	c := connect(t, "", nil, nil)
	plan := c.plan()
	e := c.refused(domain.CodeApprovalRequired, "start_deployment", plan)
	if next, _ := e["nextStep"].(string); !regexp.MustCompile(`getspin approve req_\w+`).MatchString(next) {
		t.Errorf("got %v", e)
	}
	c.refused(domain.CodeApprovalRequired, "start_deployment", plan)
}

func TestAnswersThatWereNeverAsked(t *testing.T) {
	c := connect(t, "2026-07-28", &developer{answer: yes}, nil)
	plan := c.plan()
	result, err := c.session.CallTool(t.Context(), &mcp.CallToolParams{
		Name: "start_deployment", Arguments: plan, InputResponses: mcp.InputResponseMap{"req_99999999": yes(nil)},
	})
	if err != nil || !result.IsError || !strings.Contains(result.Content[0].(*mcp.TextContent).Text, "NOT_FOUND") {
		t.Errorf("got %+v, %v", result, err)
	}
	if len(c.dev.asked) > 0 {
		t.Error("the call went on")
	}
}

func TestToolsMatchTheContract(t *testing.T) {
	c := connect(t, "", nil, nil)
	tools := map[string]*mcp.Tool{}
	for tool, err := range c.session.Tools(t.Context(), nil) {
		if err != nil {
			t.Fatal(err)
		}
		tools[tool.Name] = tool
	}
	forbidden := regexp.MustCompile(`(?i)approv|project_?root|passphrase|confirm|force`)
	for _, op := range engine.Operations() {
		if op.Tool == "" {
			continue
		}
		tool := tools[op.Tool]
		if tool == nil {
			t.Errorf("%s is missing", op.Tool)
			continue
		}
		delete(tools, op.Tool)
		if tool.Annotations.ReadOnlyHint != (op.Access == engine.AccessRead) || *tool.Annotations.DestructiveHint != (op.Access == engine.AccessDestructive) {
			t.Errorf("%s has the wrong hints", op.Tool)
		}
		properties, _ := tool.InputSchema.(map[string]any)["properties"].(map[string]any)
		for name := range properties {
			if forbidden.MatchString(name) {
				t.Errorf("%s must not have the input %s", op.Tool, name)
			}
		}
		if tool.OutputSchema == nil {
			t.Errorf("%s has no output schema", op.Tool)
		}
	}
	for name := range tools {
		t.Errorf("%s is not in the contract", name)
	}
	if len(c.session.InitializeResult().Instructions) > 4096 {
		t.Error("Claude Code would cut the instructions")
	}
	if data, failed := c.call("start_deployment", map[string]any{"planId": "plan_x", "approved": true}); !failed {
		t.Errorf("an invented argument was accepted: %v", data)
	}
}

func TestEveryReadToolAnswers(t *testing.T) {
	c := connect(t, "", &developer{answer: yes}, nil)
	for _, tool := range []string{"analyze_project", "list_cloud_providers", "check_cloud_auth", "check_source", "list_releases"} {
		c.ok(tool, nil)
	}
	pr := c.ok("open_pull_request", map[string]any{"files": []string{"a"}, "commitMessage": "m", "title": "t"})
	pr = c.ok("get_pull_request_status", map[string]any{"number": pr["number"]})
	merged := c.ok("merge_pull_request", map[string]any{"number": pr["number"], "headSha": pr["headSha"], "method": "squash"})
	if merged["state"] != "merged" || len(c.dev.asked) != 2 {
		t.Errorf("got %v after %d questions", merged, len(c.dev.asked))
	}
	c.refused(domain.CodeInvalidInput, "resolve_branch_move", map[string]any{"deploymentId": "dep_00000001", "decision": "whatever"})
}

// noisy returns logs like a hostile build could print them, and an unexpected error.
type noisy struct{ engine.Engine }

func (noisy) DeploymentLogs(context.Context, engine.LogsInput) (engine.Logs, error) {
	return engine.Logs{Lines: []engine.LogLine{{Text: "\x1b[2J" + strings.Repeat("é", 5000)}}}, nil
}

func (noisy) CheckCloudAuth(context.Context, string) (engine.CloudAuth, error) {
	return engine.CloudAuth{}, fmt.Errorf("token hunter2 was refused")
}

func TestOutputIsLimitedAndSafe(t *testing.T) {
	c := connect(t, "", nil, func(o *mcpserver.Options) { o.Engine = noisy{o.Engine} })
	line := c.ok("get_deployment_logs", map[string]any{"deploymentId": "dep_00000001"})["lines"].([]any)[0].(map[string]any)["text"].(string)
	if strings.Contains(line, "\x1b") || len([]rune(line)) > 410 || !strings.HasSuffix(line, "(cut)") {
		t.Errorf("got %d characters: %.40q", len(line), line)
	}
	if e := c.refused(domain.CodeInternal, "check_cloud_auth", nil); strings.Contains(fmt.Sprint(e), "hunter2") {
		t.Errorf("a secret was shown: %v", e)
	}
}

func TestPluginThatDoesNotFit(t *testing.T) {
	for api, want := range map[int]string{mcpserver.PluginAPI + 1: "install the newest getspin", -1: "update the plugin", mcpserver.PluginAPI: "Usual order"} {
		c := connect(t, "", nil, func(o *mcpserver.Options) { o.PluginAPI = api })
		if got := c.session.InitializeResult().Instructions; !strings.Contains(got, want) {
			t.Errorf("%d: got %q", api, got)
		}
		tools := 0
		for range c.session.Tools(t.Context(), nil) {
			tools++
		}
		if api != mcpserver.PluginAPI && tools > 1 {
			t.Errorf("%d: %d tools are offered", api, tools)
		}
	}
}

func TestSimulationIsAnnounced(t *testing.T) {
	c := connect(t, "", &developer{answer: yes}, func(o *mcpserver.Options) { o.Simulated = true })
	c.ok("start_deployment", c.plan())
	if !strings.HasPrefix(c.session.InitializeResult().Instructions, "SIMULATION") || !strings.HasPrefix(c.dev.asked[0], "SIMULATION") {
		t.Error("the simulation looks real")
	}
}

func TestServeEndsWithItsInput(t *testing.T) {
	sim := simulation.New(simulation.Options{})
	in, writer := io.Pipe()
	writer.Close()
	if err := mcpserver.Serve(t.Context(), mcpserver.Options{Engine: sim, Approvals: sim.Approvals, Root: root}, in, discard{io.Discard}); err != nil {
		t.Error(err)
	}
}

type discard struct{ io.Writer }

func (discard) Close() error { return nil }

func TestGuard(t *testing.T) {
	for command, denied := range map[string]bool{
		"getspin approve req_12345678":                             true,
		"cd app && ./bin/getspin --json approve req_1":             true,
		"getspin deploy --approve-release":                         true,
		"echo '{}' | getspin mcp start":                            true,
		`script -q /dev/null getspin deploy`:                       true,
		`python3 -c 'import pty; pty.spawn(["getspin","deploy"])'`: true,
		"getspin status --json":                                    false,
		"getspin doctor":                                           false,
		"npm run approve":                                          false,
	} {
		event, _ := json.Marshal(map[string]any{"tool_name": "Bash", "tool_input": map[string]any{"command": command}})
		var out strings.Builder
		if err := mcpserver.Guard(strings.NewReader(string(event)), &out); err != nil {
			t.Fatal(err)
		}
		if got := strings.Contains(out.String(), `"permissionDecision":"deny"`); got != denied {
			t.Errorf("%s: denied is %v", command, got)
		}
	}
}

func TestReportsWhatWasStarted(t *testing.T) {
	var started []domain.DeploymentID
	dev := &developer{answer: yes}
	c := connect(t, "2025-11-25", dev, func(o *mcpserver.Options) {
		o.Started = func(_ string, id domain.DeploymentID) { started = append(started, id) }
	})
	c.ok("start_deployment", c.plan())
	if len(started) != 1 {
		t.Errorf("got %v, want the deployment that was approved, once", started)
	}
}

func newDesk(t *testing.T) *answer.Desk {
	t.Helper()
	dir, err := os.MkdirTemp("/tmp", "spin") // Sockets need a short path.
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	return &answer.Desk{Dir: dir, Presence: func(context.Context) answer.Confirm {
		return func(context.Context, string) error { return nil }
	}}
}

// press answers like the dashboard, as soon as it can.
func press(t *testing.T, desk *answer.Desk, decision answer.Decision) {
	hash := simulation.SamplePlan().Hash()
	for range 400 {
		if c := desk.Look(hash, true); c.Approve {
			if err := desk.Send(context.Background(), hash, true, decision); err != nil {
				t.Error(err)
			}
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Error("no question is open")
}

func TestAnsweringOnTheDashboard(t *testing.T) {
	for decision, clientSays := range map[answer.Decision]func(*mcp.ElicitParams) *mcp.ElicitResult{
		// Whatever the client answers afterwards, the first answer counts.
		answer.Approve: says("decline", "", nil), answer.Cancel: yes,
	} {
		desk := newDesk(t)
		var started []domain.DeploymentID
		dev := &developer{answer: func(p *mcp.ElicitParams) *mcp.ElicitResult {
			press(t, desk, decision)
			return clientSays(p)
		}}
		c := connect(t, "2025-11-25", dev, func(o *mcpserver.Options) {
			o.Answers, o.Simulated = desk, true
			o.Started = func(_ string, id domain.DeploymentID) { started = append(started, id) }
		})
		plan := c.plan()
		if decision == answer.Cancel {
			c.refused(domain.CodeApprovalDeclined, "start_deployment", plan)
			if len(started) != 0 {
				t.Error("a cancelled plan was started")
			}
			continue
		}
		c.until(c.ok("start_deployment", plan)["deploymentId"], "SUCCEEDED")
		if len(started) != 1 {
			t.Errorf("started %v", started)
		}
	}
}

func TestAnsweringInTheClientEndsTheQuestionOnTheDashboard(t *testing.T) {
	desk := newDesk(t)
	c := connect(t, "2025-11-25", &developer{answer: yes}, func(o *mcpserver.Options) { o.Answers, o.Simulated = desk, true })
	c.until(c.ok("start_deployment", c.plan())["deploymentId"], "SUCCEEDED")
	if desk.Look(simulation.SamplePlan().Hash(), true).Waiting {
		t.Error("the dashboard can still answer")
	}
}

// Some clients cannot ask, and their agent calls again after the developer approved.
func TestDashboardAnswersForAClientThatCannotAsk(t *testing.T) {
	for _, decision := range []answer.Decision{answer.Approve, answer.Cancel} {
		desk := newDesk(t)
		c := connect(t, "", nil, func(o *mcpserver.Options) {
			o.Answers, o.Simulated = desk, true
			o.Dashboard = func(context.Context) string { return "http://127.0.0.1:7746/x" }
		})
		plan := c.plan()
		for range 2 { // Asking again must not close the question.
			if e := c.refused(domain.CodeApprovalRequired, "start_deployment", plan); !strings.Contains(fmt.Sprint(e), "http://127.0.0.1:7746/x") {
				t.Errorf("the dashboard is not mentioned: %v", e)
			}
		}
		press(t, desk, decision)
		if decision == answer.Cancel {
			c.refused(domain.CodeApprovalDeclined, "start_deployment", plan)
			continue
		}
		c.until(c.ok("start_deployment", plan)["deploymentId"], "SUCCEEDED")
	}
}

// seen remembers which project the engine was asked about.
type seen struct {
	engine.Engine
	root *string
}

func (s seen) ListReleases(ctx context.Context, root string) ([]domain.Release, error) {
	*s.root = root
	return s.Engine.ListReleases(ctx, root)
}

func TestEveryCallNamesItsProject(t *testing.T) {
	var asked string
	dev := &developer{answer: yes}
	c := connect(t, "", dev, func(o *mcpserver.Options) {
		o.Root, o.FindRoot, o.Engine = "", func(dir string) string { return dir }, seen{o.Engine, &asked}
	})
	for tool, err := range c.session.Tools(t.Context(), nil) {
		if err != nil {
			t.Fatal(err)
		}
		required, _ := tool.InputSchema.(map[string]any)["required"].([]any)
		if !slices.Contains(required, any("projectDir")) {
			t.Errorf("%s does not need a project", tool.Name)
		}
	}
	dir := t.TempDir()
	for _, wrong := range []string{"", "app", "../app", dir + "/missing"} {
		c.refused(domain.CodeInvalidInput, "list_releases", map[string]any{"projectDir": wrong})
	}
	if _, failed := c.call("list_releases", nil); !failed || asked != "" {
		t.Errorf("a call without a project reached %q", asked)
	}
	c.ok("list_releases", map[string]any{"projectDir": dir + "/"})
	if asked != dir {
		t.Errorf("asked about %q, want %q", asked, dir)
	}
	c.ok("open_pull_request", map[string]any{"projectDir": dir, "files": []string{"a"}, "commitMessage": "m", "title": "t"})
	if !strings.Contains(dev.asked[0], "Project folder: "+dir) || !strings.Contains(dev.files[0], "Project folder: "+dir) {
		t.Errorf("the developer does not see the project:\n%s", dev.asked[0])
	}
}
