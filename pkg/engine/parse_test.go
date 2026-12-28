package engine

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Scope bounds the cases below expect.
var (
	noScopes  = []string{}
	anyScope  = []string{"*"}
	dqlScopes = []string{"storage:*:read"}
)

// TestParse holds the answers a host relies on: the files a command line
// reads and writes, whether it reads the request's input, and the scope
// bounds.
func TestParse(t *testing.T) {
	for name, tc := range map[string]struct {
		command string
		want    Parsed
	}{
		"file flag": {
			command: "create workflow -f wf.yaml",
			want: Parsed{Verb: "create", Resource: "workflow", InputFiles: []string{"wf.yaml"},
				MinimumScopes: []string{"automation:workflows:write"},
				MaximumScopes: []string{"automation:workflows:read", "automation:workflows:write"}},
		},
		"write-back": {
			command: "apply -f ./dashboard.yaml --write-id",
			want: Parsed{Verb: "apply", InputFiles: []string{"dashboard.yaml"}, OutputFiles: []string{"dashboard.yaml"},
				MinimumScopes: noScopes, MaximumScopes: anyScope},
		},
		"stdin as a file": {
			command: "apply -f -",
			want:    Parsed{Verb: "apply", RequiresInput: true, MinimumScopes: noScopes, MaximumScopes: anyScope},
		},
		"at-path body": {
			command: "exec api /platform/x -X POST -d @body.json",
			want: Parsed{Verb: "exec", Resource: "api", InputFiles: []string{"body.json"},
				MinimumScopes: noScopes, MaximumScopes: anyScope},
		},
		"inline body": {
			command: `exec api /platform/x -X POST -d '{"a":1}'`,
			want:    Parsed{Verb: "exec", Resource: "api", MinimumScopes: noScopes, MaximumScopes: anyScope},
		},
		"query from stdin": {
			command: "query",
			want:    Parsed{Verb: "query", RequiresInput: true, MinimumScopes: noScopes, MaximumScopes: dqlScopes},
		},
		"output format is not a file": {
			command: "query 'fetch logs' -o json",
			want:    Parsed{Verb: "query", MinimumScopes: noScopes, MaximumScopes: dqlScopes},
		},
		"two files": {
			command: "diff -f a.yaml -f /b.yaml",
			want:    Parsed{Verb: "diff", InputFiles: []string{"a.yaml", "b.yaml"}, MinimumScopes: noScopes, MaximumScopes: anyScope},
		},
		"empty argument flag still reads stdin": {
			command: `query --dql ""`,
			want:    Parsed{Verb: "query", RequiresInput: true, MinimumScopes: noScopes, MaximumScopes: dqlScopes},
		},
		"no file named": {
			command: "apply -f .",
			want:    Parsed{Verb: "apply", MinimumScopes: noScopes, MaximumScopes: anyScope},
		},
		// Only the literal "-" is stdin; ./- and /- name a file that Execute
		// opens through the filesystem.
		"a file named -": {
			command: "apply -f ./-",
			want:    Parsed{Verb: "apply", InputFiles: []string{"-"}, MinimumScopes: noScopes, MaximumScopes: anyScope},
		},
		"an absolute file named -": {
			command: "apply -f /-",
			want:    Parsed{Verb: "apply", InputFiles: []string{"-"}, MinimumScopes: noScopes, MaximumScopes: anyScope},
		},
		"an at-path file named -": {
			command: "exec api /platform/x -X POST -d @./-",
			want: Parsed{Verb: "exec", Resource: "api", InputFiles: []string{"-"},
				MinimumScopes: noScopes, MaximumScopes: anyScope},
		},
		"at-path stdin": {
			command: "exec api /platform/x -X POST -d @-",
			want:    Parsed{Verb: "exec", Resource: "api", RequiresInput: true, MinimumScopes: noScopes, MaximumScopes: anyScope},
		},
		"empty at-path": {
			command: "exec api /platform/x -X POST -d @",
			want:    Parsed{Verb: "exec", Resource: "api", MinimumScopes: noScopes, MaximumScopes: anyScope},
		},
		"help is not a command to run": {
			command: "get workflows --help",
			want:    Parsed{Verb: "get", Resource: "workflows", MinimumScopes: noScopes, MaximumScopes: noScopes, Help: true},
		},
		"local command": {
			command: "version",
			want:    Parsed{Verb: "version", MinimumScopes: noScopes, MaximumScopes: noScopes},
		},
	} {
		t.Run(name, func(t *testing.T) {
			got, err := Parse(context.Background(), ParseRequest{Command: tc.command})
			require.NoError(t, err)
			// The lists are never nil, so a host serializes [] and not null.
			for _, l := range []*[]string{&tc.want.InputFiles, &tc.want.OutputFiles} {
				if *l == nil {
					*l = []string{}
				}
			}
			got.Flags, got.Args = nil, nil // TestParse_FlagsAndArgs
			assert.Equal(t, &tc.want, got)
		})
	}
}

