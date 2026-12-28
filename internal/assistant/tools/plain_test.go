package tools

import (
	"encoding/json"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/protocol"
)

// TestPlainFieldsComeFromOneTable: every shape's Plain is exactly the rows
// of plainFields for its method, each row names a method behind the option
// and gives a reason, and no other Go file sets a Plain field.
func TestPlainFieldsComeFromOneTable(t *testing.T) {
	want := map[string][]string{}
	for _, p := range plainFields {
		if _, ok := accessTiers[p.method]; !ok {
			t.Errorf("plainFields row %s %s names no method of accessTiers", p.method, p.path)
		}
		if strings.TrimSpace(p.reason) == "" {
			t.Errorf("plainFields row %s %s has no reason", p.method, p.path)
		}
		want[p.method] = append(want[p.method], p.path)
	}
	for method, shape := range fields {
		if !slices.Equal(shape.Plain, want[method]) {
			t.Errorf("%s Plain = %v, want %v from plainFields", method, shape.Plain, want[method])
		}
	}
	root, err := filepath.Abs(filepath.Join("..", "..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	self, err := filepath.Abs("access.go")
	if err != nil {
		t.Fatal(err)
	}
	err = filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() && (d.Name() == ".git" || d.Name() == "node_modules") {
			return filepath.SkipDir
		}
		if d.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return nil
		}
		src, err := os.ReadFile(path)
		if err != nil || !strings.Contains(string(src), "Plain") {
			return err
		}
		file, err := parser.ParseFile(token.NewFileSet(), path, src, parser.SkipObjectResolution)
		if err != nil {
			return err
		}
		ast.Inspect(file, func(n ast.Node) bool {
			switch n := n.(type) {
			case *ast.KeyValueExpr:
				if key, ok := n.Key.(*ast.Ident); ok && key.Name == "Plain" {
					t.Errorf("%s sets Plain in a literal; list the field in plainFields", path)
				}
			case *ast.AssignStmt:
				for _, lhs := range n.Lhs {
					if sel, ok := lhs.(*ast.SelectorExpr); ok && sel.Sel.Name == "Plain" && path != self {
						t.Errorf("%s assigns Plain; list the field in plainFields", path)
					}
				}
			}
			return true
		})
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

// TestPlainFieldsLeaveTheNameRule: each field of plainFields, and a number
// under a secret's name, comes through the screen, while a token under a
// Plain field is still blanked by the text rule.
func TestPlainFieldsLeaveTheNameRule(t *testing.T) {
	for _, c := range []struct{ method, reply, want string }{
		{protocol.MethodFilesTree,
			`{"entries":[{"name":"auth","kind":"dir","size":4096},{"name":"token.go","kind":"file","size":12},{"name":"keys","kind":"` + screenToken + `","size":1}]}`,
			`{"entries":[{"kind":"dir","name":"auth","size":4096},{"kind":"file","name":"token.go","size":12},{"kind":"[secret]","name":"keys","size":1}]}`},
		{protocol.MethodServerDisk,
			`{"used_bytes":1,"sessions":[{"run_id":"run-1","bytes":10,"limit_bytes":20,"kept":true}]}`,
			`{"sessions":[{"bytes":10,"kept":true,"limit_bytes":20,"run_id":"run-1"}],"used_bytes":1}`},
		{protocol.MethodWorkspaceMirrorStatus, `{"enabled":true,"auth":"deploy-key"}`, `{"auth":"deploy-key","enabled":true}`},
		{protocol.MethodWorkspaceMirrorStatus, `{"auth":"` + screenToken + `"}`, `{"auth":"[secret]"}`},
		{protocol.MethodLinearStatus, `{"connected":true,"url_key":"acme"}`, `{"connected":true,"url_key":"acme"}`},
		{protocol.MethodLinearTeams, `{"teams":[{"key":"CLO","name":"Cloud"}]}`, `{"teams":[{"key":"CLO","name":"Cloud"}]}`},
		{protocol.MethodLinearIssues, `{"issues":[{"identifier":"CLO-1","team":{"key":"CLO","name":"Cloud"}}]}`,
			`{"issues":[{"identifier":"CLO-1","team":{"key":"CLO","name":"Cloud"}}]}`},
		{protocol.MethodLinearIssue, `{"identifier":"CLO-1","team":{"key":"CLO","name":"Cloud"}}`, `{"identifier":"CLO-1","team":{"key":"CLO","name":"Cloud"}}`},
		{protocol.MethodDevBrowserStatus, `{"running":true,"session_id":"3f1c2b9e-6a7d-4e21-9c55-0b8f2d7e4a13"}`,
			`{"running":true,"session_id":"3f1c2b9e-6a7d-4e21-9c55-0b8f2d7e4a13"}`},
		{protocol.MethodDevBrowserPages, `{"pages":[{"session_id":"3f1c2b9e-6a7d-4e21-9c55-0b8f2d7e4a13","page_id":"p1"}]}`,
			`{"pages":[{"page_id":"p1","session_id":"3f1c2b9e-6a7d-4e21-9c55-0b8f2d7e4a13"}]}`},
		{protocol.MethodHostList, `{"hosts":[{"id":"h1","session_cap":4}]}`, `{"hosts":[{"id":"h1","session_cap":4}]}`},
		{protocol.MethodCostReport, `{"total":{"input_tokens":10,"output_tokens":20}}`, `{"total":{"input_tokens":10,"output_tokens":20}}`},
	} {
		out, perr := ScreenedReply(c.method, json.RawMessage(`{}`), json.RawMessage(c.reply), nil)
		if perr != nil || string(out) != c.want {
			t.Errorf("%s(%s) = %s, %v; want %s", c.method, c.reply, out, perr, c.want)
		}
	}
}
