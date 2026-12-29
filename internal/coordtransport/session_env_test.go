package coordtransport_test

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/coordtransport"
)

// outsideSessions are the files that write CLOUDFIELD_ names only into an
// environment no workspace variable or secret reaches, each with the
// reason.
var outsideSessions = map[string]string{
	"internal/assistant/oneoff.go":       "one-off assistant execs run outside workspaces",
	"internal/carry/endpoint/receive.go": "the host runs git receive-pack with its own environment",
	"cmd/cloudfield/autoupdate.go":       "the client's own re-run of itself; it holds a process id, so a workspace variable of that name is ignored",
	"internal/assistant/assistant.go":    "the assistant's exec: its container has HOME and PATH only, and its launch the agent's own settings",
	"internal/runtime/docker_browser.go": "the browser companion's container: the browser image and these names only",
	"internal/runtime/vm/browser.go":     "the browser companion in a VM: the browser image's ENV and these names only",
	"internal/selfupdate/selfupdate.go":  "the client's start check of its own new binary, on the person's machine",
}

// TestSessionEnvListsEveryNameTheServerSets fails on a CLOUDFIELD_ name written
// into an environment anywhere under internal/ and cmd/ that is missing
// from coordtransport.SessionEnv, the names a workspace's variables and
// secrets do not reach, unless outsideSessions holds the file.
func TestSessionEnvListsEveryNameTheServerSets(t *testing.T) {
	root, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	var files []string
	for _, dir := range []string{"internal", "cmd"} {
		err = filepath.WalkDir(filepath.Join(root, dir), func(path string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if d.IsDir() && d.Name() == "testdata" {
				return filepath.SkipDir
			}
			if !d.IsDir() && filepath.Ext(path) == ".go" && !strings.HasSuffix(path, "_test.go") {
				files = append(files, path)
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	g := scanGo(t, root, files)
	for name, at := range g {
		at = slices.DeleteFunc(at, func(a string) bool {
			_, outside := outsideSessions[a[:strings.LastIndex(a, ":")]]
			return outside
		})
		if len(at) > 0 && !slices.Contains(coordtransport.SessionEnv, name) {
			t.Errorf("%s is set at %s but is not in coordtransport.SessionEnv, so a workspace variable reaches the session; add it, or add the file to outsideSessions with the reason", name, strings.Join(at, ", "))
		}
	}
}

// scanGo resolves names given as literals or as constants declared
// anywhere in the repository.
func scanGo(t *testing.T, root string, paths []string) map[string][]string {
	fset := token.NewFileSet()
	files := make([]*ast.File, 0, len(paths))
	consts := map[string]string{}
	for _, path := range paths {
		f, err := parser.ParseFile(fset, path, nil, parser.SkipObjectResolution)
		if err != nil {
			t.Fatal(err)
		}
		files = append(files, f)
		for _, decl := range f.Decls {
			gen, ok := decl.(*ast.GenDecl)
			if !ok || gen.Tok != token.CONST {
				continue
			}
			for _, spec := range gen.Specs {
				vs := spec.(*ast.ValueSpec)
				for i, name := range vs.Names {
					if i < len(vs.Values) {
						if v, ok := cloudfieldLiteral(vs.Values[i]); ok {
							consts[name.Name] = v
						}
					}
				}
			}
		}
	}
	resolve := func(e ast.Expr) (string, bool) {
		if v, ok := cloudfieldLiteral(e); ok {
			return v, true
		}
		switch e := e.(type) {
		case *ast.Ident:
			v, ok := consts[e.Name]
			return v, ok
		case *ast.SelectorExpr:
			v, ok := consts[e.Sel.Name]
			return v, ok
		}
		return "", false
	}
	out := map[string][]string{}
	for i, f := range files {
		rel, _ := filepath.Rel(root, paths[i])
		rel = filepath.ToSlash(rel)
		at := func(n ast.Node) string { return rel + ":" + strconv.Itoa(fset.Position(n.Pos()).Line) }
		set := func(n ast.Node, e ast.Expr) {
			if name, ok := resolve(e); ok {
				out[name] = append(out[name], at(n))
			}
		}
		ast.Inspect(f, func(n ast.Node) bool {
			switch n := n.(type) {
			case *ast.AssignStmt:
				for _, lhs := range n.Lhs {
					if index, ok := lhs.(*ast.IndexExpr); ok {
						set(n, index.Index)
					}
				}
			case *ast.CompositeLit:
				if sel, ok := n.Type.(*ast.SelectorExpr); ok && sel.Sel.Name == "EnvVariable" {
					for _, elt := range n.Elts {
						if kv, ok := elt.(*ast.KeyValueExpr); ok {
							if key, ok := kv.Key.(*ast.Ident); ok && key.Name == "Name" {
								set(kv, kv.Value)
							}
						}
					}
				}
			case *ast.KeyValueExpr:
				set(n, n.Key)
			case *ast.BinaryExpr:
				if lit, ok := n.Y.(*ast.BasicLit); ok && n.Op == token.ADD && strings.HasPrefix(lit.Value, "\"=") {
					set(n, n.X)
				}
			case *ast.BasicLit:
				if v, err := strconv.Unquote(n.Value); err == nil && n.Kind == token.STRING && strings.HasPrefix(v, "CLOUDFIELD_") {
					if name, _, ok := strings.Cut(v, "="); ok {
						set(n, &ast.BasicLit{Kind: token.STRING, Value: strconv.Quote(name)})
					}
				}
			}
			return true
		})
	}
	return out
}

func cloudfieldLiteral(e ast.Expr) (string, bool) {
	lit, ok := e.(*ast.BasicLit)
	if !ok || lit.Kind != token.STRING {
		return "", false
	}
	v, err := strconv.Unquote(lit.Value)
	return v, err == nil && strings.HasPrefix(v, "CLOUDFIELD_")
}
