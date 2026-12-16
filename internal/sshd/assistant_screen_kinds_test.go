package sshd

import (
	"bufio"
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/acphost"
	"github.com/3xDevOps/cloudfield/internal/assistant"
	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/protocol"
	"github.com/3xDevOps/cloudfield/internal/scheduler"
)

const (
	screenWords  = "markerwords never deploy on fridays"
	screenReason = "markerreason member-a said this twice"
)

var screenAt = time.Date(2026, 12, 20, 10, 41, 7, 0, time.UTC)

// screenItem is a screen of kind in the conversation at seq, holding
// screenWords and screenReason.
func screenItem(seq int64, kind string) acphost.Item {
	return acphost.Item{Seq: seq, Epoch: 7, Time: screenAt, Turn: 3, Kind: acphost.KindScreen, Screen: &protocol.Screen{
		RequestID: "prs-test-" + kind, Kind: kind, State: protocol.PresentShown, WorkspaceID: "ws-shop", Reason: screenReason,
		RuleID: "rule-test", Rule: &protocol.ScreenRule{Words: screenWords, Sentence: screenWords, Enforcement: protocol.MemberRuleJudged}}}
}

// screenConversation is an assistant service whose conversation holds a
// rule screen at seq 1, replayed on subscribe, and an order screen at seq
// 2, sent live after the replay.
type screenConversation struct {
	AssistantService
}

func (screenConversation) items() []acphost.Item {
	return []acphost.Item{screenItem(1, protocol.PresentRule), screenItem(2, protocol.PresentOrder)}
}

func (screenConversation) Status(context.Context, domain.MemberID) (protocol.AssistantStatus, error) {
	return protocol.AssistantStatus{State: protocol.AssistantStateRunning, Agents: []protocol.AssistantAgent{}, Confirmations: []protocol.AssistantConfirmation{}}, nil
}

func (screenConversation) Generation(context.Context, domain.MemberID) (int64, error) { return 0, nil }

func (c screenConversation) Subscribe(context.Context, domain.MemberID, int64, int64) (assistant.Stream, error) {
	live := make(chan acphost.Item, 1)
	live <- c.items()[1]
	return assistant.Stream{ACPStream: scheduler.ACPStream{Replay: c.items()[:1], Seq: 1, Epoch: 7, Items: live, Cancel: func() {}}}, nil
}

func (c screenConversation) History(domain.MemberID, int64, int) (acphost.HistoryPage, error) {
	return acphost.HistoryPage{Items: c.items(), OldestSeq: 1}, nil
}

func (c screenConversation) Item(_ domain.MemberID, seq int64) (acphost.Item, error) {
	return c.items()[seq-1], nil
}

// screenEnv is a server with the conversation above, -assistant-memory on
// and -assistant-screens as screens says.
func screenEnv(t *testing.T, screens bool) *testEnv {
	t.Helper()
	return newTestEnv(t, func(c *Config) {
		c.Services.Assistant = screenConversation{}
		c.AssistantMemory, c.AssistantScreens = true, screens
	})
}

// streamedItems opens the member's assistant stream declaring kinds and
// returns the replayed item and the live one, each as sent.
func streamedItems(t *testing.T, e *testEnv, kinds []string) (replay, live []byte) {
	t.Helper()
	stream, _, err := e.srv.Local(e.member.ID).Assistant(t.Context(), protocol.AssistantStreamRequest{Kinds: kinds})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = stream.Close() }()
	got := map[int64][]byte{}
	sc := bufio.NewScanner(stream)
	sc.Buffer(nil, 1<<20)
	for len(got) < 2 && sc.Scan() {
		var f protocol.AssistantFrame
		if err := json.Unmarshal(sc.Bytes(), &f); err != nil {
			t.Fatal(err)
		}
		if f.Item != nil {
			got[f.Seq] = f.Item
		}
	}
	if len(got) < 2 {
		t.Fatalf("stream ended with items %v: %v", got, sc.Err())
	}
	return got[1], got[2]
}

func historyItems(t *testing.T, e *testEnv, kinds []string) (rule, order []byte) {
	t.Helper()
	var res protocol.RunACPHistoryResult
	if perr := call(t, e, e.member.ID, protocol.MethodAssistantHistory, protocol.AssistantHistoryParams{Kinds: kinds}, &res); perr != nil {
		t.Fatal(perr)
	}
	if len(res.Frames) != 2 {
		t.Fatalf("history = %+v; want two frames", res)
	}
	return res.Frames[0].Item, res.Frames[1].Item
}

