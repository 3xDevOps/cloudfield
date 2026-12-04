package edgestore

import (
	"context"
	"go/ast"
	"go/parser"
	"go/token"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
)

// reads are the exported Store methods that write nothing.
var reads = []string{
	"AccountAccess", "Close", "DeviceAuth", "Devices", "Egress", "HasIdentities", "ListAccounts",
	"ListServers", "OwnedBy", "Pairings", "PendingDeletions", "PendingDeviceAuth", "Ping", "Recorded",
	"Server", "ServerAccess", "ServerBlocked", "ServerOwned", "SignInOrigins", "SignInsWithoutOrigin", "TraceWrites",
}

// writeHelpers take a write; with Close, they are the only code that uses
// the writer database.
var writeHelpers = []string{"writer", "exec", "begin"}

// TestEveryWriteHasAClass reads the package's source: every write helper
// call names one declared write, the write of the function it is in;
// every declared write is used; and every exported Store method is a
// declared write, calls one, or is listed in reads.
func TestEveryWriteHasAClass(t *testing.T) {
	fset := token.NewFileSet()
	names, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	var files []*ast.File
	for _, name := range names {
		if strings.HasSuffix(name, "_test.go") {
			continue
		}
		f, err := parser.ParseFile(fset, name, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		files = append(files, f)
	}

	declared := map[string]string{}
	for _, f := range files {
		for _, d := range f.Decls {
			g, ok := d.(*ast.GenDecl)
			if !ok || g.Tok != token.VAR {
				continue
			}
			for _, spec := range g.Specs {
				v := spec.(*ast.ValueSpec)
				for i, value := range v.Values {
					lit, ok := value.(*ast.CompositeLit)
					if !ok || !isIdent(lit.Type, "write") {
						continue
					}
					declared[v.Names[i].Name] = writeName(t, lit)
				}
			}
		}
	}
	seen := map[string]string{}
	for v, name := range declared {
		if other, ok := seen[name]; ok {
			t.Errorf("%s and %s both declare the write %s", v, other, name)
		}
		seen[name] = v
	}

	used := map[string]bool{}
	writes := map[string]bool{}
	type method struct {
		name  string
		calls []string
	}
	var methods []method
	for _, f := range files {
		for _, d := range f.Decls {
			fn, ok := d.(*ast.FuncDecl)
			if !ok || fn.Body == nil {
				continue
			}
			helper := slices.Contains(writeHelpers, fn.Name.Name)
			usesDB := helper || fn.Name.Name == "Close"
			var calls []string
			ast.Inspect(fn.Body, func(n ast.Node) bool {
				switch n := n.(type) {
				case *ast.Ident:
					if name, ok := declared[n.Name]; ok {
						used[n.Name] = true
						if name != fn.Name.Name {
							t.Errorf("%s: %s uses %s, the write of %s", fset.Position(n.Pos()), fn.Name.Name, n.Name, name)
						}
					}
				case *ast.SelectorExpr:
					if isIdent(n.X, "s") && n.Sel.Name == "db" && !usesDB {
						t.Errorf("%s: %s uses the writer database outside the write helpers", fset.Position(n.Pos()), fn.Name.Name)
					}
				case *ast.CallExpr:
					sel, ok := n.Fun.(*ast.SelectorExpr)
					if !ok || !isIdent(sel.X, "s") {
						return true
					}
					calls = append(calls, sel.Sel.Name)
					if helper || !slices.Contains(writeHelpers, sel.Sel.Name) {
						return true
					}
					var refs []string
					for _, arg := range n.Args {
						ast.Inspect(arg, func(a ast.Node) bool {
							if id, ok := a.(*ast.Ident); ok && declared[id.Name] != "" {
								refs = append(refs, id.Name)
							}
							return true
						})
					}
					if len(refs) != 1 {
						t.Errorf("%s: %s calls s.%s with declared writes %v, want exactly one", fset.Position(n.Pos()), fn.Name.Name, sel.Sel.Name, refs)
					}
					writes[fn.Name.Name] = true
				}
				return true
			})
			if fn.Recv != nil && fn.Name.IsExported() && receiverIs(fn, "Store") {
				methods = append(methods, method{fn.Name.Name, calls})
			}
		}
	}
	for v := range declared {
		if !used[v] {
			t.Errorf("the write %s is declared and never used", v)
		}
	}
	for _, m := range methods {
		wrote := writes[m.name] || slices.ContainsFunc(m.calls, func(c string) bool { return writes[c] })
		read := slices.Contains(reads, m.name)
		switch {
		case wrote && read:
			t.Errorf("Store.%s writes and is listed in reads", m.name)
		case !wrote && !read:
			t.Errorf("Store.%s is neither a declared write nor listed in reads: declare its write in durability.go or list it in reads", m.name)
		}
	}
}

func isIdent(e ast.Expr, name string) bool {
	id, ok := e.(*ast.Ident)
	return ok && id.Name == name
}

func receiverIs(fn *ast.FuncDecl, typ string) bool {
	star, ok := fn.Recv.List[0].Type.(*ast.StarExpr)
	return ok && isIdent(star.X, typ)
}

func writeName(t *testing.T, lit *ast.CompositeLit) string {
	t.Helper()
	for _, e := range lit.Elts {
		kv, ok := e.(*ast.KeyValueExpr)
		if !ok || !isIdent(kv.Key, "name") {
			continue
		}
		if b, ok := kv.Value.(*ast.BasicLit); ok {
			name, err := strconv.Unquote(b.Value)
			if err != nil {
				t.Fatal(err)
			}
			return name
		}
	}
	t.Fatalf("a write is declared without a literal name")
	return ""
}

// A full write leaves the writer connection at synchronous NORMAL.
func TestFullWriteResetsSync(t *testing.T) {
	s := openStore(t)
	ctx := context.Background()
	if _, err := s.SignIn(ctx, owner(), testNow); err != nil {
		t.Fatal(err)
	}
	var level int
	if err := s.db.QueryRowContext(ctx, `PRAGMA synchronous`).Scan(&level); err != nil {
		t.Fatal(err)
	}
	if level != 1 {
		t.Fatalf("PRAGMA synchronous on the writer after SignIn = %d, want 1 (NORMAL)", level)
	}
}