// TestParse_FlagsAndArgs: Parse reports the flags the command line set, by
// long name, and its positional arguments in order, so a host can show how a
// command line was understood.
func TestParse_FlagsAndArgs(t *testing.T) {
	for name, tc := range map[string]struct {
		command string
		flags   []ParsedFlag
		args    []string
	}{
		"long flag": {
			command: "get dashboards --output json",
			flags:   []ParsedFlag{{Name: "output", Value: "json"}},
		},
		"shorthand reported by long name": {
			command: "get dashboards -o yaml",
			flags:   []ParsedFlag{{Name: "output", Value: "yaml"}},
		},
		"no flags, no arguments": {command: "get dashboards"},
		"arguments in order": {
			command: "delete trash id-b id-a --permanent -y",
			flags:   []ParsedFlag{{Name: "permanent", Value: "true"}, {Name: "yes", Value: "true"}},
			args:    []string{"id-b", "id-a"},
		},
		"arguments after --": {
			command: "query -o json -- 'fetch logs'",
			flags:   []ParsedFlag{{Name: "output", Value: "json"}},
			args:    []string{"fetch logs"},
		},
		"boolean and global flags, sorted by name": {
			command: "delete workflow wf --yes --agent",
			flags:   []ParsedFlag{{Name: "agent", Value: "true"}, {Name: "yes", Value: "true"}},
			args:    []string{"wf"},
		},
		"explicitly false": {
			command: "delete workflow wf --yes=false",
			flags:   []ParsedFlag{{Name: "yes", Value: "false"}},
			args:    []string{"wf"},
		},
		"repeated flag, one entry per value in order": {
			command: "diff -f b.yaml -f a.yaml",
			flags:   []ParsedFlag{{Name: "file", Value: "b.yaml"}, {Name: "file", Value: "a.yaml"}},
		},
		"comma-separated slice value, one entry per item": {
			command: "exec copilot document-search q --collections notebooks,dashboards",
			flags:   []ParsedFlag{{Name: "collections", Value: "notebooks"}, {Name: "collections", Value: "dashboards"}},
			args:    []string{"q"},
		},
		"stdin value": {
			command: "apply -f -",
			flags:   []ParsedFlag{{Name: "file", Value: "-"}},
		},
	} {
		t.Run(name, func(t *testing.T) {
			got, err := Parse(context.Background(), ParseRequest{Command: tc.command})
			require.NoError(t, err)
			if tc.flags == nil {
				tc.flags = []ParsedFlag{}
			}
			if tc.args == nil {
				tc.args = []string{}
			}
			assert.Equal(t, tc.flags, got.Flags)
			assert.Equal(t, tc.args, got.Args)
		})
	}

	// Help runs nothing, so there is no invocation to report.
	got, err := Parse(context.Background(), ParseRequest{Command: "get workflows -o json --help"})
	require.NoError(t, err)
	assert.True(t, got.Help)
	assert.Equal(t, []ParsedFlag{}, got.Flags)
	assert.Equal(t, []string{}, got.Args)
}

// TestParse_ScopeBounds holds the reference values of the scope bounds.
func TestParse_ScopeBounds(t *testing.T) {
	for command, want := range map[string][2][]string{
		"help":                              {noScopes, noScopes},
		"commands --full":                   {noScopes, noScopes},
		"get workflows --help":              {noScopes, noScopes},
		"exec function x -h":                {noScopes, noScopes},
		"get notebooks":                     {{"document:documents:read"}, {"document:documents:read"}},
		"get notebooks --admin-access":      {{"document:documents:admin", "document:documents:read"}, {"document:documents:admin", "document:documents:read"}},
		"query 'fetch logs'":                {noScopes, dqlScopes},
		"verify query 'fetch logs'":         {noScopes, dqlScopes},
		"wait query 'fetch logs' --for any": {noScopes, dqlScopes},
		"exec function my-app/fn":           {{"app-engine:functions:run"}, anyScope},
		"exec analyzer dt.loganalysis.LogPatternExtractor -f in.json":                                     {{"davis:analyzers:execute"}, anyScope},
		"exec analyzer dt.statistics.GenericForecastAnalyzer --query 'timeseries avg(dt.host.cpu.usage)'": {{"davis:analyzers:execute"}, anyScope},
		"get lookups":           {{"storage:files:read"}, {"storage:*:read", "storage:files:read"}},
		"exec api /platform/x":  {noScopes, anyScope},
		"apply -f x.yaml":       {noScopes, anyScope},
		"delete dashboard d":    {{"document:documents:delete"}, {"app-engine:apps:run", "document:documents:delete", "document:documents:read"}},
		"restore dashboard d 3": {{"document:documents:write"}, {"app-engine:apps:run", "document:documents:read", "document:documents:write"}},
		"get workflows --mine":  {{"automation:workflows:read"}, {"app-engine:apps:run", "automation:workflows:read"}},
		"create aws connection --name n --role-arn arn:x": {noScopes, {
			"extensions:configurations:read", "extensions:configurations:write", "settings:objects:read", "settings:objects:write"}},
		"describe anomaly-detector a": {{"settings:objects:read"}, {"settings:objects:read", "storage:*:read"}},
		"describe aws monitoring m":   {noScopes, {"extensions:configurations:read", "settings:objects:read", "storage:*:read"}},
		// The endpoint accepts any one of three scopes, so none is a minimum.
		"get environment": {noScopes, {"app-engine:apps:run", "app-engine:functions:run", "platform-management:environments:read"}},
	} {
		t.Run(command, func(t *testing.T) {
			got, err := Parse(context.Background(), ParseRequest{Command: command, MinStability: "experimental"})
			require.NoError(t, err)
			assert.Equal(t, want[0], got.MinimumScopes, "minimum")
			assert.Equal(t, want[1], got.MaximumScopes, "maximum")
		})
	}
}

