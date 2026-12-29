package carry_test

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/carry"
	"github.com/cloudfield-ai/cloudfield/internal/carry/reason"
	"github.com/cloudfield-ai/cloudfield/internal/class"
	"github.com/cloudfield-ai/cloudfield/internal/store"
)

// slotNow is what the registered answer.questions condition reads.
var slotNow carry.CallFacts

func init() {
	carry.Register(carry.AnswerQuestions{Read: func(context.Context, carry.Call) (carry.CallFacts, error) { return slotNow, nil }})
	carry.Register(carry.AnswerPermissions{})
	carry.Register(otherCondition{})
}

// otherCondition is a registered condition of a capability that answers
// nothing.
type otherCondition struct{ carry.AnswerPermissions }

func (otherCondition) Capability() store.GrantCapability { return "test.other" }
func (otherCondition) Name() string                      { return "test.other" }

var bothCaps = []store.GrantCapability{store.CapAnswerQuestions, store.CapAnswerPermissions}

const overruledOnce reason.Reason = "overruled_once"

func passing() carry.Common {
	return carry.Common{
		Member:       "mem-a",
		Workspace:    "ws-shop",
		Run:          "run-1",
		Tree:         "run-1",
		Need:         "need-1",
		State:        carry.State{Carried: true, Mode: carry.ModeConfined, Sandbox: carry.ModeConfined},
		StepsOn:      []int{1},
		Level:        "answer_routine",
		HasGrant:     true,
		GrantVersion: 1,
		GrantCaps:    bothCaps,
		Ceiling:      bothCaps,
		Pause:        carry.PauseNone,
		LevelVerdict: carry.LevelNone,
		BudgetLimit:  10,
		ItemKind:     class.ItemQuestion,
	}
}

// ask is the member's call answering question q-1 of run-1 with option.
func ask(option string) carry.Call {
	return carry.Call{Member: "mem-a", Run: "run-1", Item: "q-1", Option: option}
}

// reply is the member's call answering request req-1 of run-1 with option.
func reply(option string) carry.Call {
	return carry.Call{Member: "mem-a", Run: "run-1", Item: "req-1", Option: option}
}

var ownRun = class.RunFacts{ID: "run-1", Workspace: "ws-shop", Owner: "mem-a"}

func openQuestion() carry.QuestionOwn {
	return carry.QuestionOwn{
		ID:       "q-1",
		Open:     true,
		Question: class.QuestionFacts{Run: "run-1", HasOptions: true, Default: "a"},
		Run:      ownRun,
		Options:  []string{"a", "b"},
	}
}

func withOwn(t *testing.T, call carry.Call, com carry.Common, own any) carry.CallFacts {
	t.Helper()
	raw, err := json.Marshal(own)
	if err != nil {
		t.Fatal(err)
	}
	return carry.CallFacts{Call: call, Common: com, Own: raw, Version: 1}
}

func questionFacts(t *testing.T, com carry.Common) carry.CallFacts {
	t.Helper()
	return withOwn(t, ask("a"), com, openQuestion())
}

func openRequest(kinds map[string]string) carry.PermissionOwn {
	return carry.PermissionOwn{Open: true, Permission: class.PermissionFacts{
		Run: ownRun, RequestID: "req-1", Kind: class.RequestPermission, ToolKind: "edit", OptionKinds: kinds,
	}}
}

func permissionFacts(t *testing.T, com carry.Common, kinds map[string]string) carry.CallFacts {
	t.Helper()
	com.ItemKind = class.ItemPermission
	return withOwn(t, reply("y"), com, openRequest(kinds))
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
	{reason.Floor, func(c *carry.Common, _ *carry.Call) { raise(c, class.Teammate, reason.TouchesTeammate) }},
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
		v := carry.AnswerPermissions{}.Check(reply(option), f)
		if (v.Kind == carry.VerdictPass) != want {
			t.Fatalf("option %s (%s): %+v", option, kinds[option], v)
		}
	}
	elicit := openRequest(map[string]string{"accept": "", "decline": ""})
	elicit.Permission.Kind = class.RequestQuestion
	g := withOwn(t, reply("accept"), passing(), elicit)
	if v := (carry.AnswerPermissions{}).Check(reply("accept"), g); v.Code != reason.Floor {
		t.Fatalf("an option of no once kind on a request of kind question: %+v", v)
	}
	if ok, code := could(t, store.CapAnswerPermissions, g, carry.Assume{}); ok {
		t.Fatalf("could pass a request of kind question: %s", code)
	}
	f := permissionFacts(t, passing(), map[string]string{"y": "allow_once"})
	if v := (carry.AnswerPermissions{}).Check(carry.Call{Member: "mem-a", Run: "run-1", Item: "req-1", Option: "y", Values: true}, f); v.Code != reason.FreeText {
		t.Fatalf("form values: %+v", v)
	}
}

