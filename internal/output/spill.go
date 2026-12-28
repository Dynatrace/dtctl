package output

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

// Spill privacy/perm defaults (D12). Directories are owner-only, files
// owner-only read/write — spilled results are raw telemetry at rest.
const (
	spillDirMode  os.FileMode = 0o700
	spillFileMode os.FileMode = 0o600
)

// DefaultSpillTTL bounds how long spilled telemetry sits on disk (D11). It
// doubles as a privacy exposure-window bound.
const DefaultSpillTTL = 24 * time.Hour

// pruneThrottle gates opportunistic TTL pruning so we sweep at most ~hourly
// (no stat-storm, no daemon) — D11.
const pruneThrottle = time.Hour

const (
	pruneMarkerName = ".last-prune"
	spillSubdir     = "results"
	tmpSuffix       = ".tmp"
)

// SpillBaseDir resolves the base directory for managed spills (D7). Resolution:
// an explicit preferred dir (config spill.dir / DTCTL_SPILL_DIR) if writable →
// the OS user cache dir → $TMPDIR. Returns an error only if none are usable, in
// which case the caller degrades to summary-only (D8). The returned bool
// reports whether the location is the managed cache (false ⇒ a user-chosen dir
// that opts out of the managed privacy guarantees, D25).
func SpillBaseDir(preferred string) (dir string, managed bool, err error) {
	if preferred != "" {
		full := filepath.Join(preferred, spillSubdir)
		if ProbeWritable(full) {
			return full, false, nil
		}
		return "", false, fmt.Errorf("spill dir %q is not writable", preferred)
	}

	if cache, cerr := os.UserCacheDir(); cerr == nil {
		full := filepath.Join(cache, "dtctl", spillSubdir)
		if ProbeWritable(full) {
			return full, true, nil
		}
	}

	tmp := filepath.Join(os.TempDir(), "dtctl", spillSubdir)
	if ProbeWritable(tmp) {
		return tmp, true, nil
	}

	return "", false, fmt.Errorf("no writable spill location")
}

var contextSanitizer = regexp.MustCompile(`[^A-Za-z0-9._-]+`)

// SanitizeContextName makes a context name safe to use as a single path
// segment (D9). Empty/degenerate names collapse to "default".
func SanitizeContextName(name string) string {
	s := contextSanitizer.ReplaceAllString(name, "-")
	s = strings.Trim(s, "-._")
	if s == "" {
		return "default"
	}
	return s
}

// SpillHash returns the short stable digest used in the spill filename
// q-<hash>.<ext> (D10). It is computed over the canonical query + timeframe +
// segments + sampling so re-running the same query overwrites in place rather
// than accumulating. It is deliberately NOT a cache key — re-runs always
// re-query Grail and overwrite (D10 Non-Goal).
func SpillHash(parts ...string) string {
	h := sha256.New()
	for _, p := range parts {
		_, _ = io.WriteString(h, p)
		_, _ = h.Write([]byte{0}) // domain separator between parts
	}
	sum := h.Sum(nil)
	return hex.EncodeToString(sum[:4]) // 8 hex chars, e.g. "7f3a9c12"
}

// ProbeWritable reports whether dir can be created and written to. It does not
// trust config; it probes (D8) by ensuring the dir exists and creating then
// removing a marker file.
func ProbeWritable(dir string) bool {
	if err := os.MkdirAll(dir, spillDirMode); err != nil {
		return false
	}
	f, err := os.CreateTemp(dir, ".probe-*")
	if err != nil {
		return false
	}
	name := f.Name()
	_ = f.Close()
	_ = os.Remove(name)
	return true
}

// WriteSpillFile writes data atomically to targetPath: it writes to a unique
// temp file in the same directory and rename(2)s it onto the final name on
// success (D22). A crashed/partial spill leaves only a .tmp that the TTL prune
// sweeps; readers never observe a half-written file. Returns the number of
// bytes written. The parent directory is created with 0700 and the file ends up
// 0600.
func WriteSpillFile(targetPath string, write func(io.Writer) error) (int64, error) {
	dir := filepath.Dir(targetPath)
	if err := os.MkdirAll(dir, spillDirMode); err != nil {
		return 0, err
	}

	base := filepath.Base(targetPath)
	tmp, err := os.CreateTemp(dir, base+".*"+tmpSuffix)
	if err != nil {
		return 0, err
	}
	tmpName := tmp.Name()
	// Best-effort cleanup if we don't make it to the rename.
	committed := false
	defer func() {
		if !committed {
			_ = os.Remove(tmpName)
		}
	}()

	counter := &countingWriter{w: tmp}
	if werr := write(counter); werr != nil {
		_ = tmp.Close()
		return 0, werr
	}
	if cerr := tmp.Close(); cerr != nil {
		return 0, cerr
	}
	if err := os.Chmod(tmpName, spillFileMode); err != nil {
		return 0, err
	}
	if err := os.Rename(tmpName, targetPath); err != nil {
		return 0, err
	}
	committed = true
	return counter.n, nil
}

