package sshd

import (
	"bufio"
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/acphost"
	"github.com/cloudfield-ai/cloudfield/internal/assistant"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/present"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/scheduler"
	"github.com/cloudfield-ai/cloudfield/internal/store"
)

const (
	screenWords  = "markerwords never deploy on fridays"
	screenReason = "markerreason member-a said this twice"
)

var screenAt = time.Date(2026, 12, 20, 10, 41, 7, 0, time.UTC)

// screenItem is the item at seq holding sc.
func screenItem(seq int64, sc protocol.Screen) acphost.Item {
	return acphost.Item{Seq: seq, Epoch: 7, Time: screenAt.Add(time.Duration(seq) * time.Second), Turn: 3, Kind: acphost.KindScreen, Screen: &sc}
}

// shownScreen is a first screen of kind, holding screenWords and
// screenReason.
func shownScreen(kind string) protocol.Screen {
	return protocol.Screen{RequestID: "prs-test-" + kind, Kind: kind, State: protocol.PresentShown, WorkspaceID: "ws-shop", Reason: screenReason,
		RuleID: "rule-test", Rule: &protocol.ScreenRule{Words: screenWords, Sentence: screenWords, Enforcement: protocol.MemberRuleJudged}}
}

// screenConversation is an assistant service whose conversation is items:
// the first replay of them are replayed on subscribe, the rest sent live.
type screenConversation struct {
	AssistantService
	items  []acphost.Item
	replay int
}

// ruleThenOrder is a rule screen replayed at seq 1 and an order screen
// sent live at seq 2.
func ruleThenOrder() screenConversation {
	return screenConversation{items: []acphost.Item{screenItem(1, shownScreen(protocol.PresentRule)), screenItem(2, shownScreen(protocol.PresentOrder))}, replay: 1}
}

func (screenConversation) Status(context.Context, domain.MemberID) (protocol.AssistantStatus, error) {
	return protocol.AssistantStatus{State: protocol.AssistantStateRunning, Agents: []protocol.AssistantAgent{}, Confirmations: []protocol.AssistantConfirmation{}}, nil
}

func (screenConversation) Generation(context.Context, domain.MemberID) (int64, error) { return 0, nil }

func (c screenConversation) Subscribe(context.Context, domain.MemberID, int64, int64) (assistant.Stream, error) {
	live := make(chan acphost.Item, len(c.items))
	for _, it := range c.items[c.replay:] {
		live <- it
	}
	return assistant.Stream{ACPStream: scheduler.ACPStream{Replay: c.items[:c.replay], Seq: int64(c.replay), Epoch: 7, Items: live, Cancel: func() {}}}, nil
}

func (c screenConversation) History(domain.MemberID, int64, int) (acphost.HistoryPage, error) {
	return acphost.HistoryPage{Items: c.items, OldestSeq: 1}, nil
}

func (c screenConversation) Item(_ domain.MemberID, seq int64) (acphost.Item, error) {
	return c.items[seq-1], nil
}

// screenEnv is a server with conversation c, -assistant-memory on and
// -assistant-screens as screens says.
func screenEnv(t *testing.T, c screenConversation, screens bool) *testEnv {
	t.Helper()
	return newTestEnv(t, func(cfg *Config) {
		cfg.Services.Assistant = c
		cfg.AssistantMemory, cfg.AssistantScreens = true, screens
	})
}

// streamedItems opens the member's assistant stream with header and
// returns the first n items it sends, in order. The stream stays open until
// the test ends.
func streamedItems(t *testing.T, e *testEnv, header protocol.AssistantStreamRequest, n int) [][]byte {
	t.Helper()
	stream, _, err := e.srv.Local(e.member.ID).Assistant(t.Context(), header)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = stream.Close() })
	var got [][]byte
	sc := bufio.NewScanner(stream)
	sc.Buffer(nil, 1<<20)
	for len(got) < n && sc.Scan() {
		var f protocol.AssistantFrame
		if err := json.Unmarshal(sc.Bytes(), &f); err != nil {
			t.Fatal(err)
		}
		if f.Item != nil {
			got = append(got, f.Item)
		}
	}
	if len(got) < n {
		t.Fatalf("stream ended after %d items: %v", len(got), sc.Err())
	}
	return got
}

