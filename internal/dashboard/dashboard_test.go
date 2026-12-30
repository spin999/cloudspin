package dashboard

import (
	"context"
	"encoding/json/v2"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"getspin/internal/answer"
	"getspin/internal/domain"
	"getspin/internal/state"
)

const testKey = "test-key"

// site is a dashboard over a real state folder.
type site struct {
	t     *testing.T
	store state.Store
	desk  answer.Desk
	port  int
	ended chan error
}

func freePort(t *testing.T) int {
	t.Helper()
	l, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	return l.Addr().(*net.TCPAddr).Port
}

func newStore(t *testing.T) state.Store {
	t.Helper()
	store, err := state.NewStore(filepath.Join(t.TempDir(), "state"))
	if err != nil {
		t.Fatal(err)
	}
	return store
}

func open(t *testing.T, idle time.Duration) *site {
	t.Helper()
	s := &site{t: t, store: newStore(t), port: freePort(t), ended: make(chan error, 1)}
	listeners, err := listen(s.port)
	if err != nil {
		t.Fatal(err)
	}
	if s.desk.Dir, err = os.MkdirTemp("/tmp", "spin"); err != nil { // Sockets need a short path.
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(s.desk.Dir) })
	web := &server{key: testKey, build: "b", version: "v", port: s.port, records: &records{sources: []Source{{Store: s.store}}, answers: s.desk, open: map[string]opened{}}}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { s.ended <- web.serve(ctx, listeners, idle); close(done) }()
	t.Cleanup(func() { cancel(); <-done })
	return s
}

func (s *site) request(method, path, key, host string) (int, string) {
	s.t.Helper()
	req, err := http.NewRequest(method, "http://127.0.0.1:"+strconv.Itoa(s.port)+path, nil)
	if err != nil {
		s.t.Fatal(err)
	}
	if key != "" {
		req.Header.Set("Authorization", "Bearer "+key)
	}
	if host != "" {
		req.Host = host
	}
	res, err := client.Do(req)
	if err != nil {
		s.t.Fatal(err)
	}
	defer res.Body.Close()
	body, err := io.ReadAll(res.Body)
	if err != nil {
		s.t.Fatal(err)
	}
	return res.StatusCode, string(body)
}

func (s *site) get(path string, into any) {
	s.t.Helper()
	status, body := s.request("GET", path, testKey, "")
	if status != http.StatusOK {
		s.t.Fatalf("%s: %d %s", path, status, body)
	}
	if err := json.Unmarshal([]byte(body), into); err != nil {
		s.t.Fatal(err)
	}
}

func TestOnlyTheKeyAndLocalhostOpenTheData(t *testing.T) {
	s := open(t, time.Hour)
	for _, path := range []string{"/api/overview", "/api/deployment?project=x&id=dep_12345678"} {
		for _, key := range []string{"", "wrong", testKey + "x"} {
			if status, _ := s.request("GET", path, key, ""); status != http.StatusUnauthorized {
				t.Errorf("%s with key %q: %d", path, key, status)
			}
		}
	}
	if status, _ := s.request("POST", "/api/stop", "wrong", ""); status != http.StatusUnauthorized {
		t.Errorf("stop with a wrong key: %d", status)
	}
	// A hostile name that points at this computer.
	if status, _ := s.request("GET", "/api/overview", testKey, "evil.example:"+strconv.Itoa(s.port)); status != http.StatusForbidden {
		t.Errorf("foreign host: %d", status)
	}
	for _, path := range []string{"/", "/app.js", "/chart.js", "/glass.js", "/style.css", "/icon.png", "/logo-light.png", "/logo-dark.png", "/familjen-grotesk.woff2"} {
		status, body := s.request("GET", path, "", "")
		if status != http.StatusOK || strings.Contains(body, testKey) {
			t.Errorf("%s: %d", path, status)
		}
	}
}

