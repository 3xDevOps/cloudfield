package sshd

import (
	"go/ast"
	"go/parser"
	"go/token"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/3xDevOps/cloudfield/internal/assistant/tools"
)

// TestServiceAuditedWritesHaveCoveringTests keeps each write that
// TestAssistantWriteCallsHaveAuditRows leaves to the Assistant service a
// write of the Assistant's tools, with a covering test that exists and
// names the method.
func TestServiceAuditedWritesHaveCoveringTests(t *testing.T) {
	t.Parallel()
	root := filepath.Join("..", "..")
	consts := protocolStrings(t, filepath.Join(root, "internal", "protocol"))
	writes := tools.WriteMethods()
	for method, c := range serviceAudited {
		if !slices.Contains(writes, method) {
			t.Errorf("%s is left to the Assistant service but is not a write of the Assistant's tools", method)
		}
		name, _, _ := strings.Cut(c.test, "/")
		fn := testFunc(t, filepath.Join(root, c.dir), name)
		if fn == nil {
			t.Errorf("%s: covering test %s/%s does not exist", method, c.dir, name)
			continue
		}
		if !namesMethod(fn, method, consts) {
			t.Errorf("%s: covering test %s/%s does not name it", method, c.dir, name)
		}
	}
}

// protocolStrings is every string constant of the Go files in dir, by name.
func protocolStrings(t *testing.T, dir string) map[string]string {
	t.Helper()
	out := map[string]string{}
	for _, f := range parseDir(t, dir, "*.go") {
		for _, d := range f.Decls {
			g, ok := d.(*ast.GenDecl)
			if !ok || g.Tok != token.CONST {
				continue
			}
			for _, spec := range g.Specs {
				vs := spec.(*ast.ValueSpec)
				for i, n := range vs.Names {
					if i >= len(vs.Values) {
						continue
					}
					if lit, ok := vs.Values[i].(*ast.BasicLit); ok && lit.Kind == token.STRING {
						if v, err := strconv.Unquote(lit.Value); err == nil {
							out[n.Name] = v
						}
					}
				}
			}
		}
	}
	return out
}

// testFunc is the test function name in the test files of dir, or nil.
func testFunc(t *testing.T, dir, name string) *ast.FuncDecl {
	t.Helper()
	for _, f := range parseDir(t, dir, "*_test.go") {
		for _, d := range f.Decls {
			if fn, ok := d.(*ast.FuncDecl); ok && fn.Recv == nil && fn.Name.Name == name {
				return fn
			}
		}
	}
	return nil
}

func parseDir(t *testing.T, dir, pattern string) []*ast.File {
	t.Helper()
	paths, err := filepath.Glob(filepath.Join(dir, pattern))
	if err != nil || len(paths) == 0 {
		t.Fatalf("no %s in %s: %v", pattern, dir, err)
	}
	fset := token.NewFileSet()
	var files []*ast.File
	for _, p := range paths {
		f, err := parser.ParseFile(fset, p, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		files = append(files, f)
	}
	return files
}

// namesMethod reports whether fn's body holds method as a string or as a
// protocol constant.
func namesMethod(fn *ast.FuncDecl, method string, consts map[string]string) bool {
	found := false
	ast.Inspect(fn.Body, func(n ast.Node) bool {
		switch n := n.(type) {
		case *ast.BasicLit:
			if v, err := strconv.Unquote(n.Value); n.Kind == token.STRING && err == nil && v == method {
				found = true
			}
		case *ast.SelectorExpr:
			if x, ok := n.X.(*ast.Ident); ok && x.Name == "protocol" && consts[n.Sel.Name] == method {
				found = true
			}
		}
		return !found
	})
	return found
}
