package apply

import (
	"fmt"
	"math"
	"net/http"
	"strconv"
	"time"

	"github.com/Dynatrace/dtctl/internal/resources/document"
	"github.com/Dynatrace/dtctl/internal/util/format"
	"github.com/Dynatrace/dtctl/sdk/httpclient"
)

// fileVersion returns the document version a file says it updates, and
// whether it carries one.
//
// Only an envelope carries one: a file that wraps the content under
// "content", the shape 'dtctl get document -o yaml' writes, whose root
// "version" is the document's. A file that is only the content (a dashboard
// with its tiles at the root, or a custom document's body, which may have a
// "content" that is not an object and a "version" of its own) has no document
// version: its root "version" is the content's own. Which one a file is, the
// payload extractor decides (DocumentPayload.Envelope), so the version is
// never part of what the update stores: a file whose "content" is an object
// is an envelope however it was written, and only that object is stored.
// The version counts for whichever document the update targets, --id
// included: a file that carries one says which version it overwrites.
//
// Without a version the update goes ahead over the live version, as it always
// has. A root "version" that is not a version number is an error.
func fileVersion(envelope bool, version interface{}) (int, bool, error) {
	if !envelope || version == nil {
		return 0, false, nil
	}
	switch v := version.(type) {
	case float64:
		if v == math.Trunc(v) && v >= 1 && v <= math.MaxInt32 {
			return int(v), true, nil
		}
	case string:
		if n, err := strconv.Atoi(v); err == nil && n >= 1 {
			return n, true, nil
		}
	}
	return 0, false, fmt.Errorf("the file's version %v is not a document version: it must be the whole number 'dtctl get document -o yaml' writes, or left out", version)
}

// lockVersion is fileVersion for an update made with opts. --overwrite writes
// over the live version whatever the file says, so under it a root "version"
// that is not a document version is no error: the file just has no lock.
func lockVersion(envelope bool, version interface{}, opts ApplyOptions) (int, bool, error) {
	v, has, err := fileVersion(envelope, version)
	if err != nil && opts.Overwrite {
		return 0, false, nil
	}
	return v, has, err
}

// StaleDocumentError is a document update whose file was exported at another
// version than the live document's: writing it would undo the changes made
// since. It unwraps to a 409, so the agent envelope reports a conflict, as the
// API does for a write at a version that is not the current one.
type StaleDocumentError struct {
	// ID is the document's id, and DocType its type.
	ID      string
	DocType string
	// FileVersion is the version the file carries; LiveVersion the document's.
	FileVersion int
	LiveVersion int
	// ModifiedBy and ModifiedTime say who wrote the live version and when;
	// empty and zero when the API did not say.
	ModifiedBy   string
	ModifiedTime time.Time
	// Diff is how the file's content differs from the live version's, as
	// document.ConflictDiff renders it: what to redo the edits on. Empty when
	// the live content could not be read, or either is not text.
	Diff string

	msg string
	err error
}

func (e *StaleDocumentError) Error() string { return e.msg }

func (e *StaleDocumentError) Unwrap() error { return e.err }

// ConflictDiff is the diff an error report shows after the message: to a
// person under it, to an agent as the envelope's diff.
func (e *StaleDocumentError) ConflictDiff() string { return e.Diff }

// addDiff sets e.Diff to the diff from the live content of the document to
// content, the content the file would have written, shown in the file's
// format, as. source is the file's name (StdinSourceFile for stdin), empty
// when not known. The live content is read again for it: when that fails, the
// error goes without a diff.
func (e *StaleDocumentError) addDiff(handler *document.Handler, content []byte, source string, as format.Format) {
	live, err := handler.Get(e.ID)
	if err != nil {
		return
	}
	liveVersion := e.LiveVersion
	if live.Version > 0 {
		liveVersion = live.Version
	}
	if source == "" {
		source = "the file"
	}
	e.Diff = document.ConflictDiff(live.Content, content, as,
		fmt.Sprintf("live %s (version %d)", e.DocType, liveVersion),
		fmt.Sprintf("%s (version %d)", source, e.FileVersion))
}

// Suggestions is the advice the agent envelope carries, in place of the
// generic advice for a 409.
func (e *StaleDocumentError) Suggestions() []string {
	return []string{
		fmt.Sprintf("export it again with '%s', redo your edits, and apply that", e.exportCommand()),
		"or pass --overwrite to replace the live version",
	}
}

// exportCommand is the command that exports the document with its current
// version.
func (e *StaleDocumentError) exportCommand() string {
	return fmt.Sprintf("dtctl get %s %s -o yaml", exportResource(e.DocType), e.ID)
}

// exportResource is the resource 'dtctl get' exports a document of docType as.
func exportResource(docType string) string {
	if docType == "dashboard" || docType == "notebook" {
		return docType
	}
	return "document"
}

// staleDocument is the error an update reports when the file, exported at
// fileVersion, would overwrite the live document described by live. nameUser
// names its last modifier, by id, in the message.
func staleDocument(docType, id string, fileVersion int, live *document.DocumentMetadata, nameUser func(string) string) *StaleDocumentError {
	e := &StaleDocumentError{
		ID:           id,
		DocType:      docType,
		FileVersion:  fileVersion,
		LiveVersion:  live.Version,
		ModifiedBy:   live.ModificationInfo.LastModifiedBy,
		ModifiedTime: live.ModificationInfo.LastModifiedTime,
	}
	what := fmt.Sprintf("%s %q", docType, id)
	if fileVersion < live.Version {
		who := LastModified(e.ModifiedBy, e.ModifiedTime, nameUser)
		e.msg = fmt.Sprintf("%s changed since the file's version %d (it is at version %d now%s): applying the file would undo those changes",
			what, fileVersion, live.Version, who)
	} else {
		// A file version above the live one has not been "changed since".
		e.msg = fmt.Sprintf("the file's version %d doesn't match the current version %d of %s", fileVersion, live.Version, what)
	}
	e.msg += fmt.Sprintf(". Export it again with '%s', redo your edits, and apply that, or pass --overwrite to replace the live version", e.exportCommand())
	e.err = httpclient.NewAPIError(http.StatusConflict, e.msg, "")
	return e
}

// checkFileVersion refuses an update whose file was exported at another
// version than live's (see fileVersion), unless opts.Overwrite. nameUser
// names the live version's last modifier in the refusal.
func checkFileVersion(version int, hasVersion bool, opts ApplyOptions, docType, id string, live *document.DocumentMetadata, nameUser func(string) string) *StaleDocumentError {
	if !hasVersion || opts.Overwrite || version == live.Version {
		return nil
	}
	return staleDocument(docType, id, version, live, nameUser)
}

// LastModified is the part of a conflict message that says who wrote the live
// version and when: ", last modified by <user> at <time>", with the user named
// by nameUser (nil leaves the id), and empty when the API did not say who.
func LastModified(by string, at time.Time, nameUser func(string) string) string {
	if by == "" {
		return ""
	}
	if nameUser != nil {
		by = nameUser(by)
	}
	if at.IsZero() {
		return fmt.Sprintf(", last modified by %s", by)
	}
	return fmt.Sprintf(", last modified by %s at %s", by, at.UTC().Format(time.RFC3339))
}