func TestShowsStagesLogsAndInterruptions(t *testing.T) {
	s := open(t, time.Hour)
	var all overview
	if s.get("/api/overview", &all); len(all.Projects) != 0 {
		t.Fatalf("got %+v", all)
	}

	p, err := s.store.Open(state.Key{AccountID: "123456789012", Project: "shop", Environment: domain.EnvironmentProduction})
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close()
	lock, err := p.Lock(state.Holder{PID: os.Getpid(), Purpose: state.PurposePlan, StartedAt: time.Now()})
	if err != nil {
		t.Fatal(err)
	}
	const id domain.DeploymentID = "dep_12345678"
	now := time.Now()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	must(lock.CreateDeployment(state.Deployment{ID: id, Operation: domain.OperationDeploy, State: domain.StateCheckingSource, StartedAt: now, Branch: "main"}))
	must(lock.Advance(id, domain.StateBuilding, now.Add(time.Second)))
	must(lock.AppendLog(id, domain.StateBuilding, "one\x1b[2J", now))
	must(lock.AppendLog(id, domain.StateBuilding, "two", now))

	s.get("/api/overview", &all)
	if len(all.Projects) != 1 || len(all.Projects[0].Deployments) != 1 {
		t.Fatalf("got %+v", all)
	}
	if d := all.Projects[0].Deployments[0]; d.State != domain.StateBuilding || d.Finished || d.Interrupted {
		t.Errorf("got %+v", d)
	}
	path := "/api/deployment?project=" + all.Projects[0].ID + "&id=" + string(id)
	var one details
	s.get(path, &one)
	if len(one.Stages) != 2 || len(one.Logs) != 2 || strings.Contains(one.Logs[0].Text, "\x1b") {
		t.Errorf("got %+v", one)
	}
	var rest details
	if s.get(path+"&after=1", &rest); len(rest.Logs) != 1 || rest.Logs[0].Text != "two" {
		t.Errorf("got %+v", rest.Logs)
	}
	if status, _ := s.request("GET", "/api/deployment?project=real/123456789012/other&id="+string(id), testKey, ""); status != http.StatusNotFound {
		t.Errorf("unknown project: %d", status)
	}

	// Reading must not have taken the lock, and a deployment without a process is interrupted.
	must(lock.Release())
	if s.get("/api/overview", &all); !all.Projects[0].Deployments[0].Interrupted {
		t.Error("the deployment is not shown as interrupted")
	}
}

func TestStopsOnRequestAndWhenNobodyLooks(t *testing.T) {
	for name, idle := range map[string]time.Duration{"request": time.Hour, "idle": time.Millisecond} {
		s := open(t, idle)
		if name == "request" {
			if status, _ := s.request("POST", "/api/stop", testKey, ""); status != http.StatusOK {
				t.Errorf("stop: %d", status)
			}
		}
		select {
		case err := <-s.ended:
			if err != nil {
				t.Errorf("%s: %v", name, err)
			}
		case <-time.After(5 * time.Second):
			t.Errorf("%s: still running", name)
		}
	}
}

// TestMain lets the test program play the getspin program that Start launches.
func TestMain(m *testing.M) {
	if len(os.Args) == 5 && os.Args[1] == "dashboard" && os.Args[2] == "serve" {
		port, _ := strconv.Atoi(os.Args[4])
		dir, _ := os.Getwd()
		if err := testControl(dir).Serve(context.Background(), port); err != nil {
			os.Stderr.WriteString(err.Error())
			os.Exit(1)
		}
		os.Exit(0)
	}
	os.Exit(m.Run())
}

func testControl(dir string) Control {
	executable, _ := os.Executable()
	return Control{Dir: dir, Version: "test", Executable: executable, Sources: func() ([]Source, error) {
		store, err := state.NewStore(filepath.Join(dir, "state"))
		return []Source{{Store: store}}, err
	}}
}

