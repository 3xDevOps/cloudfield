package present

import (
	"context"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/acphost"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/memberrule"
	"github.com/cloudfield-ai/cloudfield/internal/memstore"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/store"
	"github.com/cloudfield-ai/cloudfield/internal/store/storetest"
)

// reachCaller answers workspace.get and run.get for one member: what that
// member reaches, and not found for everything else.
type reachCaller struct {
	workspaces map[string]bool
	runs       map[string]string // run id to workspace id
	denied     map[string]bool   // runs that exist but are not the member's
}

func (c reachCaller) Call(_ context.Context, method string, params json.RawMessage) (json.RawMessage, *protocol.Error) {
	switch method {
	case protocol.MethodWorkspaceGet:
		var p protocol.WorkspaceGetParams
		_ = json.Unmarshal(params, &p)
		if !c.workspaces[p.WorkspaceID] {
			return nil, &protocol.Error{Code: protocol.CodeNotFound, Message: "workspace " + p.WorkspaceID + " not found"}
		}
		return json.RawMessage(`{"workspace":{}}`), nil
	case protocol.MethodRunGet:
		var p protocol.RunIDParams
		_ = json.Unmarshal(params, &p)
		if c.denied[p.RunID] {
			return nil, &protocol.Error{Code: protocol.CodeDenied, Message: "run " + p.RunID + " is private to its owner"}
		}
		ws, ok := c.runs[p.RunID]
		if !ok {
			return nil, &protocol.Error{Code: protocol.CodeNotFound, Message: "run " + p.RunID + " not found"}
		}
		raw, _ := json.Marshal(protocol.RunResult{Run: protocol.Run{ID: p.RunID, WorkspaceID: ws}})
		return raw, nil
	}
	return nil, &protocol.Error{Code: protocol.CodeMethodNotFound, Message: method}
}

type savedCall struct {
	member     domain.MemberID
	prompt     acphost.UserMessage
	havePrompt bool
	requestID  string
	body       string
}

// fakeSaver answers every rule request with result, recording each call;
// during, when set, runs inside each call.
type fakeSaver struct {
	result protocol.PresentRuleResult
	calls  []savedCall
	during func(requestID string)
}

func (f *fakeSaver) SaveRuleRequest(_ context.Context, member domain.MemberID, prompt acphost.UserMessage, havePrompt bool,
	_ protocol.AssistantOrigin, requestID string, body json.RawMessage) (protocol.PresentRuleResult, error) {
	f.calls = append(f.calls, savedCall{member, prompt, havePrompt, requestID, string(body)})
	if f.during != nil {
		f.during(requestID)
	}
	return f.result, nil
}

