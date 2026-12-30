package terminal

import (
	"context"
	"errors"
	"io"
	"os"
	"testing"
	"time"
)

func TestUntrustedTextCannotDisguiseItself(t *testing.T) {
	for in, want := range map[string]string{
		"a\x1b[2Kb\nc\u202ed": "a\uFFFD[2Kb c\uFFFDd", "a\rb\tc": "a\uFFFDb\uFFFDc", "\u200bx\u2066\ufeff": "\uFFFDx\uFFFD\uFFFD", "\u009b31m": "\uFFFD31m",
		"héllo 日本 🎉": "héllo 日本 🎉", "bad\xffbyte": "bad\uFFFDbyte",
	} {
		if got := Clean(in); got != want {
			t.Errorf("Clean(%q) = %q, want %q", in, got, want)
		}
	}
	if got, want := CleanBlock("a\r\nb\n\rc"), "    a\n    b\n    \uFFFDc"; got != want {
		t.Errorf("CleanBlock = %q, want %q", got, want)
	}
}

func TestFormatBytes(t *testing.T) {
	for n, want := range map[int64]string{999: "999 B", 1500: "1.5 kB", 2_500_000: "2.5 MB"} {
		if got := FormatBytes(n); got != want {
			t.Errorf("%d: got %s, want %s", n, got, want)
		}
	}
}

func typed(t *testing.T, text string) (*Prompt, *os.File) {
	t.Helper()
	read, write, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = write.Close(); _ = read.Close() })
	if _, err := write.WriteString(text); err != nil {
		t.Fatal(err)
	}
	return NewPrompt(read, io.Discard), write
}

func TestPrompt(t *testing.T) {
	p, end := typed(t, "yes\nY\n\nsure\n9\nx\n2\n\n  hi  \n")
	ctx := t.Context()
	for i, want := range []bool{true, true, false, false} {
		if got, err := p.Confirm(ctx, "?"); got != want || err != nil {
			t.Errorf("answer %d: got %v, %v", i, got, err)
		}
	}
	if got, err := p.Choose(ctx, "?", []Choice{{"a", "A"}, {"b", "B"}}); got != "b" || err != nil {
		t.Errorf("got %q, %v", got, err)
	}
	if got, _ := p.Text(ctx, "?", "initial"); got != "initial" {
		t.Errorf("got %q", got)
	}
	if got, _ := p.Text(ctx, "?", "initial"); got != "hi" {
		t.Errorf("got %q", got)
	}
	// A closed terminal is not an answer, even after a partial line.
	_, _ = end.WriteString("y")
	_ = end.Close()
	if got, err := p.Confirm(ctx, "?"); got || !errors.Is(err, ErrStopped) {
		t.Errorf("got %v, %v", got, err)
	}
}

func TestPromptStopsWhenInterrupted(t *testing.T) {
	p, _ := typed(t, "")
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Millisecond)
	defer cancel()
	if got, err := p.Confirm(ctx, "?"); got || !errors.Is(err, ErrStopped) {
		t.Errorf("got %v, %v", got, err)
	}
}

func TestCancelledQuestionLeavesTheNextAnswerAlone(t *testing.T) {
	p, end := typed(t, "")
	cancelled, cancel := context.WithCancel(t.Context())
	cancel()
	for range 2 {
		if _, err := p.Confirm(cancelled, "first?"); !errors.Is(err, ErrStopped) {
			t.Fatal(err)
		}
	}
	answered := make(chan string, 1)
	go func() {
		text, _ := p.Text(t.Context(), "second?", "")
		answered <- text
	}()
	time.Sleep(20 * time.Millisecond)
	_, _ = end.WriteString("mine\n")
	if got := <-answered; got != "mine" {
		t.Errorf("got %q", got)
	}

	// What was typed for the cancelled question does not answer the next one.
	_, _ = p.Confirm(cancelled, "third?")
	_, _ = end.WriteString("yes\n")
	time.Sleep(50 * time.Millisecond)
	short, stop := context.WithTimeout(t.Context(), 50*time.Millisecond)
	defer stop()
	if agreed, err := p.Confirm(short, "fourth?"); agreed || !errors.Is(err, ErrStopped) {
		t.Errorf("got %v, %v", agreed, err)
	}
}