// TestParse_ScopeBounds_CopilotMaximum holds the maximum of the CoPilot
// commands. Each skill declares a scope of its own, not the conversation scope
// of exec copilot, and it is also the minimum: the entry at the verb's access
// level.
func TestParse_ScopeBounds_CopilotMaximum(t *testing.T) {
	for command, want := range map[string][]string{
		"exec copilot 'hello'":                      {"davis-copilot:conversations:execute"},
		"exec copilot nl2dql 'show errors'":         {"davis-copilot:nl2dql:execute"},
		"exec copilot dql2nl 'fetch logs'":          {"davis-copilot:dql2nl:execute"},
		"exec copilot document-search 'kubernetes'": {"davis-copilot:document-search:execute"},
	} {
		t.Run(command, func(t *testing.T) {
			got, err := Parse(context.Background(), ParseRequest{Command: command, MinStability: "experimental"})
			require.NoError(t, err)
			assert.Equal(t, want, got.MaximumScopes)
			assert.Equal(t, want, got.MinimumScopes)
		})
	}
}

// TestParse_UsageErrors holds a refused command line to a *UsageError: the
// request's surface (blocked commands, profile, floor) applies as it does to
// Execute, and so does cobra's validation.
func TestParse_UsageErrors(t *testing.T) {
	for name, tc := range map[string]struct {
		req  ParseRequest
		code string
		exit int
	}{
		"unsupported in a service": {ParseRequest{Command: "config view"}, "unsupported_in_service", 2},
		"outside the profile":      {ParseRequest{Command: "get buckets", Profile: "query"}, "profile_blocked", 2},
		"profile through Env": {
			ParseRequest{Command: "get buckets", Env: map[string]string{"DTCTL_PROFILE": "query"}},
			"profile_blocked", 2,
		},
		"below the floor":  {ParseRequest{Command: "get breakpoints"}, "stability_blocked", 2},
		"unknown flag":     {ParseRequest{Command: "get workflows --bogus"}, "unknown_command", 2},
		"empty flag value": {ParseRequest{Command: "query --file="}, "validation_error", 2},
		// Cobra's own refusals of the command line are usage errors (#846),
		// in Parse as in Execute.
		"required flag":  {ParseRequest{Command: "apply"}, "validation_error", 2},
		"argument count": {ParseRequest{Command: "describe workflow"}, "validation_error", 2},
		"flag group":     {ParseRequest{Command: "commands --brief --full"}, "validation_error", 2},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := Parse(context.Background(), tc.req)
			var ue *UsageError
			require.ErrorAs(t, err, &ue)
			assert.Equal(t, tc.code, ue.Code)
			assert.Equal(t, tc.exit, ue.ExitCode)
		})
	}

	// An exception admits the below-floor command, as it does for Execute.
	_, err := Parse(context.Background(), ParseRequest{
		Command:             "get breakpoints",
		StabilityExceptions: []string{"get breakpoints"},
	})
	require.NoError(t, err)
}

// TestParse_RequestValidation: a malformed request is a plain error, never a
// *UsageError, so a host can tell its own bug from the caller's command line.
func TestParse_RequestValidation(t *testing.T) {
	for name, req := range map[string]ParseRequest{
		"no command":           {},
		"unparsable quote":     {Command: `create bucket -f "unclosed`},
		"invalid safety level": {Command: "get buckets", SafetyLevel: "anything-goes"},
		"development floor":    {Command: "get buckets", MinStability: "development"},
		"invalid exception":    {Command: "get buckets", StabilityExceptions: []string{"query --decode-snapshots --extra"}},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := Parse(context.Background(), req)
			require.Error(t, err)
			var ue *UsageError
			assert.NotErrorAs(t, err, &ue)
		})
	}
}

