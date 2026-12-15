package carry_test

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/3xDevOps/cloudfield/internal/carry"
	"github.com/3xDevOps/cloudfield/internal/carry/reason"
	"github.com/3xDevOps/cloudfield/internal/class"
	"github.com/3xDevOps/cloudfield/internal/store"
)

func init() {
	carry.Register(carry.AnswerQuestions{})
	carry.Register(carry.AnswerPermissions{})
}

var bothCaps = []store.GrantCapability{store.CapAnswerQuestions, store.CapAnswerPermissions}

const overruledOnce reason.Reason = "overruled_once"

func passing() carry.Common {
	return carry.Common{
		Member:       "mem-a",
		Workspace:    "ws-shop",
		Run:          "run-1",
		Tree:         "run-1",
		State:        carry.State{Carried: true, Mode: carry.ModeConfined},
		StepsOn:      []int{1},
		Level:        "answer_routine",
		HasGrant:     true,
		GrantCaps:    bothCaps,
		Ceiling:      bothCaps,
		LevelVerdict: "none",
		ItemKind:     class.ItemQuestion,
	}
}

func questionFacts(t *testing.T, com carry.Common) carry.CallFacts {
	t.Helper()
	own, err := json.Marshal(carry.QuestionOwn{
		Question: class.QuestionFacts{HasOptions: true, Default: "a"},
		Options:  []string{"a", "b"},
	})
	if err != nil {
		t.Fatal(err)
	}
	return carry.CallFacts{Call: carry.Call{Option: "a"}, Common: com, Own: own, Version: 1}
}

func permissionFacts(t *testing.T, com carry.Common, kinds map[string]string) carry.CallFacts {
	t.Helper()
	com.ItemKind = class.ItemPermission
	own, err := json.Marshal(carry.PermissionOwn{Permission: class.PermissionFacts{Kind: class.RequestPermission, OptionKinds: kinds}})
	if err != nil {
		t.Fatal(err)
	}
	return carry.CallFacts{Common: com, Own: own, Version: 1}
}

func raise(com *carry.Common, c class.Class, code reason.Reason) {
	com.Class = com.Class.Raise(class.Of(c, class.Reason{Code: code, Detail: "d"}))
}

type link struct {
	code reason.Reason
	set  func(*carry.Common, *carry.Call)
}

// chain is every code of the answer chain in its order; each link's facts
// also hold in the rows before it, so a row passes only when its code wins
// over every later one. bring_class is decided where a widening rule could
// lift it, after every code a widening never beats.
var chain = []link{
	{reason.OptionOff, func(c *carry.Common, _ *carry.Call) { c.StepsOn = nil }},
	{reason.Paused, func(c *carry.Common, _ *carry.Call) { c.Pause = carry.PauseMember }},
	{reason.Held, func(c *carry.Common, _ *carry.Call) { c.Held = true }},
	{reason.NotOwn, func(c *carry.Common, _ *carry.Call) { raise(c, class.Teammate, reason.TeammateSession) }},
	{reason.Controlled, func(c *carry.Common, _ *carry.Call) { raise(c, class.Teammate, reason.TeammateControl) }},
	{reason.PersonOnly, func(c *carry.Common, _ *carry.Call) {
		c.Class = c.Class.Raise(class.OfQuestion(class.QuestionFacts{HasOptions: true, InPerson: true}))
	}},
	{reason.Floor, func(c *carry.Common, _ *carry.Call) { raise(c, class.Authority, reason.FactsUnreadable) }},
	{reason.LevelNotApplied, func(c *carry.Common, _ *carry.Call) { c.HasGrant = false }},
	{reason.Withheld, func(c *carry.Common, _ *carry.Call) { c.Withheld = bothCaps }},
	{reason.Level, func(c *carry.Common, _ *carry.Call) { c.GrantCaps = nil }},
	{reason.WorkspaceCap, func(c *carry.Common, _ *carry.Call) { c.Ceiling = nil }},
	{reason.NotCarried, func(c *carry.Common, _ *carry.Call) { c.State = carry.State{Code: reason.NotCarried} }},
	{reason.Fallback, func(c *carry.Common, k *carry.Call) { c.State.Mode = carry.ModeFallback; k.Option = "b" }},
	{reason.FreeText, func(_ *carry.Common, k *carry.Call) { k.Text = "use b" }},
	{reason.NoListedOption, func(_ *carry.Common, k *carry.Call) { k.Option = "z" }},
	{reason.ContextLevel, func(c *carry.Common, _ *carry.Call) { c.LevelVerdict = "card" }},
	{reason.AssistantBring, func(c *carry.Common, _ *carry.Call) { raise(c, class.Irreversible, reason.AssistantBring) }},
	{overruledOnce, func(c *carry.Common, _ *carry.Call) { c.BringNext = overruledOnce }},
	{reason.Repeat, func(c *carry.Common, _ *carry.Call) { c.Stuck = reason.Repeat }},
	{reason.BringClass, func(c *carry.Common, _ *carry.Call) { raise(c, class.Irreversible, reason.NoOptions) }},
	{reason.OverBudget, func(c *carry.Common, _ *carry.Call) { c.BudgetUsed, c.BudgetLimit = 5, 5 }},
}

