package main

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Both exes restrict the DLL search before anything else runs; the DLL load
// itself is tested in winutil (TestRestrictDllSearchSkipsTheCurrentFolderAndPath).
func TestEachExeRestrictsTheDllSearchFirst(t *testing.T) {
	t.Parallel()
	for _, file := range []string{"main.go", filepath.Join("..", "dms-host", "main.go")} {
		f, err := parser.ParseFile(token.NewFileSet(), file, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		found := false
		for _, d := range f.Decls {
			fn, ok := d.(*ast.FuncDecl)
			if !ok || fn.Name.Name != "main" {
				continue
			}
			found = true
			call, ok := fn.Body.List[0].(*ast.ExprStmt)
			if !ok {
				t.Errorf("%s: main's first statement is not a call", file)
				continue
			}
			sel, ok := call.X.(*ast.CallExpr).Fun.(*ast.SelectorExpr)
			if !ok || sel.Sel.Name != "RestrictDllSearch" {
				t.Errorf("%s: main must start with winutil.RestrictDllSearch()", file)
			}
		}
		if !found {
			t.Errorf("%s has no main", file)
		}
	}
}

// wintun.dll is loaded by name when wintun's Load runs; the tunnels use the
// netstack path, so nothing may import or call it.
func TestNothingImportsWintun(t *testing.T) {
	t.Parallel()
	filepath.WalkDir(filepath.Join("..", ".."), func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || !strings.HasSuffix(p, ".go") {
			return nil
		}
		b, _ := os.ReadFile(p)
		if strings.Contains(string(b), `"golang.zx2c4.com/`+`wintun"`) {
			t.Errorf("%s imports wintun", p)
		}
		return nil
	})
}
