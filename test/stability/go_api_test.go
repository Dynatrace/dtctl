package stability_test

import (
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
)

// repoRoot is the repository root, relative to this package.
const repoRoot = "../.."

// importableDirs lists every directory of this module outside internal/ that
// holds a Go package another module can import, with why it is there. Go
// binds every exported name of such a package to the module's major version,
// so a package lands outside internal/ only on purpose. docs/STABILITY.md
// ("The Go API") says which of them are supported.
var importableDirs = map[string]string{
	".":            "package main, the dtctl binary: not importable",
	"pkg/engine":   "supported: runs dtctl command lines in-process for a service",
	"skills/dtctl": "not supported: go:embed cannot reach outside its package's directory",
	"test/integration": "not supported: the integration-test harness, built only with " +
		"-tags integration",
}

// TestGoPackagesOutsideInternalAreDeclared keeps the public Go API to what was
// decided in #807. A new package outside internal/ (in pkg/ or anywhere else)
// fails here: put it under internal/, or add it to importableDirs and to
// "The Go API" in the manifest header, which makes it a promise.
// sdk/ is a module of its own, with its own internal/.
func TestGoPackagesOutsideInternalAreDeclared(t *testing.T) {
	found := map[string]bool{}
	err := filepath.WalkDir(repoRoot, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(repoRoot, path)
		if err != nil {
			return err
		}
		rel = filepath.ToSlash(rel)
		if d.IsDir() {
			name := d.Name()
			if rel != "." && (strings.HasPrefix(name, ".") || name == "testdata" ||
				name == "node_modules" || name == "vendor") {
				return filepath.SkipDir
			}
			if rel == "internal" || rel == "sdk" {
				return filepath.SkipDir
			}
			return nil
		}
		if strings.HasSuffix(rel, ".go") && !strings.HasSuffix(rel, "_test.go") {
			found[filepath.ToSlash(filepath.Dir(rel))] = true
		}
		return nil
	})
	if err != nil {
		t.Fatalf("walking %s: %v", repoRoot, err)
	}

	var undeclared []string
	for dir := range found {
		if _, ok := importableDirs[dir]; !ok {
			undeclared = append(undeclared, dir)
		}
	}
	sort.Strings(undeclared)
	for _, dir := range undeclared {
		t.Errorf("%s/ is a Go package outside internal/, so every exported name in it would be "+
			"public API. Move it under internal/, or declare it in importableDirs and in "+
			"\"The Go API\" (internal/stability/manifest.go).", dir)
	}
	for dir := range importableDirs {
		if !found[dir] {
			t.Errorf("%s/ no longer holds a Go package: remove its importableDirs entry", dir)
		}
	}
}

// TestGoAPIIsDocumented checks that the manifest names every supported
// package, so the list a user reads is the list this test enforces.
func TestGoAPIIsDocumented(t *testing.T) {
	manifest, err := os.ReadFile(filepath.Clean(manifestPath))
	if err != nil {
		t.Fatalf("reading %s: %v", manifestPath, err)
	}
	for dir, why := range importableDirs {
		if !strings.HasPrefix(why, "supported:") {
			continue
		}
		if !strings.Contains(string(manifest), "`github.com/Dynatrace/dtctl/"+dir+"`") {
			t.Errorf("docs/STABILITY.md does not name github.com/Dynatrace/dtctl/%s in \"The Go API\"", dir)
		}
	}
}