func historyItems(t *testing.T, e *testEnv, params string) [][]byte {
	t.Helper()
	raw, perr := e.srv.Local(e.member.ID).Call(t.Context(), protocol.MethodAssistantHistory, json.RawMessage(params))
	if perr != nil {
		t.Fatal(perr)
	}
	var res protocol.RunACPHistoryResult
	if err := json.Unmarshal(raw, &res); err != nil {
		t.Fatal(err)
	}
	out := make([][]byte, len(res.Frames))
	for i, f := range res.Frames {
		out[i] = f.Item
	}
	return out
}

func readItem(t *testing.T, e *testEnv, params string) []byte {
	t.Helper()
	raw, perr := e.srv.Local(e.member.ID).Call(t.Context(), protocol.MethodAssistantItem, json.RawMessage(params))
	if perr != nil {
		t.Fatal(perr)
	}
	var res protocol.RunACPItemResult
	if err := json.Unmarshal(raw, &res); err != nil {
		t.Fatal(err)
	}
	return res.Item
}

func kindsJSON(kinds []string) string {
	b, _ := json.Marshal(kinds)
	return string(b)
}

func historyWith(kinds []string) string { return `{"kinds":` + kindsJSON(kinds) + `}` }

func itemWith(seq int64, kinds []string) string {
	b, _ := json.Marshal(protocol.AssistantItemParams{Seq: seq, Kinds: kinds})
	return string(b)
}

// requireNoScreen fails when raw carries any of want's content.
func requireNoScreen(t *testing.T, where string, raw []byte, want acphost.Item) {
	t.Helper()
	s := string(raw)
	if strings.Contains(s, "markerwords") || strings.Contains(s, "markerreason") || strings.Contains(s, want.Screen.RequestID) || strings.Contains(s, `"screen"`) {
		t.Fatalf("%s sends the screen's content: %s", where, raw)
	}
}

// requireUpdateRow fails unless raw is the update row that stands in for
// want with no word of the screen.
func requireUpdateRow(t *testing.T, where string, raw []byte, want acphost.Item, title string) {
	t.Helper()
	requireNoScreen(t, where, raw, want)
	var it acphost.Item
	if err := json.Unmarshal(raw, &it); err != nil {
		t.Fatal(err)
	}
	row := acphost.Notice{Severity: "info", Title: title, Description: "Update the app to see it."}
	if it.Seq != want.Seq || it.Epoch != want.Epoch || !it.Time.Equal(want.Time) || it.Turn != want.Turn || it.Kind != acphost.KindNotice ||
		it.Notice == nil || *it.Notice != row {
		t.Fatalf("%s sends %s; want seq %d's update row %+v", where, raw, want.Seq, row)
	}
}

// requireSkipped fails unless raw is an item of unknown kind at want's
// place, which clients skip, with no word of the screen.
func requireSkipped(t *testing.T, where string, raw []byte, want acphost.Item) {
	t.Helper()
	requireNoScreen(t, where, raw, want)
	var it acphost.Item
	if err := json.Unmarshal(raw, &it); err != nil {
		t.Fatal(err)
	}
	if it.Seq != want.Seq || it.Epoch != want.Epoch || !it.Time.Equal(want.Time) || it.Turn != want.Turn || it.Kind != acphost.KindUnknown || it.Notice != nil {
		t.Fatalf("%s sends %s; want seq %d skipped", where, raw, want.Seq)
	}
}

// requireScreen fails unless raw is want as stored.
func requireScreen(t *testing.T, where string, raw []byte, want acphost.Item) {
	t.Helper()
	b, err := json.Marshal(want)
	if err != nil {
		t.Fatal(err)
	}
	if string(raw) != string(b) {
		t.Fatalf("%s sends %s; want the screen unchanged: %s", where, raw, b)
	}
}

const (
	otherUpdate    = "This needs a newer app"
	decisionUpdate = "1 decision needs a newer app"
)

func TestUndeclaredScreenKindLiveGetsUpdateRow(t *testing.T) {
	t.Parallel()
	c := ruleThenOrder()
	e := screenEnv(t, c, true)
	requireUpdateRow(t, "the live stream", streamedItems(t, e, protocol.AssistantStreamRequest{}, 2)[1], c.items[1], decisionUpdate)
	rule := protocol.AssistantStreamRequest{Kinds: []string{protocol.DrawScreen(protocol.PresentRule), "screen:not-a-kind"}}
	requireUpdateRow(t, "the live stream to a client of rule only", streamedItems(t, e, rule, 2)[1], c.items[1], decisionUpdate)
}

