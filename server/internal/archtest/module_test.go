package archtest

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
)

// moduleRoot is the server module directory (this file is two levels down).
var moduleRoot = filepath.Join("..", "..")

// walkGo calls fn for every .go file in the module, skipping vendor and
// node_modules at the module root only, and testdata anywhere.
func walkGo(t *testing.T, fn func(path string, f *ast.File, fset *token.FileSet)) int {
	t.Helper()
	n := 0
	err := filepath.WalkDir(moduleRoot, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			rel, _ := filepath.Rel(moduleRoot, p)
			if rel == "vendor" || rel == "node_modules" || d.Name() == "testdata" {
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(p, ".go") {
			return nil
		}
		fset := token.NewFileSet()
		f, err := parser.ParseFile(fset, p, nil, 0)
		if err != nil {
			return err
		}
		n++
		fn(p, f, fset)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return n
}

func TestNoDotImportsAnywhere(t *testing.T) {
	n := walkGo(t, func(p string, f *ast.File, _ *token.FileSet) {
		for _, imp := range f.Imports {
			if imp.Name != nil && imp.Name.Name == "." {
				t.Errorf("%s: dot import of %s", p, imp.Path.Value)
			}
		}
	})
	if n < 20 {
		t.Fatalf("walked only %d files; wrong root?", n)
	}
}

func TestNothingImportsCmdAndCoreNeverImportsAdapters(t *testing.T) {
	walkGo(t, func(p string, f *ast.File, _ *token.FileSet) {
		rel, _ := filepath.Rel(moduleRoot, p)
		rel = filepath.ToSlash(rel)
		for _, imp := range f.Imports {
			path, _ := strconv.Unquote(imp.Path.Value)
			if strings.HasPrefix(path, module+"/cmd") {
				t.Errorf("%s imports a command package %s", rel, path)
			}
			if strings.HasPrefix(rel, "internal/core/") && strings.HasPrefix(path, module+"/internal/adapters") {
				t.Errorf("%s: core imports adapter %s", rel, path)
			}
		}
	})
}

// The full transitive dependency set of core must be stdlib plus core
// itself; a direct-import check alone would miss a core package pulling
// an infra library through another module.
func TestCoreTransitiveDepsAreStdlib(t *testing.T) {
	gobin := filepath.Join(runtime.GOROOT(), "bin", "go")
	cmd := exec.Command(gobin, "list", "-deps", "-f", "{{if not .Standard}}{{.ImportPath}}{{end}}", "./internal/core/...")
	cmd.Dir = moduleRoot
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("go list: %v\n%s", err, out)
	}
	for _, line := range strings.Fields(string(out)) {
		if !strings.HasPrefix(line, module+"/internal/core/") && line != module+"/internal/core" {
			t.Errorf("core depends on non-core, non-stdlib package %s", line)
		}
	}
}

// integerOnly are the files whose results must be bit-identical on every
// platform and in the TypeScript mirror: no floats, no math package.
var integerOnly = []string{
	"internal/core/domain/arena.go",
	"internal/core/domain/movement.go",
	"internal/core/domain/history.go",
	"internal/core/domain/rng.go",
	"internal/core/domain/snapshot.go",
}

func TestIntegerOnlyFilesUseNoFloats(t *testing.T) {
	for _, rel := range integerOnly {
		p := filepath.Join(moduleRoot, filepath.FromSlash(rel))
		fset := token.NewFileSet()
		f, err := parser.ParseFile(fset, p, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		for _, imp := range f.Imports {
			if path, _ := strconv.Unquote(imp.Path.Value); path == "math" || strings.HasPrefix(path, "math/") {
				t.Errorf("%s imports %s", rel, path)
			}
		}
		ast.Inspect(f, func(n ast.Node) bool {
			switch x := n.(type) {
			case *ast.BasicLit:
				if x.Kind == token.FLOAT || x.Kind == token.IMAG {
					t.Errorf("%s: float literal %s at %s", rel, x.Value, fset.Position(x.Pos()))
				}
			case *ast.Ident:
				switch x.Name {
				case "float32", "float64", "complex64", "complex128":
					t.Errorf("%s: %s at %s", rel, x.Name, fset.Position(x.Pos()))
				}
			}
			return true
		})
	}
}
