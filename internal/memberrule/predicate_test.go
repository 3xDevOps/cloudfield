package memberrule

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/protocol"
)

func TestPredicateClosedSchema(t *testing.T) {
	long := strings.Repeat("a", 201)
	cases := []struct {
		name, raw, field string
	}{
		{"unknown key", `{"words":"x"}`, "words"},
		{"class", `{"class":"merge"}`, "class"},
		{"observe", `{"capability":"observe"}`, "capability"},
		{"unknown capability", `{"capability":"directive.broadcast"}`, "capability"},
		{"absolute glob", `{"path_glob":["/etc/**"]}`, "path_glob"},
		{"dotdot glob", `{"path_glob":["db/../x"]}`, "path_glob"},
		{"ninth glob", `{"path_glob":["a","b","c","d","e","f","g","h","i"]}`, "path_glob"},
		{"no glob", `{"path_glob":[]}`, "path_glob"},
		{"long glob", `{"path_glob":["` + long + `"]}`, "path_glob"},
		{"bad glob", `{"path_glob":["db/[x"]}`, "path_glob"},
		{"bad branch pattern", `{"branch":"feat/[x"}`, "branch"},
		{"long branch", `{"branch":"` + long + `"}`, "branch"},
		{"empty branch", `{"branch":""}`, "branch"},
		{"empty repo", `{"repo":""}`, "repo"},
		{"not an object", `[]`, "predicate"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := ParsePredicate([]byte(tc.raw))
			var fe *FieldError
			if !errors.As(err, &fe) {
				t.Fatalf("ParsePredicate(%s) = %v, want a FieldError", tc.raw, err)
			}
			if fe.Field != tc.field {
				t.Fatalf("ParsePredicate(%s) field = %q, want %q (%v)", tc.raw, fe.Field, tc.field, err)
			}
		})
	}
	if _, err := ParsePredicate([]byte(`{"class":"merge"}`)); err == nil || !strings.Contains(err.Error(), "method classes are not available yet") {
		t.Fatalf("class refusal = %v", err)
	}

	p, err := ParsePredicate([]byte(`{}`))
	if err != nil || p.Capability != "" || p.Repo != "" || p.Branch != "" || p.PathGlob != nil {
		t.Fatalf("empty predicate = %+v, %v", p, err)
	}
	p, err = ParsePredicate([]byte(`{"capability":"merge.when","repo":"ws-shop","branch":"release/*","path_glob":["**/migrations/**"]}`))
	if err != nil {
		t.Fatal(err)
	}
	if p.Capability != "merge.when" || p.Repo != "ws-shop" || p.Branch != "release/*" || len(p.PathGlob) != 1 {
		t.Fatalf("predicate = %+v", p)
	}
}

func TestDirectionRefusesWidening(t *testing.T) {
	for _, d := range []string{"", protocol.MemberRuleNarrow} {
		if err := CheckDirection(d); err != nil {
			t.Fatalf("CheckDirection(%q) = %v", d, err)
		}
	}
	err := CheckDirection(protocol.MemberRuleWiden)
	if !errors.Is(err, ErrWidening) {
		t.Fatalf("CheckDirection(widen) = %v", err)
	}
	if err.Error() != "I can't stop asking about this yet. For now, rules can only make me ask more. Nothing changed." {
		t.Fatalf("widening sentence = %q", err.Error())
	}
	var fe *FieldError
	if err := CheckDirection("sideways"); !errors.As(err, &fe) || fe.Field != "direction" {
		t.Fatalf("CheckDirection(sideways) = %v", err)
	}
}

func TestUntilBounds(t *testing.T) {
	now := time.Date(2026, 12, 15, 10, 0, 0, 0, time.UTC)
	at, ev, err := ParseUntil(&protocol.MemberRuleUntil{At: "2026-12-19"}, now)
	if err != nil || ev != "" || !at.Equal(time.Date(2026, 12, 20, 0, 0, 0, 0, time.UTC)) {
		t.Fatalf("date until = %v %q %v", at, ev, err)
	}
	at, _, err = ParseUntil(&protocol.MemberRuleUntil{At: "2026-12-19T15:00:00Z"}, now)
	if err != nil || !at.Equal(time.Date(2026, 12, 19, 15, 0, 0, 0, time.UTC)) {
		t.Fatalf("time until = %v %v", at, err)
	}
	_, ev, err = ParseUntil(&protocol.MemberRuleUntil{Event: &protocol.MemberRuleUntilEvent{Kind: "session_merged", Session: "run-1"}}, now)
	if err != nil || ev != "session_merged:run-1" {
		t.Fatalf("event until = %q %v", ev, err)
	}
	if at, ev, err := ParseUntil(nil, now); err != nil || at != nil || ev != "" {
		t.Fatalf("no until = %v %q %v", at, ev, err)
	}
	for name, u := range map[string]protocol.MemberRuleUntil{
		"past":       {At: "2026-12-01"},
		"over year":  {At: "2028-01-01"},
		"both":       {At: "2026-12-19", Event: &protocol.MemberRuleUntilEvent{Kind: "session_ended", Session: "run-1"}},
		"bad kind":   {Event: &protocol.MemberRuleUntilEvent{Kind: "session_paused", Session: "run-1"}},
		"no session": {Event: &protocol.MemberRuleUntilEvent{Kind: "session_ended"}},
		"bad time":   {At: "Friday"},
		"empty":      {},
	} {
		var fe *FieldError
		if _, _, err := ParseUntil(&u, now); !errors.As(err, &fe) || !strings.HasPrefix(fe.Field, "until") {
			t.Fatalf("%s: ParseUntil = %v", name, err)
		}
	}
}

func TestUntypedActionsSavedJudged(t *testing.T) {
	if got := Enforcement(nil); got != protocol.MemberRuleJudged {
		t.Fatalf("Enforcement(nil) = %q", got)
	}
	if got := Enforcement(&protocol.MemberRulePredicate{}); got != protocol.MemberRuleEnforced {
		t.Fatalf("Enforcement({}) = %q", got)
	}
	for _, c := range Capabilities {
		if len(GatedMethods(c)) == 0 {
			t.Fatalf("capability %s names no call the gate sees", c)
		}
		if got := Enforcement(&protocol.MemberRulePredicate{Capability: c}); got != protocol.MemberRuleEnforced {
			t.Fatalf("Enforcement(%s) = %q", c, got)
		}
	}
	if got := Enforcement(&protocol.MemberRulePredicate{Capability: "act.pause"}); got != protocol.MemberRuleJudged {
		t.Fatalf("Enforcement(act.pause) = %q", got)
	}
	if s := Sentence(nil, Scope{}, Names{}); s != "" {
		t.Fatalf("a judged rule has a sentence: %q", s)
	}
}
