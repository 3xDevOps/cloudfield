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
	if w, ok := ClassWords(Pictures, "ignored"); !ok || w != "it shows pictures" {
		t.Fatalf("ClassWords(pictures) = %q, %v", w, ok)
	}
	if _, ok := ClassWords(Machine, ""); ok {
		t.Fatal("a confinement reason has class words")
	}
}
