package tools

import (
	"go/ast"
	"go/parser"
	"go/token"
	"path/filepath"
	"strings"
	"testing"
)

// TestAssistantToolsReadNoAssistantHome holds the tool socket to files it
// embeds: no handler opens, lists or stats a path, so none reads the
// Assistant's home or its sign-in, and every other read is a server method.
func TestAssistantToolsReadNoAssistantHome(t *testing.T) {
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	fset := token.NewFileSet()
	for _, name := range files {
		if strings.HasSuffix(name, "_test.go") {
			continue
		}
		f, parseErr := parser.ParseFile(fset, name, nil, 0)
		if parseErr != nil {
			t.Fatal(parseErr)
		}
		imports := map[string]string{}
		for _, imp := range f.Imports {
			p := strings.Trim(imp.Path.Value, `"`)
			local := filepath.Base(p)
			if imp.Name != nil {
				local = imp.Name.Name
			}
			imports[local] = p
		}
		ast.Inspect(f, func(n ast.Node) bool {
			call, ok := n.(*ast.CallExpr)
			if !ok {
				return true
			}
			sel, ok := call.Fun.(*ast.SelectorExpr)
			if !ok {
				return true
			}
			pkg, ok := sel.X.(*ast.Ident)
			if !ok {
				return true
			}
			switch p := imports[pkg.Name]; {
			case p == "os", p == "path/filepath", p == "io/ioutil", p == "syscall", p == "golang.org/x/sys/unix",
				strings.HasSuffix(p, "/scheduler"), strings.HasSuffix(p, "/memberhome"):
				t.Errorf("%s: %s.%s: the tool socket touches the file system", fset.Position(call.Pos()), pkg.Name, sel.Sel.Name)
			case p == "io/fs":
				if len(call.Args) == 0 || !isDocsFS(call.Args[0]) {
					t.Errorf("%s: fs.%s reads a file system other than the embedded docs", fset.Position(call.Pos()), sel.Sel.Name)
				}
			}
			return true
		})
	}
}

func isDocsFS(e ast.Expr) bool {
	sel, ok := e.(*ast.SelectorExpr)
	if !ok {
		return false
	}
	pkg, ok := sel.X.(*ast.Ident)
	return ok && pkg.Name == "docs" && sel.Sel.Name == "FS"
}
