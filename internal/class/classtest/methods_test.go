package classtest

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/carry/reason"
	"github.com/cloudfield-ai/cloudfield/internal/class"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
)

const (
	me       domain.MemberID = "member-ada"
	teammate domain.MemberID = "member-bo"
)

func TestInitialClassTable(t *testing.T) {
	want := map[string]struct {
		class      string
		restricted bool
		classified bool
	}{
		"question.answer":            {"plain", false, true},
		"run.input.respond":          {"plain", false, true},
		"run.inject":                 {"plain", false, true},
		"run.room.post":              {"plain", false, true},
		"run.launch":                 {"plain", false, true},
		"run.relaunch":               {"plain", false, true},
		"run.resume":                 {"plain", false, true},
		"run.pause":                  {"plain", false, true},
		"run.mode.switch":            {"plain", false, true},
		"run.kill":                   {"irreversible", false, true},
		"run.close":                  {"plain", false, true},
		"run.archive":                {"plain", false, true},
		"run.pr.create":              {"plain", false, true},
		"run.pr.merge":               {"irreversible", false, true},
		"watch.create":               {"plain", false, true},
		"watch.update":               {"plain", false, true},
		"watch.delete":               {"plain", false, false},
		"memory.add":                 {"teammate", false, false},
		"template.launch":            {"authority", true, false},
		"env.save":                   {"authority", true, false},
		"launch.defaults.set":        {"authority", true, false},
		"run.protect":                {"authority", true, false},
		"run.handoff":                {"teammate", true, false},
		"run.adopt":                  {"teammate", true, false},
		"run.review":                 {"authority", true, false},
		"run.discard":                {"irreversible", true, false},
		"memory.pin":                 {"teammate", true, false},
		"memory.unpin":               {"teammate", true, false},
		"assistant.remember":         {"authority", true, false},
		"assistant.forget":           {"authority", true, false},
		"assistant.my_memory.write":  {"plain", false, false},
		"assistant.my_memory.retire": {"plain", false, false},
		"assistant.present":          {"plain", false, false},
	}
	if len(Methods) != len(want) {
		t.Fatalf("%d rows, want %d", len(Methods), len(want))
	}
	for method, w := range want {
		row, ok := Methods[method]
		if !ok {
			t.Fatalf("%s has no row", method)
		}
		if row.Class.String() != w.class || row.Class == class.Unset || row.Restricted != w.restricted || (row.Classify != nil) != w.classified {
			t.Errorf("%s = %v restricted %v classified %v, want %+v", method, row.Class, row.Restricted, row.Classify != nil, w)
		}
		if row.Restricted {
			if v := ClassOf(context.Background(), &Reader{}, me, method, json.RawMessage(`{}`), class.Reading{}); v.Kind() != class.KindFloor {
				t.Errorf("restricted %s is %v, not on the floor", method, v.Kind())
			}
		}
	}
}

func TestClassOfUnknownMethodIsAuthority(t *testing.T) {
	v := ClassOf(context.Background(), &Reader{}, me, "run.teleport", json.RawMessage(`{}`), class.Reading{})
	if v.Max() != class.Authority || v.Kind() != class.KindFloor || v.First() != (class.Reason{Code: reason.NoRow, Detail: "run.teleport"}) {
		t.Fatalf("unknown method = %+v", v)
	}
	unset := class.OfMethod(context.Background(), &Reader{}, me, "run.blank", &class.Row{}, nil, class.Reading{})
	if unset.Max() != class.Authority || unset.Kind() != class.KindFloor {
		t.Fatalf("a row with no class = %+v", unset)
	}
}

