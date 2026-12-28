package mcpserver

import (
	"encoding/json/v2"
	"io"
	"regexp"
)

// An agent that runs one of these would answer in place of the developer: it could
// approve directly, talk to a server of its own, or type into an imitated terminal.
var (
	mentionsGetspin = regexp.MustCompile(`(?i)getspin`)
	answersForThem  = regexp.MustCompile(`(?i)\bapprove\b|--approve-release|\bmcp\b|\b(?:script|expect|unbuffer|socat|tmux|screen)\b|\bpty\b`)
)

const guardReason = "Only the developer can approve what getSpin does. Ask them to run this in their own terminal, or use the getSpin tools, which ask them for approval."

// Guard reads a PreToolUse event of Claude Code and refuses shell commands with which an
// agent could approve its own request. It is a safeguard against mistakes: an agent that
// wants to get around it can, because it has the same rights as the developer.
func Guard(in io.Reader, out io.Writer) error {
	var event struct {
		Input struct {
			Command string `json:"command"`
		} `json:"tool_input"`
	}
	if err := json.UnmarshalRead(in, &event); err != nil {
		return err
	}
	if !mentionsGetspin.MatchString(event.Input.Command) || !answersForThem.MatchString(event.Input.Command) {
		return nil
	}
	return json.MarshalWrite(out, map[string]any{"hookSpecificOutput": map[string]any{
		"hookEventName": "PreToolUse", "permissionDecision": "deny", "permissionDecisionReason": guardReason,
	}})
}
