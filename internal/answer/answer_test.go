package answer

import (
	"context"
	"errors"
	"net"
	"os"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"getspin/internal/domain"
)

var plan = domain.DeploymentPlan{PlanID: "plan_12345678", Project: "shop"}

// newDesk uses a short path, because sockets need one.
func newDesk(t *testing.T, confirm Confirm) Desk {
	t.Helper()
	dir, err := os.MkdirTemp("/tmp", "spin")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	return Desk{Dir: dir, Presence: func(context.Context) Confirm { return confirm }}
}

func agrees(context.Context, string) error { return nil }

func ask(t *testing.T, d Desk, settle func(Decision) error) *Question {
	t.Helper()
	q, err := d.Ask(t.Context(), plan, false, settle)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { q.Close() })
	return q
}

func waitForPresence(t *testing.T, d Desk) {
	t.Helper()
	for range 200 {
		if d.Look(plan.Hash(), false).Approve {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatal("approving is never offered")
}

func TestApprovingNeedsThePerson(t *testing.T) {
	refuse := true
	d := newDesk(t, func(context.Context, string) error {
		if refuse {
			return errors.New("cancelled")
		}
		return nil
	})
	var got []Decision
	q := ask(t, d, func(d Decision) error { got = append(got, d); return nil })
	waitForPresence(t, d)
	if err := d.Send(t.Context(), plan.Hash(), false, Approve); !domain.HasCode(err, domain.CodeApprovalDeclined) || len(got) != 0 {
		t.Fatalf("without the person: %v, %v", err, got)
	}
	refuse = false
	if err := d.Send(t.Context(), plan.Hash(), false, Approve); err != nil {
		t.Fatal(err)
	}
	if q.Close() || len(got) != 1 || got[0] != Approve {
		t.Errorf("got %v", got)
	}
}

func TestComputerThatCannotConfirmOnlyCancels(t *testing.T) {
	d := newDesk(t, nil)
	var got []Decision
	ask(t, d, func(d Decision) error { got = append(got, d); return nil })
	if c := d.Look(plan.Hash(), false); !c.Waiting || c.Approve {
		t.Errorf("choices = %+v", c)
	}
	if err := d.Send(t.Context(), plan.Hash(), false, Approve); !domain.HasCode(err, domain.CodeApprovalMethodNotAllowed) || len(got) != 0 {
		t.Errorf("approve: %v, %v", err, got)
	}
	if err := d.Send(t.Context(), plan.Hash(), false, Cancel); err != nil || len(got) != 1 || got[0] != Cancel {
		t.Errorf("cancel: %v, %v", err, got)
	}
}

func TestOnlyOneAnswerCounts(t *testing.T) {
	d := newDesk(t, agrees)
	for range 20 {
		var settled, accepted atomic.Int32
		q := ask(t, d, func(Decision) error { settled.Add(1); return nil })
		waitForPresence(t, d)
		var all sync.WaitGroup
		for _, decision := range []Decision{Approve, Cancel, Approve, Cancel} {
			all.Go(func() {
				if d.Send(t.Context(), plan.Hash(), false, decision) == nil {
					accepted.Add(1)
				}
			})
		}
		all.Go(func() {
			if q.Close() {
				accepted.Add(1)
				if settled.Load() != 0 {
					t.Error("the terminal and the dashboard both won")
				}
			}
		})
		all.Wait()
		if accepted.Load() != 1 || settled.Load() > 1 {
			t.Fatalf("%d accepted, %d settled", accepted.Load(), settled.Load())
		}
	}
}

func TestAnsweringElsewhereEndsTheConfirmation(t *testing.T) {
	asked := make(chan struct{})
	d := newDesk(t, func(ctx context.Context, _ string) error {
		close(asked)
		<-ctx.Done()
		return nil // Even a late yes must not count.
	})
	q := ask(t, d, func(Decision) error { t.Error("settled"); return nil })
	waitForPresence(t, d)
	sent := make(chan error, 1)
	go func() { sent <- d.Send(context.Background(), plan.Hash(), false, Approve) }()
	<-asked
	if !q.Close() {
		t.Error("the first answer did not count")
	}
	if err := <-sent; !domain.HasCode(err, domain.CodeApprovalUsed) {
		t.Errorf("err = %v", err)
	}
}

func TestAnswersReachOnlyTheirPlan(t *testing.T) {
	d := newDesk(t, agrees)
	ask(t, d, func(Decision) error { t.Error("settled"); return nil })
	changed := plan
	changed.Project = "other"
	for name, err := range map[string]error{
		"changed plan": d.Send(t.Context(), changed.Hash(), false, Cancel),
		"simulation":   d.Send(t.Context(), plan.Hash(), true, Cancel),
	} {
		if !domain.HasCode(err, domain.CodeNotFound) {
			t.Errorf("%s: %v", name, err)
		}
	}
	if err := d.Send(t.Context(), plan.Hash(), false, "yes"); !domain.HasCode(err, domain.CodeInvalidInput) {
		t.Errorf("unknown answer: %v", err)
	}
}

func TestSocketOfAStoppedProcessIsReplaced(t *testing.T) {
	d := newDesk(t, nil)
	left, err := net.Listen("unix", d.address(plan.Hash(), false))
	if err != nil {
		t.Fatal(err)
	}
	left.(*net.UnixListener).SetUnlinkOnClose(false)
	left.Close()
	if d.Look(plan.Hash(), false).Waiting {
		t.Error("a stopped process counts as waiting")
	}
	q := ask(t, d, func(Decision) error { return nil })
	if _, err := d.Ask(t.Context(), plan, false, nil); err == nil {
		t.Error("two processes ask the same question")
	}
	q.Close()
	if d.Look(plan.Hash(), false).Waiting {
		t.Error("a closed question counts as waiting")
	}
}

func TestFolderMustBePrivate(t *testing.T) {
	d := newDesk(t, nil)
	if err := os.Chmod(d.Dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := d.Ask(t.Context(), plan, false, nil); err == nil {
		t.Error("others can enter the folder")
	}
}
