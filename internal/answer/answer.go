// Package answer lets the dashboard answer a question of another getSpin process, which
// waits for the developer to approve a plan.
//
// The waiting process stays in charge: it listens on a private socket, asks the operating
// system to confirm that a person approves, and acts on the answer itself. The dashboard
// only passes on what the developer pressed.
package answer

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"getspin/internal/domain"
	"getspin/internal/terminal"
)

// Decision is what the developer chose on the dashboard.
type Decision string

const (
	Approve Decision = "approve"
	Cancel  Decision = "cancel"
	// look only asks what can be answered.
	look Decision = "look"
)

const (
	lookLimit    = 500 * time.Millisecond
	messageLimit = 5 * time.Second
	confirmLimit = 2 * time.Minute
	maxMessage   = 4096
)

// Confirm asks the person at this computer to prove that they agree to do something. It
// returns nil only if they did.
type Confirm func(ctx context.Context, what string) error

// Desk is where questions are open. Its folder belongs to this user only.
type Desk struct {
	Dir string
	// Presence returns nil when this computer cannot confirm that a person approves. Then
	// the dashboard can only cancel. The dashboard itself needs no Presence.
	Presence func(ctx context.Context) Confirm
}

// Choices are the answers that a waiting process accepts now.
type Choices struct {
	Waiting bool `json:"waiting"`
	Approve bool `json:"approve"`
}

type message struct {
	Decision Decision `json:"decision"`
}

type reply struct {
	Choices
	Error *domain.ErrorPayload `json:"error,omitzero"`
}

// address covers the hash of the plan, so an answer to one plan never reaches another.
func (d Desk) address(planHash string, simulated bool) string {
	sum := sha256.Sum256(fmt.Appendf(nil, "%t %s", simulated, planHash))
	// Short, because the path of a socket can have only about 100 characters.
	return filepath.Join(d.Dir, hex.EncodeToString(sum[:10])+".sock")
}

// Question is open until it is answered on the dashboard or closed. A nil Question was
// never open.
type Question struct {
	listener net.Listener
	ctx      context.Context
	cancel   context.CancelFunc
	working  sync.WaitGroup
	what     string
	settle   func(Decision) error
	confirm  atomic.Pointer[Confirm]
	asking   atomic.Bool
	answered atomic.Bool
}

// Ask opens a question about plan. It calls settle at most once: with Approve only after
// the person at this computer confirmed it. settle must not call Close.
func (d Desk) Ask(ctx context.Context, plan domain.DeploymentPlan, simulated bool, settle func(Decision) error) (*Question, error) {
	if err := d.prepare(); err != nil {
		return nil, err
	}
	listener, err := listen(d.address(plan.Hash(), simulated))
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, domain.ApprovalLifetime)
	q := &Question{listener: listener, ctx: ctx, cancel: cancel, settle: settle, what: describe(plan, simulated)}
	context.AfterFunc(ctx, func() { listener.Close() })
	if d.Presence != nil {
		q.working.Go(func() {
			if confirm := d.Presence(ctx); confirm != nil {
				q.confirm.Store(&confirm)
			}
		})
	}
	q.working.Go(func() {
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			q.working.Go(func() { q.serve(ctx, conn) })
		}
	})
	return q, nil
}

// describe completes the sentence "getSpin wants to ...".
func describe(plan domain.DeploymentPlan, simulated bool) string {
	text := fmt.Sprintf("deploy %s, commit %s, to AWS account %s in %s", plan.Project, plan.Source.Commit.SHA.Short(), plan.Target.AccountID, plan.Target.Region)
	if simulated {
		text = "simulate: " + text
	}
	return terminal.Clean(text)
}

// Answered reports whether the dashboard answered, or the question was closed.
func (q *Question) Answered() bool { return q.answered.Load() }

// Open reports whether the dashboard can still answer.
func (q *Question) Open() bool { return !q.answered.Load() && q.ctx.Err() == nil }

// Close ends the question. It returns false when the dashboard answered first, and then
// settle has returned.
func (q *Question) Close() bool {
	if q == nil {
		return true
	}
	first := q.answered.CompareAndSwap(false, true)
	q.cancel()
	q.listener.Close()
	q.working.Wait()
	return first
}

func (q *Question) serve(ctx context.Context, conn net.Conn) {
	defer conn.Close()
	_ = conn.SetReadDeadline(time.Now().Add(messageLimit))
	var in message
	if err := receive(conn, &in); err != nil {
		return
	}
	out := reply{Choices: Choices{Waiting: !q.answered.Load(), Approve: q.confirm.Load() != nil}}
	if in.Decision != look {
		if err := q.answer(ctx, in.Decision); err != nil {
			out.Error = new(payload(err))
		}
	}
	_ = conn.SetWriteDeadline(time.Now().Add(messageLimit))
	_ = send(conn, out)
}