func TestUndeclaredScreenKindReplayGetsUpdateRow(t *testing.T) {
	t.Parallel()
	c := ruleThenOrder()
	e := screenEnv(t, c, true)
	requireUpdateRow(t, "the replay", streamedItems(t, e, protocol.AssistantStreamRequest{}, 1)[0], c.items[0], otherUpdate)
}

func TestUndeclaredScreenKindHistoryGetsUpdateRow(t *testing.T) {
	t.Parallel()
	c := ruleThenOrder()
	e := screenEnv(t, c, true)
	got := historyItems(t, e, `{}`)
	requireUpdateRow(t, "assistant.history", got[0], c.items[0], otherUpdate)
	requireUpdateRow(t, "assistant.history", got[1], c.items[1], decisionUpdate)
}

func TestUndeclaredScreenKindItemGetsUpdateRow(t *testing.T) {
	t.Parallel()
	c := ruleThenOrder()
	e := screenEnv(t, c, true)
	requireUpdateRow(t, "assistant.item", readItem(t, e, itemWith(1, nil)), c.items[0], otherUpdate)
	requireUpdateRow(t, "assistant.item", readItem(t, e, itemWith(2, []string{protocol.DrawScreen(protocol.PresentRule)})), c.items[1], decisionUpdate)
}

// A client that declares a kind gets its screens unchanged on every path.
func TestDeclaredScreenKindUnchanged(t *testing.T) {
	t.Parallel()
	both := []string{protocol.DrawScreen(protocol.PresentRule), protocol.DrawScreen(protocol.PresentOrder)}
	c := ruleThenOrder()
	e := screenEnv(t, c, true)
	streamed := streamedItems(t, e, protocol.AssistantStreamRequest{Kinds: both}, 2)
	requireScreen(t, "the replay", streamed[0], c.items[0])
	requireScreen(t, "the live stream", streamed[1], c.items[1])
	for i, raw := range historyItems(t, e, historyWith(both)) {
		requireScreen(t, "assistant.history", raw, c.items[i])
		requireScreen(t, "assistant.item", readItem(t, e, itemWith(int64(i+1), both)), c.items[i])
	}
}

// With -assistant-screens off, a recommend, order or open screen stored
// while it was on reaches every client, on every path, as an item of
// unknown kind with none of its content, even one that declares the kind;
// rule and memory screens reach it as before. With it on, a client that
// declares them gets all five unchanged.
func TestScreensOffSendsNoScreenOfItsKinds(t *testing.T) {
	t.Parallel()
	content := func(kind string) protocol.Screen {
		sc := shownScreen(kind)
		sc.QuestionIDs, sc.Lines, sc.Option, sc.Version = []string{"q-markerwords"}, []string{screenWords}, "markerwords-option", 2
		sc.Label, sc.URL = screenWords, "https://example.com/markerwords"
		sc.Target = &protocol.PresentTarget{Kind: protocol.TargetPR, Run: "run-markerwords"}
		return sc
	}
	memory := shownScreen(protocol.ScreenMemoryKind)
	memory.Rule, memory.RuleID = nil, ""
	memory.Memory = &protocol.ScreenMemory{EntryID: "mem-1", Path: "notes.md", Version: 1}
	c := screenConversation{items: []acphost.Item{
		screenItem(1, shownScreen(protocol.PresentRule)), screenItem(2, memory),
		screenItem(3, content(protocol.PresentRecommend)), screenItem(4, content(protocol.PresentOrder)), screenItem(5, content(protocol.PresentOpen)),
	}, replay: 3}
	all := []string{}
	for _, k := range []string{protocol.PresentRule, protocol.ScreenMemoryKind, protocol.PresentRecommend, protocol.PresentOrder, protocol.PresentOpen} {
		all = append(all, protocol.DrawScreen(k))
	}
	for name, screens := range map[string]bool{"off": false, "on": true} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			e := screenEnv(t, c, screens)
			want := func(where string, raw []byte, i int) {
				t.Helper()
				if screens || i < 2 {
					requireScreen(t, where, raw, c.items[i])
					return
				}
				requireSkipped(t, where, raw, c.items[i])
				for _, word := range []string{"q-markerwords", "example.com", "run-markerwords", "option"} {
					if strings.Contains(string(raw), word) {
						t.Fatalf("%s sends %q: %s", where, word, raw)
					}
				}
			}
			for i, raw := range streamedItems(t, e, protocol.AssistantStreamRequest{Kinds: all}, len(c.items)) {
				want("the stream", raw, i)
			}
			for i, raw := range historyItems(t, e, historyWith(all)) {
				want("assistant.history", raw, i)
				want("assistant.item", readItem(t, e, itemWith(int64(i+1), all)), i)
			}
		})
	}
}