func fixture() *Reader {
	own := class.RunFacts{ID: "run-own", Workspace: "ws-ok", Owner: me}
	others := class.RunFacts{ID: "run-other", Workspace: "ws-ok", Owner: teammate}
	held := class.RunFacts{ID: "run-held", Workspace: "ws-ok", Owner: me, Controller: teammate}
	over := class.RunFacts{ID: "run-over", Workspace: "ws-over", Owner: me}
	odd := class.RunFacts{ID: "run-odd", Workspace: "ws-odd", Owner: me}
	warned := class.RunFacts{ID: "run-warned", Workspace: "ws-ok", Owner: me}
	edit := map[string]string{"y": "allow_once", "Y": "allow_always"}
	return &Reader{
		Runs: map[domain.RunID]class.RunFacts{"run-own": own, "run-other": others, "run-held": held, "run-over": over, "run-warned": warned, "run-odd": odd},
		Questions: map[string]Question{
			"q-plain":  {Facts: class.QuestionFacts{Run: "run-own", Version: 1, HasOptions: true}},
			"q-spend":  {Facts: class.QuestionFacts{Run: "run-own", Version: 1, HasOptions: true}, Verdict: class.Of(class.Spend, class.Reason{Code: reason.TouchesSpend})},
			"q-held":   {Facts: class.QuestionFacts{Run: "run-held", Version: 1, HasOptions: true}},
			"q-others": {Facts: class.QuestionFacts{Run: "run-other", Version: 1, HasOptions: true}},
			"q-in-person-gone": {Facts: class.QuestionFacts{Run: "run-gone", Version: 1, HasOptions: true, InPerson: true},
				Verdict: class.OfQuestion(class.QuestionFacts{Version: 1, HasOptions: true, InPerson: true})},
		},
		Permissions: map[string]class.PermissionFacts{
			"req-edit":   {Run: own, RequestID: "req-edit", Kind: class.RequestPermission, ToolKind: "edit", OptionKinds: edit},
			"sudo-1":     {Run: own, RequestID: "sudo-1", Kind: class.RequestPermission, ToolKind: "execute", OptionKinds: edit},
			"req-others": {Run: others, RequestID: "req-others", Kind: class.RequestPermission, ToolKind: "edit", OptionKinds: edit},
		},
		Warnings:   map[domain.RunID][]string{"run-warned": {"unmerged_work", "pull_request"}},
		Budgets:    map[domain.WorkspaceID]string{"ws-over": class.BudgetExceeded, "ws-ok": class.BudgetWarn, "ws-ok2": class.BudgetOK, "ws-odd": "frozen"},
		Relays:     map[string][]domain.RunID{"w-1": {"run-own"}, "w-2": {"run-other"}},
		RoomAskers: map[string]domain.MemberID{"corr-bo": teammate, "corr-me": me},
	}
}

type call struct {
	method, params string
	class          class.Class
	personOnly     bool
	codes          []reason.Reason
}