func TestStartFindsRestartsAndStopsOneDashboard(t *testing.T) {
	c := testControl(t.TempDir())
	ctx := t.Context()
	t.Cleanup(func() { _, _ = c.Stop(context.Background()) })
	if stopped, err := c.Stop(ctx); stopped || err != nil {
		t.Fatalf("stopped nothing: %v, %v", stopped, err)
	}
	port := freePort(t)
	first, started, err := c.Start(ctx, port)
	if err != nil || !started || !strings.HasPrefix(first, "http://localhost:"+strconv.Itoa(port)+"/#key=") {
		t.Fatalf("got %q, %v, %v", first, started, err)
	}
	if again, started, err := c.Start(ctx, 0); again != first || started || err != nil {
		t.Errorf("second start: %q, %v, %v", again, started, err)
	}
	for _, name := range []string{infoFile, logFile, lockFile} {
		if file, err := os.Stat(filepath.Join(c.Dir, name)); err != nil || file.Mode().Perm() != 0o600 {
			t.Errorf("%s: %v, %v", name, file.Mode(), err)
		}
	}

	// A newer getSpin replaces it, and open pages keep their key.
	newer := c
	newer.Version = "newer"
	next, started, err := newer.Start(ctx, port)
	if err != nil || !started || next != first {
		t.Errorf("upgrade: %q, %v, %v", next, started, err)
	}
	if stopped, err := c.Stop(ctx); !stopped || err != nil {
		t.Errorf("stop: %v, %v", stopped, err)
	}
	if stopped, err := c.Stop(ctx); stopped || err != nil {
		t.Errorf("second stop: %v, %v", stopped, err)
	}
}

func TestAnotherProgramOnThePortNeverGetsTheKey(t *testing.T) {
	port := freePort(t)
	l, err := net.Listen("tcp4", "127.0.0.1:"+strconv.Itoa(port))
	if err != nil {
		t.Fatal(err)
	}
	impostor := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "" || strings.Contains(r.URL.String(), testKey) {
			t.Error("the key was sent to another program")
		}
		_, _ = w.Write([]byte(`{"proof":"x","build":"test"}`))
	})}
	go func() { _ = impostor.Serve(l) }()
	defer impostor.Close()

	c := testControl(t.TempDir())
	if err := c.save(info{Key: testKey, Port: port}); err != nil {
		t.Fatal(err)
	}
	if stopped, err := c.Stop(t.Context()); stopped || err != nil {
		t.Errorf("got %v, %v", stopped, err)
	}
	if _, _, err := c.Start(t.Context(), port); !domain.HasCode(err, domain.CodeInvalidInput) {
		t.Errorf("a taken port: %v", err)
	}
}

func TestAKeyThatOthersCouldReadIsReplaced(t *testing.T) {
	c := testControl(t.TempDir())
	if err := c.save(info{Key: testKey, Port: 1}); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(filepath.Join(c.Dir, infoFile), 0o644); err != nil {
		t.Fatal(err)
	}
	if saved, found, err := c.load(); found || saved.Key != "" || err != nil {
		t.Errorf("got %+v, %v, %v", saved, found, err)
	}
}

