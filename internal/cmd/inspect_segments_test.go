package cmd

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	osexec "os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"

	"github.com/Dynatrace/dtctl/internal/exec"
	"github.com/Dynatrace/dtctl/internal/inspect"
	"github.com/Dynatrace/dtctl/internal/output"
)

// inspectGoneSpill writes a sidecar with the given segments JSON next to a data file that does not exist, runs inspect on the file and
// returns the spill_file_not_found suggestions and the sidecar's path.
func inspectGoneSpill(t *testing.T, query, segmentsJSON string) ([]string, string) {
	t.Helper()
	dataPath := filepath.Join(t.TempDir(), "q-0123456789abcdef.jsonl")
	sidecar := map[string]json.RawMessage{
		"envelope_version": json.RawMessage(`1`),
		"format":           json.RawMessage(`"jsonl"`),
		"sampled":          json.RawMessage(`false`),
		"rows":             json.RawMessage(`50`),
		"bytes":            json.RawMessage(`4096`),
		"created":          json.RawMessage(`"2026-01-01T00:00:00Z"`),
	}
	q, _ := json.Marshal(query)
	sidecar["query"] = q
	sidecar["segments"] = json.RawMessage(segmentsJSON)
	data, err := json.Marshal(sidecar)
	if err != nil {
		t.Fatal(err)
	}
	sidecarPath := output.SidecarPathFor(dataPath)
	if err := os.WriteFile(sidecarPath, data, 0o600); err != nil {
		t.Fatal(err)
	}

	_, err = inspect.Run(inspect.Request{Path: dataPath, Primitive: inspect.PrimHead, N: 5})
	var ie *inspect.Error
	if !errors.As(err, &ie) || ie.Code != output.ErrCodeSpillFileNotFound {
		t.Fatalf("inspect of a gone spill = %v, want %s", err, output.ErrCodeSpillFileNotFound)
	}
	return ie.Suggestions, sidecarPath
}

// advisedQuery runs the `dtctl query ...` command of a suggestion through a
// real bash, which prints the argv it would hand to dtctl, and returns the query
// text and the --segment values. Expansion of `$`, backticks or escapes by the
// shell shows up as a changed argument.
func advisedQuery(t *testing.T, suggestion string) (string, []string) {
	t.Helper()
	if runtime.GOOS == "windows" {
		// Go builds a Windows command line that Git Bash's MSYS runtime parses
		// back into argv by its own rules; for arguments with quotes or newlines
		// that round trip is not the shell's parse of the advice, so the check
		// would test the bridge, not the quoting.
		t.Skip("the argv round trip through bash is only exact on a POSIX host")
	}
	bash, err := osexec.LookPath("bash")
	if err != nil {
		t.Skip("bash not found; the advice is a shell command")
	}
	i := strings.Index(suggestion, "dtctl query ")
	if i < 0 {
		t.Fatalf("suggestion names no command: %q", suggestion)
	}
	out, err := osexec.Command(bash, "--norc", "--noprofile", "-c", `printf '%s\0' `+suggestion[i:]).Output()
	if err != nil {
		t.Fatalf("bash -c %q: %v", suggestion[i:], err)
	}
	args := strings.Split(strings.TrimSuffix(string(out), "\x00"), "\x00")
	if len(args) < 3 {
		t.Fatalf("bash split %q into %q", suggestion[i:], args)
	}
	var segs []string
	for j := 3; j < len(args); j++ {
		if args[j] == "-S" && j+1 < len(args) {
			segs = append(segs, args[j+1])
			j++
		}
	}
	return args[2], segs
}

// When a spill is gone, inspect advises re-running the query. For a query that
// ran with filter segments the advised command must carry them, in a form that
// a shell passes through unchanged and the real --segment parser turns back
// into the segments the sidecar recorded; otherwise it reads other rows (#830).
func TestInspectAdviceReRunsTheQueryWithItsSegments(t *testing.T) {
	const query = `fetch logs | filter content == "a b"`
	for _, tc := range []struct {
		name, segmentsJSON string
	}{
		{"plain", `[{"id":"seg-a"},{"id":"seg-b","variables":[{"name":"host","values":["HOST-1","HOST-2"]},{"name":"ns","values":["prod"]}]}]`},
		{"dollar", `[{"id":"seg $USER","variables":[{"name":"path","values":["$HOME"]}]}]`},
		{"backtick", "[{\"id\":\"x`id`y\"}]"},
		{"single quote", `[{"id":"seg-a","variables":[{"name":"owner","values":["it's"]}]}]`},
		{"backslash and double quote", `[{"id":"seg-a","variables":[{"name":"re","values":["a\\b\"c"]}]}]`},
		{"tab", `[{"id":"seg-a","variables":[{"name":"label","values":["tab\there"]}]}]`},
		{"newline", `[{"id":"seg-a","variables":[{"name":"label","values":["new\nline"]}]}]`},
		{"no-break space", `[{"id":"seg-a","variables":[{"name":"label","values":["nbsp\u00a0x"]}]}]`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			suggestions, _ := inspectGoneSpill(t, query, tc.segmentsJSON)
			if len(suggestions) != 1 {
				t.Fatalf("suggestions = %q, want one runnable command", suggestions)
			}
			gotQuery, flags := advisedQuery(t, suggestions[0])
			if gotQuery != query {
				t.Errorf("advised query = %q, want %q", gotQuery, query)
			}
			got, err := parseSegmentFlags(flags)
			if err != nil {
				t.Fatalf("advised -S %q do not parse: %v", flags, err)
			}
			var want []exec.FilterSegmentRef
			if err := json.Unmarshal([]byte(tc.segmentsJSON), &want); err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(got, want) {
				t.Errorf("advised -S %q parse to %+v, want the recorded segments %+v", flags, got, want)
			}
		})
	}
}

// A binding the -S syntax cannot carry (a value holding a comma) is not written
// inline; the advice points at --segments-file instead, and the sidecar's
// segments list is a valid segments file as it stands.
func TestInspectAdviceNamesASegmentsFileWhenABindingCannotBeInline(t *testing.T) {
	const segmentsJSON = `[{"id":"seg-a","variables":[{"name":"label","values":["a,b"]}]}]`

	suggestions, sidecarPath := inspectGoneSpill(t, "fetch logs", segmentsJSON)
	all := strings.Join(suggestions, "\n")
	// The advice names the sidecar as one single-quoted shell word; a temp dir
	// path holds no single quote, so that is the path between two quotes, on
	// Windows (backslashes kept) as anywhere else.
	quotedSidecar := "'" + sidecarPath + "'"
	if strings.Contains(all, " -S ") || !strings.Contains(all, "--segments-file") || !strings.Contains(all, quotedSidecar) {
		t.Fatalf("suggestions = %q, want --segments-file and the sidecar path %s, and no -S", suggestions, quotedSidecar)
	}

	file := filepath.Join(t.TempDir(), "segments.yaml")
	if err := os.WriteFile(file, []byte(segmentsJSON), 0o600); err != nil {
		t.Fatal(err)
	}
	got, err := parseSegmentsFile(context.Background(), file)
	if err != nil {
		t.Fatal(err)
	}
	var want []exec.FilterSegmentRef
	if err := json.Unmarshal([]byte(segmentsJSON), &want); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("segments file parses to %+v, want %+v", got, want)
	}
}