// TestEngineParse_TakesNoSlot: a parse is not refused or delayed because
// executions hold every slot.
func TestEngineParse_TakesNoSlot(t *testing.T) {
	e := New(DefaultLimits())
	e.adm.slot <- struct{}{} // the only slot, held
	defer func() { <-e.adm.slot }()

	got, err := e.Parse(context.Background(), ParseRequest{Command: "get workflows"})
	require.NoError(t, err)
	assert.Equal(t, "workflows", got.Resource)
}

func BenchmarkParse(b *testing.B) {
	req := ParseRequest{Command: "apply -f dashboard.yaml --write-id"}
	b.ReportAllocs()
	for b.Loop() {
		if _, err := Parse(context.Background(), req); err != nil {
			b.Fatal(err)
		}
	}
}

// TestParse_CheckScopesReadsNoInput: --check-scopes prints a verdict and does
// not run the command, so the command reads no input.
func TestParse_CheckScopesReadsNoInput(t *testing.T) {
	for _, command := range []string{
		"delete workflow wf-1 --check-scopes",
		"query --check-scopes",
		"apply -f - --check-scopes",
	} {
		t.Run(command, func(t *testing.T) {
			got, err := Parse(context.Background(), ParseRequest{Command: command})
			require.NoError(t, err)
			assert.False(t, got.RequiresInput)
		})
	}
}

func TestParse_RequiresInputForSecretFromStdin(t *testing.T) {
	for command, want := range map[string]bool{
		"create azure connection --name x --type clientSecret --client-secret -":      true,
		"create azure connection --name x --type clientSecret --client-secret s3cr3t": false,
		"update azure connection c-1 --client-secret -":                               true,
	} {
		t.Run(command, func(t *testing.T) {
			got, err := Parse(context.Background(), ParseRequest{Command: command})
			require.NoError(t, err)
			assert.Equal(t, want, got.RequiresInput)
		})
	}
}

// TestParse_RequiresInputForConfirmationPrompts: a command that asks for
// confirmation reads Request.Stdin, and cancels itself with exit 0 when there
// is no answer, so Parse reports it unless the run skips the prompt.
func TestParse_RequiresInputForConfirmationPrompts(t *testing.T) {
	const id = "00000000-0000-0000-0000-000000000001"
	for name, tc := range map[string]struct {
		command string
		want    bool
	}{
		"delete":                  {"delete workflow " + id, true},
		"delete --yes":            {"delete workflow " + id + " --yes", false},
		"delete -y":               {"delete workflow " + id + " -y", false},
		"delete --yes=false":      {"delete workflow " + id + " --yes=false", true},
		"delete --plain":          {"delete workflow " + id + " --plain", false},
		"delete --agent":          {"delete workflow " + id + " --agent", false},
		"delete --dry-run":        {"delete workflow " + id + " --dry-run", false},
		"delete bucket":           {"delete bucket b", true},
		"delete bucket --confirm": {"delete bucket b --confirm b", false},
		"restore":                 {"restore workflow " + id + " 1", true},
		"restore --yes":           {"restore workflow " + id + " 1 --yes", false},
		"restore -y":              {"restore workflow " + id + " 1 -y", false},
		"restore trash":           {"restore trash " + id, true},
		"restore trash --force":   {"restore trash " + id + " --force", false},
		"restore trash --yes":     {"restore trash " + id + " --yes", false},
		"restore trash -y":        {"restore trash " + id + " -y", false},
		// restore trash asks only for a single document.
		"restore trash, two documents": {"restore trash " + id + " " + id, false},
		"delete breakpoint":            {"delete breakpoint 123", true},
		"delete breakpoint --yes":      {"delete breakpoint 123 --yes", false},
		"delete breakpoint --dry-run":  {"delete breakpoint 123 --dry-run", false},
		// This one asks before its dry run returns, so --dry-run does not
		// keep it from reading stdin.
		"delete scheduling-rule --dry-run": {"delete scheduling-rule r --dry-run", true},
		"delete scheduling-rule --yes":     {"delete scheduling-rule r --yes", false},
		"a read never asks":                {"get workflows", false},
		"a create never asks":              {"create bucket -f b.yaml", false},
	} {
		t.Run(name, func(t *testing.T) {
			got, err := Parse(context.Background(), ParseRequest{Command: tc.command, MinStability: "experimental"})
			require.NoError(t, err)
			assert.Equal(t, tc.want, got.RequiresInput)
		})
	}
}
