package terminal

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"

	"golang.org/x/term"
)

// ErrStopped means that the developer pressed Ctrl+C or closed the terminal instead of
// answering. It must never count as an answer.
var ErrStopped = errors.New("stopped by the developer")

// Choice is one option of a question.
type Choice struct {
	Value string
	Label string
}

// Prompt asks questions at a real terminal. It is not safe for concurrent use.
type Prompt struct {
	in     *os.File
	lines  *bufio.Reader
	out    io.Writer
	secret func(fd int) ([]byte, error)
}

// NewPrompt reads answers from in and writes questions to out.
func NewPrompt(in *os.File, out io.Writer) *Prompt {
	return &Prompt{in: in, lines: bufio.NewReader(in), out: out, secret: term.ReadPassword}
}

// Confirm returns true only for an explicit yes.
func (p *Prompt) Confirm(ctx context.Context, question string) (bool, error) {
	answer, err := p.ask(ctx, question+" [y/N] ")
	answer = strings.ToLower(answer)
	return err == nil && (answer == "y" || answer == "yes"), err
}

// Choose repeats the question until the answer is one of the options.
func (p *Prompt) Choose(ctx context.Context, question string, choices []Choice) (string, error) {
	var menu strings.Builder
	fmt.Fprintln(&menu, question)
	for i, c := range choices {
		fmt.Fprintf(&menu, "  %d. %s\n", i+1, c.Label)
	}
	fmt.Fprintf(&menu, "Choose 1-%d: ", len(choices))
	for {
		answer, err := p.ask(ctx, menu.String())
		if err != nil {
			return "", err
		}
		if n, err := strconv.Atoi(answer); err == nil && n >= 1 && n <= len(choices) {
			return choices[n-1].Value, nil
		}
	}
}

// Text returns initial when the answer is empty.
func (p *Prompt) Text(ctx context.Context, question, initial string) (string, error) {
	if initial != "" {
		question += " (" + initial + ")"
	}
	answer, err := p.ask(ctx, question+": ")
	if err == nil && answer == "" {
		return initial, nil
	}
	return answer, err
}

// Secret reads an answer without showing it.
func (p *Prompt) Secret(ctx context.Context, question string) (string, error) {
	fmt.Fprint(p.out, question+": ")
	fd := int(p.in.Fd())
	// ReadPassword restores the terminal only when it returns, which it does not do when
	// the developer presses Ctrl+C.
	before, err := term.GetState(fd)
	if err != nil {
		return "", err
	}
	answer, err := wait(ctx, func() (string, error) {
		answer, err := p.secret(fd)
		return string(answer), err
	})
	fmt.Fprintln(p.out)
	if err != nil {
		return "", errors.Join(err, term.Restore(fd, before))
	}
	return answer, nil
}

func (p *Prompt) ask(ctx context.Context, question string) (string, error) {
	fmt.Fprint(p.out, question)
	answer, err := wait(ctx, func() (string, error) { return p.lines.ReadString('\n') })
	if err != nil {
		fmt.Fprintln(p.out)
		return "", err
	}
	return strings.TrimSpace(answer), nil
}

// wait returns when read does, or when ctx is cancelled. A blocked terminal read cannot
// be interrupted, so in that case it is abandoned: the process is about to exit.
func wait(ctx context.Context, read func() (string, error)) (string, error) {
	type result struct {
		text string
		err  error
	}
	done := make(chan result, 1)
	go func() {
		text, err := read()
		done <- result{text, err}
	}()
	select {
	case <-ctx.Done():
		return "", ErrStopped
	case r := <-done:
		if errors.Is(r.err, io.EOF) || ctx.Err() != nil {
			return "", ErrStopped
		}
		return r.text, r.err
	}
}
