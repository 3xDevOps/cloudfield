package present

import (
	"context"
	"encoding/json"
	"fmt"
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/store"
)

// asksCaller answers attention.list and run.pr.status as well: the
// questions listed for the member, and the pull request of each run.
type asksCaller struct {
	reachCaller
	items, optional, defaulted []protocol.AttentionItem
	prs                        map[string]string
	listed                     int
}

func (c *asksCaller) Call(ctx context.Context, method string, params json.RawMessage) (json.RawMessage, *protocol.Error) {
	switch method {
	case protocol.MethodAttentionList:
		c.listed++
		raw, _ := json.Marshal(protocol.AttentionListResult{Items: c.items, Optional: c.optional, Defaulted: c.defaulted})
		return raw, nil
	case protocol.MethodRunPRStatus:
		var p protocol.RunPRStatusParams
		_ = json.Unmarshal(params, &p)
		res := protocol.RunPRStatusResult{}
		if url, ok := c.prs[p.RunID]; ok {
			res.PullRequest = &protocol.RunPullRequest{Number: 7, URL: url}
		}
		raw, _ := json.Marshal(res)
		return raw, nil
	}
	return c.reachCaller.Call(ctx, method, params)
}

func ask(run, id string, version int) protocol.AttentionItem {
	return protocol.AttentionItem{Kind: protocol.AttentionKindAsk, RunID: run, Question: &protocol.AttentionQuestion{ID: id, Version: version,
		State: protocol.QuestionOpen, Answers: true, Options: []protocol.CoordQuestionOption{{ID: "opt-a", Label: "A"}, {ID: "opt-b", Label: "B"}}}}
}

func screensFixture(t *testing.T) (*fixture, *asksCaller) {
	t.Helper()
	f := newFixture(t)
	f.svc.Screens = true
	c := &asksCaller{reachCaller: f.callA, items: []protocol.AttentionItem{ask("run-a1", "q-1", 2)}, optional: []protocol.AttentionItem{ask("run-a1", "q-2", 1)},
		defaulted: []protocol.AttentionItem{ask("run-a1", "q-late", 1)}, prs: map[string]string{"run-a1": "https://github.com/example/shop/pull/7"}}
	return f, c
}

func (f *fixture) screenCall(t *testing.T, c *asksCaller, kind, key string, body any) (protocol.PresentResult, *protocol.Error) {
	t.Helper()
	raw, err := json.Marshal(map[string]any{"v": 1, "kind": kind, "key": key, "subject": map[string]string{"workspace": f.ws},
		"reason": "The migration blocks the release.", "body": body})
	if err != nil {
		t.Fatal(err)
	}
	call := f.call(f.a)
	call.Caller = c
	return f.svc.Present(context.Background(), call, raw)
}

