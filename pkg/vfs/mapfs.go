package vfs

import (
	"io/fs"
	"maps"
	"path"
	"strings"
	"sync"
)

// MapFS is an in-memory FS for embedded invocations: the request's virtual
// files go in, and anything the invocation writes (writebacks, generated
// files) can be read back out with Files, or handed over with Take. Safe for
// concurrent use.
//
// Paths are normalized with path.Clean and a stripped leading "/", so
// "./x.yaml", "x.yaml" and "/x.yaml" address the same entry — a request's
// virtual namespace has no meaningful root or working directory.
type MapFS struct {
	mu    sync.RWMutex
	files map[string][]byte
}

// NewMapFS builds a MapFS from the given files (copied; the input map is not
// retained). A nil map yields an empty filesystem.
func NewMapFS(files map[string][]byte) *MapFS {
	m := &MapFS{files: make(map[string][]byte, len(files))}
	for name, data := range files {
		m.files[Key(name)] = append([]byte(nil), data...)
	}
	return m
}

// Key is the name a MapFS keeps a file under: "x.yaml", "./x.yaml" and
// "/x.yaml" are one file. A caller matching paths against the files it hands a
// MapFS uses it instead of a rule of its own.
func Key(name string) string {
	return strings.TrimPrefix(path.Clean("/"+name), "/")
}

func (m *MapFS) ReadFile(name string) ([]byte, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	data, ok := m.files[Key(name)]
	if !ok {
		return nil, &fs.PathError{Op: "open", Path: name, Err: fs.ErrNotExist}
	}
	return append([]byte(nil), data...), nil
}

func (m *MapFS) WriteFile(name string, data []byte, _ fs.FileMode) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.files[Key(name)] = append([]byte(nil), data...)
	return nil
}

// Take hands over the current contents, keyed by normalized path, without
// copying the files: the last read of a run, such as the engine's once the
// command has returned. The MapFS keeps the files under a map of its own, so a
// read that still arrives finds them, and a write lands there, never in the map
// Take returned. The MapFS never changes a file's bytes in place, so the two
// can share them; the caller must not change them in place either while the
// MapFS is still in use. Files is the snapshot to take when it may be.
func (m *MapFS) Take() map[string][]byte {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := m.files
	m.files = maps.Clone(out)
	return out
}

// Files returns a snapshot of the current contents, keyed by normalized
// path. Embedders use it to hand written files back to the request's caller.
func (m *MapFS) Files() map[string][]byte {
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := make(map[string][]byte, len(m.files))
	for name, data := range m.files {
		out[name] = append([]byte(nil), data...)
	}
	return out
}