func readItem(t *testing.T, e *testEnv, seq int64, kinds []string) []byte {
	t.Helper()
	var res protocol.RunACPItemResult
	if perr := call(t, e, e.member.ID, protocol.MethodAssistantItem, protocol.AssistantItemParams{Seq: seq, Kinds: kinds}, &res); perr != nil {
		t.Fatal(perr)
	}
	return res.Item
}

// requireUpdateRow fails unless raw is the update notice that replaces
// want for a client that cannot draw it, with no word of the screen.
func requireUpdateRow(t *testing.T, where string, raw []byte, want acphost.Item, title string) {
	t.Helper()
	if strings.Contains(string(raw), "markerwords") || strings.Contains(string(raw), "markerreason") || strings.Contains(string(raw), want.Screen.RequestID) {
		t.Fatalf("%s sends the screen's content: %s", where, raw)
	}
	var it acphost.Item
	if err := json.Unmarshal(raw, &it); err != nil {
		t.Fatal(err)
	}
	wantRow := acphost.Item{Seq: want.Seq, Epoch: want.Epoch, Time: want.Time, Turn: want.Turn, Kind: acphost.KindNotice,
		Notice: &acphost.Notice{Severity: "info", Title: title, Description: "Update the app to see it."}}
	if it.Screen != nil || it.Notice == nil || !it.Time.Equal(want.Time) || it.Seq != wantRow.Seq || it.Epoch != wantRow.Epoch ||
		it.Turn != wantRow.Turn || it.Kind != wantRow.Kind || *it.Notice != *wantRow.Notice {
		t.Fatalf("%s sends %s; want %+v with notice %+v", where, raw, wantRow, *wantRow.Notice)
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
	e := screenEnv(t, true)
	items := screenConversation{}.items()
	_, live := streamedItems(t, e, nil)
	requireUpdateRow(t, "the live stream", live, items[1], decisionUpdate)
	_, live = streamedItems(t, e, []string{protocol.DrawScreen(protocol.PresentRule), "screen:not-a-kind"})
	requireUpdateRow(t, "the live stream to a client of rule only", live, items[1], decisionUpdate)
}

func TestUndeclaredScreenKindReplayGetsUpdateRow(t *testing.T) {
	t.Parallel()
	e := screenEnv(t, true)
	replay, _ := streamedItems(t, e, nil)
	requireUpdateRow(t, "the replay", replay, screenConversation{}.items()[0], otherUpdate)
}

func TestUndeclaredScreenKindHistoryGetsUpdateRow(t *testing.T) {
	t.Parallel()
	e := screenEnv(t, true)
	items := screenConversation{}.items()
	rule, order := historyItems(t, e, nil)
	requireUpdateRow(t, "assistant.history", rule, items[0], otherUpdate)
	requireUpdateRow(t, "assistant.history", order, items[1], decisionUpdate)
}

func TestUndeclaredScreenKindItemGetsUpdateRow(t *testing.T) {
	t.Parallel()
	e := screenEnv(t, true)
	items := screenConversation{}.items()
	requireUpdateRow(t, "assistant.item", readItem(t, e, 1, nil), items[0], otherUpdate)
	requireUpdateRow(t, "assistant.item", readItem(t, e, 2, []string{protocol.DrawScreen(protocol.PresentRule)}), items[1], decisionUpdate)
}

// A client that declares a kind gets its screens unchanged on every path,
// and with -assistant-screens off every client does.
func TestDeclaredScreenKindUnchanged(t *testing.T) {
	t.Parallel()
	items := screenConversation{}.items()
	both := []string{protocol.DrawScreen(protocol.PresentRule), protocol.DrawScreen(protocol.PresentOrder)}
	for name, c := range map[string]struct {
		screens bool
		kinds   []string
	}{"declared": {true, both}, "screens off": {false, nil}} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			e := screenEnv(t, c.screens)
			replay, live := streamedItems(t, e, c.kinds)
			requireScreen(t, "the replay", replay, items[0])
			requireScreen(t, "the live stream", live, items[1])
			rule, order := historyItems(t, e, c.kinds)
			requireScreen(t, "assistant.history", rule, items[0])
			requireScreen(t, "assistant.history", order, items[1])
			requireScreen(t, "assistant.item", readItem(t, e, 1, c.kinds), items[0])
			requireScreen(t, "assistant.item", readItem(t, e, 2, c.kinds), items[1])
		})
	}
}
