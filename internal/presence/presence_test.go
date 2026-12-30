package presence

import (
	"context"
	"errors"
	"os/exec"
	"runtime"
	"slices"
	"strings"
	"testing"
)

type program struct {
	answers []string
	args    [][]string
	err     error
}

func (p *program) Run(_ context.Context, _, name string, args ...string) (string, error) {
	p.args = append(p.args, append([]string{name}, args...))
	out := p.answers[0]
	p.answers = p.answers[1:]
	return out, p.err
}

func TestOnlyAClearYesConfirms(t *testing.T) {
	const what = "deploy it'; do something else"
	for answer, want := range map[string]bool{"yes\n": true, "no\n": false, "": false, "yes, maybe": false} {
		p := &program{answers: []string{"yes\n", answer}}
		confirm := Find(t.Context(), "darwin", p)
		if err := confirm(t.Context(), what); (err == nil) != want {
			t.Errorf("%q: %v", answer, err)
		}
		// The text is an argument, never a part of the script.
		if last := p.args[1]; last[0] != osascript || last[len(last)-1] != what || strings.Contains(script, what) {
			t.Errorf("ran %v", last)
		}
	}
	p := &program{answers: []string{"yes", "yes"}}
	confirm := Find(t.Context(), "darwin", p)
	p.err = errors.New("failed")
	if confirm(t.Context(), what) == nil {
		t.Error("a failed program confirms")
	}
}

func TestComputersThatCannotConfirm(t *testing.T) {
	if Find(t.Context(), "linux", nil) != nil || Find(t.Context(), "darwin", &program{answers: []string{"no"}}) != nil {
		t.Error("it can confirm")
	}
}

// The check shows nothing to the person, so it can run for real.
func TestScriptRuns(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("needs a Mac")
	}
	out, err := exec.CommandContext(t.Context(), osascript, "-l", "JavaScript", "-e", script, "check").CombinedOutput()
	if err != nil || !slices.Contains([]string{"yes", "no"}, strings.TrimSpace(string(out))) {
		t.Errorf("%v: %s", err, out)
	}
}
