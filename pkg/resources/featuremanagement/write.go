package featuremanagement

import (
	"encoding/json"
	"fmt"
	"strconv"
)

// WriteOptions are the write controls the update commands share.
type WriteOptions struct {
	// ExpectedVersion, when set, is sent as the optimistic-locking version
	// in place of the one just read, so the write fails with 409 unless the
	// resource is still at it.
	ExpectedVersion string
}

// version returns the optimistic-locking version a write sends: the caller's
// when set, else the one just read.
func (o WriteOptions) version(read int) string {
	if o.ExpectedVersion != "" {
		return o.ExpectedVersion
	}
	return strconv.Itoa(read)
}

// conflict explains a 409 on a write to what, read at version read (see
// conflictError).
func (o WriteOptions) conflict(err error, what string, read int) error {
	return conflictError(err, what, o.ExpectedVersion, read)
}

// ResourceFile is a create body read from a YAML or JSON file.
type ResourceFile struct {
	Kind string
	// ReadOnly are members a read returns that a create does not take; a
	// file exported with get -o yaml carries them, so they are dropped.
	ReadOnly []string
	// Parents are members naming the resource's parents, with the value the
	// command targets. A file naming a different parent is refused; deleting
	// the member retargets the file.
	Parents map[string]string
}

// Decode parses data as YAML or JSON into v, after checking the file's
// optional `kind` (a wrong or unknown one fails) and parent keys, and
// dropping the kind and the read-only members.
func (f ResourceFile) Decode(data []byte, v any) error {
	doc, _, err := readApplyFile(data, f.Kind, "put one object in the file")
	if err != nil {
		return err
	}
	for member, want := range f.Parents {
		if got, ok := doc[member]; ok && got != want {
			return fmt.Errorf("the file's %s is %v, but the command targets %s; delete %s from the file to use it here", member, got, want, member)
		}
		delete(doc, member)
	}
	for _, member := range f.ReadOnly {
		delete(doc, member)
	}
	clean, err := json.Marshal(doc)
	if err != nil {
		return err
	}
	return json.Unmarshal(clean, v)
}