// waitingThenSettled is a rule request that waits for Save rule and is
// then dismissed (seqs 1 and 2), and another that waits and is then saved
// (seqs 3 and 4), with their replacements written as the server writes them.
func waitingThenSettled() []acphost.Item {
	waiting := func(id string) protocol.Screen {
		return protocol.Screen{RequestID: id, Kind: protocol.ScreenRuleKind, State: protocol.PresentParked, WorkspaceID: "ws-shop", Reason: screenReason,
			Rule: &protocol.ScreenRule{Level: "outside", ParkedBy: protocol.ParkedByLevel}}
	}
	req := func(id string) store.PresentRequest { return store.PresentRequest{ID: id, WorkspaceID: "ws-shop"} }
	saved := &protocol.ScreenRule{Words: screenWords, Sentence: screenWords, Enforcement: protocol.MemberRuleJudged}
	return []acphost.Item{
		screenItem(1, waiting("prs-dismissed")),
		screenItem(2, present.Replaced(req("prs-dismissed"), protocol.PresentDismissed, "", nil)),
		screenItem(3, waiting("prs-saved")),
		screenItem(4, present.Replaced(req("prs-saved"), protocol.PresentShown, "rule-saved", saved)),
	}
}

// TestOldClientUpdateRow: a client that sends the stream header, history
// and item reads with no kinds, as a dashboard from before the declaration
// does, gets exactly one update row for a rule request that waits and is
// then dismissed, and one for a rule request that waits and is then saved,
// on the live stream, the replay, history and item alike; a declaring
// client gets every item unchanged.
func TestOldClientUpdateRow(t *testing.T) {
	t.Parallel()
	items := waitingThenSettled()
	requireOneRowEach := func(t *testing.T, where string, got [][]byte) {
		t.Helper()
		if len(got) != len(items) {
			t.Fatalf("%s sends %d items; want %d", where, len(got), len(items))
		}
		requireUpdateRow(t, where, got[0], items[0], otherUpdate)
		requireSkipped(t, where, got[1], items[1])
		requireUpdateRow(t, where, got[2], items[2], otherUpdate)
		requireSkipped(t, where, got[3], items[3])
	}
	declared := []string{protocol.DrawScreen(protocol.PresentRule)}
	for name, replay := range map[string]int{"live": 0, "replay": len(items)} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			e := screenEnv(t, screenConversation{items: items, replay: replay}, true)
			requireOneRowEach(t, "the "+name+" stream", streamedItems(t, e, protocol.AssistantStreamRequest{}, len(items)))
			for i, raw := range streamedItems(t, e, protocol.AssistantStreamRequest{Kinds: declared}, len(items)) {
				requireScreen(t, "the "+name+" stream to a declaring client", raw, items[i])
			}
		})
	}
	t.Run("history and item", func(t *testing.T) {
		t.Parallel()
		e := screenEnv(t, screenConversation{items: items}, true)
		requireOneRowEach(t, "assistant.history", historyItems(t, e, `{"limit":1000}`))
		var one [][]byte
		for seq := range int64(len(items)) {
			one = append(one, readItem(t, e, itemWith(seq+1, nil)))
		}
		requireOneRowEach(t, "assistant.item", one)
		for i, raw := range historyItems(t, e, historyWith(declared)) {
			requireScreen(t, "assistant.history to a declaring client", raw, items[i])
			requireScreen(t, "assistant.item to a declaring client", readItem(t, e, itemWith(int64(i+1), declared)), items[i])
		}
	})
}

// runningAssistant is the real assistant service with a status read that
// needs no agent list.
type runningAssistant struct{ *assistant.Service }