// WriteSidecar writes the on-disk sidecar manifest next to a spilled data file
// (D34). For data file q-<hash>.<ext> the sidecar is q-<hash>.manifest.json. It
// uses the same atomic temp+rename and 0600 perms, and is intended to be written
// LAST so its presence implies a complete data file.
func WriteSidecar(dataPath string, sc *SidecarManifest) error {
	sidecarPath := SidecarPathFor(dataPath)
	data, err := json.MarshalIndent(sc, "", "  ")
	if err != nil {
		return err
	}
	_, err = WriteSpillFile(sidecarPath, func(w io.Writer) error {
		_, werr := w.Write(data)
		return werr
	})
	return err
}

// SidecarPathFor returns the sidecar manifest path for a spilled data file.
func SidecarPathFor(dataPath string) string {
	dir := filepath.Dir(dataPath)
	base := filepath.Base(dataPath)
	stem := strings.TrimSuffix(base, filepath.Ext(base))
	return filepath.Join(dir, stem+".manifest.json")
}

// FormatForExt maps a spilled-file extension to its spill format, or "" for a
// missing/unrecognised extension. It is the single source of truth for the
// extension→format mapping shared by the query spill path, `inspect`'s readers,
// and the re-spill path (so the supported-format set cannot drift between them).
func FormatForExt(path string) string {
	switch strings.ToLower(strings.TrimPrefix(filepath.Ext(path), ".")) {
	case "jsonl", "ndjson":
		return "jsonl"
	case "json":
		return "json"
	case "csv":
		return "csv"
	case "parquet":
		return "parquet"
	default:
		return ""
	}
}

// ExtForFormat maps a spill format to the file extension used on disk. It is the
// inverse of FormatForExt and the single source of truth for the format→extension
// mapping (shared by query and inspect re-spill); an unknown format defaults to
// the jsonl extension to match the default spill format.
func ExtForFormat(format string) string {
	switch strings.ToLower(format) {
	case "csv":
		return "csv"
	case "json":
		return "json"
	case "parquet":
		return "parquet"
	default:
		return "jsonl"
	}
}

// ReadSidecar reads and decodes the sidecar manifest next to a spilled data file
// (D34). It returns (nil, nil) when no sidecar exists — an older spill or a
// hand-copied bare file — so a caller can degrade gracefully (Layer 2 still does
// row access and schema re-derivation without it, only losing provenance). A
// present-but-corrupt sidecar returns an error.
func ReadSidecar(dataPath string) (*SidecarManifest, error) {
	data, err := os.ReadFile(SidecarPathFor(dataPath))
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	var sc SidecarManifest
	if err := json.Unmarshal(data, &sc); err != nil {
		return nil, fmt.Errorf("corrupt sidecar manifest: %w", err)
	}
	return &sc, nil
}

// ManagedContextFor reports whether path lies inside a managed spill cache tree
// (D7) and, if so, the context-partition segment it sits under (D9). It does not
// touch the filesystem or require the location to be writable — it is a pure
// path comparison used by Layer 2 to refuse cross-context reads structurally,
// before opening the file. ok is false for user-chosen paths (--spill-to /
// DTCTL_SPILL_DIR), which opt out of partitioning (D25) and so carry no
// structural context guarantee.
func ManagedContextFor(path string) (contextName string, ok bool) {
	abs, err := filepath.Abs(path)
	if err != nil {
		return "", false
	}
	for _, base := range managedBaseCandidates() {
		baseAbs, err := filepath.Abs(base)
		if err != nil {
			continue
		}
		rel, err := filepath.Rel(baseAbs, abs)
		if err != nil {
			continue
		}
		// rel must descend into the tree: <context>/q-<hash>.<ext> ⇒ two segments,
		// the first being the context partition. A rel that escapes the base
		// (starts with "..") or is shallow is not a managed path.
		if strings.HasPrefix(rel, "..") {
			continue
		}
		parts := strings.Split(rel, string(filepath.Separator))
		if len(parts) >= 2 && parts[0] != "" && parts[0] != ".." {
			return parts[0], true
		}
	}
	return "", false
}

