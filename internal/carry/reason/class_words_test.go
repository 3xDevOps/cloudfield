package reason

import (
	"go/ast"
	"go/parser"
	"go/token"
	"strconv"
	"testing"
)

func TestEveryClassReasonHasWords(t *testing.T) {
	f, err := parser.ParseFile(token.NewFileSet(), "class.go", nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	n := 0
	ast.Inspect(f, func(node ast.Node) bool {
		spec, ok := node.(*ast.ValueSpec)
		if !ok {
			return true
		}
		for _, value := range spec.Values {
			code, err := strconv.Unquote(value.(*ast.BasicLit).Value)
			if err != nil {
				t.Fatal(err)
			}
			n++
			if _, ok := classWords[Reason(code)]; !ok {
				t.Errorf("%s has no words", code)
			}
		}
		return true
	})
	if n != len(classWords) {
		t.Fatalf("class.go declares %d reasons, classWords has %d", n, len(classWords))
	}
	if w, ok := ClassWords(TeammateControl, "Bo"); !ok || w != "Bo controls the session" {
		t.Fatalf("ClassWords(teammate_control) = %q, %v", w, ok)
	}
	if w, _ := ClassWords(FallbackDefault, ""); w != "On this session your Assistant can only pick the session's own default answer." {
		t.Fatalf("ClassWords(fallback_default) = %q", w)
	}
	if w, ok := ClassWords(Pictures, "ignored"); !ok || w != "it shows pictures" {
		t.Fatalf("ClassWords(pictures) = %q, %v", w, ok)
	}
	for code, want := range map[string]string{
		"protected":     "closing it would close a protected session",
		"pull_request":  "closing it would leave its pull request unmerged",
		"unmerged_work": "closing it would leave its work unmerged",
		"messages":      "closing it would leave recent messages to it unread",
		"awaited":       "closing it would stop a session other sessions wait for",
		"subsessions":   "closing it would close its subsessions too",
		"new_code":      "closing it would affect new_code",
	} {
		if w, _ := ClassWords(CloseWarning, code); w != want {
			t.Errorf("close warning %s = %q, want %q", code, w, want)
		}
	}
	if _, ok := ClassWords(Machine, ""); ok {
		t.Fatal("a confinement reason has class words")
	}
}