func TestFallbackPassesOnlyThePlainDefaultAndNoPermission(t *testing.T) {
	com := passing()
	com.State.Mode = carry.ModeFallback
	f := questionFacts(t, com)
	if v := (carry.AnswerQuestions{}).Check(ask("a"), f); v.Kind != carry.VerdictPass {
		t.Fatalf("default: %+v", v)
	}
	if v := (carry.AnswerQuestions{}).Check(ask("b"), f); v.Code != reason.Fallback {
		t.Fatalf("other option: %+v", v)
	}
	raise(&f.Common, class.Irreversible, reason.NoOptions)
	f.Common.Widening = []carry.Widening{{ID: "rul-1", Capability: store.CapAnswerQuestions, Classes: class.Set(0).Add(class.Irreversible)}}
	if v := (carry.AnswerQuestions{}).Check(ask("b"), f); v.Code != reason.Fallback {
		t.Fatalf("widened other option: %+v", v)
	}
	if v := (carry.AnswerQuestions{}).Check(ask("a"), f); v.Code != reason.Fallback {
		t.Fatalf("widened default of a question that is not plain: %+v", v)
	}
	p := permissionFacts(t, com, map[string]string{"y": "allow_once"})
	if v := (carry.AnswerPermissions{}).Check(reply("y"), p); v.Code != reason.Fallback {
		t.Fatalf("permission: %+v", v)
	}
}

func everything() []carry.Widening {
	return []carry.Widening{{ID: "rul-all", Workspace: "", Capability: store.CapAnswerQuestions,
		Classes: class.Set(0).Add(class.Irreversible).Add(class.Outward).Add(class.Spend).Add(class.Teammate).Add(class.Authority)}}
}

