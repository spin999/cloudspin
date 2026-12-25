// Package secrets recognizes passwords, tokens and keys in text. It finds common kinds
// only: finding nothing does not prove that a text is safe to publish.
package secrets

import (
	"bytes"
	"io"
	"regexp"
	"slices"
)

type pattern struct {
	kind string
	// certain patterns do not match ordinary code, so they can stop a deployment.
	certain bool
	// Every match contains one of these. Looking for them first is much faster.
	hints []string
	expr  *regexp.Regexp
}

var patterns = []pattern{
	// Libraries contain the header alone, so key material must follow it.
	{"a private key", true, []string{"PRIVATE KEY-----"}, regexp.MustCompile(`-----BEGIN [A-Z ]*PRIVATE KEY-----(?:\\r|\\n|\s)*[A-Za-z0-9+/=]{40}`)},
	{"an AWS access key", true, []string{"AKIA", "ASIA"}, regexp.MustCompile(`\b(?:AKIA|ASIA)[A-Z2-7]{16}\b`)},
	{"a GitHub token", true, []string{"ghp_", "gho_", "ghs_", "ghu_", "ghr_", "github_pat_"}, regexp.MustCompile(`\bgh[opsur]_[A-Za-z0-9]{36}|\bgithub_pat_[A-Za-z0-9_]{50}`)},
	{"an npm token", true, []string{"npm_"}, regexp.MustCompile(`\bnpm_[A-Za-z0-9]{36}\b`)},
	{"a Stripe secret key", true, []string{"k_live_"}, regexp.MustCompile(`\b[sr]k_live_[A-Za-z0-9]{16}`)},
	{"an AI provider key", true, []string{"sk-ant-", "sk-proj-"}, regexp.MustCompile(`\bsk-(?:ant|proj)-[A-Za-z0-9_-]{20}`)},
	{"a Slack token", true, []string{"xox"}, regexp.MustCompile(`\bxox[abprs]-[0-9]{8,}-[A-Za-z0-9-]{10}`)},
	{"a password in an address", false, nil, regexp.MustCompile(`://[^/\s:@"'<>]+:[^/\s@"'<>]+@`)},
	{"the start of a secret", false, nil, regexp.MustCompile(`-----BEGIN [A-Z ]*PRIVATE KEY|\b(?:AKIA|ASIA)[A-Z0-9]{16}\b|\bgh[opsur]_[A-Za-z0-9]{20}|\bgithub_pat_|\bsk[-_](?:live|test|proj|ant)[-_]|\bxox[abprs]-`)},
}

// documented is the end of the example keys in the AWS documentation.
var documented = []byte("EXAMPLE")

var secretName = regexp.MustCompile(`(?i)SECRET|TOKEN|PASSWORD|PASSWD|PRIVATE|CREDENTIAL|API_?KEY|ACCESS_?KEY`)

// InVariable reports whether a build variable needs confirmation. Build variables end up
// in public files, so it prefers a needless question to a published secret.
func InVariable(name, value string) bool {
	if secretName.MatchString(name) {
		return true
	}
	for _, p := range patterns {
		if p.expr.MatchString(value) {
			return true
		}
	}
	return false
}

const (
	windowBytes = 1 << 20
	// overlapBytes is longer than any match, so none is missed between two windows.
	overlapBytes = 4 << 10
)

// Scanner looks for secrets in what is written to it, however it is divided.
type Scanner struct {
	known  map[string]string
	window []byte
	found  []string
	seen   map[string]bool
}

var _ io.Writer = (*Scanner)(nil)

// NewScanner returns a scanner for common kinds of secrets, and for the values of known,
// which maps names to secrets.
func NewScanner(known map[string]string) *Scanner {
	return &Scanner{known: known, seen: map[string]bool{}}
}

func (s *Scanner) Write(p []byte) (int, error) {
	s.window = append(s.window, p...)
	if len(s.window) >= windowBytes {
		s.scan()
		s.window = append(s.window[:0], s.window[len(s.window)-overlapBytes:]...)
	}
	return len(p), nil
}

// Found scans the rest and describes each kind of secret once, without its value.
func (s *Scanner) Found() []string {
	s.scan()
	s.window = nil
	return s.found
}

func (s *Scanner) scan() {
	for name, value := range s.known {
		if value != "" && bytes.Contains(s.window, []byte(value)) {
			s.add("the value of " + name)
		}
	}
	for _, p := range patterns {
		if !p.certain || !slices.ContainsFunc(p.hints, func(hint string) bool { return bytes.Contains(s.window, []byte(hint)) }) {
			continue
		}
		for _, match := range p.expr.FindAll(s.window, -1) {
			if !bytes.HasSuffix(match, documented) {
				s.add(p.kind)
			}
		}
	}
}

func (s *Scanner) add(kind string) {
	if !s.seen[kind] {
		s.seen[kind] = true
		s.found = append(s.found, kind)
	}
}