func (f *fixture) stored(t *testing.T, key string) store.PresentRequest {
	t.Helper()
	r, err := f.db.PresentRequestByKey(context.Background(), f.a, key)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func TestRecommendWritesPickPinnedToVersion(t *testing.T) {
	f, c := screensFixture(t)
	res, perr := f.screenCall(t, c, "recommend", "r1", map[string]any{"question": "q-1", "version": 2, "option": "opt-b"})
	if perr != nil || res.State != protocol.PresentShown {
		t.Fatalf("got %+v, %+v", res, perr)
	}
	r := f.stored(t, "r1")
	if r.QuestionID != "q-1" || r.Reason != "The migration blocks the release." || r.State != protocol.PresentShown {
		t.Fatalf("stored %+v", r)
	}
	recs, err := f.db.Recommendations(context.Background(), f.a, []string{"q-1"})
	if err != nil || len(recs) != 1 || recs[0] != (store.Recommendation{QuestionID: "q-1", Version: 2, Option: "opt-b"}) {
		t.Fatalf("recommendations = %+v, %v", recs, err)
	}
	if other, err := f.db.Recommendations(context.Background(), f.b, []string{"q-1"}); err != nil || len(other) != 0 {
		t.Fatalf("member-b reads %+v, %v", other, err)
	}
	if len(f.screens) != 1 || f.screens[0].Kind != "recommend" || f.screens[0].Option != "opt-b" || f.screens[0].Version != 2 || f.screens[0].QuestionIDs[0] != "q-1" ||
		f.screens[0].RequestID != res.RequestID || f.screens[0].Reason != r.Reason {
		t.Fatalf("screens %+v", f.screens)
	}
	if _, perr := f.screenCall(t, c, "recommend", "none", map[string]any{"question": "q-2", "version": 1, "option": "none"}); perr != nil {
		t.Fatalf("none: %+v", perr)
	}

	for _, tc := range []struct {
		name string
		body map[string]any
		want string
	}{
		{"behind", map[string]any{"question": "q-1", "version": 1, "option": "opt-a"}, "present: question q-1 is at version 2 now; read it again and send that version"},
		{"closed", map[string]any{"question": "q-late", "version": 1, "option": "opt-a"}, "present: question q-late is no longer open"},
		{"missing", map[string]any{"question": "q-9", "version": 1, "option": "opt-a"}, "present: question q-9 not found"},
		{"option", map[string]any{"question": "q-1", "version": 2, "option": "opt-z"}, `present: option must be one of opt-a, opt-b or none; got "opt-z"`},
		{"field", map[string]any{"question": "q-1", "version": 2, "option": "opt-a", "answer": "opt-a"}, "invalid params: body: unknown field answer"},
	} {
		if _, perr := f.screenCall(t, c, "recommend", "x-"+tc.name, tc.body); perr == nil || perr.Message != tc.want {
			t.Errorf("%s: got %+v, want %q", tc.name, perr, tc.want)
		}
	}
	if n := f.count(t, f.a); n != 2 {
		t.Fatalf("stored %d requests, want the two accepted", n)
	}
}

func TestRecommendNotForProposals(t *testing.T) {
	f, c := screensFixture(t)
	c.items = append(c.items, ask("", "q-prop", 1))
	_, perr := f.screenCall(t, c, "recommend", "r1", map[string]any{"question": "q-prop", "version": 1, "option": "opt-a"})
	if perr == nil || perr.Message != "present: question q-prop is a proposal; recommend only a session's question" {
		t.Fatalf("got %+v", perr)
	}
	if n := f.count(t, f.a); n != 0 {
		t.Fatalf("stored %d", n)
	}
}

func TestOrderLimitAndNoAnswer(t *testing.T) {
	f, c := screensFixture(t)
	for i := range 9 {
		c.items = append(c.items, ask("run-a1", fmt.Sprintf("q-o%d", i), 1))
	}
	items := func(n int) []map[string]any {
		var out []map[string]any
		for i := range n {
			id := fmt.Sprintf("q-o%d", i)
			out = append(out, map[string]any{"question": id, "version": 1, "line": "Line " + id})
		}
		return out
	}
	nine, perr := f.screenCall(t, c, "order", "o9", map[string]any{"items": items(9)})
	if perr != nil || nine.State != protocol.PresentRefused || nine.Limit != protocol.PresentLimitOrderItems ||
		nine.Reason != "present: an order lists at most 8 questions; this one lists 9" {
		t.Fatalf("9 items: %+v, %+v", nine, perr)
	}
	eight, perr := f.screenCall(t, c, "order", "o8", map[string]any{"items": items(8)})
	if perr != nil || eight.State != protocol.PresentShown {
		t.Fatalf("8 items: %+v, %+v", eight, perr)
	}
	sc := f.screens[len(f.screens)-1]
	if sc.Kind != "order" || len(sc.QuestionIDs) != 8 || sc.Lines[0] != "Line q-o0" || sc.QuestionIDs[7] != "q-o7" {
		t.Fatalf("screen %+v", sc)
	}
	if _, perr := f.screenCall(t, c, "order", "stale", map[string]any{"items": []map[string]any{{"question": "q-1", "version": 1, "line": "x"}}}); perr == nil ||
		perr.Message != "present: question q-1 is at version 2 now; read it again and send that version" {
		t.Fatalf("stale: %+v", perr)
	}
	for name, item := range map[string]map[string]any{"empty": {"question": "q-1", "version": 2, "line": " "}, "missing": {"question": "q-1", "version": 2}} {
		if _, perr := f.screenCall(t, c, "order", "line-"+name, map[string]any{"items": []any{item}}); perr == nil || perr.Message != "present: question q-1 needs a line" {
			t.Errorf("%s line: %+v", name, perr)
		}
	}
	if n := f.count(t, f.a); n != 2 {
		t.Fatalf("stored %d requests, want the refused 9 and the shown 8", n)
	}
	for _, it := range c.items {
		if it.Question.State != protocol.QuestionOpen {
			t.Fatalf("question %s changed to %s", it.Question.ID, it.Question.State)
		}
	}
	if len(f.saver.calls) != 0 {
		t.Fatalf("an order saved %d rules", len(f.saver.calls))
	}
}

func TestOpenTargetsClosedList(t *testing.T) {
	f, c := screensFixture(t)
	for _, tc := range []struct {
		name   string
		target map[string]any
		want   string
	}{
		{"kind", map[string]any{"kind": "url"}, `present: open targets are session, pr, page or question; got "url"`},
		{"view", map[string]any{"kind": "session", "run": "run-a1", "view": "settings"}, "present: view must be one of session, trace, terminal, changes, files, browser"},
		{"page", map[string]any{"kind": "page", "page": "billing"}, "present: page must be one of needs-you, memory, settings, insights, templates, workspace"},
		{"run", map[string]any{"kind": "session", "run": "run-b1"}, "present: target.run run-b1 not found"},
		{"no pr", map[string]any{"kind": "pr", "run": "run-a1"}, "present: session run-a1 has no pull request"},
		{"link", map[string]any{"kind": "pr", "run": "run-a1", "url": "https://example.com"}, "invalid params: body: unknown field url"},
		{"question", map[string]any{"kind": "question", "question": "q-9"}, "present: question q-9 not found"},
	} {
		prs := c.prs
		if tc.name == "no pr" {
			c.prs = nil
		}
		if _, perr := f.screenCall(t, c, "open", "x-"+tc.name, map[string]any{"target": tc.target}); perr == nil || perr.Message != tc.want {
			t.Errorf("%s: got %+v, want %q", tc.name, perr, tc.want)
		}
		c.prs = prs
	}
	long := map[string]any{"target": map[string]any{"kind": "page", "page": "memory"}, "label": string(make([]byte, 65))}
	if res, perr := f.screenCall(t, c, "open", "long", long); perr != nil || res.Limit != protocol.PresentLimitLabelBytes {
		t.Fatalf("long label: %+v, %+v", res, perr)
	}
	for key, target := range map[string]map[string]any{
		"pr":       {"kind": "pr", "run": "run-a1"},
		"session":  {"kind": "session", "run": "run-a1", "view": "changes", "page": "memory"},
		"ws":       {"kind": "page", "page": "workspace", "workspace": f.ws},
		"question": {"kind": "question", "question": "q-late"},
	} {
		if res, perr := f.screenCall(t, c, "open", key, map[string]any{"target": target}); perr != nil || res.State != protocol.PresentShown {
			t.Fatalf("%s: %+v, %+v", key, res, perr)
		}
		sc := f.screens[len(f.screens)-1]
		switch key {
		case "pr":
			if sc.URL != "https://github.com/example/shop/pull/7" {
				t.Errorf("pr link %q is not the one run.pr.status read", sc.URL)
			}
		case "session":
			if *sc.Target != (protocol.PresentTarget{Kind: "session", Run: "run-a1", View: "changes"}) {
				t.Errorf("session target %+v keeps a field it does not use", sc.Target)
			}
		}
	}
}

func TestPresentScreensOffOffersOnlyRule(t *testing.T) {
	f, c := screensFixture(t)
	f.svc.Screens = false
	for _, kind := range []string{"recommend", "order", "open", "decide"} {
		_, perr := f.screenCall(t, c, kind, "k-"+kind, map[string]any{})
		if perr == nil || perr.Code != protocol.CodeUnavailable || perr.Message != "`assistant.present`: kind "+kind+" is not switched on on this server" {
			t.Errorf("%s: got %+v", kind, perr)
		}
	}
	f.svc.Screens = true
	if _, perr := f.screenCall(t, c, "decide", "k-decide-on", map[string]any{}); perr == nil || perr.Code != protocol.CodeUnavailable {
		t.Errorf("decide with screens on: got %+v", perr)
	}
	if n := f.count(t, f.a); n != 0 || c.listed != 0 {
		t.Fatalf("stored %d, listed %d times", n, c.listed)
	}
}