// Each classifier walked over the facts that raise it, and those that do
// not; every result contains the row's own class.
func TestClassifiersOnlyRaise(t *testing.T) {
	m := reason.Method
	calls := []call{
		{"question.answer", `{"question_id":"q-plain","option_id":"a"}`, class.Plain, false, nil},
		{"question.answer", `{"question_id":"q-spend"}`, class.Spend, false, []reason.Reason{reason.TouchesSpend}},
		{"question.answer", `{"question_id":"q-held"}`, class.Teammate, false, []reason.Reason{reason.TeammateControl}},
		{"question.answer", `{"question_id":"q-others"}`, class.Teammate, false, []reason.Reason{reason.TeammateSession}},
		{"run.input.respond", `{"run_id":"run-own","request_id":"req-edit","option_id":"y"}`, class.Plain, false, nil},
		{"run.input.respond", `{"run_id":"run-own","request_id":"req-edit","option_id":"Y"}`, class.Authority, true, []reason.Reason{reason.LastingPermission}},
		{"run.input.respond", `{"run_id":"run-own","request_id":"req-edit","option_id":"y","always":"run"}`, class.Authority, true, []reason.Reason{reason.LastingPermission}},
		{"run.input.respond", `{"run_id":"run-own","request_id":"sudo-1","option_id":"y"}`, class.Authority, true, []reason.Reason{reason.ElevatedPermission}},
		{"run.input.respond", `{"run_id":"run-other","request_id":"req-others","option_id":"y"}`, class.Teammate, false, []reason.Reason{reason.TeammateSession}},
		{"run.inject", `{"run_id":"run-own","message":"go on"}`, class.Plain, false, nil},
		{"run.inject", `{"run_id":"run-other"}`, class.Teammate, false, []reason.Reason{reason.TeammateSession}},
		{"run.inject", `{"run_id":"run-held"}`, class.Teammate, false, []reason.Reason{reason.TeammateControl}},
		{"run.room.post", `{"run_id":"run-own","body":"done"}`, class.Plain, false, nil},
		{"run.room.post", `{"run_id":"run-own","correlation_id":"corr-me"}`, class.Plain, false, nil},
		{"run.room.post", `{"run_id":"run-own","correlation_id":"corr-bo"}`, class.Teammate, false, []reason.Reason{reason.TeammateQuestion}},
		{"run.room.post", `{"run_id":"run-held"}`, class.Teammate, false, []reason.Reason{reason.TeammateControl}},
		{"run.launch", `{"workspace_id":"ws-ok","harness":"claude"}`, class.Plain, false, nil},
		{"run.launch", `{"workspace_id":"ws-over"}`, class.Spend, false, []reason.Reason{reason.BudgetExceeded}},
		{"run.relaunch", `{"run_id":"run-own"}`, class.Plain, false, nil},
		{"run.relaunch", `{"run_id":"run-over"}`, class.Spend, false, []reason.Reason{reason.BudgetExceeded}},
		{"run.relaunch", `{"run_id":"run-other"}`, class.Teammate, false, []reason.Reason{reason.TeammateSession}},
		{"run.resume", `{"run_id":"run-over"}`, class.Spend, false, []reason.Reason{reason.BudgetExceeded}},
		{"run.resume", `{"run_id":"run-held"}`, class.Teammate, false, []reason.Reason{reason.TeammateControl}},
		{"run.pause", `{"run_id":"run-own"}`, class.Plain, false, nil},
		{"run.pause", `{"run_id":"run-held"}`, class.Teammate, false, []reason.Reason{reason.TeammateControl}},
		{"run.mode.switch", `{"run_id":"run-own","mode":"tui"}`, class.Authority, false, []reason.Reason{reason.ElevatedPermission}},
		{"run.kill", `{"run_id":"run-own"}`, class.Irreversible, false, []reason.Reason{m}},
		{"run.kill", `{"run_id":"run-other"}`, class.Teammate, false, []reason.Reason{m, reason.TeammateSession}},
		{"run.close", `{"run_id":"run-own","outcome":"done"}`, class.Plain, false, nil},
		{"run.close", `{"run_id":"run-warned"}`, class.Irreversible, false, []reason.Reason{reason.CloseWarning, reason.CloseWarning}},
		{"run.close", `{"run_id":"run-held"}`, class.Teammate, false, []reason.Reason{reason.TeammateControl}},
		{"run.archive", `{"run_id":"run-other","archived":true}`, class.Teammate, false, []reason.Reason{reason.TeammateSession}},
		{"run.pr.create", `{"run_id":"run-own"}`, class.Plain, false, nil},
		{"run.pr.create", `{"run_id":"run-held"}`, class.Teammate, false, []reason.Reason{reason.TeammateControl}},
		{"watch.create", `{"target":{"kind":"run","run_id":"run-other"}}`, class.Plain, false, nil},
		{"watch.create", `{"relay_to":["run-own","run-other"]}`, class.Teammate, false, []reason.Reason{reason.TeammateSession}},
		{"watch.update", `{"watch_id":"w-1","relay_to":["run-held"]}`, class.Teammate, false, []reason.Reason{reason.TeammateControl}},
		{"watch.update", `{"watch_id":"w-1"}`, class.Plain, false, nil},
		{"watch.update", `{"watch_id":"w-2"}`, class.Teammate, false, []reason.Reason{reason.TeammateSession}},
		{"watch.update", `{"watch_id":"w-2","paused":false}`, class.Teammate, false, []reason.Reason{reason.TeammateSession}},
		{"watch.update", `{"watch_id":"w-2","label":"ci"}`, class.Teammate, false, []reason.Reason{reason.TeammateSession}},
		{"watch.update", `{"watch_id":"w-2","relay_to":[]}`, class.Plain, false, nil},
		{"watch.update", `{"watch_id":"w-2","paused":true}`, class.Plain, false, nil},
		{"watch.update", `{"watch_id":"w-gone"}`, class.Authority, false, []reason.Reason{reason.FactsUnreadable}},
		{"run.launch", `{"workspace_id":"ws-ok","extra_workspace_ids":["ws-ok2","ws-over"]}`, class.Spend, false, []reason.Reason{reason.BudgetExceeded}},
		{"run.launch", `{"workspace_id":"ws-odd"}`, class.Authority, false, []reason.Reason{reason.FactsUnreadable}},
		{"run.launch", `{"workspace_id":"ws-ok","extra_workspace_ids":["ws-unknown"]}`, class.Authority, false, []reason.Reason{reason.FactsUnreadable}},
		{"run.launch", `{"workspace_id":"ws-ok","permission_prompts":"allow"}`, class.Authority, true, []reason.Reason{reason.LastingPermission}},
		{"run.launch", `{"workspace_id":"ws-ok","permission_prompts":"ask"}`, class.Plain, false, nil},
		{"run.relaunch", `{"run_id":"run-odd"}`, class.Authority, false, []reason.Reason{reason.FactsUnreadable}},
		{"run.resume", `{"run_id":"run-odd"}`, class.Authority, false, []reason.Reason{reason.FactsUnreadable}},
		{"run.pr.merge", `{"run_id":"run-own"}`, class.Irreversible, false, []reason.Reason{m}},
		{"run.pr.merge", `{"run_id":"run-held"}`, class.Teammate, false, []reason.Reason{m, reason.TeammateControl}},
		{"run.pr.merge", `{"run_id":"run-gone"}`, class.Authority, false, []reason.Reason{m, reason.FactsUnreadable}},
	}
	r := fixture()
	walked := map[string]bool{}
	for _, c := range calls {
		row := Methods[c.method]
		walked[c.method] = true
		v := ClassOf(context.Background(), r, me, c.method, json.RawMessage(c.params), class.Reading{})
		if !v.Set.Has(row.Class) && row.Class != class.Plain || v.Max() < row.Class {
			t.Errorf("%s %s lowered its row's %v: %+v", c.method, c.params, row.Class, v)
		}
		var got []reason.Reason
		for _, why := range v.Reasons {
			got = append(got, why.Code)
		}
		if v.Max() != c.class || v.PersonOnly != c.personOnly || !slices.Equal(got, c.codes) {
			t.Errorf("%s %s = %v person-only %v %v, want %v %v %v", c.method, c.params, v.Max(), v.PersonOnly, got, c.class, c.personOnly, c.codes)
		}
	}
	for method, row := range Methods {
		if row.Classify != nil && !walked[method] {
			t.Errorf("%s's classifier is not walked", method)
		}
	}
}

