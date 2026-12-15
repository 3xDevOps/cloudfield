package class

import (
	"go/parser"
	"go/token"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/3xDevOps/cloudfield/internal/carry/reason"
)

func TestMaxTreatsUnsetAsAuthority(t *testing.T) {
	if got := Max(); got != Plain {
		t.Fatalf("Max() = %v, want plain", got)
	}
	if got := Max(Plain, Unset); got != Authority {
		t.Fatalf("Max(plain, unset) = %v, want authority", got)
	}
	if got := Max(Spend, Outward); got != Spend {
		t.Fatalf("Max(spend, outward) = %v", got)
	}
	if got := Set(0).Add(Unset).Max(); got != Authority {
		t.Fatalf("Set.Add(unset).Max() = %v, want authority", got)
	}
	if got := Of(Unset, Reason{}).Kind(); got != KindFloor {
		t.Fatalf("Of(unset).Kind() = %v, want floor", got)
	}
	if Unset.String() != "authority" {
		t.Fatalf("Unset.String() = %q", Unset.String())
	}
	for c := Plain; c <= Authority; c++ {
		got, err := Parse(c.String())
		if err != nil || got != c {
			t.Fatalf("Parse(%q) = %v, %v", c.String(), got, err)
		}
	}
	if _, err := Parse("unset"); err == nil {
		t.Fatal("Parse(unset) passed")
	}
}

func TestKindOfEverySet(t *testing.T) {
	for s := Set(0); s < 32; s++ {
		highest := Plain
		for c := Irreversible; c <= Authority; c++ {
			if s&(1<<(c-Irreversible)) != 0 {
				highest = c
			}
		}
		if s.Max() != highest {
			t.Fatalf("Set(%d).Max() = %v, want %v", s, s.Max(), highest)
		}
		rebuilt := Set(0)
		for _, c := range s.Classes() {
			rebuilt = rebuilt.Add(c)
			if !s.Has(c) {
				t.Fatalf("Set(%d).Has(%v) = false", s, c)
			}
		}
		if rebuilt != s || s.Has(Plain) != (s == 0) {
			t.Fatalf("Set(%d).Classes() = %v", s, s.Classes())
		}
		for _, po := range []bool{false, true} {
			for _, rs := range []bool{false, true} {
				want := Carried
				switch {
				case po || rs || highest >= Teammate:
					want = KindFloor
				case highest >= Irreversible:
					want = Bring
				}
				v := Verdict{Set: s, PersonOnly: po, Restricted: rs}
				if v.Kind() != want {
					t.Fatalf("Kind(set %d, personOnly %v, restricted %v) = %v, want %v", s, po, rs, v.Kind(), want)
				}
			}
		}
	}
}

func TestRaiseIsAUnion(t *testing.T) {
	for a := Set(0); a < 32; a++ {
		for b := Set(0); b < 32; b++ {
			for marks := range 16 {
				v := Verdict{Set: a, PersonOnly: marks&1 != 0, Restricted: marks&2 != 0, Reasons: []Reason{{Code: "a"}}}
				o := Verdict{Set: b, PersonOnly: marks&4 != 0, Restricted: marks&8 != 0, Reasons: []Reason{{Code: "b"}}}
				got := v.Raise(o)
				if got.Set != a|b || got.PersonOnly != (v.PersonOnly || o.PersonOnly) || got.Restricted != (v.Restricted || o.Restricted) {
					t.Fatalf("%+v.Raise(%+v) = %+v", v, o, got)
				}
				if !slices.Equal(got.Reasons, []Reason{{Code: "a"}, {Code: "b"}}) {
					t.Fatalf("reasons = %v", got.Reasons)
				}
				if got.Max() < v.Max() || got.Max() < o.Max() || got.Kind() < v.Kind() || got.Kind() < o.Kind() {
					t.Fatalf("%+v.Raise(%+v) lowered to %+v", v, o, got)
				}
				got.Reasons[0].Code = "changed"
				if v.Reasons[0].Code != "a" {
					t.Fatal("Raise shares its reasons with its receiver")
				}
			}
		}
	}
}

// The names other parts build on, and the leaf's imports: the standard
// library, internal/domain and the reason codes only.
func TestClassLeafBuildsOnMain(t *testing.T) {
	var (
		_ func(Actor, string, Item, bool) *Refusal                             = Floor
		_ Kind                                                                 = KindFloor
		_ func(QuestionFacts) Verdict                                          = OfQuestion
		_ func(Verdict, CarryFacts, QuestionFacts, AnswerFacts) (bool, Reason) = Alone
		_ func(Verdict, CarryFacts, QuestionFacts, string) bool                = Answerable
		_ reason.Reason                                                        = Reason{}.Code
		_ Reader                                                               = nil
		_ Carry                                                                = nil
	)
	_ = QuestionClass
	_ = PermissionClass
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	allowed := []string{"github.com/3xDevOps/cloudfield/internal/domain", "github.com/3xDevOps/cloudfield/internal/carry/reason"}
	for _, name := range files {
		if strings.HasSuffix(name, "_test.go") {
			continue
		}
		f, err := parser.ParseFile(token.NewFileSet(), name, nil, parser.ImportsOnly)
		if err != nil {
			t.Fatal(err)
		}
		for _, imp := range f.Imports {
			path, _ := strconv.Unquote(imp.Path.Value)
			first, _, _ := strings.Cut(path, "/")
			if strings.Contains(first, ".") && !slices.Contains(allowed, path) {
				t.Errorf("%s imports %s", name, path)
			}
		}
	}
}