func (runningAssistant) Status(ctx context.Context, member domain.MemberID) (protocol.AssistantStatus, error) {
	return screenConversation{}.Status(ctx, member)
}

// TestUpdateRowLeavesTheRequestWaiting: while a client that does not draw
// rule screens is shown the update row for a waiting rule request, the
// request stays waiting on the server, and a client of the same member that
// draws them shows its chip and answers it: Save rule saves one request and
// Dismiss dismisses another.
func TestUpdateRowLeavesTheRequestWaiting(t *testing.T) {
	t.Parallel()
	var svc *assistant.Service
	e, db, _ := ruleRequestEnv(t, func(c *Config) {
		svc = c.Services.Assistant.(*assistant.Service)
		c.Services.Assistant = runningAssistant{svc}
		c.AssistantScreens = true
	})
	member := e.member.ID
	declared := []string{protocol.DrawScreen(protocol.PresentRule)}
	toSave := addWaitingRuleRequest(t, e, db, member, "k-save")
	toDismiss := addWaitingRuleRequest(t, e, db, member, "k-dismiss")
	var chips []protocol.Screen
	for _, r := range []store.PresentRequest{toSave, toDismiss} {
		chips = append(chips, protocol.Screen{RequestID: r.ID, Kind: protocol.ScreenRuleKind, State: protocol.PresentParked, WorkspaceID: r.WorkspaceID,
			Rule: &protocol.ScreenRule{Level: r.ContextLevel, ParkedBy: protocol.ParkedByLevel}})
	}
	if err := svc.RecordScreens(t.Context(), member, chips); err != nil {
		t.Fatal(err)
	}
	stillWaiting := func(when string) {
		t.Helper()
		for _, r := range []store.PresentRequest{toSave, toDismiss} {
			if got, err := db.PresentRequest(t.Context(), member, r.ID); err != nil || got.State != protocol.PresentParked || got.Reason != waitingReason {
				t.Fatalf("request %s %s = %+v, %v; want it still waiting", r.ID, when, got, err)
			}
		}
	}
	rowOf := func(where string, raw []byte, id string) {
		t.Helper()
		var it acphost.Item
		if err := json.Unmarshal(raw, &it); err != nil {
			t.Fatal(err)
		}
		if it.Kind != acphost.KindNotice || it.Notice == nil || it.Notice.Title != otherUpdate || strings.Contains(string(raw), id) {
			t.Fatalf("%s sends %s; want the update row", where, raw)
		}
	}
	chipOf := func(where string, raw []byte, id, state string) {
		t.Helper()
		var it acphost.Item
		if err := json.Unmarshal(raw, &it); err != nil {
			t.Fatal(err)
		}
		if it.Screen == nil || it.Screen.RequestID != id || it.Screen.State != state {
			t.Fatalf("%s sends %s; want %s's chip %s", where, raw, id, state)
		}
	}

	undeclaredStream := streamedItems(t, e, protocol.AssistantStreamRequest{}, 2)
	declaredStream := streamedItems(t, e, protocol.AssistantStreamRequest{Kinds: declared}, 2)
	undeclaredHistory := historyItems(t, e, `{}`)
	for i, id := range []string{toSave.ID, toDismiss.ID} {
		rowOf("the replay", undeclaredStream[i], id)
		rowOf("assistant.history", undeclaredHistory[i], id)
		rowOf("assistant.item", readItem(t, e, itemWith(int64(i+1), nil)), id)
		chipOf("the replay to a declaring client", declaredStream[i], id, protocol.PresentParked)
	}
	stillWaiting("after the update rows")

	asDeclaring := memoryCaller(t, e, member, "dev-declaring")
	if perr := asDeclaring(protocol.MethodMemberRulesAdd, protocol.RulesAddParams{RequestID: toSave.ID, PayloadHash: toSave.PayloadHash}, nil); perr != nil {
		t.Fatalf("Save rule = %v", perr)
	}
	if perr := asDeclaring(protocol.MethodMemberRulesDismiss, protocol.RulesDismissParams{RequestID: toDismiss.ID}, nil); perr != nil {
		t.Fatalf("Dismiss = %v", perr)
	}
	if got, err := db.PresentRequest(t.Context(), member, toSave.ID); err != nil || got.State != protocol.PresentShown {
		t.Fatalf("saved request = %+v, %v; want it saved", got, err)
	}
	requireNoWords(t, db, member, toDismiss.ID, protocol.PresentDismissed)

	undeclaredHistory = historyItems(t, e, `{}`)
	declaredHistory := historyItems(t, e, historyWith(declared))
	if len(undeclaredHistory) != 4 || len(declaredHistory) != 4 {
		t.Fatalf("history holds %d and %d items; want the two chips and their replacements", len(undeclaredHistory), len(declaredHistory))
	}
	for i, raw := range undeclaredHistory[2:] {
		var it acphost.Item
		if err := json.Unmarshal(raw, &it); err != nil || it.Kind != acphost.KindUnknown {
			t.Fatalf("assistant.history sends %s for a replacement; want it skipped", raw)
		}
		chipOf("assistant.history to a declaring client", declaredHistory[i+2], []string{toSave.ID, toDismiss.ID}[i],
			[]string{protocol.PresentShown, protocol.PresentDismissed}[i])
	}
}

