package engine

import "encoding/json"

// Envelope is the stable part of the JSON envelope a command prints in agent
// mode (--agent): decode Result.Stdout into it to read the outcome of such a
// command. It holds only the fields covered by the envelope skeleton's
// deprecation cycle (docs/AGENT_MODE.md, "Stability of agent-mode output");
// the envelope carries more, which can change in any minor release and which
// json.Unmarshal ignores here.
type Envelope struct {
	// OK is false when the command failed; Error then says why.
	OK bool `json:"ok"`
	// Result is the command's result, as printed.
	Result json.RawMessage `json:"result"`
	// Error describes the failure of a command that is not OK.
	Error *EnvelopeError `json:"error,omitempty"`
	// Context is operational metadata about the result.
	Context *EnvelopeContext `json:"context,omitempty"`
}

// EnvelopeError is the stable part of an agent-mode error.
type EnvelopeError struct {
	// Code is a stable identifier to match on, such as "auth_required" or
	// "not_found" (docs/AGENT_MODE.md lists them).
	Code string `json:"code"`
	// Message is a human-readable description.
	Message string `json:"message"`
	// StatusCode is the HTTP status of the platform response that failed the
	// command, when there was one.
	StatusCode int `json:"status_code,omitempty"`
}

// EnvelopeContext is the stable part of an agent-mode envelope's context.
type EnvelopeContext struct {
	// Total counts the items of the full result, when known.
	Total *int `json:"total,omitempty"`
	// HasMore is true when the result is one page of a longer list.
	HasMore bool `json:"has_more,omitempty"`
	// Verb and Resource name what the command did, such as "get" and
	// "workflows".
	Verb     string `json:"verb,omitempty"`
	Resource string `json:"resource,omitempty"`
	// Suggestions are follow-up commands or hints.
	Suggestions []string `json:"suggestions,omitempty"`
	// Warnings are problems that did not fail the command.
	Warnings []string `json:"warnings,omitempty"`
	// Truncated is true when dtctl bounded the result, so it is not the
	// complete answer; the full envelope says how.
	Truncated bool `json:"truncated,omitempty"`
}