func TestComparesOnlyWithEarlierSuccesses(t *testing.T) {
	p, err := newStore(t).Open(state.Key{AccountID: "123456789012", Project: "shop", Environment: domain.EnvironmentProduction})
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close()
	lock, err := p.Lock(state.Holder{PID: os.Getpid(), Purpose: state.PurposePlan, StartedAt: time.Now()})
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Release()
	start := time.Now().Add(-time.Hour)
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	deploy := func(id domain.DeploymentID, after time.Duration, release domain.ReleaseID) {
		t.Helper()
		at := start.Add(after)
		must(lock.CreateDeployment(state.Deployment{ID: id, Operation: domain.OperationDeploy, State: domain.StateCheckingSource, StartedAt: at, Branch: "main"}))
		if release == "" {
			must(lock.Advance(id, domain.StateFailed, at))
			return
		}
		for _, next := range []domain.State{domain.StatePlanned, domain.StateApproved, domain.StateUploading, domain.StatePublishing, domain.StateVerifying} {
			must(lock.Advance(id, next, at))
		}
		must(lock.SaveRelease(state.Release{Release: domain.Release{ReleaseID: release, DeploymentID: id, Branch: "main", PublishedAt: at}, VerifiedAt: at}))
		must(lock.Succeed(id, release, at))
	}
	deploy("dep_11111111", 0, "rel_11111111")
	deploy("dep_22222222", time.Minute, "")
	deploy("dep_33333333", 2*time.Minute, "rel_33333333")
	deploy("dep_44444444", 3*time.Minute, "rel_44444444")

	middle, err := p.Deployment("dep_33333333")
	if err != nil {
		t.Fatal(err)
	}
	earlier, err := earlierStages(p, middle)
	if err != nil {
		t.Fatal(err)
	}
	if len(earlier) != 1 || !earlier[0][0].EnteredAt.Equal(start) || earlier[0][len(earlier[0])-1].State != domain.StateSucceeded {
		t.Errorf("got %+v, want only the first deployment", earlier)
	}
}

func TestSaysWhatADeploymentWithoutAProcessNeeds(t *testing.T) {
	store := newStore(t)
	p, err := store.Open(state.Key{AccountID: "123456789012", Project: "shop", Environment: domain.EnvironmentProduction})
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	lock, err := p.Lock(state.Holder{PID: os.Getpid(), Purpose: state.PurposeDeploy, StartedAt: time.Now()})
	must(err)
	start := time.Now().Add(-time.Hour)
	create := func(id domain.DeploymentID, after time.Duration, states ...domain.State) {
		t.Helper()
		at := start.Add(after)
		must(lock.CreateDeployment(state.Deployment{ID: id, Operation: domain.OperationDeploy, State: domain.StateCheckingSource, StartedAt: at}))
		for _, next := range states {
			must(lock.Advance(id, next, at))
		}
	}
	// The older plan is carried out while a newer one waits.
	create("dep_11111111", 0, domain.StateBuilding, domain.StatePlanned, domain.StateApproved, domain.StateUploading)
	create("dep_22222222", time.Minute, domain.StateBuilding, domain.StatePlanned)
	r := &records{sources: []Source{{Store: store}}, open: map[string]opened{}}
	defer r.close()
	look := func() (newer, older deployment) {
		t.Helper()
		all, err := r.overview()
		must(err)
		if len(all) != 1 || all[0].Problem != "" || len(all[0].Deployments) != 2 {
			t.Fatalf("got %+v", all)
		}
		return all[0].Deployments[0], all[0].Deployments[1]
	}
	if newer, older := look(); newer.Interrupted || older.Interrupted || older.Unsettled {
		t.Errorf("while it runs: %+v, %+v", newer, older)
	}
	must(lock.Release())
	if newer, older := look(); newer.Interrupted || !older.Interrupted || older.Unsettled {
		t.Errorf("stopped before the site changed: %+v, %+v", newer, older)
	}
	if lock, err = p.Lock(state.Holder{PID: os.Getpid(), Purpose: state.PurposeDeploy, StartedAt: time.Now()}); err != nil {
		t.Fatal(err)
	}
	must(lock.Advance("dep_11111111", domain.StatePublishing, time.Now()))
	must(lock.Release())
	if _, older := look(); !older.Interrupted || !older.Unsettled {
		t.Errorf("stopped while publishing: %+v", older)
	}
}

func (s *site) answer(key, body string) (int, string) {
	s.t.Helper()
	req, err := http.NewRequest("POST", "http://127.0.0.1:"+strconv.Itoa(s.port)+"/api/answer", strings.NewReader(body))
	if err != nil {
		s.t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+key)
	res, err := client.Do(req)
	if err != nil {
		s.t.Fatal(err)
	}
	defer res.Body.Close()
	text, err := io.ReadAll(res.Body)
	if err != nil {
		s.t.Fatal(err)
	}
	return res.StatusCode, string(text)
}

