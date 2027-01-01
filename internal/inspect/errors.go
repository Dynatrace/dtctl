// Package inspect implements `dtctl inspect`: a small, fixed set of pure-Go
// analytics primitives over a spilled query-result file (Layer 2 of the result
// spill design). Its genuinely new capability over the Layer 1 manifest is row
// access (--head/--tail/--page/--fields); --schema/--stats/--sample re-derive the
// manifest from disk for a file whose envelope is no longer in context.
//
// The package is pure: it reads files and returns data structures. It never
// writes to stdout, parses CLI flags, or talks to Grail — the command layer owns
// those. It deliberately exposes no query/expression language (D16): aggregate
// questions go back to DQL, complex local analysis goes to an external tool on
// the file.
package inspect

import (
	"strings"

	"github.com/Dynatrace/dtctl/internal/output"
)

// Error is a typed inspect failure carrying a stable envelope error code (D32 /
// INSPECT IN9) and actionable suggestions. The command layer surfaces Code and
// Suggestions in the agent envelope (via errorToDetail) and Message to humans.
type Error struct {
	Code        string
	Message     string
	Suggestions []string
	// Err is an optional wrapped cause for errors.Is/As chains; it is not shown
	// to the user (Message already carries the human-readable text).
	Err error
}

func (e *Error) Error() string { return e.Message }

func (e *Error) Unwrap() error { return e.Err }

// errNotFound reports a spilled path that is missing / pruned / never existed
// (D32). The suggestion re-runs the original query, with its filter segments,
// when it is known from the sidecar, otherwise it nudges to re-query generically.
func errNotFound(path string, query requery, cause error) *Error {
	return &Error{
		Code:        output.ErrCodeSpillFileNotFound,
		Message:     "spill file not found: " + path,
		Suggestions: requerySuggestions(path, query),
		Err:         cause,
	}
}

// errUnreadable reports a present-but-unreadable file: a truncated .tmp survivor,
// a corrupt/partial file, or one written by an incompatible dtctl version (D32).
func errUnreadable(path string, query requery, cause error) *Error {
	msg := "spill file is unreadable: " + path
	if cause != nil {
		msg += " (" + cause.Error() + ")"
	}
	return &Error{
		Code:        output.ErrCodeSpillFileUnreadable,
		Message:     msg,
		Suggestions: requerySuggestions(path, query),
		Err:         cause,
	}
}

// errWrongContext refuses a path that belongs to a different context/tenant than
// the active one (D9/D32) — never read another tenant's spilled data after a
// context switch.
func errWrongContext(path, fileContext, activeContext string) *Error {
	msg := "spill file belongs to a different context"
	if fileContext != "" && activeContext != "" {
		msg += " (file: " + fileContext + ", active: " + activeContext + ")"
	}
	msg += ": " + path
	return &Error{
		Code:    output.ErrCodeSpillFileWrongContext,
		Message: msg,
		Suggestions: []string{
			"switch to the file's context with 'dtctl ctx use <name>', or",
			"re-run the original query in the active context to spill a fresh file",
		},
	}
}

// errWrongTenant refuses a path whose recorded tenant differs from the active
// tenant (D9/D32) — the strongest cross-account signal. It carries the same
// envelope code as errWrongContext but names the tenant axis so the message
// matches the mismatch that was actually detected.
func errWrongTenant(path, fileTenant, activeTenant string) *Error {
	msg := "spill file belongs to a different tenant"
	if fileTenant != "" && activeTenant != "" {
		msg += " (file tenant: " + fileTenant + ", active tenant: " + activeTenant + ")"
	}
	msg += ": " + path
	return &Error{
		Code:    output.ErrCodeSpillFileWrongContext,
		Message: msg,
		Suggestions: []string{
			"switch to the file's tenant/context with 'dtctl ctx use <name>', or",
			"re-run the original query in the active context to spill a fresh file",
		},
	}
}

