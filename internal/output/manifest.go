package output

import "time"

// EnvelopeVersion is the current agent-envelope contract version (D31). It is
// introduced at 1 with the spill feature and must be incremented on any future
// backward-incompatible shape change. Consumers MUST treat an unrecognised
// result.kind as opaque and fall back to context (the forward-compat rule).
const EnvelopeVersion = 1

// result.kind discriminator values (D2). A consumer branches once on this.
const (
	// KindRecords is today's inline behaviour: the rows are returned directly.
	KindRecords = "records"
	// KindResultFile means the result was spilled to disk; the payload is a
	// manifest (stats + sample + a file handle).
	KindResultFile = "result-file"
	// KindSummaryOnly means the result was large but there was no writable
	// filesystem; the manifest is returned without a path (stats + sample only).
	KindSummaryOnly = "summary-only"
	// KindFileSummary is emitted by Layer 2 `dtctl inspect` for the re-derived
	// manifest primitives (--schema/--stats/--sample): the on-disk re-derivation
	// of the schema/stats/sample shape from a spilled file (INSPECT IN5). It is a
	// new kind, so a pre-inspect consumer treats it as opaque and falls back to
	// context — non-breaking by construction (D31).
	KindFileSummary = "file-summary"
	// KindDocumentFile means an opaque document — not a row set — was written to
	// disk and the payload is a handle to it. It is emitted by
	// `dtctl describe api --raw`, whose payload is one published OpenAPI document
	// rather than records, so none of the row/column primitives apply. Another new
	// kind, opaque to older consumers (D31).
	KindDocumentFile = "document-file"
	// KindFileList is emitted by `dtctl inspect --list`: an enumeration of the
	// spilled files visible in the active context's partition, each with its
	// sidecar provenance. It lets an agent recover a file handle that has aged out
	// of its context (the original spill envelope was trimmed/summarised) from disk
	// rather than re-querying Grail. Another new kind, opaque to older consumers
	// (D31).
	KindFileList = "file-list"
)

// Stable spill-file error codes (D32). These are part of the versioned envelope
// contract and are consumed by Layer 2 (`dtctl inspect`) when it acts on a
// handed-out path that has since become mortal (TTL prune / overwrite / delete).
const (
	ErrCodeSpillFileNotFound     = "spill_file_not_found"
	ErrCodeSpillFileUnreadable   = "spill_file_unreadable"
	ErrCodeSpillFileWrongContext = "spill_file_wrong_context"
)

// SampleStats wraps per-column stats computed on a sampled result (D23). When a
// result is sampled the stats move out of the manifest's top-level `columns`
// into this block, each column additionally carrying basis:"sample", so an
// agent cannot read a sample-based figure as population truth.
type SampleStats struct {
	Basis   string        `json:"basis"` // always "sample"
	Columns []ColumnStats `json:"columns"`
}

// InlineRecords is the result payload for the KindRecords envelope (D2): the
// result was small enough to return inline, so the rows are carried directly,
// still behind the same self-describing discriminator so an agent branches on
// result.kind uniformly across inline and spilled results (D2/D31). Emitted only
// in agent mode on the spill-aware path; the non-spill output path is unchanged.
// Query metadata rides on the envelope's top-level `metadata` key (Response.Metadata),
// not inside the result payload, so it is placed identically for inline and
// spilled results.
//
// When the result was compacted (--compact, the agent-mode default), Constant
// carries the columns that hold the same value in every row and Records omits
// them along with every null value; a row is `constant ∪ record`, an absent key
// meaning null (see CompactRecords). Constant precedes Records so a reader sees
// it first, and it is omitted when nothing was hoisted.
//
// Types is the DQL per-column type block (indexRange + mappings), set only when
// the caller explicitly asked for it (--include-types) and the API returned it.
// It describes the full result, so it is the same whether the rows were
// compacted, clipped or cut by an output budget.
type InlineRecords struct {
	Kind     string                   `json:"kind"`
	Constant map[string]interface{}   `json:"constant,omitempty"`
	Records  []map[string]interface{} `json:"records"`
	Types    interface{}              `json:"types,omitempty"`
}

// InlineRecordsEncoded is the KindRecords payload when the agent asked for a
// dense row encoding (`-o toon`). It carries the same `kind` discriminator as
// InlineRecords so a consumer branches identically, but `records` is an encoded
// string rather than native JSON, and `encoding` names the codec so the string
// is self-describing. Keeping the envelope here is what makes `-o toon` behave
// the same way either side of the spill threshold: below it the rows come back
// encoded under this shape, above it as a `result-file` manifest — never as a
// bare TOON document with no `ok`/`context`.
// Constant is the compaction's hoisted columns, as on InlineRecords; it stays
// native JSON rather than joining the encoded string, and so does Types.
type InlineRecordsEncoded struct {
	Kind     string                 `json:"kind"`
	Encoding string                 `json:"encoding"`
	Constant map[string]interface{} `json:"constant,omitempty"`
	Records  string                 `json:"records"`
	Types    interface{}            `json:"types,omitempty"`
}

