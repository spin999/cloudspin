package state

import (
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"getspin/internal/domain"
)

func TestLogsPaging(t *testing.T) {
	p, l := lockProject(t)
	newDeployment(t, l, "dep_abc123", domain.OperationDeploy, t0)
	for _, text := range []string{"a", "b", "c", "d", "e"} {
		if err := l.AppendLog("dep_abc123", domain.StateBuilding, text, t0); err != nil {
			t.Fatal(err)
		}
	}
	for _, c := range []struct {
		after int64
		limit int
		want  []int64
	}{{0, 2, []int64{1, 2}}, {2, 10, []int64{3, 4, 5}}, {5, 10, nil}} {
		lines, err := p.Logs("dep_abc123", c.after, c.limit)
		if err != nil {
			t.Fatal(err)
		}
		var got []int64
		for _, line := range lines {
			got = append(got, line.Seq)
		}
		if len(got) != len(c.want) || (len(got) > 0 && (got[0] != c.want[0] || got[len(got)-1] != c.want[len(c.want)-1])) {
			t.Errorf("after %d limit %d: got %v, want %v", c.after, c.limit, got, c.want)
		}
	}
	lines, _ := p.Logs("dep_abc123", 0, 1)
	if lines[0].Text != "a" || lines[0].Stage != domain.StateBuilding || !lines[0].At.Equal(t0) {
		t.Fatalf("got %+v", lines[0])
	}
}

func TestLogLineCut(t *testing.T) {
	p, l := lockProject(t)
	newDeployment(t, l, "dep_abc123", domain.OperationDeploy, t0)
	if err := l.AppendLog("dep_abc123", domain.StateBuilding, strings.Repeat("é", 2500), t0); err != nil {
		t.Fatal(err)
	}
	lines, _ := p.Logs("dep_abc123", 0, 10)
	text := lines[0].Text
	if len(text) > maxLogLine+6 || !utf8.ValidString(text) || !strings.HasSuffix(text, " [cut]") {
		t.Fatalf("length %d, suffix %q", len(text), text[len(text)-8:])
	}
}

func TestLogsLimit(t *testing.T) {
	p, _ := openProject(t)
	for _, limit := range []int{0, 501} {
		_, err := p.Logs("dep_abc123", 0, limit)
		wantCode(t, err, domain.CodeInvalidInput)
	}
}

func TestAuditAppends(t *testing.T) {
	p, l := lockProject(t)
	if err := l.Audit("dep_abc123", AuditPublish, map[string]string{"release": "rel_aaaaaa"}, t0); err != nil {
		t.Fatal(err)
	}
	if err := l.Audit("dep_abc123", AuditRollback, map[string]string{"release": "rel_bbbbbb"}, t0); err != nil {
		t.Fatal(err)
	}
	rows, err := p.db.Query(`SELECT action, details FROM audit ORDER BY seq`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var got []string
	for rows.Next() {
		var action, details string
		if err := rows.Scan(&action, &details); err != nil {
			t.Fatal(err)
		}
		got = append(got, action+" "+details)
	}
	if len(got) != 2 || got[0] != `publish {"release":"rel_aaaaaa"}` || got[1] != `rollback {"release":"rel_bbbbbb"}` {
		t.Fatalf("got %q", got)
	}
	wantCode(t, l.Audit("dep_abc123", "party", nil, t0), domain.CodeInvalidInput)
}

func TestInterruptedLogsCancellation(t *testing.T) {
	p, l := lockProject(t)
	newDeployment(t, l, "dep_build1", domain.OperationDeploy, t0)
	advance(t, l, "dep_build1", t0, domain.StateBuilding)
	if _, err := l.Interrupted(t0.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	lines, _ := p.Logs("dep_build1", 0, 10)
	if len(lines) == 0 || lines[len(lines)-1].Text != cancelledLine {
		t.Fatalf("got %+v", lines)
	}
}
