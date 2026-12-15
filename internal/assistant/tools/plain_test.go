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

	"github.com/3xDevOps/cloudfield/internal/protocol"
	"github.com/3xDevOps/cloudfield/internal/secretscreen"
)

// TestPlainFieldsComeFromOneTable: every shape's Plain and Digests are
// exactly the rows of plainFields and digestFields for its method, each row
// names a method behind the option and gives a reason, and no other Go file
// sets a Plain or Digests field.
func TestPlainFieldsComeFromOneTable(t *testing.T) {
	for _, table := range []struct {
		name string
		rows []struct{ method, path, reason string }
		of   func(secretscreen.Shape) []string
	}{
		{"plainFields", plainFields, func(s secretscreen.Shape) []string { return s.Plain }},
		{"digestFields", digestFields, func(s secretscreen.Shape) []string { return s.Digests }},
	} {
		want := map[string][]string{}
		for _, p := range table.rows {
			if _, ok := accessTiers[p.method]; !ok {
				t.Errorf("%s row %s %s names no method of accessTiers", table.name, p.method, p.path)
			}
			if strings.TrimSpace(p.reason) == "" {
				t.Errorf("%s row %s %s has no reason", table.name, p.method, p.path)
			}
			want[p.method] = append(want[p.method], p.path)
		}
		for method, shape := range fields {
			if got := table.of(shape); !slices.Equal(got, want[method]) {
				t.Errorf("%s fields = %v, want %v from %s", method, got, want[method], table.name)
			}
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
		if err != nil || !strings.Contains(string(src), "Plain") && !strings.Contains(string(src), "Digests") {
			return err
		}
		file, err := parser.ParseFile(token.NewFileSet(), path, src, parser.SkipObjectResolution)
		if err != nil {
			return err
		}
		table := map[string]string{"Plain": "plainFields", "Digests": "digestFields"}
		ast.Inspect(file, func(n ast.Node) bool {
			switch n := n.(type) {
			case *ast.KeyValueExpr:
				if key, ok := n.Key.(*ast.Ident); ok && table[key.Name] != "" {
					t.Errorf("%s sets %s in a literal; list the field in %s", path, key.Name, table[key.Name])
				}
			case *ast.AssignStmt:
				for _, lhs := range n.Lhs {
					if sel, ok := lhs.(*ast.SelectorExpr); ok && table[sel.Sel.Name] != "" && path != self {
						t.Errorf("%s assigns %s; list the field in %s", path, sel.Sel.Name, table[sel.Sel.Name])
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
		{protocol.MethodHostList, `{"hosts":[{"id":"h1","session_cap":4}]}`, `{"hosts":[{"id":"h1","session_cap":4}]}`},
		{protocol.MethodCostReport, `{"total":{"input_tokens":10,"output_tokens":20}}`, `{"total":{"input_tokens":10,"output_tokens":20}}`},
	} {
		out, perr := ScreenedReply(c.method, json.RawMessage(`{}`), json.RawMessage(c.reply), nil)
		if perr != nil || string(out) != c.want {
			t.Errorf("%s(%s) = %s, %v; want %s", c.method, c.reply, out, perr, c.want)
		}
	}
}

// TestDigestFieldsComeThrough: a file's SHA-256 revision comes through the
// screen, while the same digest in its content still reads [secret].
func TestDigestFieldsComeThrough(t *testing.T) {
	const digest = "9f86d081884c7d659a2feaa0c55ad015a3bf4f1b2b0b822cd15d6c15b0f00a08"
	out, perr := ScreenedReply(protocol.MethodFilesRead, json.RawMessage(`{"workspace_id":"w","path":"a.txt"}`),
		json.RawMessage(`{"content":"sum `+digest+`","truncated":false,"binary":false,"size":68,"revision":"`+digest+`","writable":true}`), nil)
	want := `{"binary":false,"content":"sum [secret]","revision":"` + digest + `","size":68,"truncated":false}`
	if perr != nil || string(out) != want {
		t.Errorf("files.read = %s, %v; want %s", out, perr, want)
	}
}