func TestAnswerChainEveryCode(t *testing.T) {
	for i := range chain {
		t.Run(string(chain[i].code), func(t *testing.T) {
			f := questionFacts(t, passing())
			for j := len(chain) - 1; j >= i; j-- {
				chain[j].set(&f.Common, &f.Call)
			}
			v := carry.AnswerQuestions{}.Check(f.Call, f)
			if v.Code != chain[i].code || v.Kind == carry.VerdictPass {
				t.Fatalf("verdict %+v, want %s", v, chain[i].code)
			}
			if v.Next == "" {
				t.Fatalf("%s has no next step", v.Code)
			}
		})
	}
	for _, p := range []struct {
		pause string
		code  reason.Reason
	}{{carry.PauseWorkspace, reason.WorkspacePaused}, {carry.PauseServer, reason.ServerPaused}} {
		f := questionFacts(t, passing())
		f.Common.Pause = p.pause
		f.Common.Held = true
		if v := (carry.AnswerQuestions{}).Check(f.Call, f); v.Code != p.code {
			t.Fatalf("pause %s: %+v", p.pause, v)
		}
	}
	f := questionFacts(t, passing())
	if v := (carry.AnswerQuestions{}).Check(f.Call, f); v.Kind != carry.VerdictPass {
		t.Fatalf("passing facts: %+v", v)
	}
	f.Common.Class = class.Of(class.Irreversible, class.Reason{Code: reason.AssistantBring, Detail: "unsure"})
	if v := (carry.AnswerQuestions{}).Check(f.Call, f); v.Kind != carry.VerdictBrought {
		t.Fatalf("assistant bring: %+v", v)
	}
}

func TestPermissionPassesOnlyOnceOptions(t *testing.T) {
	kinds := map[string]string{"y": "allow_once", "n": "reject_once", "Y": "allow_always", "N": "reject_always", "q": "other"}
	for option, want := range map[string]bool{"y": true, "n": true, "Y": false, "N": false, "q": false, "z": false} {
		f := permissionFacts(t, passing(), kinds)
		f.Common.Class = class.PermissionClass(class.PermissionFacts{Run: class.RunFacts{Owner: "mem-a"}, Kind: class.RequestPermission, ToolKind: "edit", OptionKinds: kinds}, "mem-a", option, class.Reading{})
		v := carry.AnswerPermissions{}.Check(carry.Call{Option: option}, f)
		if (v.Kind == carry.VerdictPass) != want {
			t.Fatalf("option %s (%s): %+v", option, kinds[option], v)
		}
	}
	f := permissionFacts(t, passing(), map[string]string{"y": "allow_once"})
	if v := (carry.AnswerPermissions{}).Check(carry.Call{Option: "y", Values: true}, f); v.Code != reason.FreeText {
		t.Fatalf("form values: %+v", v)
	}
}

func TestFallbackPassesOnlyThePlainDefaultAndNoPermission(t *testing.T) {
	com := passing()
	com.State.Mode = carry.ModeFallback
	f := questionFacts(t, com)
	if v := (carry.AnswerQuestions{}).Check(carry.Call{Option: "a"}, f); v.Kind != carry.VerdictPass {
		t.Fatalf("default: %+v", v)
	}
	if v := (carry.AnswerQuestions{}).Check(carry.Call{Option: "b"}, f); v.Code != reason.Fallback {
		t.Fatalf("other option: %+v", v)
	}
	raise(&f.Common, class.Irreversible, reason.NoOptions)
	f.Common.Widening = []carry.Widening{{ID: "rul-1", Capability: store.CapAnswerQuestions, Classes: class.Set(0).Add(class.Irreversible)}}
	if v := (carry.AnswerQuestions{}).Check(carry.Call{Option: "b"}, f); v.Code != reason.Fallback {
		t.Fatalf("widened other option: %+v", v)
	}
	p := permissionFacts(t, com, map[string]string{"y": "allow_once"})
	if v := (carry.AnswerPermissions{}).Check(carry.Call{Option: "y"}, p); v.Code != reason.Fallback {
		t.Fatalf("permission: %+v", v)
	}
}

func everything() []carry.Widening {
	return []carry.Widening{{ID: "rul-all", Workspace: "", Capability: store.CapAnswerQuestions,
		Classes: class.Set(0).Add(class.Irreversible).Add(class.Outward).Add(class.Spend).Add(class.Teammate).Add(class.Authority)}}
}

