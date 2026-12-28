// Package archtest enforces the hexagonal layering of the server.
package archtest

import (
	"go/parser"
	"go/token"
	"io/fs"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

const module = "github.com/Quinos2003/rift-arena/server"

// allowed lists which internal prefixes each core layer may import, on top
// of the standard library.
var allowed = map[string][]string{
	"internal/core/domain":  {"internal/core/domain"},
	"internal/core/ports":   {"internal/core/domain", "internal/core/ports"},
	"internal/core/service": {"internal/core/domain", "internal/core/ports", "internal/core/service"},
}

func isStdlib(path string) bool {
	first := strings.SplitN(path, "/", 2)[0]
	return !strings.Contains(first, ".")
}

func TestCoreImportsOnlyStdlibAndInnerLayers(t *testing.T) {
	root := filepath.Join("..", "..")
	checked := 0
	for layer, ok := range allowed {
		dir := filepath.Join(root, filepath.FromSlash(layer))
		err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() || !strings.HasSuffix(p, ".go") {
				return err
			}
			f, err := parser.ParseFile(token.NewFileSet(), p, nil, parser.ImportsOnly)
			if err != nil {
				return err
			}
			checked++
			for _, imp := range f.Imports {
				path, _ := strconv.Unquote(imp.Path.Value)
				if isStdlib(path) {
					continue
				}
				rel, inModule := strings.CutPrefix(path, module+"/")
				if !inModule {
					t.Errorf("%s imports third-party package %q; core must stay infra-free", p, path)
					continue
				}
				permitted := false
				for _, prefix := range ok {
					if rel == prefix || strings.HasPrefix(rel, prefix+"/") {
						permitted = true
					}
				}
				if !permitted {
					t.Errorf("%s (layer %s) imports %q", p, layer, path)
				}
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	if checked == 0 {
		t.Fatal("no core files found; is the test running from the right directory?")
	}
}

func TestCoreDoesNotUseNetworkingOrOSPackages(t *testing.T) {
	banned := []string{"net", "net/http", "os", "os/exec", "database/sql", "math/rand", "math/rand/v2"}
	dir := filepath.Join("..", "core")
	err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || !strings.HasSuffix(p, ".go") || strings.HasSuffix(p, "_test.go") {
			return err
		}
		f, err := parser.ParseFile(token.NewFileSet(), p, nil, parser.ImportsOnly)
		if err != nil {
			return err
		}
		for _, imp := range f.Imports {
			path, _ := strconv.Unquote(imp.Path.Value)
			for _, b := range banned {
				if path == b {
					t.Errorf("%s imports %q; core logic must not touch the network, OS or unseeded randomness", p, path)
				}
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}
