package sandbox

import (
	"bytes"
	"strings"
	"sync"
)

const (
	maxLineBytes = 4000
	tailLines    = 30
)

// lineWriter splits a program's output into lines and remembers the last ones. Long
// lines are cut, so that a build cannot make getSpin hold unlimited text.
type lineWriter struct {
	mu      sync.Mutex
	emit    func(string)
	hide    *strings.Replacer
	partial []byte
	last    []string
}

const hidden = "[hidden]"

// newLineWriter returns a writer that calls emit for each line, without secrets.
func newLineWriter(emit func(string), secrets map[string]string) *lineWriter {
	var pairs []string
	for _, value := range secrets {
		if value != "" {
			pairs = append(pairs, value, hidden)
		}
	}
	return &lineWriter{emit: emit, hide: strings.NewReplacer(pairs...)}
}

func (w *lineWriter) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	written := len(p)
	for {
		line, rest, found := bytes.Cut(p, []byte("\n"))
		w.partial = append(w.partial, line[:min(len(line), max(0, maxLineBytes-len(w.partial)))]...)
		if !found {
			return written, nil
		}
		w.end()
		p = rest
	}
}

// flush emits a last line that has no line break.
func (w *lineWriter) flush() {
	w.mu.Lock()
	defer w.mu.Unlock()
	if len(w.partial) > 0 {
		w.end()
	}
}

func (w *lineWriter) end() {
	line := strings.TrimRight(strings.ToValidUTF8(string(w.partial), "\uFFFD"), "\r")
	// A progress bar redraws its line. Only its final state matters.
	if at := strings.LastIndexByte(line, '\r'); at >= 0 {
		line = line[at+1:]
	}
	line = w.hide.Replace(line)
	w.partial = w.partial[:0]
	if w.last = append(w.last, line); len(w.last) > tailLines {
		w.last = w.last[1:]
	}
	w.emit(line)
}

func (w *lineWriter) tail() []string {
	w.mu.Lock()
	defer w.mu.Unlock()
	return append([]string{}, w.last...)
}
