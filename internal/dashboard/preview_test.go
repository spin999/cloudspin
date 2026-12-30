package dashboard

import (
	"bytes"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"getspin/internal/domain"
)

// The preview is only useful when it shows what getSpin can really do.
func TestPreviewScenariosArePossible(t *testing.T) {
	shown := map[domain.State]bool{}
	for _, s := range scenarios() {
		if len(s.run.steps) == 0 {
			continue
		}
		runs := s.runs()
		for _, other := range s.others {
			runs = append(runs, other.run)
		}
		for _, r := range runs {
			if first := r.steps[0].state; first != r.operation.InitialState() {
				t.Errorf("%s: starts at %s", s.ID, first)
			}
			for i, step := range r.steps {
				shown[step.state] = true
				if i == 0 {
					continue
				}
				if err := r.operation.CheckTransition(r.steps[i-1].state, step.state); err != nil {
					t.Errorf("%s: %v", s.ID, err)
				}
			}
		}
	}
	for _, state := range []domain.State{
		domain.StateCheckingSource, domain.StateBuilding, domain.StatePlanned, domain.StateApproved, domain.StateProvisioning, domain.StateUploading,
		domain.StateAwaitingDecision, domain.StatePublishing, domain.StateVerifying, domain.StateSucceeded, domain.StateAwaitingMerge, domain.StateNoChange,
		domain.StateCancelled, domain.StateFailed, domain.StateReverted, domain.StateNeedsAttention,
	} {
		if !shown[state] {
			t.Errorf("no scenario shows %s", state)
		}
	}
}

func TestPreviewPlaysADeployment(t *testing.T) {
	s := scenarios()[0]
	loaded := time.Now()
	start := s.projects(loaded, loaded)[0].Deployments[0]
	end := s.projects(loaded, loaded.Add(s.run.length()))[0]
	if start.State != domain.StateCheckingSource || end.Deployments[0].State != domain.StateSucceeded {
		t.Errorf("from %s to %s", start.State, end.Deployments[0].State)
	}
	if len(end.Releases) != 1 || !end.Releases[0].Live {
		t.Errorf("releases = %+v", end.Releases)
	}
}

func TestPreviewShowsEachProjectWithItsOwnDeployment(t *testing.T) {
	loaded := time.Now()
	for _, s := range scenarios() {
		if len(s.run.steps) == 0 {
			continue
		}
		for _, p := range s.projects(loaded, loaded) {
			if len(p.Deployments) == 0 {
				continue
			}
			d, err := s.details(p.ID, p.Deployments[0].ID, 0, loaded, loaded)
			if err != nil {
				t.Errorf("%s, %s: %v", s.ID, p.Name, err)
			} else if last := d.Stages[len(d.Stages)-1].State; last != p.Deployments[0].State {
				t.Errorf("%s, %s: details say %s, the overview says %s", s.ID, p.Name, last, p.Deployments[0].State)
			}
		}
	}
}

func TestPreviewServesTheRealPage(t *testing.T) {
	server := httptest.NewServer(Preview("page"))
	defer server.Close()
	get := func(path, from string) (int, string) {
		t.Helper()
		request, err := http.NewRequest(http.MethodGet, server.URL+path, nil)
		if err != nil {
			t.Fatal(err)
		}
		request.Header.Set("Referer", server.URL+from)
		answer, err := http.DefaultClient.Do(request)
		if err != nil {
			t.Fatal(err)
		}
		defer answer.Body.Close()
		body, err := io.ReadAll(answer.Body)
		if err != nil {
			t.Fatal(err)
		}
		return answer.StatusCode, string(body)
	}
	for _, s := range scenarios() {
		view := "/view/" + s.ID + "/"
		if status, body := get(view, "/"); status != http.StatusOK || !strings.Contains(body, `src="app.js"`) {
			t.Errorf("%s: status %d", s.ID, status)
		}
		if s.answer == answerStopped {
			continue // It closes the connection on purpose.
		}
		want := http.StatusOK
		if s.answer == answerNoKey {
			want = http.StatusUnauthorized
		}
		if status, body := get("/api/overview", view); status != want {
			t.Errorf("%s: status %d: %s", s.ID, status, body)
		}
	}
	if status, _ := get("/view/deployed/%2e%2e/server.go", "/"); status == http.StatusOK {
		t.Error("a file outside the page was served")
	}
}

func TestPreviewIsNotPartOfTheProgram(t *testing.T) {
	file := filepath.Join(t.TempDir(), "getspin")
	if out, err := exec.CommandContext(t.Context(), "go", "build", "-o", file, "getspin/cmd/getspin").CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	program, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	for _, text := range []string{checking.logs[0], deciding.logs[0], earlier()[0].subject, "/preview/scenarios"} {
		if bytes.Contains(program, []byte(text)) {
			t.Errorf("the program contains %q", text)
		}
	}
}
