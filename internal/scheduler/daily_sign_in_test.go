package scheduler

import (
	"go/ast"
	"go/parser"
	"go/token"
	"maps"
	"slices"
	"strconv"
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/harness"
)

// TestSignInVariablesCoverWhatLaunchReads: every variable a shipped agent's
// profile names for its keys, config, state or model, and every variable
// the launch code writes for a login, is in SignInVariables.
func TestSignInVariablesCoverWhatLaunchReads(t *testing.T) {
	list := SignInVariables()
	var read []string
	for _, p := range harness.Profiles() {
		read = append(read, p.EnvPassthrough...)
		read = append(read, p.ConfigEnv...)
		read = append(read, slices.Collect(maps.Keys(p.ModelEnv))...)
		if p.AccountConfig != nil {
			read = append(read, p.AccountConfig.Env)
		}
		for _, v := range p.VMState {
			read = append(read, v.Env)
		}
	}
	for _, file := range []string{"agent_logins_launch.go", "omp_broker.go"} {
		read = append(read, launchWrites(t, file)...)
	}
	for _, name := range read {
		if name != "" && !slices.Contains(list, name) {
			t.Errorf("%s is read for a sign-in at launch but is not in SignInVariables", name)
		}
	}
	for _, name := range []string{"ANTHROPIC_PROFILE", "ANTHROPIC_CONFIG_DIR", "CLAUDE_CONFIG_DIR", "CODEX_HOME", "OMP_PROFILE", "COPILOT_HOME", "HOME"} {
		if !slices.Contains(list, name) {
			t.Errorf("SignInVariables lacks %s", name)
		}
	}
}

// launchWrites are the variable names file writes into a launch
// environment: env["NAME"] = ... and set("NAME", ...).
func launchWrites(t *testing.T, file string) []string {
	t.Helper()
	f, err := parser.ParseFile(token.NewFileSet(), file, nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	literal := func(e ast.Expr) {
		if lit, ok := e.(*ast.BasicLit); ok && lit.Kind == token.STRING {
			if s, err := strconv.Unquote(lit.Value); err == nil {
				names = append(names, s)
			}
		}
	}
	ast.Inspect(f, func(n ast.Node) bool {
		switch n := n.(type) {
		case *ast.AssignStmt:
			for _, l := range n.Lhs {
				if ix, ok := l.(*ast.IndexExpr); ok {
					if id, ok := ix.X.(*ast.Ident); ok && id.Name == "env" {
						literal(ix.Index)
					}
				}
			}
		case *ast.CallExpr:
			if id, ok := n.Fun.(*ast.Ident); ok && id.Name == "set" && len(n.Args) > 0 {
				literal(n.Args[0])
			}
		}
		return true
	})
	if len(names) == 0 {
		t.Fatalf("%s writes no variable by name", file)
	}
	return names
}
