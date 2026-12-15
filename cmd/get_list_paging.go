package cmd

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"

	"github.com/Dynatrace/dtctl/internal/output"
	"github.com/Dynatrace/dtctl/sdk/httpclient"
)

// --page-key continues a get list where its previous page ended. It is
// cursor-based pagination: --limit is the page size, context.next_page_key
// (and the stderr hint) the key of the next page, absent on the last page.
// The key carries the command, its filters and its page size, so
// `dtctl get dashboards --page-key <key>` needs nothing else.
//
// A key is a shorthand for the command line it continues, not a grant:
// expandPageKey writes the flags and arguments it records into the command
// line before cobra parses it, so they are validated, held to the stability
// floor and the deprecated surface, and reported by Parse exactly like flags
// typed by hand. A key made by hand can do no more than the flags it names.

// pageKeySince is the release that introduced --page-key.
const pageKeySince = "0.50.0"

// pageKeyVersion is the layout of the key. A key of another version is
// refused, so the layout can change without misreading old keys.
const pageKeyVersion = 1

// pageKey is what a --page-key holds, as compact JSON in base64url without
// padding. Callers treat it as opaque; dtctl does not promise its layout.
type pageKey struct {
	V       int                 `json:"v"`
	Command string              `json:"c"`
	Args    []string            `json:"a,omitempty"`
	Env     string              `json:"e"`
	Flags   map[string][]string `json:"f,omitempty"`
	Limit   int                 `json:"n"`
	// Pos is how many items came before this page, for the hint of a list
	// that fetched only its page (the cursor holds the API's key, not a
	// position).
	Pos int `json:"i,omitempty"`
	httpclient.Cursor
}

func (k pageKey) encode() (string, error) {
	b, err := json.Marshal(k)
	if err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(b), nil
}

func decodePageKey(s string) (pageKey, error) {
	var k pageKey
	b, err := base64.RawURLEncoding.DecodeString(s)
	if err != nil || json.Unmarshal(b, &k) != nil {
		return pageKey{}, invalidPageKey("--page-key is not a page key dtctl made; pass the next_page_key of a previous page")
	}
	if k.V != pageKeyVersion {
		return pageKey{}, invalidPageKey("--page-key was made by another dtctl version; start again without --page-key")
	}
	// A list asks the API for pages no larger than its --limit, so a key with a
	// larger page size was not made by dtctl. The page size is sent to the API
	// without going through --chunk-size, so it is refused here rather than by
	// the API.
	if k.Limit <= 0 || k.Skip < 0 || k.Offset < 0 || k.PageSize < 0 || k.Pos < 0 || k.PageSize > int64(k.Limit) {
		return pageKey{}, invalidPageKey("--page-key is not a page key dtctl made; pass the next_page_key of a previous page")
	}
	return k, nil
}

func invalidPageKey(format string, args ...any) error {
	return &invalidInputError{err: fmt.Errorf(format, args...)}
}

// environmentKey is a short hash of an environment URL. A key used against
// another environment fails with a clear error instead of a confusing one from
// the API.
func environmentKey(url string) string {
	sum := sha256.Sum256([]byte(strings.ToLower(strings.TrimRight(url, "/"))))
	return hex.EncodeToString(sum[:4])
}

// nonListFlags are flags of a get list verb that do not change which items it
// lists, so a page key neither records nor checks them.
var nonListFlags = map[string]bool{
	"limit":      true, // recorded as the key's page size
	"page-key":   true,
	"watch":      true, // refused with --page-key
	"watch-only": true,
	"interval":   true,
}

// listPaging is the --page-key state of one get invocation, kept for the
// duration of its RunE by the installGetListPaging wrapper.
type listPaging struct {
	cmd  *cobra.Command
	args []string
	// key is the decoded --page-key; nil on a first page.
	key *pageKey

	// served is set when the command fetched only the page it prints, with
	// the position of the next page (nil on the last), the API's total and
	// how many items the page holds.
	served bool
	next   *httpclient.Cursor
	total  *int
	count  int

	// pinned holds what the key records for a list flag in place of what was
	// typed (pinRelativeTime).
	pinned map[string][]string

	env string // environmentKey of this invocation, once resolved
}

// invokedListPaging is the serialized path's listPaging (safe under runMu);
// concurrent invocations keep theirs on the invocation.
var invokedListPaging *listPaging

