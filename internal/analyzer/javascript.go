package analyzer

import (
	"encoding/json/jsontext"
	"encoding/json/v2"
	"regexp"
	"strings"

	"getspin/internal/domain"
)

// This file reads JavaScript as text. It recognizes only plain literals and reports
// everything else as computed, because the analyzer must never run project code or guess.

// endOfString returns the index after the string literal that starts at start, or -1
// when it is not closed. An apostrophe in ordinary text is therefore not a string.
func endOfString(src string, start int) int {
	quote := src[start]
	for i := start + 1; i < len(src); i++ {
		switch {
		case src[i] == '\\':
			i++
		case src[i] == quote:
			return i + 1
		case src[i] == '\n' && quote != '`':
			return -1
		}
	}
	return -1
}

func isQuote(c byte) bool { return c == '"' || c == '\'' || c == '`' }

// stripComments replaces JavaScript comments with a space and leaves strings alone.
func stripComments(src string) string {
	var out strings.Builder
	for i := 0; i < len(src); {
		rest := src[i:]
		switch {
		case isQuote(src[i]):
			end := endOfString(src, i)
			if end < 0 {
				end = i + 1
			}
			out.WriteString(src[i:end])
			i = end
		case strings.HasPrefix(rest, "//"):
			out.WriteByte(' ')
			if end := strings.IndexByte(rest, '\n'); end >= 0 {
				i += end
			} else {
				i = len(src)
			}
		case strings.HasPrefix(rest, "/*") && strings.Contains(rest[2:], "*/"):
			out.WriteByte(' ')
			i += 2 + strings.Index(rest[2:], "*/") + 2
		default:
			out.WriteByte(src[i])
			i++
		}
	}
	return out.String()
}

func removeTrailingCommas(src string) string {
	var out strings.Builder
	for i := 0; i < len(src); {
		if src[i] == '"' {
			if end := endOfString(src, i); end > 0 {
				out.WriteString(src[i:end])
				i = end
				continue
			}
		}
		next := strings.TrimLeft(src[i+1:], " \t\r\n")
		if src[i] != ',' || next == "" || (next[0] != '}' && next[0] != ']') {
			out.WriteByte(src[i])
		}
		i++
	}
	return out.String()
}

// object is a decoded JSON object. Its methods return a zero value for anything missing
// or of another type, because project files cannot be trusted to have the right shape.
type object map[string]any

// parseObject accepts JSON with comments and trailing commas. The error never includes
// the file's content.
func parseObject(text, name string) (object, error) {
	for _, candidate := range []func() string{
		func() string { return text },
		func() string { return removeTrailingCommas(stripComments(text)) },
	} {
		var parsed object
		if json.Unmarshal([]byte(candidate()), &parsed, jsontext.AllowDuplicateNames(true)) == nil && parsed != nil {
			return parsed, nil
		}
	}
	return nil, domain.Errorf(domain.CodeUnsupportedProject, "%s is not a valid JSON object.", name)
}

func (o object) object(key string) object {
	child, _ := o[key].(map[string]any)
	return child
}

func (o object) text(key string) string {
	text, _ := o[key].(string)
	return text
}

// option is the value of a setting in a JavaScript configuration file.
type option struct {
	kind  optionKind
	value string
}

type optionKind int

const (
	optionAbsent optionKind = iota
	optionLiteral
	// optionComputed means the setting exists, but only running the code would tell its value.
	optionComputed
)

// or returns the literal value, or fallback when the setting is absent. It returns ""
// when the value is computed.
func (o option) or(fallback string) string {
	if o.kind == optionAbsent {
		return fallback
	}
	return o.value
}

var afterLiteral = regexp.MustCompile(`^\s*(?:[,}]|as\b|$)`)

// findOption looks for name as an object key anywhere in config. More than one match is
// ambiguous, so it counts as computed.
func findOption(config, name string) option {
	src := stripComments(config)
	found := option{}
	for from := 0; ; {
		at := strings.Index(src[from:], name)
		if at < 0 {
			return found
		}
		start := from + at
		from = start + len(name)
		match, ok := optionAt(src, start, from)
		if !ok {
			continue
		}
		if found.kind != optionAbsent {
			return option{kind: optionComputed}
		}
		found = match
	}
}

// optionAt reads the key at src[start:end] and its value. It reports false when the text
// there is not an object key.
func optionAt(src string, start, end int) (option, bool) {
	if start > 0 && isQuote(src[start-1]) && end < len(src) && src[end] == src[start-1] {
		start, end = start-1, end+1
	}
	partOfName := start > 0 && (isIdentifier(src[start-1]) || src[start-1] == '.') || end < len(src) && isIdentifier(src[end])
	if partOfName {
		return option{}, false
	}
	rest := skipSpace(src[end:])
	if value, ok := strings.CutPrefix(rest, ":"); ok {
		return readValue(skipSpace(value)), true
	}
	if strings.HasPrefix(rest, ",") || strings.HasPrefix(rest, "}") {
		return option{kind: optionComputed}, true // Shorthand: the value is a variable.
	}
	return option{}, false
}

func skipSpace(src string) string { return strings.TrimLeft(src, " \t\r\n") }

// readValue recognizes a plain string. Anything else counts as computed.
func readValue(src string) option {
	computed := option{kind: optionComputed}
	if src == "" || !isQuote(src[0]) {
		return computed
	}
	end := endOfString(src, 0)
	if end <= 0 || !afterLiteral.MatchString(src[end:]) {
		return computed
	}
	value := src[1 : end-1]
	if strings.ContainsAny(value, "\\\n$") {
		return computed
	}
	return option{kind: optionLiteral, value: value}
}

func isIdentifier(c byte) bool {
	return c == '_' || c == '$' || c >= '0' && c <= '9' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z'
}