// errUnknownField reports a --fields name absent from the file schema (IN9). The
// suggestion lists the available columns so the caller can correct the call.
func errUnknownField(field string, available []string) *Error {
	return &Error{
		Code:        codeUnknownField,
		Message:     "unknown field " + quote(field) + " is not a column in this file",
		Suggestions: []string{"available columns: " + joinColumns(available)},
	}
}

// errBadFlags reports invalid primitive/flag usage (IN9). It is constructed in
// the command layer (which owns flag parsing) but uses the shared code so the
// envelope error contract is consistent.
func errBadFlags(message string, suggestions ...string) *Error {
	return &Error{Code: codeBadFlags, Message: message, Suggestions: suggestions}
}

// BadFlags builds an inspect_bad_flags error. It is exported for the command
// layer, which owns flag parsing and one-primitive-per-call validation (IN9), so
// usage errors share the same stable envelope code as engine-side failures.
func BadFlags(message string, suggestions ...string) *Error {
	return errBadFlags(message, suggestions...)
}

// Inspect-local error codes (IN9). The spill_file_* codes are shared with Layer 1
// (output.ErrCodeSpillFile*) so the stale/missing-file contract is identical.
const (
	codeBadFlags     = "inspect_bad_flags"
	codeUnknownField = "inspect_unknown_field"
)

// requery is what a re-run suggestion needs from the sidecar: the original
// query text and the filter segments it ran with. Both are empty when the file
// has no sidecar.
type requery struct {
	query    string
	segments []output.SidecarSegment
}

// requerySuggestions advises re-running the original query. A query that ran
// with filter segments reads other rows without them (#830), so the advice
// carries them as -S flags, or points at --segments-file when a binding cannot
// be written inline.
func requerySuggestions(path string, q requery) []string {
	if len(q.segments) == 0 {
		if q.query != "" {
			return []string{"re-run the original query to spill a fresh file: dtctl query " + quote(q.query)}
		}
		return []string{"re-run the original query to spill a fresh file"}
	}

	flags, inline := segmentFlags(q.segments)
	if inline && q.query != "" {
		return []string{"re-run the original query with its filter segments to spill a fresh file: dtctl query " +
			quote(q.query) + flags}
	}
	run := "re-run the original query with its filter segments to spill a fresh file"
	if q.query != "" {
		run += ": dtctl query " + quote(q.query) + " --segments-file <file>"
	}
	ids := make([]string, len(q.segments))
	for i, s := range q.segments {
		ids[i] = s.ID
	}
	return []string{
		run,
		"the query ran with filter segments " + strings.Join(ids, ", ") + "; write the \"segments\" list of " +
			shellQuote(output.SidecarPathFor(path)) + " to a YAML file and pass it with --segments-file",
	}
}

// segmentFlags renders segments as `-S 'id?var=v1,v2&var2=v3'` flags in the
// syntax `dtctl query --segment` parses, each a single-quoted shell word so a
// shell passes it through unexpanded. inline is false when an id, name or
// value holds a character that syntax splits on, so the flags would not
// reproduce the segments.
func segmentFlags(segments []output.SidecarSegment) (flags string, inline bool) {
	var b strings.Builder
	for _, s := range segments {
		if !inlineToken(s.ID, "?") {
			return "", false
		}
		arg := s.ID
		for i, v := range s.Variables {
			if !inlineToken(v.Name, "=&") || len(v.Values) == 0 {
				return "", false
			}
			for _, val := range v.Values {
				if !inlineToken(val, ",&") {
					return "", false
				}
			}
			sep := "&"
			if i == 0 {
				sep = "?"
			}
			arg += sep + v.Name + "=" + strings.Join(v.Values, ",")
		}
		b.WriteString(" -S " + shellQuote(arg))
	}
	return b.String(), true
}

// inlineToken reports whether s survives the --segment parser unchanged: it is
// not empty, has no surrounding space (the parser trims it) and none of the
// separator characters in seps.
func inlineToken(s, seps string) bool {
	return s != "" && s == strings.TrimSpace(s) && !strings.ContainsAny(s, seps)
}

// shellQuote wraps s in single quotes for a POSIX shell, so `$`, backticks and
// backslashes in a segment id or value, or in a path, reach the command as
// written.
func shellQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}