func currentListPaging(ctx context.Context) *listPaging {
	if inv := current(ctx); inv != nil && inv.concurrent {
		return inv.listPaging
	}
	return invokedListPaging
}

// beginListPaging checks --page-key for c: that the key belongs to this
// command and environment, and that the command line holds exactly the list
// flags and arguments it records. expandPageKey wrote the ones the caller left
// out into the command line before cobra parsed it, so what is checked here is
// what was parsed, validated and admitted.
func beginListPaging(c *cobra.Command, args []string) (*listPaging, error) {
	lp := &listPaging{cmd: c, args: args}
	f := c.Flags().Lookup("page-key")
	if f == nil || !f.Changed {
		return lp, nil
	}
	raw := f.Value.String()
	if raw == "" {
		// A loop that feeds back next_page_key would otherwise start over at
		// the last page, which has none.
		return nil, invalidPageKey("--page-key is empty: leave it out to start the list, or pass the next_page_key of a previous page (the last page has none)")
	}
	if !lp.usesGetLimit() {
		return nil, invalidPageKey("%s does not support --page-key yet; use its --limit", lp.commandPath())
	}
	if lp.watching() {
		return nil, invalidPageKey("--page-key cannot be combined with --watch")
	}
	k, err := decodePageKey(raw)
	if err != nil {
		return nil, err
	}
	if k.Command != lp.commandPath() {
		return nil, invalidPageKey("this page key belongs to '%s', not '%s'", k.Command, lp.commandPath())
	}
	env, err := lp.environment()
	if err != nil {
		return nil, err
	}
	if k.Env != env {
		return nil, invalidPageKey("this page key belongs to another environment; run it with the context it came from, or start again without --page-key")
	}
	if !slices.Equal(args, k.Args) {
		return nil, invalidPageKey("the arguments differ from the page key's; drop --page-key to start a new list")
	}
	if err := checkListFlags(c, k); err != nil {
		return nil, err
	}
	lp.key = &k
	return lp, nil
}

// checkListFlags refuses a command line whose list flags differ from the
// key's: a --limit or filter with another value, a filter the key does not
// record, or a flag the key names that the command does not have.
func checkListFlags(c *cobra.Command, k pageKey) error {
	if f := c.Flags().Lookup("limit"); f != nil && f.Value.String() != fmt.Sprint(k.Limit) {
		return invalidPageKey("--limit %s differs from the page key's %d; drop --page-key to start a new list", f.Value.String(), k.Limit)
	}
	for _, name := range slices.Sorted(maps.Keys(k.Flags)) {
		if ownListFlag(c, name) == nil {
			return invalidPageKey("--page-key names --%s, which '%s' does not have", name, strings.TrimPrefix(c.CommandPath(), c.Root().Name()+" "))
		}
	}
	var err error
	c.LocalNonPersistentFlags().VisitAll(func(f *pflag.Flag) {
		if err != nil || !f.Changed || nonListFlags[f.Name] {
			return
		}
		if want, ok := k.Flags[f.Name]; !ok || !slices.Equal(flagValues(f), want) {
			err = invalidPageKey("--%s differs from the page key; drop --page-key to start a new list", f.Name)
		}
	})
	return err
}

// ownListFlag is c's own, non-persistent flag name when it is a list flag (one
// a key records), nil otherwise. It does not merge the inherited flags into
// c's flag set, which the stability floor would then read as c's own.
func ownListFlag(c *cobra.Command, name string) *pflag.Flag {
	f := c.Flags().Lookup(name)
	if f == nil || nonListFlags[name] || c.PersistentFlags().Lookup(name) == f {
		return nil
	}
	for p := c.Parent(); p != nil; p = p.Parent() {
		if p.PersistentFlags().Lookup(name) == f {
			return nil
		}
	}
	return f
}

