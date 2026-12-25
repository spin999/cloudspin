// Package terminal shows text to the developer and reads their answers.
package terminal

import (
	"fmt"
	"strings"
)

const replacement = '\uFFFD'

// disguising reports characters that can hide or reorder text on screen: control
// characters, zero-width characters and direction overrides. It excludes newlines.
//
// Commit messages, file names and logs are untrusted. Without this check they could
// disguise what the developer is approving.
func disguising(r rune) bool {
	switch {
	case r == '\n':
		return false
	case r < 0x20, r >= 0x7f && r <= 0x9f:
		return true
	case r == 0x061c, r == 0x200b, r == 0x200e, r == 0x200f, r == 0xfeff:
		return true
	}
	return r >= 0x2028 && r <= 0x202e || r >= 0x2066 && r <= 0x2069
}

func replaceDisguising(r rune) rune {
	if disguising(r) {
		return replacement
	}
	return r
}

// Clean makes untrusted text safe to show on one line. Hidden characters stay visible
// as a replacement character.
func Clean(text string) string {
	return strings.ReplaceAll(strings.Map(replaceDisguising, text), "\n", " ")
}

// CleanBlock makes untrusted text safe to show over several lines. Each line is
// indented, so that it cannot pass as getSpin's own output.
func CleanBlock(text string) string {
	text = strings.Map(replaceDisguising, strings.ReplaceAll(text, "\r\n", "\n"))
	return "    " + strings.ReplaceAll(text, "\n", "\n    ")
}

// FormatBytes returns a size for display.
func FormatBytes(n int64) string {
	switch {
	case n < 1000:
		return fmt.Sprintf("%d B", n)
	case n < 1_000_000:
		return fmt.Sprintf("%.1f kB", float64(n)/1000)
	default:
		return fmt.Sprintf("%.1f MB", float64(n)/1_000_000)
	}
}