func TestFloorRefusalNeverPassesEvenWithWidening(t *testing.T) {
	for _, c := range []class.Verdict{
		class.Of(class.Teammate, class.Reason{Code: reason.TouchesTeammate}),
		class.Of(class.Authority, class.Reason{Code: reason.ElevatedPermission}),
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

func could(t *testing.T, capability store.GrantCapability, f carry.CallFacts, a carry.Assume) (bool, reason.Reason) {
	t.Helper()
	ok, v := carry.CouldPass(capability, f, a)
	if ok != (v.Kind == carry.VerdictPass) {
		t.Fatalf("could pass %v with verdict %+v", ok, v)
	}
	return ok, v.Code
}

func TestCouldPassIgnoresOnlyTheChoice(t *testing.T) {
	f := questionFacts(t, passing())
	f.Call = carry.Call{Option: "z", Text: "words"}
	if ok, code := could(t, store.CapAnswerQuestions, f, carry.Assume{}); !ok {
		t.Fatalf("no choice made: %s", code)
	}
	for _, i := range []int{0, 1, 3, 9, 15, 19, 20} {
		g := questionFacts(t, passing())
		chain[i].set(&g.Common, &g.Call)
		if ok, code := could(t, store.CapAnswerQuestions, g, carry.Assume{}); ok || code != chain[i].code {
			t.Fatalf("%s: could pass %v, %s", chain[i].code, ok, code)
		}
	}
	g := questionFacts(t, passing())
	g.Common.State = carry.State{Code: reason.NotCarried, Mode: carry.ModeOff, Sandbox: carry.ModeConfined}
	if ok, code := could(t, store.CapAnswerQuestions, g, carry.Assume{}); ok || code != reason.NotCarried {
		t.Fatalf("not carried: %v %s", ok, code)
	}
	if ok, code := could(t, store.CapAnswerQuestions, g, carry.Assume{Carried: true}); !ok {
		t.Fatalf("assumed carried: %s", code)
	}
	p := permissionFacts(t, passing(), map[string]string{"y": "allow_once"})
	if ok, code := could(t, store.CapAnswerPermissions, p, carry.Assume{}); !ok {
		t.Fatalf("permission: %s", code)
	}
	p.Common.State.Mode = carry.ModeFallback
	if ok, code := could(t, store.CapAnswerPermissions, p, carry.Assume{}); ok || code != reason.Fallback {
		t.Fatalf("permission in fallback: %v %s", ok, code)
	}
	lasting := permissionFacts(t, passing(), map[string]string{"Y": "allow_always", "N": "reject_always"})
	if ok, code := could(t, store.CapAnswerPermissions, lasting, carry.Assume{}); ok || code != reason.PersonOnly {
		t.Fatalf("permission with only lasting options: %v %s", ok, code)
	}
	odd := permissionFacts(t, passing(), map[string]string{"q": "other"})
	if ok, code := could(t, store.CapAnswerPermissions, odd, carry.Assume{}); ok || code != reason.ReadError {
		t.Fatalf("permission with no once option: %v %s", ok, code)
	}
	widened := passing()
	widened.Widening = everything()
	noOptions := openQuestion()
	noOptions.Question.HasOptions, noOptions.Options = false, nil
	notListed := openQuestion()
	notListed.Question.Default, notListed.Options = "x", nil
	empty := openQuestion()
	empty.Options = []string{""}
	for name, own := range map[string]carry.QuestionOwn{"no options": noOptions, "a default not listed": notListed, "an empty option id": empty} {
		if ok, code := could(t, store.CapAnswerQuestions, withOwn(t, ask(""), widened, own), carry.Assume{}); ok || code != reason.NoListedOption {
			t.Fatalf("widened question with %s: %v %s", name, ok, code)
		}
	}
	none := permissionFacts(t, passing(), nil)
	if ok, code := could(t, store.CapAnswerPermissions, none, carry.Assume{}); ok || code != reason.NoListedOption {
		t.Fatalf("permission with no options: %v %s", ok, code)
	}
	for _, capability := range []store.GrantCapability{"act.message", "test.other"} {
		if ok, code := could(t, capability, permissionFacts(t, passing(), map[string]string{"y": "allow_once"}), carry.Assume{}); ok || code != reason.OptionOff {
			t.Fatalf("%s: %v %s", capability, ok, code)
		}
	}
	null := questionFacts(t, passing())
	null.Own = json.RawMessage("null")
	if ok, code := could(t, store.CapAnswerQuestions, null, carry.Assume{}); ok || code != reason.ReadError {
		t.Fatalf("null own facts: %v %s", ok, code)
	}
}

func TestCouldPassAssumesTheSandboxModeItWouldHave(t *testing.T) {
	unmarked := passing()
	unmarked.State = carry.State{Code: reason.NotCarried, Mode: carry.ModeOff, Sandbox: carry.ModeFallback}
	p := permissionFacts(t, unmarked, map[string]string{"y": "allow_once"})
	if ok, code := could(t, store.CapAnswerPermissions, p, carry.Assume{Carried: true}); ok || code != reason.Fallback {
		t.Fatalf("a sandbox in fallback: %v %s", ok, code)
	}
	q := questionFacts(t, unmarked)
	if ok, code := could(t, store.CapAnswerQuestions, q, carry.Assume{Carried: true}); !ok {
		t.Fatalf("the default in fallback: %s", code)
	}
	unmarked.State.Sandbox = ""
	q = questionFacts(t, unmarked)
	if ok, code := could(t, store.CapAnswerQuestions, q, carry.Assume{Carried: true}); ok || code != reason.ReadError {
		t.Fatalf("a sandbox mode not known: %v %s", ok, code)
	}
}

func TestCheckClassesTheChoiceFromItsOwnFacts(t *testing.T) {
	inPerson := openQuestion()
	inPerson.Question.InPerson = true
	teammates := openQuestion()
	teammates.Run.Owner = "mem-b"
	controlled := openQuestion()
	controlled.Run.Controller = "mem-b"
	for name, c := range map[string]struct {
		own  carry.QuestionOwn
		want reason.Reason
	}{
		"in person":         {inPerson, reason.PersonOnly},
		"another's session": {teammates, reason.NotOwn},
		"another's control": {controlled, reason.Controlled},
	} {
		if v := (carry.AnswerQuestions{}).Check(ask("a"), withOwn(t, ask("a"), passing(), c.own)); v.Code != c.want {
			t.Fatalf("%s: %+v", name, v)
		}
	}
	elsewhere := openRequest(map[string]string{"y": "allow_once"})
	elsewhere.Permission.Run.Owner = "mem-b"
	if v := (carry.AnswerPermissions{}).Check(reply("y"), withOwn(t, reply("y"), passing(), elsewhere)); v.Code != reason.NotOwn {
		t.Fatalf("another's request: %+v", v)
	}
	del := openRequest(map[string]string{"y": "allow_once", "n": "reject_once"})
	del.Permission.ToolKind = "delete"
	f := withOwn(t, reply("y"), passing(), del)
	if v := (carry.AnswerPermissions{}).Check(reply("y"), f); v.Code != reason.BringClass {
		t.Fatalf("allow a delete: %+v", v)
	}
	if v := (carry.AnswerPermissions{}).Check(reply("n"), f); v.Kind != carry.VerdictPass {
		t.Fatalf("reject a delete: %+v", v)
	}
	if ok, code := could(t, store.CapAnswerPermissions, f, carry.Assume{}); !ok {
		t.Fatalf("a delete with a reject option: %s", code)
	}
}

func TestFactsDecideOnlyTheirOwnCall(t *testing.T) {
	f := questionFacts(t, passing())
	for name, c := range map[string]carry.Call{
		"another member":   {Member: "mem-b", Run: "run-1", Item: "q-1", Option: "a"},
		"another session":  {Member: "mem-a", Run: "run-2", Item: "q-1", Option: "a"},
		"another question": {Member: "mem-a", Run: "run-1", Item: "q-2", Option: "a"},
	} {
		if v := (carry.AnswerQuestions{}).Check(c, f); v.Code != reason.ReadError || v.Reason == "" {
			t.Fatalf("%s: %+v", name, v)
		}
	}
	movedQuestion := openQuestion()
	movedQuestion.Question.Run = "run-2"
	movedRun := openQuestion()
	movedRun.Run.ID = "run-2"
	for name, own := range map[string]carry.QuestionOwn{"a question of another session": movedQuestion, "a session record of another session": movedRun} {
		if v := (carry.AnswerQuestions{}).Check(ask("a"), withOwn(t, ask("a"), passing(), own)); v.Code != reason.ReadError {
			t.Fatalf("%s: %+v", name, v)
		}
	}
	movedRequest := openRequest(map[string]string{"y": "allow_once"})
	movedRequest.Permission.Run.ID = "run-2"
	if v := (carry.AnswerPermissions{}).Check(reply("y"), withOwn(t, reply("y"), passing(), movedRequest)); v.Code != reason.ReadError {
		t.Fatalf("a request of another session: %+v", v)
	}
	closed := openQuestion()
	closed.Open = false
	if v := (carry.AnswerQuestions{}).Check(ask("a"), withOwn(t, ask("a"), passing(), closed)); v.Code != reason.NoListedOption {
		t.Fatalf("a closed question: %+v", v)
	}
	done := openRequest(map[string]string{"y": "allow_once"})
	done.Open = false
	if v := (carry.AnswerPermissions{}).Check(reply("y"), withOwn(t, reply("y"), passing(), done)); v.Code != reason.NoListedOption {
		t.Fatalf("a closed request: %+v", v)
	}
	for name, g := range map[string]carry.CallFacts{
		"version 0":    {Call: f.Call, Common: f.Common, Own: f.Own},
		"no own facts": {Call: f.Call, Common: f.Common, Own: json.RawMessage("null"), Version: 1},
	} {
		if v := (carry.AnswerQuestions{}).Check(ask("a"), g); v.Code != reason.ReadError {
			t.Fatalf("%s: %+v", name, v)
		}
	}
}

func TestUnreadFactShowsItsError(t *testing.T) {
	com := passing()
	raise(&com, class.Irreversible, reason.NoOptions)
	com.Class = com.Class.Raise(class.Of(class.Authority, class.Reason{Code: reason.FactsUnreadable, Detail: "read request: unavailable"}))
	f := questionFacts(t, com)
	if v := (carry.AnswerQuestions{}).Check(f.Call, f); v.Code != reason.ReadError || v.Reason != "read request: unavailable" {
		t.Fatalf("%+v", v)
	}
	if ok, v := carry.CouldPass(store.CapAnswerQuestions, f, carry.Assume{}); ok || v.Reason != "read request: unavailable" {
		t.Fatalf("could pass: %v %+v", ok, v)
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

func TestUnsetFactIsAReadError(t *testing.T) {
	for name, set := range map[string]func(*carry.Common){
		"pause":         func(c *carry.Common) { c.Pause = "" },
		"unknown pause": func(c *carry.Common) { c.Pause = "everyone" },
		"context level": func(c *carry.Common) { c.LevelVerdict = "" },
		"budget limit":  func(c *carry.Common) { c.BudgetLimit = 0 },
		"carry mode":    func(c *carry.Common) { c.State.Mode = "" },
		"level":         func(c *carry.Common) { c.Level = "answer_everything" },
		"budget used":   func(c *carry.Common) { c.BudgetUsed = -1 },
	} {
		com := passing()
		set(&com)
		if v := check(t, com); v.Code != reason.ReadError || v.Reason == "" {
			t.Fatalf("%s: %+v", name, v)
		}
	}
}