// expandPageKey writes the list flags, --limit and arguments a --page-key
// records into argv, so cobra parses them like flags typed by hand: each goes
// through the command's validation, the stability floor and the deprecated
// surface, and Parse reports it. A flag or the arguments argv already has are
// left as given; beginListPaging refuses them when they differ from the key.
// A key that cannot be read, or that belongs to another command, leaves argv
// as it is, for beginListPaging to refuse with a message saying why.
func expandPageKey(root *cobra.Command, argv []string) []string {
	raw, ok := pageKeyArg(argv)
	if !ok || raw == "" {
		return argv
	}
	k, err := decodePageKey(raw)
	if err != nil {
		return argv
	}
	c, given, hasArgs := scanCommandLine(root, argv)
	if k.Command != strings.TrimPrefix(c.CommandPath(), root.Name()+" ") {
		return argv
	}

	var add []string
	if !given["limit"] {
		add = append(add, "--limit="+strconv.Itoa(k.Limit))
	}
	for _, name := range slices.Sorted(maps.Keys(k.Flags)) {
		f := ownListFlag(c, name)
		if f == nil || given[name] {
			continue // a flag the command does not have is refused later
		}
		for _, v := range k.Flags[name] {
			if f.Value.Type() == "stringSlice" && strings.ContainsAny(v, `,"`) {
				v = `"` + strings.ReplaceAll(v, `"`, `""`) + `"` // one CSV field
			}
			add = append(add, "--"+name+"="+v)
		}
	}

	end := slices.Index(argv, "--")
	if end < 0 {
		end = len(argv)
	}
	out := slices.Concat(argv[:end], add, argv[end:])
	if !hasArgs && len(k.Args) > 0 {
		if end == len(argv) {
			out = append(out, "--")
		}
		out = append(out, k.Args...)
	}
	return out
}

// pageKeyArg returns the value of --page-key in argv, and whether it is there.
func pageKeyArg(argv []string) (string, bool) {
	for i, a := range argv {
		switch {
		case a == "--":
			return "", false
		case a == "--page-key" && i+1 < len(argv):
			return argv[i+1], true
		case strings.HasPrefix(a, "--page-key="):
			return strings.TrimPrefix(a, "--page-key="), true
		}
	}
	return "", false
}

// scanCommandLine reads argv the way cobra will parse it, without parsing it:
// the command it runs, which flags it gives (by name) and whether it has
// positional arguments. It walks the tree itself rather than calling cobra's
// Find, which merges each command's inherited flags into its own set; the
// stability floor, which runs after this, would then read them as the
// command's own.
func scanCommandLine(root *cobra.Command, argv []string) (c *cobra.Command, given map[string]bool, hasArgs bool) {
	c, given = root, map[string]bool{}
	for i := 0; i < len(argv); i++ {
		a := argv[i]
		switch {
		case a == "--":
			return c, given, hasArgs || i+1 < len(argv)
		case strings.HasPrefix(a, "--"):
			name, _, inline := strings.Cut(a[2:], "=")
			given[name] = true
			if f := lookupFlag(c, name); !inline && f != nil && f.NoOptDefVal == "" {
				i++ // the value is the next argument
			}
		case strings.HasPrefix(a, "-") && len(a) > 1:
			shorts := a[1:]
			for j := 0; j < len(shorts); j++ {
				f := lookupShorthand(c, shorts[j:j+1])
				if f == nil {
					break
				}
				given[f.Name] = true
				if f.NoOptDefVal == "" {
					if j == len(shorts)-1 {
						i++ // -o json
					}
					break // -ojson
				}
			}
		case !hasArgs && subcommand(c, a) != nil:
			c = subcommand(c, a)
		default:
			hasArgs = true // and no later word names a subcommand
		}
	}
	return c, given, hasArgs
}

// subcommand is c's subcommand called name, by name or alias.
func subcommand(c *cobra.Command, name string) *cobra.Command {
	for _, s := range c.Commands() {
		if s.Name() == name || s.HasAlias(name) {
			return s
		}
	}
	return nil
}

// lookupFlag and lookupShorthand find a flag c accepts, its own or inherited,
// without merging the inherited ones into c's flag set.
func lookupFlag(c *cobra.Command, name string) *pflag.Flag {
	for p := c; p != nil; p = p.Parent() {
		if p == c {
			if f := p.Flags().Lookup(name); f != nil {
				return f
			}
		}
		if f := p.PersistentFlags().Lookup(name); f != nil {
			return f
		}
	}
	return nil
}

func lookupShorthand(c *cobra.Command, s string) *pflag.Flag {
	for p := c; p != nil; p = p.Parent() {
		if p == c {
			if f := p.Flags().ShorthandLookup(s); f != nil {
				return f
			}
		}
		if f := p.PersistentFlags().ShorthandLookup(s); f != nil {
			return f
		}
	}
	return nil
}

