package stability_test

import (
	"bufio"
	"bytes"
	"go/importer"
	"go/token"
	"go/types"
	"io"
	"os"
	"os/exec"
	"strings"
	"testing"
)

const (
	enginePath = "github.com/Dynatrace/dtctl/pkg/engine"
	dtctlPath  = "github.com/Dynatrace/dtctl/"
	sdkPath    = "github.com/Dynatrace/dtctl/sdk"
)

// TestEngineAPIUsesNoSDKType keeps pkg/engine, which is under Go's
// compatibility rules from 1.0, independent of the sdk module, which stays at
// v0 without that promise: a breaking sdk change must not break the engine's
// API. It walks every exported name of pkg/engine, through the dtctl types it
// exposes (an alias of an internal type included), and fails on any type from
// the sdk module.
func TestEngineAPIUsesNoSDKType(t *testing.T) {
	if testing.Short() {
		t.Skip("builds pkg/engine's export data")
	}
	pkg := importEngine(t)

	w := apiWalker{visited: map[types.Type]bool{}, report: func(where string, named *types.Named) {
		t.Errorf("%s exposes %s.%s from the sdk module", where, named.Obj().Pkg().Path(), named.Obj().Name())
	}}
	scope := pkg.Scope()
	for _, name := range scope.Names() {
		obj := scope.Lookup(name)
		if !obj.Exported() {
			continue
		}
		w.walk("engine."+name, obj.Type())
	}
}

// importEngine type-checks pkg/engine from the export data `go list -export`
// builds for it and its dependencies.
func importEngine(t *testing.T) *types.Package {
	t.Helper()
	cmd := exec.Command("go", "list", "-export", "-deps", "-f", "{{.ImportPath}}\t{{.Export}}", enginePath)
	cmd.Dir = "../.." // the repository root
	cmd.Stderr = os.Stderr
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("go list -export: %v", err)
	}
	exports := map[string]string{}
	sc := bufio.NewScanner(bytes.NewReader(out))
	for sc.Scan() {
		if path, file, ok := strings.Cut(sc.Text(), "\t"); ok && file != "" {
			exports[path] = file
		}
	}
	imp := importer.ForCompiler(token.NewFileSet(), "gc", func(path string) (io.ReadCloser, error) {
		return os.Open(exports[path])
	})
	pkg, err := imp.Import(enginePath)
	if err != nil {
		t.Fatalf("import %s: %v", enginePath, err)
	}
	return pkg
}

type apiWalker struct {
	visited map[types.Type]bool
	report  func(where string, named *types.Named)
}

func (w apiWalker) walk(where string, typ types.Type) {
	if typ == nil || w.visited[typ] {
		return
	}
	w.visited[typ] = true
	switch t := typ.(type) {
	case *types.Alias:
		w.walk(where, types.Unalias(t))
	case *types.Named:
		// Type arguments first: a third-party generic such as
		// atomic.Pointer[agentmode.Response] still exposes its argument.
		for i := 0; i < t.TypeArgs().Len(); i++ {
			w.walk(where, t.TypeArgs().At(i))
		}
		pkg := t.Obj().Pkg()
		if pkg == nil || !strings.HasPrefix(pkg.Path(), dtctlPath) {
			return // a predeclared or third-party type: not ours to promise
		}
		if pkg.Path() == sdkPath || strings.HasPrefix(pkg.Path(), sdkPath+"/") {
			w.report(where, t)
			return
		}
		for i := 0; i < t.NumMethods(); i++ {
			if m := t.Method(i); m.Exported() {
				w.walk(where+"."+m.Name(), m.Type())
			}
		}
		w.walk(where, t.Underlying())
	case *types.Struct:
		for i := 0; i < t.NumFields(); i++ {
			if f := t.Field(i); f.Exported() || f.Embedded() {
				w.walk(where+"."+f.Name(), f.Type())
			}
		}
	case *types.Signature:
		for _, tuple := range []*types.Tuple{t.Params(), t.Results()} {
			for i := 0; i < tuple.Len(); i++ {
				w.walk(where, tuple.At(i).Type())
			}
		}
	case *types.Interface:
		for i := 0; i < t.NumMethods(); i++ {
			if m := t.Method(i); m.Exported() {
				w.walk(where+"."+m.Name(), m.Type())
			}
		}
		for i := 0; i < t.NumEmbeddeds(); i++ {
			w.walk(where, t.EmbeddedType(i))
		}
	case *types.Pointer:
		w.walk(where, t.Elem())
	case *types.Slice:
		w.walk(where, t.Elem())
	case *types.Array:
		w.walk(where, t.Elem())
	case *types.Map:
		w.walk(where, t.Key())
		w.walk(where, t.Elem())
	case *types.Chan:
		w.walk(where, t.Elem())
	}
}

// TestAPIWalkerSeesTypeArguments checks that the walker reports an sdk type
// passed as a type argument to a generic type from outside dtctl.
func TestAPIWalkerSeesTypeArguments(t *testing.T) {
	sdkPkg := types.NewPackage(sdkPath+"/agentmode", "agentmode")
	resp := types.NewNamed(types.NewTypeName(token.NoPos, sdkPkg, "Response", nil), types.NewStruct(nil, nil), nil)

	atomicPkg := types.NewPackage("sync/atomic", "atomic")
	any := types.NewInterfaceType(nil, nil)
	any.Complete()
	tparam := types.NewTypeParam(types.NewTypeName(token.NoPos, atomicPkg, "T", nil), any)
	pointer := types.NewNamed(types.NewTypeName(token.NoPos, atomicPkg, "Pointer", nil), types.NewStruct(nil, nil), nil)
	pointer.SetTypeParams([]*types.TypeParam{tparam})
	inst, err := types.Instantiate(nil, pointer, []types.Type{resp}, true)
	if err != nil {
		t.Fatal(err)
	}

	var got []string
	apiWalker{
		visited: map[types.Type]bool{},
		report:  func(_ string, named *types.Named) { got = append(got, named.Obj().Name()) },
	}.walk("engine.X", inst)
	if len(got) != 1 || got[0] != "Response" {
		t.Fatalf("walker reported %v, want [Response]", got)
	}
}