type fixture struct {
	db      *store.DB
	svc     *Service
	saver   *fakeSaver
	now     time.Time
	screens []protocol.Screen
	a, b    domain.MemberID
	ws, ws2 string
	callA   reachCaller
	callB   reachCaller
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	ctx := context.Background()
	db, err := storetest.Open(filepath.Join(t.TempDir(), "cloudfield.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	f := &fixture{db: db, now: time.Date(2026, 12, 20, 10, 0, 0, 0, time.UTC),
		saver: &fakeSaver{result: protocol.PresentRuleResult{State: protocol.PresentParked, Enforcement: protocol.MemberRuleEnforced,
			Sentence: "I ask you first before I act on sessions in shop whose changes touch **/migrations/**."}}}
	for _, name := range []string{"member-a", "member-b"} {
		m := &domain.Member{DisplayName: name, TailnetLogin: name + "@example.com", Color: "#3cb44b", Role: domain.RoleCollaborator}
		if err := db.CreateMember(ctx, m); err != nil {
			t.Fatal(err)
		}
		if f.a == "" {
			f.a = m.ID
		} else {
			f.b = m.ID
		}
	}
	for _, name := range []string{"shop", "shop-b"} {
		w := &domain.Workspace{Name: name, BaseBranch: domain.DefaultBaseBranch}
		if err := db.CreateWorkspace(ctx, w); err != nil {
			t.Fatal(err)
		}
		if f.ws == "" {
			f.ws = string(w.ID)
		} else {
			f.ws2 = string(w.ID)
		}
	}
	f.callA = reachCaller{workspaces: map[string]bool{f.ws: true}, runs: map[string]string{"run-a1": f.ws}}
	f.callB = reachCaller{workspaces: map[string]bool{f.ws: true, f.ws2: true}, runs: map[string]string{"run-b1": f.ws2}, denied: map[string]bool{"run-a1": true}}
	f.svc = &Service{Store: db, Rules: f.saver, Memory: true, Now: func() time.Time { return f.now },
		Record: func(_ context.Context, _ domain.MemberID, s protocol.Screen) (int64, error) {
			f.screens = append(f.screens, s)
			return int64(len(f.screens)), nil
		}}
	return f
}

func (f *fixture) call(member domain.MemberID) Call {
	c := Call{Member: member, Caller: f.callA, Origin: protocol.AssistantOrigin{Door: protocol.AssistantDoorDashboard},
		Prompt: acphost.UserMessage{Turn: 3, MessageID: "msg-1", Text: "ask me about database migrations first"}, HavePrompt: true,
		Level: protocol.ContextLevelTeam}
	if member == f.b {
		c.Caller = f.callB
	}
	return c
}

func (f *fixture) params(key, words string) json.RawMessage {
	raw, _ := json.Marshal(map[string]any{"v": 1, "kind": "rule", "key": key, "subject": map[string]string{"workspace": f.ws},
		"reason": "You asked to be asked first.", "body": map[string]any{"words": words, "scope": map[string]string{"workspace": f.ws},
			"predicate": map[string]any{"path_glob": []string{"**/migrations/**"}}}})
	return raw
}

func (f *fixture) count(t *testing.T, member domain.MemberID) int {
	t.Helper()
	n, err := f.db.PresentRequestsSince(context.Background(), member, time.Time{}, protocol.PresentLimitPerHour)
	if err != nil {
		t.Fatal(err)
	}
	return n
}

func TestPresentRefusedWhileSwitchOff(t *testing.T) {
	f := newFixture(t)
	f.svc.Memory = false
	for _, kind := range []string{"rule", "recommend", "decide", "order", "open"} {
		raw := strings.Replace(string(f.params("k-"+kind, "ask me about database migrations first")), `"kind":"rule"`, `"kind":"`+kind+`"`, 1)
		_, perr := f.svc.Present(context.Background(), f.call(f.a), json.RawMessage(raw))
		if perr == nil || perr.Code != protocol.CodeUnavailable || perr.Message != "`assistant.present`: screen requests are not switched on on this server" {
			t.Fatalf("%s: got %+v", kind, perr)
		}
	}
	if n := f.count(t, f.a); n != 0 || len(f.screens) != 0 || len(f.saver.calls) != 0 {
		t.Fatalf("stored %d rows, %d screens, %d saves", n, len(f.screens), len(f.saver.calls))
	}
}

func TestPresentEnvelopeRefusals(t *testing.T) {
	f := newFixture(t)
	base := string(f.params("k1", "ask me about database migrations first"))
	cases := []struct {
		name, raw string
		code      int
		want      string
	}{
		{"version", strings.Replace(base, `"v":1`, `"v":2`, 1), protocol.CodeInvalidParams, "present: v must be 1"},
		{"kind", strings.Replace(base, `"kind":"rule"`, `"kind":"poll"`, 1), protocol.CodeInvalidParams, `present: unknown kind "poll"`},
		{"key", strings.Replace(base, `"key":"k1"`, `"key":"`+strings.Repeat("k", 129)+`"`, 1), protocol.CodeInvalidParams, "present: key must be 1 to 128 bytes on one line"},
		{"reason", strings.Replace(base, `"You asked to be asked first."`, `"`+strings.Repeat("r", 513)+`"`, 1), protocol.CodeInvalidParams, "present: reason must be valid UTF-8 of at most 512 bytes"},
		{"priority", strings.Replace(base, `"v":1`, `"v":1,"priority":"high"`, 1), protocol.CodeInvalidParams, "present: priority is set by the server; leave it out"},
		{"other kind", strings.Replace(base, `"kind":"rule"`, `"kind":"recommend"`, 1), protocol.CodeUnavailable, "`assistant.present`: kind recommend is not switched on on this server"},
	}
	for _, tc := range cases {
		_, perr := f.svc.Present(context.Background(), f.call(f.a), json.RawMessage(tc.raw))
		if perr == nil || perr.Code != tc.code || perr.Message != tc.want {
			t.Errorf("%s: got %+v, want %d %q", tc.name, perr, tc.code, tc.want)
		}
	}
	if n := f.count(t, f.a); n != 0 {
		t.Fatalf("stored %d rows", n)
	}
}

func TestPresentKeyReplaysSameRequest(t *testing.T) {
	f := newFixture(t)
	first, perr := f.svc.Present(context.Background(), f.call(f.a), f.params("k1", "ask me about database migrations first"))
	if perr != nil {
		t.Fatal(perr)
	}
	again, perr := f.svc.Present(context.Background(), f.call(f.a), f.params("k1", "ask me about database migrations first"))
	if perr != nil {
		t.Fatal(perr)
	}
	if again.RequestID != first.RequestID || again.State != first.State || first.State != protocol.PresentParked {
		t.Fatalf("replay = %+v, first %+v", again, first)
	}
	if len(f.screens) != 1 || len(f.saver.calls) != 1 {
		t.Fatalf("%d screens, %d saves after a replay; want 1 and 1", len(f.screens), len(f.saver.calls))
	}
}

func TestPresentKeyReuseWithOtherDataRefused(t *testing.T) {
	f := newFixture(t)
	if _, perr := f.svc.Present(context.Background(), f.call(f.a), f.params("k1", "ask me about database migrations first")); perr != nil {
		t.Fatal(perr)
	}
	_, perr := f.svc.Present(context.Background(), f.call(f.a), f.params("k1", "ask me before merging"))
	if perr == nil || perr.Code != protocol.CodeConflict || perr.Message != "present: the key was used for another request; use a new key for a new request" {
		t.Fatalf("got %+v", perr)
	}
	if n := f.count(t, f.a); n != 1 || len(f.saver.calls) != 1 {
		t.Fatalf("stored %d rows, %d saves; want 1 and 1", n, len(f.saver.calls))
	}
}

func TestPresentRefusalIsFinalForItsKey(t *testing.T) {
	f := newFixture(t)
	f.saver.result = protocol.PresentRuleResult{State: protocol.PresentRefused, Reason: "words: not found in your message"}
	first, perr := f.svc.Present(context.Background(), f.call(f.a), f.params("k1", "ask me about database migrations first"))
	if perr != nil || first.State != protocol.PresentRefused {
		t.Fatalf("got %+v, %+v", first, perr)
	}
	f.saver.result = protocol.PresentRuleResult{State: protocol.PresentParked}
	again, perr := f.svc.Present(context.Background(), f.call(f.a), f.params("k1", "ask me about database migrations first"))
	if perr != nil || again.State != protocol.PresentRefused || again.Reason != first.Reason || again.RequestID != first.RequestID {
		t.Fatalf("replay of a refused key = %+v, %+v; want %+v", again, perr, first)
	}

	for i := range protocol.PresentMaxPerHour {
		if _, nperr := f.svc.Present(context.Background(), f.call(f.a), f.params("n"+string(rune('a'+i)), "ask me about database migrations first")); nperr != nil {
			t.Fatal(nperr)
		}
	}
	limited, perr := f.svc.Present(context.Background(), f.call(f.a), f.params("late", "ask me about database migrations first"))
	if perr != nil || limited.Limit != protocol.PresentLimitPerHour {
		t.Fatalf("got %+v, %+v", limited, perr)
	}
	f.now = f.now.Add(2 * time.Hour)
	later, perr := f.svc.Present(context.Background(), f.call(f.a), f.params("late", "ask me about database migrations first"))
	if perr != nil || later != limited {
		t.Fatalf("after the limit cleared = %+v, %+v; want %+v", later, perr, limited)
	}
}

// The caller's reason is stored and shown only with a request that was
// accepted: never while it is decided, never with a refusal.
func TestRuleRequestReasonKeptOnlyOnceAccepted(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	var held []string
	f.saver.during = func(id string) {
		row, err := f.db.PresentRequest(ctx, f.a, id)
		if err != nil {
			t.Error(err)
			return
		}
		held = append(held, row.Reason)
	}
	f.saver.result = protocol.PresentRuleResult{State: protocol.PresentRefused, Reason: "predicate.path_glob: glob 1 is absolute: globs are relative to the repository"}
	refused, perr := f.svc.Present(ctx, f.call(f.a), f.params("k1", "ask me about database migrations first"))
	if perr != nil || refused.State != protocol.PresentRefused {
		t.Fatalf("got %+v, %+v", refused, perr)
	}
	row, err := f.db.PresentRequest(ctx, f.a, refused.RequestID)
	if err != nil || row.Reason != "" || row.Refusal != refused.Reason {
		t.Fatalf("stored %+v, %v; want the refusal and no reason", row, err)
	}
	if chip := f.screens[len(f.screens)-1]; chip.Reason != "" || chip.Refusal != refused.Reason {
		t.Fatalf("refused chip = %+v; want the refusal and no reason", chip)
	}

	f.saver.result = protocol.PresentRuleResult{State: protocol.PresentParked}
	parked, perr := f.svc.Present(ctx, f.call(f.a), f.params("k2", "ask me about database migrations first"))
	if perr != nil || parked.State != protocol.PresentParked {
		t.Fatalf("got %+v, %+v", parked, perr)
	}
	if row, err = f.db.PresentRequest(ctx, f.a, parked.RequestID); err != nil || row.Reason != "You asked to be asked first." {
		t.Fatalf("stored %+v, %v; want the reason", row, err)
	}
	if chip := f.screens[len(f.screens)-1]; chip.Reason != "" {
		t.Fatalf("parked chip = %+v; want the reason kept on the request only", chip)
	}
	if len(held) != 2 || held[0] != "" || held[1] != "" {
		t.Fatalf("reasons held while deciding = %q, want none", held)
	}

	f.saver.during = nil
	for i := range protocol.PresentMaxPerHour {
		if _, nperr := f.svc.Present(ctx, f.call(f.a), f.params("n"+string(rune('a'+i)), "ask me about database migrations first")); nperr != nil {
			t.Fatal(nperr)
		}
	}
	limited, perr := f.svc.Present(ctx, f.call(f.a), f.params("late", "ask me about database migrations first"))
	if perr != nil || limited.Limit != protocol.PresentLimitPerHour {
		t.Fatalf("got %+v, %+v", limited, perr)
	}
	if row, err = f.db.PresentRequest(ctx, f.a, limited.RequestID); err != nil || row.Reason != "" {
		t.Fatalf("stored over the limit %+v, %v; want no reason", row, err)
	}
}

// A refused rule request keeps its refusal and payload hash, never its
// body, and holds no body while it is decided.
func TestRuleRequestRefusedKeepsNoBody(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	var held []string
	f.saver.during = func(id string) {
		row, err := f.db.PresentRequest(ctx, f.a, id)
		if err != nil {
			t.Error(err)
			return
		}
		held = append(held, row.Body)
	}
	f.saver.result = protocol.PresentRuleResult{State: protocol.PresentRefused,
		Reason: "rule refused: it looks like a secret (gitleaks rule generic-api-key); rules never hold credentials"}
	res, perr := f.svc.Present(ctx, f.call(f.a), f.params("k1", "ask me about database migrations first"))
	if perr != nil || res.State != protocol.PresentRefused {
		t.Fatalf("got %+v, %+v", res, perr)
	}
	row, err := f.db.PresentRequest(ctx, f.a, res.RequestID)
	if err != nil || row.Body != "" || row.Refusal != res.Reason || row.PayloadHash == "" {
		t.Fatalf("stored %+v, %v; want the refusal and the hash, no body", row, err)
	}
	if len(held) != 1 || held[0] != "" {
		t.Fatalf("bodies held while deciding = %q, want one empty", held)
	}
	if again, aperr := f.svc.Present(ctx, f.call(f.a), f.params("k1", "ask me about database migrations first")); aperr != nil || again.Reason != res.Reason {
		t.Fatalf("replay = %+v, %+v; want the refusal", again, aperr)
	}

	f.saver.result, f.saver.during = protocol.PresentRuleResult{State: protocol.PresentParked}, nil
	for i := range protocol.PresentMaxPerHour {
		if _, nperr := f.svc.Present(ctx, f.call(f.a), f.params("n"+string(rune('a'+i)), "ask me about database migrations first")); nperr != nil {
			t.Fatal(nperr)
		}
	}
	limited, perr := f.svc.Present(ctx, f.call(f.a), f.params("late", "ask me about database migrations first"))
	if perr != nil || limited.Limit != protocol.PresentLimitPerHour {
		t.Fatalf("got %+v, %+v", limited, perr)
	}
	if row, err = f.db.PresentRequest(ctx, f.a, limited.RequestID); err != nil || row.Body != "" || row.PayloadHash == "" {
		t.Fatalf("stored over the limit %+v, %v; want the hash, no body", row, err)
	}
}

func TestPresentTwentyFirstInAnHourRefused(t *testing.T) {
	f := newFixture(t)
	start := f.now
	for i := range protocol.PresentMaxPerHour {
		res, perr := f.svc.Present(context.Background(), f.call(f.a), f.params("k"+string(rune('a'+i)), "ask me about database migrations first"))
		if perr != nil || res.State == protocol.PresentRefused {
			t.Fatalf("request %d: %+v, %+v", i+1, res, perr)
		}
	}
	f.now = start.Add(30 * time.Minute)
	res, perr := f.svc.Present(context.Background(), f.call(f.a), f.params("k21", "ask me about database migrations first"))
	if perr != nil || res.State != protocol.PresentRefused || res.Limit != protocol.PresentLimitPerHour ||
		res.Reason != "present: at most 20 requests an hour; 20 were sent since 09:30; put questions in one order instead" {
		t.Fatalf("21st = %+v, %+v", res, perr)
	}
	f.now = start.Add(61 * time.Minute)
	res, perr = f.svc.Present(context.Background(), f.call(f.a), f.params("k22", "ask me about database migrations first"))
	if perr != nil || res.State == protocol.PresentRefused {
		t.Fatalf("a refusal by the limit counted: %+v, %+v", res, perr)
	}
}

func TestPresentSubjectUnreachableReadsAsNotFound(t *testing.T) {
	f := newFixture(t)
	refusal := func(run string) *protocol.Error {
		raw := strings.Replace(string(f.params("k-"+run, "ask me about database migrations first")),
			`"subject":{"workspace":"`+f.ws+`"}`, `"subject":{"workspace":"`+f.ws+`","run":"`+run+`"}`, 1)
		_, perr := f.svc.Present(context.Background(), f.call(f.b), json.RawMessage(raw))
		if perr == nil {
			t.Fatalf("run %s reached", run)
		}
		return perr
	}
	private, missing := refusal("run-a1"), refusal("run-zz")
	if private.Code != missing.Code || strings.Replace(private.Message, "run-a1", "run-zz", 1) != missing.Message ||
		missing.Message != "present: subject.run run-zz not found" {
		t.Fatalf("private run: %+v; missing run: %+v", private, missing)
	}
	if n := f.count(t, f.b); n != 0 {
		t.Fatalf("stored %d rows", n)
	}
}

func TestPresentAcrossMembers(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	a, perr := f.svc.Present(ctx, f.call(f.a), f.params("same", "ask me about database migrations first"))
	if perr != nil {
		t.Fatal(perr)
	}
	b, perr := f.svc.Present(ctx, f.call(f.b), f.params("same", "ask me before merging"))
	if perr != nil {
		t.Fatalf("member-b's key collided with member-a's: %+v", perr)
	}
	if b.RequestID == a.RequestID {
		t.Fatal("member-b got member-a's request")
	}
	if _, err := f.db.PresentRequest(ctx, f.b, a.RequestID); err == nil {
		t.Fatal("member-b read member-a's request by id")
	}
	if r, err := f.db.PresentRequestByKey(ctx, f.b, "same"); err != nil || r.ID != b.RequestID {
		t.Fatalf("member-b's key read %+v, %v", r, err)
	}
	if n := f.count(t, f.b); n != 1 {
		t.Fatalf("member-b counts %d requests; want only its own", n)
	}
	raw := strings.Replace(string(f.params("run", "ask me about database migrations first")),
		`"subject":{"workspace":"`+f.ws+`"}`, `"subject":{"workspace":"`+f.ws+`","run":"run-a1"}`, 1)
	if _, perr := f.svc.Present(ctx, f.call(f.b), json.RawMessage(raw)); perr == nil || perr.Message != "present: subject.run run-a1 not found" {
		t.Fatalf("member-b naming member-a's run: %+v", perr)
	}
}

func TestRuleEnvelopeCallsRulesFunction(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	res, perr := f.svc.Present(ctx, f.call(f.a), f.params("k1", "ask me about database migrations first"))
	if perr != nil || res.State != protocol.PresentParked || res.Rule == nil || res.Rule.State != protocol.PresentParked {
		t.Fatalf("got %+v, %+v", res, perr)
	}
	got := f.saver.calls[0]
	if got.member != f.a || !got.havePrompt || got.prompt.MessageID != "msg-1" || got.requestID != res.RequestID || !strings.Contains(got.body, "database migrations") {
		t.Fatalf("saver got %+v", got)
	}
	row, err := f.db.PresentRequest(ctx, f.a, res.RequestID)
	if err != nil || row.State != protocol.PresentParked || row.Body != got.body || row.ContextLevel != "team" || row.ItemSeq != 1 {
		t.Fatalf("stored %+v, %v", row, err)
	}
	s := f.screens[0]
	if s.Kind != "rule" || s.State != protocol.PresentParked || s.Rule == nil || s.Rule.Level != "team" {
		t.Fatalf("screen %+v %+v", s, s.Rule)
	}
	if raw, _ := json.Marshal(s); strings.Contains(string(raw), "migrations") || strings.Contains(string(raw), "You asked") {
		t.Fatalf("the waiting chip holds the words, sentence or reason: %s", raw)
	}

	f.saver.result = protocol.PresentRuleResult{State: protocol.PresentRefused, Reason: "Rules come only from your own message in the Cloudfield app."}
	wake := Call{Member: f.a, Caller: f.callA, Wake: true, Level: protocol.ContextLevelOutside}
	res, perr = f.svc.Present(ctx, wake, f.params("k2", "ask me about database migrations first"))
	if perr != nil || res.State != protocol.PresentRefused {
		t.Fatalf("wake: %+v, %+v", res, perr)
	}
	if f.saver.calls[1].havePrompt {
		t.Fatal("a wake turn passed a prompt")
	}
	row, err = f.db.PresentRequest(ctx, f.a, res.RequestID)
	if err != nil || row.Origin != "wake" || row.Refusal != res.Reason {
		t.Fatalf("stored %+v, %v", row, err)
	}
}

func TestRuleWideningRefused(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	f.saver.result = protocol.PresentRuleResult{State: protocol.PresentRefused, Reason: memberrule.ErrWidening.Error()}
	res, perr := f.svc.Present(ctx, f.call(f.a), f.params("k1", "stop asking me about merges"))
	if perr != nil || res.State != protocol.PresentRefused || res.Reason != "I can't stop asking about this yet. For now, rules can only make me ask more. Nothing changed." {
		t.Fatalf("got %+v, %+v", res, perr)
	}
	if res.Rule == nil || res.Rule.RuleID != "" {
		t.Fatalf("a widening saved a rule: %+v", res.Rule)
	}
	s := f.screens[0]
	if s.State != protocol.PresentRefused || s.Refusal != res.Reason || s.Rule != nil {
		t.Fatalf("screen %+v", s)
	}
}

func TestPresentShownKeepsNoWords(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	f.saver.result = protocol.PresentRuleResult{State: protocol.PresentShown, RuleID: "rul-1", Enforcement: protocol.MemberRuleEnforced, Sentence: "I ask you first."}
	res, perr := f.svc.Present(ctx, f.call(f.a), f.params("k1", "ask me about database migrations first"))
	if perr != nil || res.State != protocol.PresentShown || res.Rule.RuleID != "rul-1" {
		t.Fatalf("got %+v, %+v", res, perr)
	}
	row, err := f.db.PresentRequest(ctx, f.a, res.RequestID)
	if err != nil || row.Body != `{"rule_id":"rul-1"}` {
		t.Fatalf("stored %+v, %v", row, err)
	}
	if again, _ := f.svc.Present(ctx, f.call(f.a), f.params("k1", "ask me about database migrations first")); again.Rule == nil || again.Rule.RuleID != "rul-1" {
		t.Fatalf("replay = %+v", again)
	}
	if s := f.screens[0]; s.RuleID != "rul-1" || s.Rule.Words == "" {
		t.Fatalf("screen %+v %+v", s, s.Rule)
	}
}

// A request a Dismiss or Forget cleared while its rule was being decided
// is not settled: the call fails, the row stays cleared and no chip is
// shown. The key, here the words themselves, is cleared too.
func TestRuleRequestClearedWhileDecidedIsNotSettled(t *testing.T) {
	for _, clear := range []string{"dismiss", "forget"} {
		t.Run(clear, func(t *testing.T) {
			f := newFixture(t)
			ctx := context.Background()
			const words = "ask me about database migrations first"
			f.saver.during = func(requestID string) {
				switch clear {
				case "dismiss":
					if _, err := f.db.DismissPresentRule(ctx, f.a, requestID); err != nil {
						t.Fatal(err)
					}
				case "forget":
					e, err := f.db.PutMemoryEntry(ctx, f.a, memstore.Write{Kind: memstore.KindLesson, Slug: "checkout", Body: "the checkout has its own tests",
						WrittenBy: memstore.ByPerson, SourceKind: memstore.SourceSettings, Trust: memstore.LevelPerson})
					if err != nil {
						t.Fatal(err)
					}
					if _, _, err = f.db.ForgetMemoryEntry(ctx, f.a, e.ID, e.Version, memstore.PurgeForget, "dev-a",
						func([]memstore.PurgedEntry) error { return nil }); err != nil {
						t.Fatal(err)
					}
				}
			}
			if _, perr := f.svc.Present(ctx, f.call(f.a), f.params(words, words)); perr == nil {
				t.Fatal("a request cleared while it was decided was settled")
			}
			if len(f.screens) != 0 {
				t.Fatalf("screens = %+v; want none", f.screens)
			}
			id := f.saver.calls[0].requestID
			row, err := f.db.PresentRequest(ctx, f.a, id)
			if err != nil || row.Reason != "" || row.Body != "{}" || row.PayloadHash != "" || strings.Contains(row.Key, words) ||
				(row.State != protocol.PresentDismissed && row.State != protocol.PresentClosed) {
				t.Fatalf("request = %+v, %v; want it cleared", row, err)
			}
		})
	}
}

// TestRetryAfterClearGetsTheClearedRequest: once a waiting rule request is
// dismissed or forgotten, the same call with its key gets that request as
// cleared, with no new request or chip, and its key is no longer stored.
func TestRetryAfterClearGetsTheClearedRequest(t *testing.T) {
	for clear, want := range map[string]string{"dismiss": protocol.PresentDismissed, "forget": protocol.PresentClosed} {
		t.Run(clear, func(t *testing.T) {
			f := newFixture(t)
			ctx := context.Background()
			const words = "ask me about database migrations first"
			first, perr := f.svc.Present(ctx, f.call(f.a), f.params(words, words))
			if perr != nil || first.State != protocol.PresentParked {
				t.Fatalf("present = %+v, %v; want it waiting", first, perr)
			}
			switch clear {
			case "dismiss":
				if _, err := f.db.DismissPresentRule(ctx, f.a, first.RequestID); err != nil {
					t.Fatal(err)
				}
			case "forget":
				e, err := f.db.PutMemoryEntry(ctx, f.a, memstore.Write{Kind: memstore.KindLesson, Slug: "checkout", Body: "the checkout has its own tests",
					WrittenBy: memstore.ByPerson, SourceKind: memstore.SourceSettings, Trust: memstore.LevelPerson})
				if err != nil {
					t.Fatal(err)
				}
				if _, _, err = f.db.ForgetMemoryEntry(ctx, f.a, e.ID, e.Version, memstore.PurgeForget, "dev-a",
					func([]memstore.PurgedEntry) error { return nil }); err != nil {
					t.Fatal(err)
				}
			}
			again, perr := f.svc.Present(ctx, f.call(f.a), f.params(words, words))
			if perr != nil || again.RequestID != first.RequestID || again.State != want {
				t.Fatalf("retry = %+v, %v; want request %s as %s", again, perr, first.RequestID, want)
			}
			if len(f.screens) != 1 || len(f.saver.calls) != 1 || f.count(t, f.a) != 1 {
				t.Fatalf("screens %d, decisions %d, requests %d; want one of each", len(f.screens), len(f.saver.calls), f.count(t, f.a))
			}
			row, err := f.db.PresentRequest(ctx, f.a, first.RequestID)
			if err != nil || strings.Contains(row.Key, words) {
				t.Fatalf("request = %+v, %v; want its key cleared", row, err)
			}
			cleared, perr := f.svc.Present(ctx, f.call(f.a), f.params("cleared-"+first.RequestID, words))
			if perr != nil || cleared.State != protocol.PresentParked || cleared.RequestID == first.RequestID {
				t.Fatalf("a request keyed cleared-<id> = %+v, %v; want a new waiting request", cleared, perr)
			}
		})
	}
}