func (q *Question) answer(ctx context.Context, decision Decision) error {
	switch decision {
	case Cancel:
	case Approve:
		if err := q.prove(ctx); err != nil {
			return err
		}
	default:
		return domain.Errorf(domain.CodeInvalidInput, "The answer must be approve or cancel.")
	}
	if !q.answered.CompareAndSwap(false, true) {
		return alreadyAnswered()
	}
	return q.settle(decision)
}

func (q *Question) prove(ctx context.Context) error {
	confirm := q.confirm.Load()
	if confirm == nil {
		return domain.Errorf(domain.CodeApprovalMethodNotAllowed, "This computer cannot confirm that it is you. Approve where you started the deployment.")
	}
	if !q.asking.CompareAndSwap(false, true) {
		return domain.Errorf(domain.CodeApprovalRequired, "This computer is already asking you to confirm.")
	}
	defer q.asking.Store(false)
	limited, stop := context.WithTimeout(ctx, confirmLimit)
	defer stop()
	err := (*confirm)(limited, q.what)
	if q.answered.Load() {
		return alreadyAnswered()
	}
	if err != nil {
		return &domain.Error{Code: domain.CodeApprovalDeclined, Message: "You did not confirm it, so nothing was approved.", Err: err}
	}
	return nil
}

func alreadyAnswered() error {
	return domain.Errorf(domain.CodeApprovalUsed, "This was already answered somewhere else.")
}

func payload(err error) domain.ErrorPayload {
	var known *domain.Error
	if !errors.As(err, &known) {
		// Its text may contain anything.
		known = &domain.Error{Code: domain.CodeInternal, Message: "Something unexpected went wrong.", NextStep: "Look where you started the deployment."}
	}
	return known.Payload()
}

// Look reports what can be answered for a plan. Without a waiting process, nothing can.
func (d Desk) Look(planHash string, simulated bool) Choices {
	ctx, cancel := context.WithTimeout(context.Background(), lookLimit)
	defer cancel()
	out, err := d.talk(ctx, planHash, simulated, look)
	if err != nil {
		return Choices{}
	}
	return out.Choices
}

// Send passes the developer's answer on, and returns when the waiting process has acted
// on it. An approval takes as long as the person needs to confirm it.
func (d Desk) Send(ctx context.Context, planHash string, simulated bool, decision Decision) error {
	ctx, cancel := context.WithTimeout(ctx, confirmLimit+messageLimit)
	defer cancel()
	out, err := d.talk(ctx, planHash, simulated, decision)
	if err != nil {
		return &domain.Error{Code: domain.CodeNotFound, Message: "getSpin no longer waits for this answer.", NextStep: "Run getspin deploy again.", Err: err}
	}
	if out.Error != nil {
		return &domain.Error{Code: out.Error.Code, Message: out.Error.Message, NextStep: out.Error.NextStep}
	}
	return nil
}

func (d Desk) talk(ctx context.Context, planHash string, simulated bool, decision Decision) (reply, error) {
	var out reply
	conn, err := new(net.Dialer).DialContext(ctx, "unix", d.address(planHash, simulated))
	if err != nil {
		return out, err
	}
	defer conn.Close()
	defer context.AfterFunc(ctx, func() { conn.Close() })()
	if err := send(conn, message{decision}); err != nil {
		return out, err
	}
	return out, receive(conn, &out)
}

// prepare makes the folder, and refuses one that other users can enter.
func (d Desk) prepare() error {
	if err := os.MkdirAll(d.Dir, 0o700); err != nil {
		return err
	}
	info, err := os.Lstat(d.Dir)
	if err != nil {
		return err
	}
	if !info.IsDir() || info.Mode().Perm()&0o077 != 0 {
		return fmt.Errorf("%s is not a private folder", d.Dir)
	}
	return nil
}

// listen replaces the socket of a process that ended without removing it.
func listen(address string) (net.Listener, error) {
	listener, err := net.Listen("unix", address)
	if !errors.Is(err, syscall.EADDRINUSE) {
		return listener, err
	}
	if conn, dialed := net.DialTimeout("unix", address, lookLimit); dialed == nil {
		conn.Close()
		return nil, err // Another process asks the same question.
	} else if !errors.Is(dialed, syscall.ECONNREFUSED) {
		return nil, err
	}
	if err := os.Remove(address); err != nil {
		return nil, err
	}
	return net.Listen("unix", address)
}

// Messages are single lines of JSON.

func send(w io.Writer, value any) error {
	data, err := json.Marshal(value)
	if err != nil {
		return err
	}
	_, err = w.Write(append(data, '\n'))
	return err
}

func receive(r io.Reader, value any) error {
	line, err := bufio.NewReader(io.LimitReader(r, maxMessage)).ReadBytes('\n')
	if err != nil {
		return err
	}
	return json.Unmarshal(line, value)
}
