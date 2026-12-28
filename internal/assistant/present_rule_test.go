package assistant

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/acphost"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/memberrule"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/store"
)

const ruleMessage = "please ask me before you merge anything into main"

var (
	appPrompt = protocol.AssistantOrigin{Door: protocol.AssistantDoorDashboard}
	ruleTurnN int64
)

func (mc *memberCtx) saveRule(t *testing.T, origin protocol.AssistantOrigin, have bool, body string) protocol.PresentRuleResult {
	t.Helper()
	ruleTurnN++
	msg := acphost.UserMessage{Turn: ruleTurnN, MessageID: "msg-1", Text: ruleMessage}
	got, err := mc.f.svc.SaveRuleRequest(t.Context(), mc.m.id, msg, have, origin, "req-1", json.RawMessage(body))
	if err != nil {
		t.Fatal(err)
	}
	return got
}

const mergeRule = `{"words":"ask me before you merge anything into main","scope":{}}`

func TestPresentRuleQuoteCheck(t *testing.T) {
	f := newStoreMemFixture(t)
	for _, words := range []string{"check with me prior to merging", "merge anything into main without asking"} {
		got := f.a.saveRule(t, appPrompt, true, `{"words":"`+words+`","scope":{}}`)
		if got.State != protocol.PresentRefused || got.Reason == "" {
			t.Fatalf("words %q = %+v; want refused", words, got)
		}
	}
	if got := f.a.saveRule(t, appPrompt, true, mergeRule); got.State != protocol.PresentParked {
		t.Fatalf("the member's own words = %+v; want parked", got)
	}
}

func TestPresentRuleOnlyFromPersonTurn(t *testing.T) {
	f := newStoreMemFixture(t)
	connector := protocol.AssistantOrigin{Door: protocol.AssistantDoorConnector}
	for name, got := range map[string]protocol.PresentRuleResult{
		"connector": f.a.saveRule(t, connector, true, mergeRule),
		"wake":      f.a.saveRule(t, appPrompt, false, mergeRule),
	} {
		if got.State != protocol.PresentRefused || got.Reason != notPersonsTurn {
			t.Errorf("%s = %+v; want refused with %q", name, got, notPersonsTurn)
		}
	}
}

func TestPresentRuleParksBelowServer(t *testing.T) {
	f := newStoreMemFixture(t)
	if got := f.a.saveRule(t, appPrompt, true, mergeRule); got.State != protocol.PresentParked || got.Reason != protocol.ParkedByLevel {
		t.Fatalf("outside = %+v; want parked by level", got)
	}
	if err := f.db.PutAssistantSettings(t.Context(), f.a.m.id, store.AssistantSettings{PreferencesEnabled: false}); err != nil {
		t.Fatal(err)
	}
	if got := f.a.saveRule(t, appPrompt, true, mergeRule); got.Reason != protocol.ParkedByMemoryOff {
		t.Fatalf("memory off = %+v; want parked by memory off", got)
	}
	if err := f.db.SetAssistantTemporary(t.Context(), f.a.m.id, true); err != nil {
		t.Fatal(err)
	}
	if got := f.a.saveRule(t, appPrompt, true, mergeRule); got.Reason != protocol.ParkedByTemporary {
		t.Fatalf("temporary chat = %+v; want parked by temporary", got)
	}
	if rules, err := f.db.ListMemberRules(t.Context(), f.a.m.id, store.RuleList{View: "all"}); err != nil || len(rules) != 0 {
		t.Fatalf("parked requests wrote rules: %v, %v", rules, err)
	}
}