// pinRelativeTime records, for the list flag name, the instant a time typed
// relative to now ("7d") meant on this page, so the key of the next page
// filters on the same window instead of one that has moved on.
func pinRelativeTime(ctx context.Context, name, typed string, at time.Time) {
	if _, err := parseAgo(typed); err != nil {
		return // an absolute time means the same on every page
	}
	if lp := currentListPaging(ctx); lp != nil {
		if lp.pinned == nil {
			lp.pinned = map[string][]string{}
		}
		lp.pinned[name] = []string{at.UTC().Format(time.RFC3339Nano)}
	}
}

// usesGetLimit reports whether the command's --limit is the get-wide one,
// which the shaping printer applies. A subcommand with a --limit of its own
// limits server-side and does not page with --page-key yet.
func (lp *listPaging) usesGetLimit() bool {
	verb := getVerbOf(lp.cmd)
	if verb == nil || verb == lp.cmd {
		return false
	}
	// Before cobra parses, the inherited flag is not in the command's own set
	// yet; a --limit found there is either the inherited one or the
	// command's own.
	f := lp.cmd.Flags().Lookup("limit")
	return f == nil || f == verb.PersistentFlags().Lookup("limit")
}

// watching reports whether the command runs with --watch, which polls the
// whole list and so does not page.
func (lp *listPaging) watching() bool {
	w, _ := lp.cmd.Flags().GetBool("watch")
	return w
}

// commandPath is the command as a key records it: "get dashboards".
func (lp *listPaging) commandPath() string {
	return strings.TrimPrefix(lp.cmd.CommandPath(), lp.cmd.Root().Name()+" ")
}

func (lp *listPaging) environment() (string, error) {
	if lp.env != "" {
		return lp.env, nil
	}
	cfg, err := loadConfig(cmdContext(lp.cmd))
	if err != nil {
		return "", err
	}
	ctx, err := cfg.CurrentContextObj()
	if err != nil {
		return "", err
	}
	lp.env = environmentKey(ctx.Environment)
	return lp.env, nil
}

// pageRequest is what a command that fetches only the page it prints asks
// the API for: where to start, and how many items. ok is false when the
// invocation does not page (no --limit outside agent mode, or a command with
// a --limit of its own); the command then fetches the whole list.
func (lp *listPaging) pageRequest() (start httpclient.Cursor, limit int, ok bool) {
	if lp == nil || !lp.usesGetLimit() {
		return httpclient.Cursor{}, 0, false
	}
	limit = getListPageLimit(cmdContext(lp.cmd))
	if limit <= 0 {
		return httpclient.Cursor{}, 0, false
	}
	if lp.key != nil {
		start = lp.key.Cursor
	}
	return start, limit, true
}

// serve records that the command fetched only the page it prints, count
// items: next is where the following page starts (nil on the last page).
func (lp *listPaging) serve(next *httpclient.Cursor, total *int, count int) {
	lp.served, lp.next, lp.total, lp.count = true, next, total, count
}

// listPageRequest and serveListPage are pageRequest and serve for the
// invocation in ctx.
func listPageRequest(ctx context.Context) (httpclient.Cursor, int, bool) {
	return currentListPaging(ctx).pageRequest()
}

func serveListPage(ctx context.Context, next *httpclient.Cursor, total *int, count int) {
	if lp := currentListPaging(ctx); lp != nil {
		lp.serve(next, total, count)
	}
}

// fetchList lists the items a get list verb prints. When the invocation pages
// it fetches only that page through page, from where --page-key left off, and
// reports the next one; otherwise it fetches the whole list through all. A
// command whose filter needs every item calls all itself.
func fetchList[T any](ctx context.Context,
	page func(context.Context, httpclient.Cursor, int) (httpclient.PageResult[T], error),
	all func() ([]T, error),
) ([]T, error) {
	start, limit, ok := listPageRequest(ctx)
	if !ok {
		return all()
	}
	res, err := page(ctx, start, limit)
	if err != nil {
		return nil, err
	}
	serveListPage(ctx, res.Next, res.TotalCount, len(res.Items))
	return res.Items, nil
}

// listTotal is the count of a get list that printed n items: the API's total
// when the command fetched only its page, n when it fetched the whole list.
func listTotal(ctx context.Context, n int) int {
	if lp := currentListPaging(ctx); lp != nil && lp.served && lp.total != nil {
		return *lp.total
	}
	return n
}