func TestFloorRefusalNeverPassesEvenWithWidening(t *testing.T) {
	for _, c := range []class.Verdict{
		class.Of(class.Teammate, class.Reason{Code: reason.FactsUnreadable}),
		class.Of(class.Authority, class.Reason{Code: reason.FactsUnreadable}),
		class.OfQuestion(class.QuestionFacts{HasOptions: true, InPerson: true}),
		class.OfQuestion(class.QuestionFacts{HasOptions: true, HasPictures: true}),
	} {
		com := passing()
		com.Class = c
		com.Widening = everything()
		f := questionFacts(t, com)
		v := carry.AnswerQuestions{}.Check(f.Call, f)
		if v.Kind == carry.VerdictPass || (v.Code != reason.Floor && v.Code != reason.PersonOnly) {
			t.Fatalf("class %+v: %+v", c, v)
		}
	}
}

func TestCouldPassIgnoresOnlyTheChoice(t *testing.T) {
	f := questionFacts(t, passing())
	f.Call = carry.Call{Option: "z", Text: "words"}
	if ok, code := carry.CouldPass(store.CapAnswerQuestions, f, carry.Assume{}); !ok {
		t.Fatalf("no choice made: %s", code)
	}
	for _, i := range []int{0, 1, 3, 9, 15, 19, 20} {
		g := questionFacts(t, passing())
		chain[i].set(&g.Common, &g.Call)
		if ok, code := carry.CouldPass(store.CapAnswerQuestions, g, carry.Assume{}); ok || code != chain[i].code {
			t.Fatalf("%s: could pass %v, %s", chain[i].code, ok, code)
		}
	}
	g := questionFacts(t, passing())
	g.Common.State = carry.State{Code: reason.NotCarried}
	if ok, code := carry.CouldPass(store.CapAnswerQuestions, g, carry.Assume{}); ok || code != reason.NotCarried {
		t.Fatalf("not carried: %v %s", ok, code)
	}
	if ok, code := carry.CouldPass(store.CapAnswerQuestions, g, carry.Assume{Carried: true}); !ok {
		t.Fatalf("assumed carried: %s", code)
	}
	p := permissionFacts(t, passing(), map[string]string{"y": "allow_once"})
	if ok, code := carry.CouldPass(store.CapAnswerPermissions, p, carry.Assume{}); !ok {
		t.Fatalf("permission: %s", code)
	}
	p.Common.State.Mode = carry.ModeFallback
	if ok, code := carry.CouldPass(store.CapAnswerPermissions, p, carry.Assume{}); ok || code != reason.Fallback {
		t.Fatalf("permission in fallback: %v %s", ok, code)
	}
	none := permissionFacts(t, passing(), nil)
	if ok, code := carry.CouldPass(store.CapAnswerPermissions, none, carry.Assume{}); ok || code != reason.NoListedOption {
		t.Fatalf("permission with no options: %v %s", ok, code)
	}
}

func TestEveryCodeHasWordsNextAndAWidenableFlag(t *testing.T) {
	for _, l := range chain {
		if l.code == overruledOnce {
			continue
		}
		info, ok := reason.Infos[l.code]
		if !ok {
			if _, words := reason.ClassWords(l.code, "d"); !words {
				t.Fatalf("%s has no words", l.code)
			}
			continue
		}
		if info.Person == "" || info.Next == "" {
			t.Fatalf("%s: %+v", l.code, info)
		}
	}
	for _, code := range []reason.Reason{reason.WorkspacePaused, reason.ServerPaused, reason.Narrowed, reason.Uncertain, reason.ReadError} {
		if info := reason.Infos[code]; info.Person == "" || info.Next == "" {
			t.Fatalf("%s: %+v", code, info)
		}
	}
	for code, info := range reason.Infos {
		if info.Person == "" || info.Next == "" || strings.Contains(strings.ToLower(info.Person), "confine") {
			t.Fatalf("%s: %+v", code, info)
		}
	}
}

func TestOnlyBringClassIsWidenable(t *testing.T) {
	for code, info := range reason.Infos {
		if info.Widenable != (code == reason.BringClass) {
			t.Fatalf("%s widenable %v", code, info.Widenable)
		}
	}
}

// A call raised to a bring class that a context card also stops shows the
// context card: bring_class is decided where a widening could lift it.
func TestBringClassWithAContextCardShowsTheContextCard(t *testing.T) {
	com := passing()
	raise(&com, class.Irreversible, reason.NoOptions)
	com.LevelVerdict = "card"
	f := questionFacts(t, com)
	if v := (carry.AnswerQuestions{}).Check(f.Call, f); v.Code != reason.ContextLevel {
		t.Fatalf("%+v, want context_level", v)
	}
	com.LevelVerdict = "none"
	f = questionFacts(t, com)
	if v := (carry.AnswerQuestions{}).Check(f.Call, f); v.Code != reason.BringClass {
		t.Fatalf("%+v, want bring_class", v)
	}
}
