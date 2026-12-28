package sshd

import (
	"context"
	"encoding/json"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/protocol"
)

// refusalSource is a package of the Assistant's daily surface, or one whose
// string constants its refusals use, and the files of it that refuse.
type refusalSource struct {
	pkg, dir string
	refuses  []string
}

var refusalSources = []refusalSource{
	{"sshd", ".", []string{"daily_*.go"}},
	{"tools", "../assistant/tools", []string{"daily_*.go", "tools.go"}},
	{"protocol", "../protocol", []string{"daily_drive.go"}},
}

// refusalWrappers are the functions that refuse with a message their
// caller passes, by its argument's index: the walk reads each call.
var refusalWrappers = map[string]int{"denied": 0, "ownFromAssistant": 3}

// refusalPassThrough are the refusals inside a wrapper, by function and
// shape, whose message is the caller's.
var refusalPassThrough = []string{
	"denied: {}",
	"ownFromAssistant: {}",
	"subsessionsCard: {}: {}",
}

// mayPassLater are the CodeDenied refusals of the daily surface that turn
// on content or state that can change between tries, so the same call can
// pass later and the dashboard keeps Retry. Only a refusal fixed by what
// the call asked goes in web/src/lib/assistant-refusals.json.
var mayPassLater = []string{
	// Whoever is in control of the session changes.
	"{}: session {} is {}'s to answer now; ask them, or take control in the dashboard",
	// The person's subsession setting changes.
	"your subsession setting is on, so following it turns this session's subsessions on; only you do that, from its More menu; the Assistant turns them off",
	// The person gives the Assistant a grant.
	"{}: the Assistant answers a session's question only for a member who uses grants; give it one with `cloudfield grant set --workspace <name> --allow answer.questions`, or answer the question yourself in Needs you or with `cloudfield answer`",
	// A declined or expired card, or one that failed to post.
	"{} was not approved: {}",
	// A new card shows what this one missed.
	"grant.revoke: the approved card showed no grant version",
	"workspace.delete: the approved card did not count the sessions, team notes and members who reach the workspace",
	// What the card would show, read from the file, environment or session
	// now: a secret-shaped line, the edit's old text, the file's size.
	"{}: the card would show text shaped like a secret, so the Assistant cannot make this change. Make it yourself.",
	"{}: the Assistant cannot show or make this change. Each edit's old text must be found exactly once in a text file with LF line endings, and the change must alter the file, keep it within 1 MiB, fit a card of 32 KiB or 600 lines, change no sign-in setting and show no control character and nothing shaped like a secret. Make this change yourself.",
	"workspace.environment.set: the card would show text shaped like a secret, so the Assistant cannot make this change. Make it yourself.",
	"daily.drive: the card would show text shaped like a secret, so the Assistant cannot make this change. Make it yourself.",
	// The server's options and the tool socket, which an admin changes.
	"{}: {} needs the server option assistant-actions, which is off",
	"{}: notes on a capture need the server option assistant-actions, which is off",
	"{}: this tool socket cannot read your grants, so the Assistant answers no question",
	"{}: only the Assistant reads this card, while the server's assistant-actions option is on",
	"daily.checkout.change: only the Assistant calls this, from a card you approve, while the server's assistant-actions option is on",
	"daily.environment: only the Assistant calls this, from a card you approve, while the server's assistant-actions option is on",
	"daily.drive: only the Assistant calls this, from a card you approve, while the server's assistant-actions option is on",
	// A message of the JSON decoder, which no list entry tells from the
	// drive surface's other refusals.
	"daily.drive: {}",
	// The member's role in the workspace, and whether a variable is marked
	// secret now.
	"Only the schedule's creator or a workspace admin may change it.",
	"{} holds a secret; only you change or remove it.",
}