// keyFitsHowTheListWasFetched refuses a key made for the other way of paging:
// a position in a list paged in memory (o) for a list that fetched only its
// page, or an API page key (k, s, p) for one paged in memory. Both happen only
// when a list changed how it pages between dtctl versions; continuing would
// silently start the list again.
func (lp *listPaging) keyFitsHowTheListWasFetched() error {
	if lp.key == nil {
		return nil
	}
	c := lp.key.Cursor
	inMemory := c.Offset != 0
	served := c.Key != "" || c.Skip != 0 || c.PageSize != 0
	if (lp.served && inMemory) || (!lp.served && served) {
		return invalidPageKey("--page-key was made by a dtctl version that paged this list differently; start again without --page-key")
	}
	return nil
}

// keyFor encodes the page key of the page that starts at cur, pos items into
// the list.
func (lp *listPaging) keyFor(cur httpclient.Cursor, pos int) (string, error) {
	env, err := lp.environment()
	if err != nil {
		return "", err
	}
	k := pageKey{
		V:       pageKeyVersion,
		Command: lp.commandPath(),
		Args:    lp.args,
		Env:     env,
		Limit:   getListPageLimit(cmdContext(lp.cmd)),
		Pos:     pos,
		Cursor:  cur,
	}
	lp.cmd.LocalNonPersistentFlags().VisitAll(func(f *pflag.Flag) {
		if f.Changed && !nonListFlags[f.Name] {
			if k.Flags == nil {
				k.Flags = map[string][]string{}
			}
			if v, ok := lp.pinned[f.Name]; ok {
				k.Flags[f.Name] = v
			} else {
				k.Flags[f.Name] = flagValues(f)
			}
		}
	})
	return k.encode()
}

// Served, Offset, KeyAt and Command implement output.Paging.

func (lp *listPaging) Served() (string, *int, bool, error) {
	if err := lp.keyFitsHowTheListWasFetched(); err != nil {
		return "", nil, false, err
	}
	if !lp.served {
		return "", nil, false, nil
	}
	if lp.next == nil {
		return "", lp.total, true, nil
	}
	key, err := lp.keyFor(*lp.next, lp.Offset()+lp.count)
	return key, lp.total, true, err
}

// Offset is how many items come before this page: the position the key
// recorded, kept by the cursor for a list paged in memory and alongside it
// for one that fetched only its page.
func (lp *listPaging) Offset() int {
	switch {
	case lp.key == nil:
		return 0
	case lp.served:
		return lp.key.Pos
	default:
		return lp.key.Offset
	}
}

func (lp *listPaging) KeyAt(offset int) (string, error) {
	return lp.keyFor(httpclient.Cursor{Offset: offset}, 0)
}

// Command is the ready-to-run command for a page: the same command and
// arguments, the --context and --fields it ran with, and the key, which
// carries the rest.
func (lp *listPaging) Command(key string) string {
	parts := []string{"dtctl", lp.commandPath()}
	for _, a := range lp.args {
		parts = append(parts, quoteCommandArg(a))
	}
	if f := lp.cmd.Flags().Lookup("context"); f != nil && f.Changed {
		parts = append(parts, "--context", quoteCommandArg(f.Value.String()))
	}
	if f := lp.cmd.Flags().Lookup("fields"); f != nil && f.Changed {
		parts = append(parts, "--fields", quoteCommandArg(f.Value.String()))
	}
	parts = append(parts, "--page-key", key)
	return strings.Join(parts, " ")
}

// getListPageLimit is the page size the shaping printer applies to a get
// list: the get-wide --limit, or agent mode's default page when it was not
// given.
func getListPageLimit(ctx context.Context) int {
	limit := listShapeLimit(ctx)
	if agentMode(ctx) && usesDefaultGetLimit(currentInvokedGetCmd(ctx)) {
		limit = agentDefaultPage
	}
	return limit
}

// listPagingFor is the output.Paging of this invocation's get list, nil when
// it does not page with the get-wide --limit, or watches the list (a watch
// cuts each poll to --limit and hands out no page key).
func listPagingFor(ctx context.Context) output.Paging {
	lp := currentListPaging(ctx)
	if lp == nil || !lp.usesGetLimit() || lp.watching() {
		return nil
	}
	return lp
}