func TestPassesAnAnswerOn(t *testing.T) {
	s := open(t, time.Hour)
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	data, err := os.ReadFile("../../testdata/plan.json")
	must(err)
	var plan domain.DeploymentPlan
	must(json.Unmarshal(data, &plan))
	p, err := s.store.Open(state.Key{AccountID: plan.Target.AccountID, Project: plan.Project, Environment: plan.Environment})
	must(err)
	defer p.Close()
	lock, err := p.Lock(state.Holder{PID: os.Getpid(), Purpose: state.PurposePlan, StartedAt: time.Now()})
	must(err)
	const id = domain.DeploymentID("dep_12345678")
	now := time.Now()
	d := state.Deployment{ID: id, Operation: domain.OperationDeploy, State: domain.StateCheckingSource, StartedAt: now, PlanID: plan.PlanID}
	must(lock.CreateDeployment(d))
	must(lock.SavePlan(state.SavedPlan{Plan: plan, DeploymentID: id, Hash: plan.Hash(), ExpiresAt: now.Add(time.Hour)}))
	must(lock.Advance(id, domain.StateBuilding, now))
	must(lock.Advance(id, domain.StatePlanned, now))
	must(lock.Release())

	choices := func() answer.Choices {
		t.Helper()
		var all overview
		s.get("/api/overview", &all)
		return all.Projects[0].Deployments[0].Choices
	}
	if c := choices(); c.Waiting || c.Approve {
		t.Errorf("nobody waits, but %+v", c)
	}
	project := "real/" + plan.Target.AccountID + "/" + plan.Project
	var one details
	s.get("/api/deployment?project="+project+"&id="+string(id), &one)
	if one.Plan == nil || one.Plan.Hash != plan.Hash() || len(one.Plan.Full.Rows) == 0 {
		t.Fatalf("plan = %+v", one.Plan)
	}
	body := func(hash, decision string) string {
		return `{"project":"` + project + `","deployment":"` + string(id) + `","planHash":"` + hash + `","decision":"` + decision + `"}`
	}
	if status, text := s.answer(testKey, body(plan.Hash(), "approve")); status != http.StatusNotFound {
		t.Errorf("nobody waits: %d %s", status, text)
	}

	person := false
	waiting := answer.Desk{Dir: s.desk.Dir, Presence: func(context.Context) answer.Confirm {
		return func(context.Context, string) error {
			if !person {
				return io.EOF
			}
			return nil
		}
	}}
	var got []answer.Decision
	question, err := waiting.Ask(t.Context(), plan, false, func(d answer.Decision) error { got = append(got, d); return nil })
	must(err)
	defer question.Close()
	for i := 0; !choices().Approve; i++ {
		if i > 200 {
			t.Fatal("approving is never offered")
		}
		time.Sleep(5 * time.Millisecond)
	}
	for name, try := range map[string]struct {
		key, body string
		status    int
	}{
		"without the key":     {"wrong", body(plan.Hash(), "approve"), http.StatusUnauthorized},
		"another plan":        {testKey, body(strings.Repeat("0", 64), "approve"), http.StatusConflict},
		"without the person":  {testKey, body(plan.Hash(), "approve"), http.StatusConflict},
		"unknown answer":      {testKey, body(plan.Hash(), "look"), http.StatusConflict},
		"claims to be proven": {testKey, `{"approved":true}`, http.StatusConflict},
	} {
		if status, text := s.answer(try.key, try.body); status != try.status || len(got) != 0 {
			t.Errorf("%s: %d %s, settled %v", name, status, text, got)
		}
	}
	person = true
	if status, text := s.answer(testKey, body(plan.Hash(), "approve")); status != http.StatusOK || len(got) != 1 || got[0] != answer.Approve {
		t.Errorf("approve: %d %s, settled %v", status, text, got)
	}
	if status, _ := s.answer(testKey, body(plan.Hash(), "cancel")); status == http.StatusOK {
		t.Error("a second answer was accepted")
	}
}