// managedBaseCandidates returns the managed spill base dirs (D7) that
// ManagedContextFor compares against, in resolution order. Unlike SpillBaseDir
// it neither probes nor creates anything — it only needs the candidate roots.
func managedBaseCandidates() []string {
	var bases []string
	if cache, err := os.UserCacheDir(); err == nil {
		bases = append(bases, filepath.Join(cache, "dtctl", spillSubdir))
	}
	bases = append(bases, filepath.Join(os.TempDir(), "dtctl", spillSubdir))
	return bases
}

// SpillRetention is how long each part of the managed spill cache is kept.
// The cache holds the results of every context, one partition per context
// (SanitizeContextName), and a context may set its own spill.ttl, so a prune
// keeps each partition for its context's TTL rather than for the TTL of the
// run that happens to prune.
type SpillRetention struct {
	// TTL applies to stray .tmp files (D22) and to files outside any context
	// partition: the pruning run's own TTL.
	TTL time.Duration
	// Fallback applies to a partition with no entry in Partitions: a context
	// that sets no TTL of its own, or no longer exists.
	Fallback time.Duration
	// Partitions maps a context partition, keyed by PartitionKey, to the
	// longest TTL of the contexts that share it.
	Partitions map[string]time.Duration
}

// PartitionKey is the key of a context partition in SpillRetention.Partitions:
// its name case-folded, since on a case-insensitive filesystem (Windows, a
// default macOS volume) partitions that differ only in case are one directory.
func PartitionKey(partition string) string {
	return strings.ToLower(partition)
}

// forFile returns the TTL for a file at rel, relative to the cache root.
func (r SpillRetention) forFile(rel string) time.Duration {
	parts := strings.Split(rel, string(filepath.Separator))
	if len(parts) < 2 || strings.HasSuffix(rel, tmpSuffix) {
		return orDefaultTTL(r.TTL)
	}
	if ttl, ok := r.Partitions[PartitionKey(parts[0])]; ok && ttl > 0 {
		return ttl
	}
	return orDefaultTTL(r.Fallback)
}

func orDefaultTTL(ttl time.Duration) time.Duration {
	if ttl <= 0 {
		return DefaultSpillTTL
	}
	return ttl
}

// PruneOldSpills prunes the managed cache with one TTL for every file. See
// PruneSpills, which the spill paths use.
func PruneOldSpills(baseDir string, ttl time.Duration) {
	PruneSpills(baseDir, SpillRetention{TTL: ttl, Fallback: ttl})
}

// PruneSpills opportunistically deletes spilled files (and stray .tmp files,
// D22) older than their retention (SpillRetention), throttled to ~hourly via a
// marker so we never stat-storm (D11). Errors are swallowed: pruning is
// best-effort and must never fail a query.
func PruneSpills(baseDir string, retention SpillRetention) {
	if baseDir == "" {
		return
	}
	marker := filepath.Join(baseDir, pruneMarkerName)
	if info, err := os.Stat(marker); err == nil {
		if time.Since(info.ModTime()) < pruneThrottle {
			return // pruned recently; skip
		}
	}
	// Touch the marker first so concurrent runs don't all prune at once.
	if err := os.MkdirAll(baseDir, spillDirMode); err != nil {
		return
	}
	_ = os.WriteFile(marker, []byte(time.Now().UTC().Format(time.RFC3339)), spillFileMode)

	now := time.Now()
	_ = filepath.WalkDir(baseDir, func(path string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return nil
		}
		if filepath.Base(path) == pruneMarkerName {
			return nil
		}
		rel, rerr := filepath.Rel(baseDir, path)
		if rerr != nil {
			return nil
		}
		info, ierr := d.Info()
		if ierr != nil {
			return nil
		}
		if info.ModTime().Before(now.Add(-retention.forFile(rel))) {
			_ = os.Remove(path)
		}
		return nil
	})
}

// JSONLayout is how a JSON value is laid out where it is printed: compact (the
// zero value), or indented by Indent per level with every line after the first
// carrying Prefix, the indentation of the depth the value sits at inside its
// document. Measuring a value with the layout it is printed in counts exactly
// the bytes it takes there.
type JSONLayout struct {
	Prefix string
	Indent string
	// Lines is JSON Lines, as JSONLPrinter prints a slice: each element compact
	// on a line of its own, with no array framing, and nothing at all for an
	// empty slice. Prefix and Indent do not apply.
	Lines bool
}

