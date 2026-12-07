package cmd

import (
	"context"
	"encoding/base64"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/spf13/pflag"

	"github.com/Dynatrace/dtctl/sdk/httpclient"
)

func TestPageKeyRoundTrip(t *testing.T) {
	in := pageKey{
		V:       pageKeyVersion,
		Command: "get dashboards",
		Env:     environmentKey("https://env-a.example.invalid"),
		Flags:   map[string][]string{"name": {"prod"}},
		Limit:   50,
		Cursor:  httpclient.Cursor{Key: "bmQgUXVhcms=", Skip: 3, PageSize: 50},
	}
	s, err := in.encode()
	if err != nil {
		t.Fatal(err)
	}
	if strings.ContainsAny(s, "+/= ") {
		t.Errorf("key %q is not URL-safe base64 without padding", s)
	}
	out, err := decodePageKey(s)
	if err != nil {
		t.Fatal(err)
	}
	if out.Command != in.Command || out.Env != in.Env || out.Limit != in.Limit || out.Cursor != in.Cursor || out.Flags["name"][0] != "prod" {
		t.Errorf("round trip changed the key: %+v -> %+v", in, out)
	}
}

func TestDecodePageKeyRefusesKeysItDidNotMake(t *testing.T) {
	enc := func(json string) string { return base64.RawURLEncoding.EncodeToString([]byte(json)) }
	for name, raw := range map[string]string{
		"not base64":        "%%%",
		"not JSON":          enc("hello"),
		"another version":   enc(`{"v":2,"c":"get dashboards","e":"x","n":50}`),
		"no page size":      enc(`{"v":1,"c":"get dashboards","e":"x"}`),
		"negative position": enc(`{"v":1,"c":"get dashboards","e":"x","n":50,"o":-1}`),
		"page above limit":  enc(`{"v":1,"c":"get dashboards","e":"x","n":50,"p":100000}`),
	} {
		t.Run(name, func(t *testing.T) {
			_, err := decodePageKey(raw)
			var invalid *invalidInputError
			if !errors.As(err, &invalid) {
				t.Fatalf("err = %v, want an invalid input error", err)
			}
		})
	}
}

func TestEnvironmentKeyIgnoresCaseAndTrailingSlash(t *testing.T) {
	a := environmentKey("https://env-a.example.invalid/")
	b := environmentKey("https://ENV-A.example.invalid")
	if a != b {
		t.Errorf("%q != %q: the same environment must give the same key", a, b)
	}
	if a == environmentKey("https://env-b.example.invalid") {
		t.Error("two environments gave the same key")
	}
}

// TestExpandPageKey: the flags, --limit and arguments a key records are
// written into the command line, unless the command line already has them; a
// key that does not fit the command leaves it untouched.
func TestExpandPageKey(t *testing.T) {
	key := func(k pageKey) string {
		k.V = pageKeyVersion
		s, err := k.encode()
		if err != nil {
			t.Fatal(err)
		}
		return s
	}
	dash := key(pageKey{Command: "get dashboards", Limit: 2, Flags: map[string][]string{"name": {"prod"}}})
	configs := key(pageKey{Command: "get extension-configs", Args: []string{"com.example.ext"}, Limit: 2})
	slice := key(pageKey{Command: "get documents", Limit: 2, Flags: map[string][]string{"add-fields": {"labels", "a,b"}}})

	for _, tc := range []struct {
		name string
		argv []string
		want []string
	}{
		{"flags and limit", []string{"get", "dashboards", "--page-key", dash},
			[]string{"get", "dashboards", "--page-key", dash, "--limit=2", "--name=prod"}},
		{"a given flag is left as given", []string{"get", "dashboards", "--name", "other", "--page-key=" + dash, "--limit", "2"},
			[]string{"get", "dashboards", "--name", "other", "--page-key=" + dash, "--limit", "2"}},
		{"root flags and aliases before the command", []string{"-A", "get", "dash", "--page-key", dash, "-o", "json"},
			[]string{"-A", "get", "dash", "--page-key", dash, "-o", "json", "--limit=2", "--name=prod"}},
		{"flags go before --", []string{"get", "dashboards", "--page-key", dash, "--", "x"},
			[]string{"get", "dashboards", "--page-key", dash, "--limit=2", "--name=prod", "--", "x"}},
		{"the key's arguments", []string{"get", "extension-configs", "--page-key", configs},
			[]string{"get", "extension-configs", "--page-key", configs, "--limit=2", "--", "com.example.ext"}},
		{"given arguments are left as given", []string{"get", "extension-configs", "com.example.ext", "--page-key", configs},
			[]string{"get", "extension-configs", "com.example.ext", "--page-key", configs, "--limit=2"}},
		{"another command's key", []string{"get", "buckets", "--page-key", dash},
			[]string{"get", "buckets", "--page-key", dash}},
		{"not a key", []string{"get", "dashboards", "--page-key", "%%%"},
			[]string{"get", "dashboards", "--page-key", "%%%"}},
		{"slice values, one per flag", []string{"get", "documents", "--page-key", slice},
			[]string{"get", "documents", "--page-key", slice, "--add-fields=\"a,b\"", "--add-fields=labels", "--limit=2"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := expandPageKey(rootCmd, tc.argv)
			slices.Sort(got[len(tc.argv):]) // flag order after the original is not part of the contract
			want := slices.Clone(tc.want)
			slices.Sort(want[len(tc.argv):])
			if !slices.Equal(got, want) {
				t.Errorf("expandPageKey(%q)\n got %q\nwant %q", tc.argv, got, want)
			}
		})
	}

	// A comma in a slice value survives the round trip through the command
	// line as one value.
	fs := pflag.NewFlagSet("x", pflag.ContinueOnError)
	values := fs.StringSlice("add-fields", nil, "")
	if err := fs.Parse([]string{"--add-fields=labels", "--add-fields=\"a,b\""}); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(*values, []string{"labels", "a,b"}) {
		t.Errorf("values = %q", *values)
	}
}

// TestExpandPageKeyDoesNotMergeInheritedFlags: expanding a key must not merge
// get's persistent flags into the subcommand's own set before the stability
// floor runs, which would then read them as the subcommand's own and let
// them through.
func TestExpandPageKeyDoesNotMergeInheritedFlags(t *testing.T) {
	tree := newCommandTree(withInvocation(context.Background(), &invocation{concurrent: true}))
	c := subcommand(subcommand(tree.root, "get"), "dashboards")
	k, err := pageKey{V: pageKeyVersion, Command: "get dashboards", Limit: 2}.encode()
	if err != nil {
		t.Fatal(err)
	}
	expandPageKey(tree.root, []string{"get", "dashboards", "--page-key", k})
	if c.Flags().Lookup("limit") != nil {
		t.Error("get's --limit was merged into get dashboards' own flags")
	}
}

// TestWatchDoesNotPage: a --watch run cuts each poll to --limit without a
// page key, because a key it handed out could not continue anything.
func TestWatchDoesNotPage(t *testing.T) {
	tree := newCommandTree(withInvocation(context.Background(), &invocation{concurrent: true}))
	c := subcommand(subcommand(tree.root, "get"), "dashboards")
	lp := &listPaging{cmd: c}
	if lp.watching() || !lp.usesGetLimit() {
		t.Fatal("get dashboards pages with the get-wide --limit when it does not watch")
	}
	if err := c.Flags().Set("watch", "true"); err != nil {
		t.Fatal(err)
	}
	if !lp.watching() {
		t.Error("--watch is not seen")
	}
}