func TestClassifierReadErrorRaisesToAuthority(t *testing.T) {
	readErr := errors.New("database is locked")
	params := json.RawMessage(`{"run_id":"run-own","question_id":"q-plain","request_id":"req-edit","workspace_id":"ws-ok","correlation_id":"corr-bo","relay_to":["run-own"]}`)
	for method, row := range Methods {
		if row.Classify == nil || method == "run.mode.switch" {
			continue
		}
		r := fixture()
		r.Err = readErr
		v := ClassOf(context.Background(), r, me, method, params, class.Reading{})
		last := v.Reasons[len(v.Reasons)-1]
		if v.Max() != class.Authority || v.Kind() != class.KindFloor || last != (class.Reason{Code: reason.FactsUnreadable, Detail: readErr.Error()}) {
			t.Errorf("%s with a read error = %+v", method, v)
		}
		bad := ClassOf(context.Background(), fixture(), me, method, json.RawMessage(`[`), class.Reading{})
		if bad.Max() != class.Authority || bad.Reasons[len(bad.Reasons)-1].Code != reason.FactsUnreadable {
			t.Errorf("%s with unreadable params = %+v", method, bad)
		}
	}
	missing := ClassOf(context.Background(), fixture(), me, "run.inject", json.RawMessage(`{"run_id":"run-gone"}`), class.Reading{})
	if missing.Max() != class.Authority || missing.First().Detail != "run run-gone not found" {
		t.Fatalf("a run that cannot be read = %+v", missing)
	}
}

// A read that fails after a person-only fact was known keeps the mark, so
// the floor still refuses everyone but a person.
func TestReadErrorKeepsPersonOnly(t *testing.T) {
	cases := []struct{ method, params string }{
		{"run.input.respond", `{"run_id":"run-own","request_id":"sudo-gone","option_id":"y"}`},
		{"run.input.respond", `{"run_id":"run-own","request_id":"carry-gone","option_id":"y"}`},
		{"run.input.respond", `{"run_id":"run-own","request_id":"req-gone","option_id":"y","always":"session"}`},
		{"question.answer", `{"question_id":"q-in-person-gone"}`},
	}
	for _, c := range cases {
		v := ClassOf(context.Background(), fixture(), me, c.method, json.RawMessage(c.params), class.Reading{})
		last := v.Reasons[len(v.Reasons)-1]
		if !v.PersonOnly || v.Max() != class.Authority || last.Code != reason.FactsUnreadable {
			t.Errorf("%s %s = %+v", c.method, c.params, v)
		}
		if r := class.Floor(class.ActorAssistantCard, "", class.Item{Kind: class.ItemQuestion, Verdict: v}, true); r == nil || !r.PersonOnly {
			t.Errorf("%s %s: a card passed the floor: %+v", c.method, c.params, r)
		}
	}
}

func TestBringIsNeverLost(t *testing.T) {
	bring := class.Reading{Bring: true, Why: "the session sounded unsure"}
	for _, c := range []struct{ method, params string }{
		{"question.answer", `{"question_id":"q-plain","option_id":"a"}`},
		{"run.input.respond", `{"run_id":"run-own","request_id":"req-edit","option_id":"y"}`},
		{"run.inject", `{"run_id":"run-own"}`},
		{"run.teleport", `{}`},
	} {
		v := ClassOf(context.Background(), fixture(), me, c.method, json.RawMessage(c.params), bring)
		if v.Kind() == class.Carried || !v.Set.Has(class.Irreversible) || !slices.Contains(v.Reasons, class.Reason{Code: reason.AssistantBring, Detail: bring.Why}) {
			t.Errorf("%s with bring = %+v", c.method, v)
		}
	}
}
