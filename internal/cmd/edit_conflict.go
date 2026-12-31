package cmd

import (
	"fmt"
	"net/http"
	"os"
	"time"

	"github.com/spf13/cobra"

	"github.com/Dynatrace/dtctl/internal/apply"
	"github.com/Dynatrace/dtctl/internal/client"
	"github.com/Dynatrace/dtctl/internal/resources/document"
	resiam "github.com/Dynatrace/dtctl/internal/resources/iam"
	"github.com/Dynatrace/dtctl/internal/util/format"
	"github.com/Dynatrace/dtctl/sdk/httpclient"
)

// editReadVersion is the version of document id the editor opens: the one
// Get returned its content at. The edit is saved only over that version, so
// without it a change made while the editor is open could not be detected:
// the edit is refused before the editor opens, unless --overwrite saves it
// over the live version anyway. Document versions start at 1, so 0 means the
// API did not say.
func editReadVersion(cmd *cobra.Command, doc *document.Document, id string) (int, error) {
	if doc.Version > 0 {
		return doc.Version, nil
	}
	if overwrite, _ := cmd.Flags().GetBool("overwrite"); overwrite {
		return 0, nil
	}
	return 0, fmt.Errorf("cannot edit %q safely: its content came without its version, so a change made while it is open in the editor could not be detected; pass --overwrite to edit it anyway", id)
}

// removeEditFile removes the temp file an edit was made in, unless *keep: an
// edit that could not be saved stays there for the user to recover.
func removeEditFile(cmd *cobra.Command, path string, keep *bool) {
	if *keep {
		return
	}
	if err := os.Remove(path); err != nil {
		fmt.Fprintf(currentStderr(cmdContext(cmd)), "failed to remove temp file: %v\n", err)
	}
}

// saveEdit writes an edit of document id, opened in the editor at
// readVersion, and returns the updated document. An edit it cannot save, for
// whatever reason, is kept in the file at path (*keep is set), and the error
// says so.
//
// The edit is saved only over the version it was made on: if the document
// changed while it was open in the editor, saving would undo that change, so
// the save is refused as a conflict and the edited file at path is kept (*keep
// is set). With --overwrite the edit is saved over the live version, as edit
// did before.
//
// resource is the edit command's resource (dashboard, notebook, document) and
// docType the document's type. nameUser names who changed the document, by
// id, in a conflict (see conflictUserNames).
func saveEdit(cmd *cobra.Command, handler *document.Handler, resource, docType, id string, readVersion int, content []byte, path string, keep *bool, nameUser func(string) string) (*document.Document, error) {
	overwrite, _ := cmd.Flags().GetBool("overwrite")
	live, err := handler.GetMetadata(id)
	if err != nil {
		*keep = true
		return nil, editNotSaved(err, path)
	}
	version := live.Version
	if !overwrite {
		if live.Version != readVersion {
			*keep = true
			conflict := editConflict(resource, docType, id, readVersion, live, path, nameUser)
			conflict.addDiff(handler, content, editedFormat(cmd))
			return nil, conflict
		}
		version = readVersion
	}
	result, err := handler.UpdateDocument(id, version, editUpdateRequest(cmd, content))
	if err != nil {
		// A change that landed between the check and the update, a lock, or
		// content the API refused: the edit stays, to merge or fix.
		*keep = true
		return nil, editNotSaved(err, path)
	}
	return result, nil
}

// editedFormat is the format an edit is made in, as the edit commands read
// --format: YAML for yaml, its default, and JSON for any other.
func editedFormat(cmd *cobra.Command) format.Format {
	if f, _ := cmd.Flags().GetString("format"); f == string(format.FormatYAML) {
		return format.FormatYAML
	}
	return format.FormatJSON
}

// conflictUserNames names a user, by id, in a conflict: by name when IAM finds
// the user, by the id otherwise (see apply.UserLabel).
func conflictUserNames(c *client.Client) func(string) string {
	users := resiam.NewHandler(c)
	return func(id string) string { return apply.UserLabel(id, users.GetUser) }
}