// A parked request's sentence names a workspace the member reaches as the
// saved rule's sentence does; one not reached shows as its id in both.
func TestPresentRuleSentenceNamesWorkspaceAsSavedRule(t *testing.T) {
	f := newStoreMemFixture(t)
	f.svc.cfg.Rules = f.db
	ctx := t.Context()
	shop, left := &domain.Workspace{Name: "shop"}, &domain.Workspace{Name: "left"}
	for _, ws := range []*domain.Workspace{shop, left} {
		if err := f.db.CreateWorkspace(ctx, ws); err != nil {
			t.Fatal(err)
		}
	}
	if err := f.db.GrantWorkspace(ctx, shop.ID, f.a.m.id, ""); err != nil {
		t.Fatal(err)
	}
	for ws, want := range map[domain.WorkspaceID]string{
		shop.ID: "I ask you first before I merge pull requests in shop.",
		left.ID: "I ask you first before I merge pull requests in " + string(left.ID) + ".",
	} {
		pred := `{"capability":"merge.when"}`
		got := f.a.saveRule(t, appPrompt, true, `{"words":"ask me before you merge anything into main","predicate":`+pred+`,"scope":{"workspace":"`+string(ws)+`"}}`)
		if got.State != protocol.PresentParked || got.Sentence != want {
			t.Errorf("parked in %s = %+v; want the sentence %q", ws, got, want)
		}
		saved, err := f.db.AddMemberRule(ctx, store.RuleWrite{Member: f.a.m.id, Words: "ask me before you merge anything into main", Source: "message",
			SaidAt: time.Now(), Workspace: ws, Predicate: json.RawMessage(pred), Actor: store.RuleActor{Via: "dashboard"}})
		if err != nil {
			t.Fatal(err)
		}
		p, err := memberrule.ParsePredicate(saved.Predicate)
		if err != nil {
			t.Fatal(err)
		}
		scope := memberrule.Scope{Workspace: string(saved.Workspace)}
		names, err := memberrule.NamesFor(ctx, f.db, f.a.m.id, scope)
		if err != nil {
			t.Fatal(err)
		}
		if s := memberrule.Sentence(&p, scope, names); s != got.Sentence {
			t.Errorf("saved in %s reads %q; parked read %q", ws, s, got.Sentence)
		}
	}
}

func TestPresentRuleRefusesWidening(t *testing.T) {
	f := newStoreMemFixture(t)
	got := f.a.saveRule(t, appPrompt, true, `{"words":"ask me before you merge anything into main","direction":"widen","scope":{}}`)
	if got.State != protocol.PresentRefused || got.Reason != memberrule.ErrWidening.Error() {
		t.Fatalf("widen = %+v", got)
	}
	if got = f.a.saveRule(t, appPrompt, true, mergeRule); got.State != protocol.PresentParked {
		t.Fatalf("no direction = %+v; want a narrowing", got)
	}
}

func TestPresentRuleJudgedNearest(t *testing.T) {
	f := newStoreMemFixture(t)
	got := f.a.saveRule(t, appPrompt, true, `{"words":"ask me before you merge anything into main","nearest":{"capability":"merge.when"},"scope":{}}`)
	if got.State != protocol.PresentParked || got.Enforcement != protocol.MemberRuleJudged || !strings.Contains(got.Sentence, "merge pull requests") {
		t.Fatalf("judged with nearest = %+v; want the nearest rule's sentence", got)
	}
	got = f.a.saveRule(t, appPrompt, true, `{"words":"ask me before you merge anything into main","nearest":{"path_glob":["/etc/**"]},"scope":{}}`)
	if got.State != protocol.PresentRefused || !strings.HasPrefix(got.Reason, "nearest.path_glob") {
		t.Fatalf("invalid nearest = %+v; want refused naming the field", got)
	}
}