// SpecFileManifest is the result payload for the KindDocumentFile envelope: a
// handle to a written document plus enough provenance to know what it is. It is
// deliberately not ResultFileManifest — that shape promises rows, columns and a
// row sample, and every one of those would be a lie about an API specification.
type SpecFileManifest struct {
	Kind   string `json:"kind"`
	Path   string `json:"path"`
	Format string `json:"format"`
	Bytes  int64  `json:"bytes"`
	// API is the API the document describes, as the environment's index names it.
	API string `json:"api,omitempty"`
	// Document is the environment-relative path the document was fetched from.
	Document string `json:"document,omitempty"`
}

// ResultFileManifest is the result payload for the KindResultFile /
// KindSummaryOnly envelope shapes. It is the in-session contract; the on-disk
// SidecarManifest (D34) carries the same provenance for cross-session use.
type ResultFileManifest struct {
	Kind string `json:"kind"`
	// Path is the on-disk location of the spilled file. Omitted for
	// summary-only (no writable filesystem).
	Path string `json:"path,omitempty"`
	// Query is the original DQL text, recorded so a stale-file recovery can
	// suggest a concrete re-query (D32).
	Query  string `json:"query,omitempty"`
	Format string `json:"format"`
	Rows   int    `json:"rows"`
	// Bytes is the size of the spilled data file. Omitted for summary-only.
	Bytes       int64  `json:"bytes,omitempty"`
	ContextName string `json:"context_name,omitempty"`
	// TenantID is provenance kept in the manifest, not the path (D9).
	TenantID      string  `json:"tenant_id,omitempty"`
	Sampled       bool    `json:"sampled,omitempty"`
	SamplingRatio float64 `json:"sampling_ratio,omitempty"`

	// Constant and NullColumns are set when the result was compacted
	// (--compact, the agent-mode default): the columns holding one value in
	// every row are collapsed into Constant, the all-null ones are listed by
	// name, and neither appears again in Columns / SampleStats or SampleRows.
	// The on-disk sidecar keeps the full per-column profile.
	Constant    map[string]interface{} `json:"constant,omitempty"`
	NullColumns []string               `json:"null_columns,omitempty"`

	// Exactly one of Columns / SampleStats is populated: Columns when the
	// result was not sampled, SampleStats (with per-column basis) when it was.
	Columns     []ColumnStats `json:"columns,omitempty"`
	SampleStats *SampleStats  `json:"sample_stats,omitempty"`

	// ColumnsOmitted lists, by name, the columns whose per-column profile was
	// dropped from this envelope to keep it compact for a wide result (the
	// least-populated columns; see CapColumnsForEnvelope). Full stats for every
	// column — including these — are in the on-disk sidecar manifest. Empty when
	// no columns were omitted.
	ColumnsOmitted []string `json:"columns_omitted,omitempty"`

	SampleRows []map[string]interface{} `json:"sample_rows,omitempty"`

	// Types is the DQL per-column type block, as on InlineRecords: set only for
	// an explicit --include-types, and describing the full spilled result.
	Types interface{} `json:"types,omitempty"`
}

// SetStats places the computed column stats in the correct location depending on
// whether the result was sampled (D23): population stats go under `columns`,
// sampled stats go under `sample_stats` with basis:"sample".
func (m *ResultFileManifest) SetStats(cols []ColumnStats, sampled bool) {
	if sampled {
		m.SampleStats = &SampleStats{Basis: "sample", Columns: cols}
		m.Columns = nil
		return
	}
	m.Columns = cols
	m.SampleStats = nil
}

// SidecarManifest is the tiny on-disk JSON written next to the spilled data file
// (D34): q-<hash>.manifest.json. A spilled file can outlive its session, and
// sampled/sampling_ratio/tenant_id/query cannot be re-derived from raw rows, so
// they are persisted here for Layer 2's inspect to (a) present sampled stats
// honestly, (b) refuse cross-context reads, and (c) suggest a concrete re-query
// when the file is gone.
type SidecarManifest struct {
	EnvelopeVersion int           `json:"envelope_version"`
	Format          string        `json:"format"`
	Sampled         bool          `json:"sampled"`
	SamplingRatio   float64       `json:"sampling_ratio,omitempty"`
	TenantID        string        `json:"tenant_id,omitempty"`
	ContextName     string        `json:"context_name,omitempty"`
	Query           string        `json:"query,omitempty"`
	Rows            int           `json:"rows"`
	Bytes           int64         `json:"bytes"`
	Created         time.Time     `json:"created"`
	Columns         []ColumnStats `json:"columns,omitempty"`

	// Segments are the filter segments the query ran with (--segment /
	// --segments-file), as sent to Grail: they narrow what the query reads, so
	// Query alone does not reproduce the rows. Omitted when the query ran
	// without segments; a sidecar written before this field has none.
	Segments []SidecarSegment `json:"segments,omitempty"`
}

// SidecarSegment is one filter segment of a spilled query: its id and variable
// bindings, in the shape of the query API's filterSegments entry (and of a
// --segments-file entry).
type SidecarSegment struct {
	ID        string                   `json:"id"`
	Variables []SidecarSegmentVariable `json:"variables,omitempty"`
}

// SidecarSegmentVariable is a variable binding of a SidecarSegment.
type SidecarSegmentVariable struct {
	Name   string   `json:"name"`
	Values []string `json:"values"`
}
