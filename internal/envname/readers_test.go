package envname

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/3xDevOps/cloudfield/internal/coordtransport"
)

// unconverted are the CLOUDFIELD_ variables still read under their old name
// alone, each with the reason.
var unconverted = map[string]string{
	"CLOUDFIELD_SHELL_EXE":                                      "the desktop shell names itself to the gateway it spawns; an inherited CLOUDFIELD_SHELL_EXE must not win",
	"CLOUDFIELD_DEVEXEC_CONTROL_GROUP":                          "set by the runtime for one helper exec; a CLOUDFIELD_ twin inherited from an image or workspace would share the helper's state with another group",
	"CLOUDFIELD_BROWSER_CREATION_KEY@images/browser/server.mjs": "set by the server for the browser companion it starts",
	"CLOUDFIELD_RELEASE_SIGNING_KEY":                            "a secret the release workflows set; no person types it",
	"CLOUDFIELD_NATIVE_HOOK_OWNER":                              "set and read by the same in-process hook plugin",
	"CLOUDFIELD_MANAGED_NATIVE_WAKE":                            "set by the server for its own hook plugin",
	"CLOUDFIELD_ACP_COMMAND_PREFIX_ENV":                         "set by the server for one exec of its own keeper or bridge, which keeps it from the agent",
	"CLOUDFIELD_TTY":                                            "test seam of install-test.sh",
	"CLOUDFIELD_UNIT_PATH":                                      "test seam of install-test.sh",
	"CLOUDFIELD_SYSTEM_BIN_DIR":                                 "test seam of install-test.sh",
	"CLOUDFIELD_SYSBOX_BASE_URL":                                "test seam of install-sysbox-test.sh",
	"CLOUDFIELD_SYSBOX_DAEMON_JSON":                             "test seam of install-sysbox-test.sh",
	"CLOUDFIELD_SYSBOX_MGR_DROPIN":                              "test seam of install-sysbox-test.sh",
	"CLOUDFIELD_LATEST_URL":                                     "test seam of install-test.ps1",
	"CLOUDFIELD_API_URL":                                        "test seam of install-test.ps1",
	"CLOUDFIELD_BIN@scripts/install.ps1":                        "saved and restored around the build install.ps1 runs, not read as a setting",
}

// passesOSGetenv hand os.Getenv on and read their CLOUDFIELD_ names through
// envname.Get: for names other than CLOUDFIELD_ ones, such as the OPENCODE_ and
// XDG_ names hook opencode-config reads exactly as OpenCode does, and in
// cloudfield-edge serve and relay, the update messages and cloudfield update --check
// and --auto to name which of a setting's two names is set.
var passesOSGetenv = []string{"cmd/cloudfield-edge/main.go", "cmd/cloudfield-edge/relay.go", "cmd/cloudfield/update.go", "internal/cli/config.go", "internal/coordcli/hook_install.go", "internal/coordcli/opencode_config.go", "internal/envname/envname.go", "internal/localgw/update.go", "internal/serverupdate/channel.go"}

// skipped are scripts that are not part of this check: tests, smoke runs,
// and edge-update.sh, whose variables a later change converts.
func skipped(rel string) bool {
	base := filepath.Base(rel)
	return strings.HasSuffix(rel, "_test.go") || strings.Contains(base, "-test.") ||
		strings.Contains(base, "-smoke.") || strings.HasSuffix(base, ".test.js") ||
		strings.HasSuffix(base, ".test.ts") || strings.HasSuffix(base, ".spec.ts") ||
		rel == "scripts/edge-update.sh"
}

var (
	shellRead  = regexp.MustCompile(`\$\{?(CLOUDFIELD_[A-Z0-9_]+)`)
	psRead     = regexp.MustCompile(`GetEnvironmentVariable\('(CLOUDFIELD_[A-Z0-9_]+)'|\$env:(CLOUDFIELD_[A-Z0-9_]+)`)
	jsRead     = regexp.MustCompile(`process\.env\.(CLOUDFIELD_[A-Z0-9_]+)`)
	kotlinRead = regexp.MustCompile(`getenv\("(CLOUDFIELD_[A-Z0-9_]+)"`)
)