// refusalShapes walks every CodeDenied refusal of the daily surface and
// returns each one's message as "file:line func" to its shape: the text with
// "{}" where a part varies.
func refusalShapes(t *testing.T) map[string]string {
	t.Helper()
	fset := token.NewFileSet()
	values := map[string]ast.Expr{}
	funcs := map[string]*ast.FuncDecl{}
	var refusing []struct {
		pkg  string
		file *ast.File
	}
	for _, src := range refusalSources {
		names, err := filepath.Glob(filepath.Join(src.dir, "*.go"))
		if err != nil {
			t.Fatal(err)
		}
		for _, name := range names {
			if strings.HasSuffix(name, "_test.go") {
				continue
			}
			f, err := parser.ParseFile(fset, name, nil, 0)
			if err != nil {
				t.Fatal(err)
			}
			for _, d := range f.Decls {
				switch d := d.(type) {
				case *ast.GenDecl:
					for _, spec := range d.Specs {
						if v, ok := spec.(*ast.ValueSpec); ok && len(v.Values) == len(v.Names) {
							for i, n := range v.Names {
								values[src.pkg+"."+n.Name] = v.Values[i]
							}
						}
					}
				case *ast.FuncDecl:
					if d.Recv == nil {
						funcs[src.pkg+"."+d.Name.Name] = d
					}
				}
			}
			for _, glob := range src.refuses {
				if ok, _ := filepath.Match(glob, filepath.Base(name)); ok {
					refusing = append(refusing, struct {
						pkg  string
						file *ast.File
					}{src.pkg, f})
					break
				}
			}
		}
	}
	verb := regexp.MustCompile(`%[-+# 0-9.]*[sqdvw]`)
	var shape func(pkg string, e ast.Expr) string
	shape = func(pkg string, e ast.Expr) string {
		switch e := e.(type) {
		case *ast.BasicLit:
			if s, err := strconv.Unquote(e.Value); err == nil && e.Kind == token.STRING {
				return s
			}
		case *ast.ParenExpr:
			return shape(pkg, e.X)
		case *ast.BinaryExpr:
			if e.Op == token.ADD {
				return shape(pkg, e.X) + shape(pkg, e.Y)
			}
		case *ast.Ident:
			if v, ok := values[pkg+"."+e.Name]; ok {
				return shape(pkg, v)
			}
		case *ast.SelectorExpr:
			if x, ok := e.X.(*ast.Ident); ok {
				if v, ok := values[x.Name+"."+e.Sel.Name]; ok {
					return shape(x.Name, v)
				}
			}
		case *ast.CallExpr:
			if sel, ok := e.Fun.(*ast.SelectorExpr); ok && fmt.Sprint(sel.X) == "fmt" && sel.Sel.Name == "Sprintf" {
				i := 0
				return strings.ReplaceAll(verb.ReplaceAllStringFunc(shape(pkg, e.Args[0]), func(v string) string {
					arg := "{}"
					if i+1 < len(e.Args) && strings.HasSuffix(v, "s") {
						arg = shape(pkg, e.Args[i+1])
					}
					i++
					return arg
				}), "%%", "%")
			}
			if id, ok := e.Fun.(*ast.Ident); ok {
				if f, ok := funcs[pkg+"."+id.Name]; ok && len(f.Body.List) == 1 {
					if r, ok := f.Body.List[0].(*ast.ReturnStmt); ok && len(r.Results) == 1 {
						return shape(pkg, r.Results[0])
					}
				}
			}
		}
		return "{}"
	}
	shapes := map[string]string{}
	for _, r := range refusing {
		drive := strings.HasPrefix(filepath.Base(fset.Position(r.file.Pos()).Filename), "daily_drive")
		for _, d := range r.file.Decls {
			f, ok := d.(*ast.FuncDecl)
			if !ok {
				continue
			}
			ast.Inspect(f.Body, func(n ast.Node) bool {
				var msg ast.Expr
				switch n := n.(type) {
				case *ast.CompositeLit:
					if t := fmt.Sprint(n.Type); t != "&{protocol Error}" && (r.pkg != "protocol" || t != "Error") {
						return true
					}
					denied := false
					for _, el := range n.Elts {
						kv, ok := el.(*ast.KeyValueExpr)
						if !ok {
							continue
						}
						switch fmt.Sprint(kv.Key) {
						case "Code":
							code := strings.TrimPrefix(strings.TrimSuffix(fmt.Sprint(kv.Value), "}"), "&{protocol ")
							denied = code == "CodeDenied" || (drive && code == "CodeInvalidParams")
						case "Message":
							msg = kv.Value
						}
					}
					if !denied {
						msg = nil
					}
				case *ast.CallExpr:
					if id, ok := n.Fun.(*ast.Ident); ok {
						if i, ok := refusalWrappers[id.Name]; ok && i < len(n.Args) {
							msg = n.Args[i]
						}
						if drive && id.Name == "invalidParams" {
							msg = n.Args[0]
						}
					}
				}
				if msg != nil {
					s := regexp.MustCompile(`(\{\})+`).ReplaceAllString(shape(r.pkg, msg), "{}")
					shapes[fmt.Sprintf("%s %s", fset.Position(n.Pos()), f.Name.Name)] = s
				}
				return true
			})
		}
	}
	return shapes
}

func assistantRefusals(t *testing.T) []string {
	t.Helper()
	raw, err := os.ReadFile("../../web/src/lib/assistant-refusals.json")
	if err != nil {
		t.Fatal(err)
	}
	var sentences []string
	if err := json.Unmarshal(raw, &sentences); err != nil {
		t.Fatal(err)
	}
	return sentences
}

