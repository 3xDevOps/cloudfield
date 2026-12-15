package carry_test

import (
	"context"
	"slices"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/carry"
	"github.com/3xDevOps/cloudfield/internal/carry/carrytest"
	"github.com/3xDevOps/cloudfield/internal/carry/reason"
	"github.com/3xDevOps/cloudfield/internal/class"
	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/store"
)

func classes(cs ...class.Class) class.Set {
	var s class.Set
	for _, c := range cs {
		s = s.Add(c)
	}
	return s
}

func rule(id string, ws domain.WorkspaceID, cs ...class.Class) carry.Widening {
	return carry.Widening{ID: id, Workspace: ws, Capability: store.CapAnswerQuestions, Classes: classes(cs...), Created: time.Unix(1_800_000_000, 0)}
}

func check(t *testing.T, com carry.Common) carry.Verdict {
	t.Helper()
	f := questionFacts(t, com)
	return carry.AnswerQuestions{}.Check(f.Call, f)
}

func TestWideningLiftsOnlyBringClass(t *testing.T) {
	com := passing()
	raise(&com, class.Irreversible, reason.NoOptions)
	raise(&com, class.Outward, reason.NoOptions)
	com.Widening = []carry.Widening{rule("rul-irr", "", class.Irreversible)}
	if v := check(t, com); v.Code != reason.BringClass {
		t.Fatalf("a rule naming one of two classes: %+v", v)
	}
	com.Widening = append(com.Widening, rule("rul-out", "", class.Irreversible, class.Outward))
	if v := check(t, com); v.Kind != carry.VerdictPass || v.RuleID != "rul-out" {
		t.Fatalf("a rule naming both: %+v", v)
	}
	other := rule("rul-perm", "", class.Irreversible, class.Outward)
	other.Capability = store.CapAnswerPermissions
	com.Widening = []carry.Widening{other}
	if v := check(t, com); v.Code != reason.BringClass {
		t.Fatalf("a rule of another capability: %+v", v)
	}
	for _, l := range chain {
		if l.code == reason.BringClass {
			continue
		}
		g := questionFacts(t, com)
		g.Common.Widening = everything()
		l.set(&g.Common, &g.Call)
		if v := (carry.AnswerQuestions{}).Check(g.Call, g); v.Kind == carry.VerdictPass {
			t.Fatalf("widening lifted %s", l.code)
		}
	}
}

func TestWideningWaitsAtAskEverything(t *testing.T) {
	com := passing()
	com.Level, com.GrantCaps = "ask_everything", nil
	raise(&com, class.Irreversible, reason.NoOptions)
	com.Widening = everything()
	if v := check(t, com); v.Code != reason.Level {
		t.Fatalf("%+v", v)
	}
}

func TestWideningNeverBeatsFloorCapContextBringBudgetOrPause(t *testing.T) {
	for _, l := range chain {
		switch l.code {
		case reason.Floor, reason.PersonOnly, reason.WorkspaceCap, reason.ContextLevel, reason.AssistantBring,
			reason.OverBudget, reason.Paused, reason.Level:
		default:
			continue
		}
		com := passing()
		raise(&com, class.Irreversible, reason.NoOptions)
		com.Widening = everything()
		f := questionFacts(t, com)
		l.set(&f.Common, &f.Call)
		if v := (carry.AnswerQuestions{}).Check(f.Call, f); v.Code != l.code {
			t.Fatalf("%s: %+v", l.code, v)
		}
	}
}