// TestEveryReaderTakesTheNewName fails on a program that reads an CLOUDFIELD_
// variable without the CLOUDFIELD_ rule, so a reader added later cannot
// miss it.
func TestEveryReaderTakesTheNewName(t *testing.T) {
	root, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	var goFiles []string
	found := map[string][]string{}
	report := func(at, name string) {
		if _, ok := unconverted[name]; ok {
			return
		}
		if _, ok := unconverted[name+"@"+at[:strings.LastIndex(at, ":")]]; ok {
			return
		}
		found[name] = append(found[name], at)
	}
	err = filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(root, path)
		rel = filepath.ToSlash(rel)
		if d.IsDir() {
			switch d.Name() {
			case ".git", "node_modules", "testdata", "docs", "dist", "build":
				return filepath.SkipDir
			}
			return nil
		}
		if skipped(rel) {
			return nil
		}
		var re *regexp.Regexp
		switch filepath.Ext(rel) {
		case ".go":
			goFiles = append(goFiles, path)
			return nil
		case ".sh":
			re = shellRead
		case ".ps1":
			re = psRead
		case ".js", ".mjs", ".ts":
			re = jsRead
		case ".kt":
			re = kotlinRead
		default:
			return nil
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		for i, line := range strings.Split(string(data), "\n") {
			if strings.HasPrefix(strings.TrimSpace(line), "#") || strings.HasPrefix(strings.TrimSpace(line), "//") {
				continue
			}
			for _, m := range re.FindAllStringSubmatchIndex(line, -1) {
				start, end := m[2], m[3]
				if start < 0 {
					start, end = m[4], m[5]
				}
				name := line[start:end]
				if readsBoth(line[:m[0]], name) || writes(line[m[1]:]) {
					continue
				}
				report(rel+":"+strconv.Itoa(i+1), name)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	g := scanGo(t, root, goFiles)
	for name, at := range g.osReads {
		for _, a := range at {
			report(a, name)
		}
	}
	for _, at := range g.passed {
		if !slices.Contains(passesOSGetenv, at[:strings.LastIndex(at, ":")]) {
			t.Errorf("%s hands os.Getenv on as a value; hand on envname.Getenv, so the reader takes CLOUDFIELD_ names", at)
		}
	}
	for name, at := range found {
		t.Errorf("%s is read without its CLOUDFIELD_ name at %s; read it through internal/envname, or add it to unconverted with the reason", name, strings.Join(at, ", "))
	}
}

// outsideSessions are the files that write CLOUDFIELD_ names only into an
// environment no workspace variable or secret reaches, each with the
// reason.
var outsideSessions = map[string]string{
	"cmd/cloudfield/autoupdate.go":           "the client's own re-run of itself; it holds a process id, so a workspace variable of that name is ignored",
	"internal/assistant/assistant.go":    "the assistant's exec: its container has HOME and PATH only, and its launch the agent's own settings",
	"internal/runtime/docker_browser.go": "the browser companion's container: the browser image and these names only",
	"internal/runtime/vm/browser.go":     "the browser companion in a VM: the browser image's ENV and these names only",
	"internal/selfupdate/selfupdate.go":  "the client's start check of its own new binary, on the person's machine",
}

// TestSessionEnvListsEveryNameTheServerSets fails on an CLOUDFIELD_ name written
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
			if !d.IsDir() && filepath.Ext(path) == ".go" && !skipped(path) {
				files = append(files, path)
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	g := scanGo(t, root, files)
	for name, at := range g.sets {
		at = slices.DeleteFunc(at, func(a string) bool {
			_, outside := outsideSessions[a[:strings.LastIndex(a, ":")]]
			return outside
		})
		if len(at) > 0 && !slices.Contains(coordtransport.SessionEnv, name) {
			t.Errorf("%s is set at %s but is not in coordtransport.SessionEnv, so a workspace variable of either name reaches the session; add it, or add the file to outsideSessions with the reason", name, strings.Join(at, ", "))
		}
	}
	for name, at := range g.twinReads {
		if slices.Contains(coordtransport.SessionEnv, name) && !slices.Contains(coordtransport.NewNameReadEnv[:], name) {
			t.Errorf("%s is read with its CLOUDFIELD_ name at %s but is not in coordtransport.NewNameReadEnv, so an image's ENV of %s would stand in for it", name, strings.Join(at, ", "), New(name))
		}
	}
}

// readsBoth reports whether the text before an CLOUDFIELD_ read already took
// the CLOUDFIELD_ name: ${CLOUDFIELD_X:-${CLOUDFIELD_X...}} in shell and
// process.env.CLOUDFIELD_X || process.env.CLOUDFIELD_X in JavaScript.
func readsBoth(before, old string) bool {
	twin := New(old)
	return strings.HasSuffix(before, "${"+twin+":-") ||
		strings.HasSuffix(before, "process.env."+twin+" || ") ||
		strings.HasSuffix(before, "process.env."+twin+" || (")
}

// writes reports whether the text after a match assigns the variable
// rather than reading it.
func writes(after string) bool {
	after = strings.TrimLeft(after, " ")
	return strings.HasPrefix(after, "=") && !strings.HasPrefix(after, "==")
}

// goEnv is what the Go source does with CLOUDFIELD_ names: where it reads one
// through os.Getenv or os.LookupEnv, and where it writes one into an
// environment.
type goEnv struct {
	osReads   map[string][]string
	twinReads map[string][]string
	sets      map[string][]string
	// passed are the places os.Getenv or os.LookupEnv is handed on as a
	// value, so a reader can bypass this package's rule.
	passed []string
}

// scanGo resolves names given as literals or as constants declared
// anywhere in the repository.
func scanGo(t *testing.T, root string, paths []string) goEnv {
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
	out := goEnv{osReads: map[string][]string{}, twinReads: map[string][]string{}, sets: map[string][]string{}}
	for i, f := range files {
		rel, _ := filepath.Rel(root, paths[i])
		rel = filepath.ToSlash(rel)
		at := func(n ast.Node) string { return rel + ":" + strconv.Itoa(fset.Position(n.Pos()).Line) }
		set := func(n ast.Node, e ast.Expr) {
			if name, ok := resolve(e); ok {
				out.sets[name] = append(out.sets[name], at(n))
			}
		}
		called := map[ast.Expr]bool{}
		ast.Inspect(f, func(n ast.Node) bool {
			switch n := n.(type) {
			case *ast.SelectorExpr:
				if isCall(n, "os", "Getenv", "LookupEnv") && !called[n] {
					out.passed = append(out.passed, at(n))
				}
			case *ast.CallExpr:
				called[n.Fun] = true
				if len(n.Args) == 0 {
					return true
				}
				if name, ok := resolve(n.Args[len(n.Args)-1]); ok {
					switch {
					case isCall(n.Fun, "os", "Getenv", "LookupEnv") && len(n.Args) == 1:
						out.osReads[name] = append(out.osReads[name], at(n))
					case isCall(n.Fun, "envname", "Getenv", "Get"):
						out.twinReads[name] = append(out.twinReads[name], at(n))
					}
				}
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
				if v, err := strconv.Unquote(n.Value); err == nil && n.Kind == token.STRING && strings.HasPrefix(v, oldPrefix) {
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

func isCall(fun ast.Expr, pkg string, names ...string) bool {
	sel, ok := fun.(*ast.SelectorExpr)
	if !ok {
		return false
	}
	x, ok := sel.X.(*ast.Ident)
	return ok && x.Name == pkg && slices.Contains(names, sel.Sel.Name)
}

func cloudfieldLiteral(e ast.Expr) (string, bool) {
	lit, ok := e.(*ast.BasicLit)
	if !ok || lit.Kind != token.STRING {
		return "", false
	}
	v, err := strconv.Unquote(lit.Value)
	return v, err == nil && strings.HasPrefix(v, oldPrefix)
}