// screenBeforeReplaces is protocol.Screen as clients built before its
// Replaces field decode it.
type screenBeforeReplaces struct {
	RequestID   string                 `json:"request_id,omitempty"`
	Kind        string                 `json:"kind"`
	State       string                 `json:"state"`
	WorkspaceID string                 `json:"workspace_id"`
	Reason      string                 `json:"reason,omitempty"`
	Refusal     string                 `json:"refusal,omitempty"`
	RuleID      string                 `json:"rule_id,omitempty"`
	Rule        *protocol.ScreenRule   `json:"rule,omitempty"`
	Memory      *protocol.ScreenMemory `json:"memory,omitempty"`
}

// TestReplacementReadsAsBeforeForAnOlderClient: a client built before the
// replaces field decodes a replacement screen item to the same fields as
// the current shape does, and with -assistant-screens off every client
// receives the item as before plus that one field.
func TestReplacementReadsAsBeforeForAnOlderClient(t *testing.T) {
	t.Parallel()
	req := store.PresentRequest{ID: "prs-1", WorkspaceID: "ws-shop"}
	saved := &protocol.ScreenRule{Words: screenWords, Sentence: screenWords, Enforcement: protocol.MemberRuleJudged}
	var items []acphost.Item
	for i, state := range []string{protocol.PresentShown, protocol.PresentDismissed, protocol.PresentClosed, protocol.PresentWithdrawn} {
		items = append(items, screenItem(int64(i+1), present.Replaced(req, state, "rule-1", saved)))
	}
	for _, it := range items {
		raw, err := json.Marshal(it)
		if err != nil {
			t.Fatal(err)
		}
		var older struct {
			Screen screenBeforeReplaces `json:"screen"`
		}
		var current struct {
			Screen protocol.Screen `json:"screen"`
		}
		if err := json.Unmarshal(raw, &older); err != nil {
			t.Fatalf("an older client cannot decode %s: %v", raw, err)
		}
		if err := json.Unmarshal(raw, &current); err != nil {
			t.Fatal(err)
		}
		c := current.Screen
		c.Replaces = false
		olderJSON, _ := json.Marshal(older.Screen)
		currentJSON, _ := json.Marshal(c)
		if !current.Screen.Replaces || string(olderJSON) != string(currentJSON) {
			t.Fatalf("an older client reads %s from %s; the current shape reads %s", olderJSON, raw, currentJSON)
		}
	}

	e := screenEnv(t, screenConversation{items: items, replay: 2}, false)
	before := func(it acphost.Item) string {
		sc := *it.Screen
		sc.Replaces = false
		it.Screen = &sc
		b, err := json.Marshal(it)
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	sameBut := func(where string, raw []byte, it acphost.Item) {
		t.Helper()
		got := strings.Replace(string(raw), `,"replaces":true`, "", 1)
		if got == string(raw) || got != before(it) {
			t.Fatalf("%s sends %s; want %s plus replaces", where, raw, before(it))
		}
	}
	for i, raw := range streamedItems(t, e, protocol.AssistantStreamRequest{}, len(items)) {
		sameBut("the stream", raw, items[i])
	}
	for i, raw := range historyItems(t, e, `{}`) {
		sameBut("assistant.history", raw, items[i])
		sameBut("assistant.item", readItem(t, e, itemWith(int64(i+1), nil)), items[i])
	}
}