func TestNarrowerWideningWins(t *testing.T) {
	v := class.Of(class.Spend, class.Reason{Code: reason.NoOptions})
	older, newer := rule("rul-old", "", class.Spend), rule("rul-new", "", class.Spend)
	newer.Created = older.Created.Add(time.Hour)
	here := rule("rul-here", "ws-shop", class.Spend)
	there := rule("rul-there", "ws-other", class.Spend)
	for _, c := range []struct {
		rules []carry.Widening
		want  string
	}{
		{[]carry.Widening{older, newer}, "rul-new"},
		{[]carry.Widening{newer, older}, "rul-new"},
		{[]carry.Widening{newer, here}, "rul-here"},
		{[]carry.Widening{here, newer}, "rul-here"},
		{[]carry.Widening{there}, ""},
	} {
		if got := carry.Lift(c.rules, store.CapAnswerQuestions, "ws-shop", v); got != c.want {
			t.Fatalf("%v: %q, want %q", c.rules, got, c.want)
		}
	}
}

func TestUnknownPathCannotWiden(t *testing.T) {
	for _, code := range []reason.Reason{reason.FactsUnreadable, reason.Backfill, reason.NoRow} {
		com := passing()
		raise(&com, class.Irreversible, reason.NoOptions)
		raise(&com, class.Irreversible, code)
		if id := carry.Lift(everything(), store.CapAnswerQuestions, com.Workspace, com.Class); id != "" {
			t.Fatalf("%s lifted by %s", code, id)
		}
		com.Widening = everything()
		if v := check(t, com); v.Kind == carry.VerdictPass {
			t.Fatalf("%s: %+v", code, v)
		}
	}
}

func TestWouldChangeCountsTheLastTwenty(t *testing.T) {
	ctx := context.Background()
	rec := &carrytest.Decisions{}
	bring := passing()
	raise(&bring, class.Outward, reason.NoOptions)
	spend := passing()
	raise(&spend, class.Spend, reason.NoOptions)
	elsewhere := bring
	elsewhere.Workspace = "ws-other"
	stale := questionFacts(t, bring)
	stale.Version = 0
	name := string(store.CapAnswerQuestions)
	rec.Record(carry.Decision{Condition: name, Facts: questionFacts(t, bring)})
	for range 10 {
		rec.Record(carry.Decision{Condition: name, Facts: questionFacts(t, passing())})
	}
	for range 4 {
		rec.Record(carry.Decision{Condition: name, Facts: questionFacts(t, bring)})
	}
	for range 3 {
		rec.Record(carry.Decision{Condition: name, Facts: questionFacts(t, spend)})
	}
	rec.Record(carry.Decision{Condition: name, Facts: questionFacts(t, elsewhere)})
	rec.Record(carry.Decision{Condition: string(store.CapAnswerPermissions), Facts: questionFacts(t, bring)})
	rec.Record(carry.Decision{Condition: name, Facts: stale})
	rec.Record(carry.Decision{Condition: name, Facts: stale})

	changed, of, err := carry.WouldChange(ctx, rec, "mem-a", rule("rul-out", "", class.Outward), "")
	if err != nil {
		t.Fatal(err)
	}
	if changed != 5 || of != 17 {
		t.Fatalf("changed %d of %d, want 5 of 17", changed, of)
	}
	changed, of, err = carry.WouldChange(ctx, rec, "mem-a", rule("rul-out", "ws-shop", class.Outward), "ws-shop")
	if err != nil {
		t.Fatal(err)
	}
	if changed != 4 || of != 17 {
		t.Fatalf("in ws-shop: changed %d of %d, want 4 of 17", changed, of)
	}
}

func TestDryRunEqualsLiveCheck(t *testing.T) {
	preset := func(rank int, _ []int) []store.GrantCapability { return bothCaps[:min(rank-1, len(bothCaps))] }
	for _, l := range chain {
		com := passing()
		com.HasGrant = false
		f := questionFacts(t, com)
		l.set(&f.Common, &f.Call)
		got := carry.DryRun(carry.AnswerQuestions{}, f, preset)
		for _, rank := range (carry.AnswerQuestions{}).Levels() {
			live := f
			live.Common.HasGrant = true
			live.Common.GrantCaps = preset(rank, f.Common.StepsOn)
			if want := (carry.AnswerQuestions{}).Check(live.Call, live); got[rank] != want {
				t.Fatalf("%s at %d: dry %+v, live %+v", l.code, rank, got[rank], want)
			}
		}
	}
	f := questionFacts(t, passing())
	got := carry.DryRun(carry.AnswerQuestions{}, f, preset)
	if got[1].Code != reason.Level || got[2].Kind != carry.VerdictPass || got[3].Kind != carry.VerdictPass {
		t.Fatalf("levels: %+v", got)
	}
}