// TestEveryDailyRefusalIsPlaced: each CodeDenied refusal of the Assistant's
// daily surface, and each refusal of the drive surface's params, is in the dashboard's list of refusals it offers no Retry
// on, or in mayPassLater, and each entry of both is still a refusal.
func TestEveryDailyRefusalIsPlaced(t *testing.T) {
	shapes := refusalShapes(t)
	listed := assistantRefusals(t)
	used := map[string]bool{}
	for site, shape := range shapes {
		fn := strings.Fields(site)[1]
		switch {
		case slices.Contains(refusalPassThrough, fn+": "+shape):
			used[fn+": "+shape] = true
		case slices.Contains(listed, shape), slices.Contains(mayPassLater, shape):
			used[shape] = true
		default:
			t.Errorf("%s refuses with %q, which is in neither web/src/lib/assistant-refusals.json nor mayPassLater", site, shape)
		}
	}
	for _, entry := range slices.Concat(listed, mayPassLater, refusalPassThrough) {
		if !used[entry] {
			t.Errorf("%q is no refusal of the daily surface", entry)
		}
	}
	for _, entry := range listed {
		if fixed := strings.NewReplacer("{}", "", ": ", "").Replace(entry); len(fixed) < 20 {
			t.Errorf("%q has too little fixed text to tell a refusal", entry)
		}
	}
}

// refusedAgain matches an error to the dashboard's list as
// web/src/lib/assistant-actions.ts does: "{}" at the start is one word, as
// a method or a name is, and elsewhere any text; a method prefix the list
// does not show is dropped.
func refusedAgain(listed []string, err string) bool {
	method := regexp.MustCompile(`^[a-z_]+(\.[a-z_]+)+: `)
	for _, entry := range listed {
		pattern := ""
		for i, p := range strings.Split(entry, "{}") {
			switch {
			case i == 1 && pattern == "":
				pattern = `\S+`
			case i > 0:
				pattern += ".+"
			}
			pattern += regexp.QuoteMeta(p)
		}
		re := regexp.MustCompile("^" + pattern + "$")
		if re.MatchString(err) || re.MatchString(method.ReplaceAllString(err, "")) {
			return true
		}
	}
	return false
}

func TestDashboardRefusalsMatchWhatTheServerSends(t *testing.T) {
	ctx := context.WithValue(context.Background(), assistantCallKey{}, true)
	_, fromCard := (&Server{}).approvedCard(ctx, "", protocol.MethodRunInject, nil)
	listed := assistantRefusals(t)
	userPart := "https://pat:secret@shop.example.test/"
	_, back := browserStepRows(&driveChange{p: protocol.DailyDriveParams{Steps: []protocol.DailyStep{{Kind: protocol.DailyStepNavigate, Direction: "back"}}}})
	for _, err := range []string{
		fmt.Sprintf(signInRefused, "AWS_PROFILE"),
		"The Assistant does not set variables that choose a provider, an endpoint or a key. Set AWS_PROFILE yourself in the workspace's environment settings.",
		"daily.checkout.change: The Assistant does not change an agent's settings or sign-in files. Change them yourself.",
		personOnly().Message,
		fromCard.Message,
		(&Server{}).cardCall(ctx, "", protocol.MethodRunInject, nil).Message,
		protocol.MethodRunChildrenAllow + ": " + protocol.ChildrenOnByHand,
		protocol.DailyDriveRefusal("cloudfield_session_drive", json.RawMessage(`{"action":"browser_open","steps":[{"kind":"scroll"}]}`)).Message,
		protocol.DailyDriveRefusal("cloudfield_session_drive", json.RawMessage(`{"action":"browser_steps","steps":[{"kind":"click"}]}`)).Message,
		driveURL("opens", &userPart).Message,
		back.Message,
	} {
		if !refusedAgain(listed, err) {
			t.Errorf("%q is refused again, but the dashboard would offer Retry", err)
		}
	}
	for _, err := range []string{
		"run.inject: session run-1 has no live agent",
		fmt.Sprintf(secretShown, protocol.MethodWorkspaceEnvironmentSet),
		cannotShow(checkoutMethod).Message,
		protocol.MethodRunInject + ": the Assistant runs this only from a card you approve in the Cloudfield app, then retry",
		"Retry later: the Assistant runs this only from a card you approve in the Cloudfield app",
	} {
		if refusedAgain(listed, err) {
			t.Errorf("%q may pass later, but the dashboard would offer no Retry", err)
		}
	}
}