// editNotSaved is err, from an edit that could not be saved, saying where
// the edit is kept.
func editNotSaved(err error, path string) error {
	return fmt.Errorf("%w. The edit was not saved: it is kept in %s", err, path)
}

// EditConflictError is an edit refused because the document changed while it
// was open in the editor: saving it would undo that change. It unwraps to a
// 409, so the agent envelope reports a conflict, as the API does for a write
// at a version that is not the current one.
type EditConflictError struct {
	// ID is the document's id, and DocType its type.
	ID      string
	DocType string
	// ReadVersion is the version the editor opened; LiveVersion the
	// document's now.
	ReadVersion int
	LiveVersion int
	// ModifiedBy and ModifiedTime say who wrote the live version and when;
	// empty and zero when the API did not say.
	ModifiedBy   string
	ModifiedTime time.Time
	// KeptFile is the file the unsaved edit is kept in.
	KeptFile string
	// Diff is how the edit differs from the live version, as
	// document.ConflictDiff renders it: what to merge into a fresh edit.
	// Empty when the live content could not be read, or either is not text.
	Diff string

	resource string
	msg      string
	err      error
}

func (e *EditConflictError) Error() string { return e.msg }

func (e *EditConflictError) Unwrap() error { return e.err }

// ConflictDiff is the diff an error report shows after the message: to a
// person under it, to an agent as the envelope's diff.
func (e *EditConflictError) ConflictDiff() string { return e.Diff }

// addDiff sets e.Diff to the diff from the live content of the document to
// content, the edit, shown in the format it was edited in, as. The live
// content is read again for it: when that fails, the error goes without a
// diff.
func (e *EditConflictError) addDiff(handler *document.Handler, content []byte, as format.Format) {
	live, err := handler.Get(e.ID)
	if err != nil {
		return
	}
	liveVersion := e.LiveVersion
	if live.Version > 0 {
		liveVersion = live.Version
	}
	e.Diff = document.ConflictDiff(live.Content, content, as,
		fmt.Sprintf("live %s (version %d)", e.resource, liveVersion),
		fmt.Sprintf("your edit (%s)", e.KeptFile))
}

// Suggestions is the advice the agent envelope carries, in place of the
// generic advice for a 409.
//
// The kept file is the content as edited, not a file to apply: 'apply' and
// 'update document' read a "content" key in it as an envelope, which a
// custom document's content may have of its own. So the way back is a fresh
// edit, not an update from the file.
func (e *EditConflictError) Suggestions() []string {
	return []string{
		fmt.Sprintf("run '%s' again and merge your changes from %s", e.editCommand(), e.KeptFile),
		"or pass --overwrite to that edit to save over any change made while it is open",
	}
}

func (e *EditConflictError) editCommand() string {
	return fmt.Sprintf("dtctl edit %s %s", e.resource, e.ID)
}

// editConflict is the error an edit of document id, opened at readVersion,
// reports when the document is at live's version instead. nameUser names its
// last modifier, by id, in the message.
func editConflict(resource, docType, id string, readVersion int, live *document.DocumentMetadata, path string, nameUser func(string) string) *EditConflictError {
	e := &EditConflictError{
		ID:           id,
		DocType:      docType,
		ReadVersion:  readVersion,
		LiveVersion:  live.Version,
		ModifiedBy:   live.ModificationInfo.LastModifiedBy,
		ModifiedTime: live.ModificationInfo.LastModifiedTime,
		KeptFile:     path,
		resource:     resource,
	}
	who := apply.LastModified(e.ModifiedBy, e.ModifiedTime, nameUser)
	e.msg = fmt.Sprintf("%s %q changed while it was open in the editor (you opened version %d, it is at version %d now%s): saving the edit would undo that change. "+
		"The edit was not saved: it is kept in %s. Run '%s' again and merge your changes from that file",
		resource, id, readVersion, live.Version, who, path, e.editCommand())
	e.err = httpclient.NewAPIError(http.StatusConflict, e.msg, "")
	return e
}