// A refusal names the field and what is wrong with it, never the value the
// request sent there.
func TestPresentRuleRefusalNamesFieldNotValue(t *testing.T) {
	f := newStoreMemFixture(t)
	const value = "member-a-private-notes"
	for body, field := range map[string]string{
		`{"words":"ask me before you merge anything into main","predicate":{"path_glob":["/home/` + value + `/**"]},"scope":{}}`:         "predicate.path_glob",
		`{"words":"ask me before you merge anything into main","predicate":{"path_glob":["../` + value + `"]},"scope":{}}`:               "predicate.path_glob",
		`{"words":"ask me before you merge anything into main","nearest":{"branch":"` + value + `[x]"},"scope":{}}`:                      "nearest.branch",
		`{"words":"ask me before you merge anything into main","predicate":{"capability":"` + value + `"},"scope":{}}`:                   "predicate.capability",
		`{"words":"ask me before you merge anything into main","direction":"` + value + `","scope":{}}`:                                  "direction",
		`{"words":"ask me before you merge anything into main","until":{"at":"` + value + `"},"scope":{}}`:                               "until.at",
		`{"words":"ask me before you merge anything into main","until":{"event":{"kind":"` + value + `","session":"run-1"}},"scope":{}}`: "until.event.kind",
	} {
		got := f.a.saveRule(t, appPrompt, true, body)
		if got.State != protocol.PresentRefused || !strings.HasPrefix(got.Reason, field+": ") || strings.Contains(got.Reason, value) {
			t.Errorf("%s = %+v; want refused naming %s without its value", body, got, field)
		}
	}
}

func TestPresentRuleRefusesFieldsTheSchemaDoesNotName(t *testing.T) {
	f := newStoreMemFixture(t)
	for body, field := range map[string]string{
		`{"words":"ask me before you merge anything into main","predicate":{"capability":"act.message","paths":["db/**"]},"scope":{}}`: "predicate.paths",
		`{"words":"ask me before you merge anything into main","predicate":{"capability":"act.message","class":"x"},"scope":{}}`:       "predicate.class",
		`{"words":"ask me before you merge anything into main","nearest":{"capability":"merge.when","repos":"x"},"scope":{}}`:          "nearest.repos",
		`{"words":"ask me before you merge anything into main","scope":{},"ends":{"at":"2026-12-20T00:00:00Z"}}`:                       "body",
	} {
		got := f.a.saveRule(t, appPrompt, true, body)
		if got.State != protocol.PresentRefused || !strings.HasPrefix(got.Reason, field) {
			t.Errorf("%s = %+v; want refused naming %s", body, got, field)
		}
	}
}

func TestPresentRuleThreePerMessage(t *testing.T) {
	f := newStoreMemFixture(t)
	msg := acphost.UserMessage{Turn: 7, MessageID: "msg-7", Text: ruleMessage}
	for i := range 4 {
		got, err := f.svc.SaveRuleRequest(t.Context(), f.a.m.id, msg, true, appPrompt, "req", json.RawMessage(mergeRule))
		if err != nil {
			t.Fatal(err)
		}
		if refused := got.State == protocol.PresentRefused; refused != (i == 3) {
			t.Fatalf("request %d = %+v", i+1, got)
		}
	}
}

func TestRememberCannotReplaceRule(t *testing.T) {
	f := newStoreMemFixture(t)
	c := f.svc.preferenceCaller(f.a.m, noLevels(f.svc), nil)
	c.prompt = func() (acphost.UserMessage, bool) {
		return acphost.UserMessage{Turn: 1, MessageID: "msg-1", Text: ruleMessage}, true
	}
	for name, p := range map[string]protocol.AssistantRememberParams{
		"replaces":      {Text: "ask me before you merge anything into main", Replaces: "pref-1"},
		"lower context": {Text: "ask me before you merge anything into main"},
	} {
		raw, _ := json.Marshal(p)
		_, err := c.remember(t.Context(), raw)
		var perr *protocol.Error
		if !errors.As(err, &perr) || perr.Code != protocol.CodeDenied {
			t.Errorf("%s = %v; want denied", name, err)
		}
	}
	if rules, err := f.db.ListMemberRules(t.Context(), f.a.m.id, store.RuleList{View: "all"}); err != nil || len(rules) != 0 {
		t.Fatalf("a refused remember wrote rules: %v, %v", rules, err)
	}
}