func TestDryRunOnOlderFactsIsUnknown(t *testing.T) {
	preset := func(int, []int) []store.GrantCapability { return bothCaps }
	old := questionFacts(t, passing())
	old.Version = 0
	missing := questionFacts(t, passing())
	missing.Own = nil
	for _, f := range []carry.CallFacts{old, missing} {
		for rank, v := range carry.DryRun(carry.AnswerQuestions{}, f, preset) {
			if v.Kind != carry.VerdictUnknown {
				t.Fatalf("rank %d: %+v", rank, v)
			}
		}
	}
	if carry.ShadowVerdict(carry.Verdict{Kind: carry.VerdictBrought}, true) != carry.VerdictPark ||
		carry.ShadowVerdict(carry.Verdict{Kind: carry.VerdictBrought}, false) != carry.VerdictCard ||
		carry.ShadowVerdict(carry.Verdict{Kind: carry.VerdictRefuse}, true) != carry.VerdictRefuse {
		t.Fatal("shadow verdict kinds")
	}
}

func TestConditionSlotServesPassDoorAndDryRun(t *testing.T) {
	ctx := context.Background()
	for _, capability := range bothCaps {
		c, ok := carry.ConditionOf(capability)
		if !ok || c.Name() != string(capability) || c.Version() < 1 || c.Step() != 1 ||
			len(c.Methods()) != 1 || !slices.Equal(c.Levels(), []int{1, 2, 3}) {
			t.Fatalf("%s: %v", capability, c)
		}
	}
	now := questionFacts(t, passing())
	cond := carry.AnswerQuestions{Read: func(context.Context, carry.Call) (carry.CallFacts, error) { return now, nil }}
	f, err := cond.Facts(ctx, carry.Call{Option: "a"})
	if err != nil {
		t.Fatal(err)
	}
	if v := cond.Check(f.Call, f); v.Kind != carry.VerdictPass {
		t.Fatalf("pass door: %+v", v)
	}
	shown := f
	if changed, err := cond.Recheck(ctx, f, shown); err != nil || len(changed) != 0 {
		t.Fatalf("unchanged: %v %v", changed, err)
	}
	now.Common.Held = true
	now.Common.BudgetUsed = 3
	if changed, err := cond.Recheck(ctx, f, shown); err != nil || !slices.Equal(changed, []string{"BudgetUsed", "Held"}) {
		t.Fatalf("changed: %v %v", changed, err)
	}
	if _, err := (carry.AnswerPermissions{}).Facts(ctx, carry.Call{}); err == nil {
		t.Fatal("facts without a reader")
	}
	duplicate := func() (panicked bool) {
		defer func() { panicked = recover() != nil }()
		carry.Register(carry.AnswerQuestions{})
		return false
	}
	if !duplicate() {
		t.Fatal("a second condition registered")
	}
}

func TestSentenceOfAWidening(t *testing.T) {
	w := rule("rul-1", "ws-shop", class.Irreversible)
	w.Capability = "test.sentence"
	if _, ok := carry.SentenceOf(w); ok {
		t.Fatal("a sentence before one is registered")
	}
	carry.RegisterSentence(w.Capability, func(w carry.Widening) string { return "I answer in " + string(w.Workspace) })
	if got, ok := carry.SentenceOf(w); !ok || got != "I answer in ws-shop" {
		t.Fatalf("%q %v", got, ok)
	}
}