// JSONLinesLayout is the layout of rows printed with -o jsonl.
var JSONLinesLayout = JSONLayout{Lines: true}

// IndentedJSONLayout is the layout of a value depth levels deep in a document
// printed with the JSON printer's 2-space indentation; depth 0 is the root.
func IndentedJSONLayout(depth int) JSONLayout {
	return JSONLayout{Prefix: strings.Repeat(jsonIndent, depth), Indent: jsonIndent}
}

// MeasureSerializedBytes serialises records in the chosen display encoding and
// returns the byte count plus the normalised encoding name used (D24). The
// threshold is measured against the actual encoding the invocation will emit so
// the byte count is a faithful proxy for the tokens the agent would otherwise
// receive (50 KB of JSON ≠ 50 KB of toon). table/wide/chart-style formats are
// measured as json because that is what agent mode actually emits.
//
// layout is the JSON layout the rows are printed in, which the caller knows:
// compact in an agent envelope piped to a tool or a model, indented at the
// rows' depth on a terminal (EnvelopeRecordsLayout). Measured with the printer's
// root-level indentation instead, a piped agent result was overstated by up to
// 2.5x for narrow rows, so --spill=auto spilled results under --spill-threshold (#570).
// For json the count is then exactly the bytes the value occupies in the
// printed document, plus one for the newline that ends a top-level encoding;
// with JSONLinesLayout it is exactly what JSONLPrinter writes (-o jsonl
// outside agent mode). layout does not affect csv, yaml and toon; inside an agent envelope those are
// carried as a JSON string, and the count is the text before string escaping.
//
// Nothing is kept: bytes go to io.Discard and only the count is returned. The
// JSON measurement — the one every agent-mode query pays, since json is the
// agent display encoding — streams element by element (streamJSONArray) rather
// than handing the whole slice to json.Encoder, whose indenting buffers the
// entire serialised result twice over. That transient buffer, not the column
// statistics or the row sample, was what made a spilling query peak higher than
// a non-spilling one (#467).
//
// For -o auto the encoding is the one ChooseAutoFormat picks for records.
func MeasureSerializedBytes(records interface{}, format string, layout JSONLayout) (int64, string) {
	if IsAutoFormat(format) {
		format = ChooseAutoFormat(records).Format
	}
	enc := NormalizeMeasureEncoding(format)
	counter := &countingWriter{w: io.Discard}
	if enc == "json" && layout.Lines {
		// The printer itself, into the counter: it already encodes one element
		// at a time, and it is by construction what -o jsonl writes — including
		// its zero bytes for an empty slice, and for a non-slice it refuses.
		_ = (&JSONLPrinter{writer: counter}).PrintList(records)
		return counter.n, enc
	}
	if enc == "json" {
		handled, err := streamJSONArray(counter, records, layout.Prefix, layout.Indent)
		if handled && err == nil {
			return counter.n, enc
		}
		// Unstreamable shape, or an element that failed to marshal partway
		// through: drop the partial count and measure the whole value the way it
		// will actually be printed. At the root with the printer's indent this
		// is byte for byte what the JSON printer writes.
		counter.n = 0
		je := json.NewEncoder(counter)
		je.SetIndent(layout.Prefix, layout.Indent)
		_ = je.Encode(records)
		return counter.n, enc
	}
	p := NewPrinterWithOpts(PrinterOptions{Format: enc, Writer: counter})
	_ = p.PrintList(records)
	return counter.n, enc
}

// NormalizeMeasureEncoding maps a display format to the encoding the bytes are
// actually measured (and emitted) as in agent mode. Human-readable layouts that
// agent mode never emits collapse to json.
func NormalizeMeasureEncoding(format string) string {
	switch strings.ToLower(strings.TrimSpace(format)) {
	case "csv":
		return "csv"
	case "toon":
		return "toon"
	case "yaml", "yml":
		return "yaml"
	case "json", "ndjson", "jsonl":
		return "json"
	default:
		// table/wide/chart/sparkline/etc. are not emitted in agent mode.
		return "json"
	}
}

// countingWriter counts bytes written through it so a spill can report the
// on-disk file size without a follow-up stat.
type countingWriter struct {
	w io.Writer
	n int64
}

func (c *countingWriter) Write(p []byte) (int, error) {
	n, err := c.w.Write(p)
	c.n += int64(n)
	return n, err
}
