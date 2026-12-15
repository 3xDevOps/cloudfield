package assistant

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/acphost"
	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/protocol"
	"github.com/3xDevOps/cloudfield/internal/store"
	"github.com/3xDevOps/cloudfield/internal/store/storetest"
)

// historyWorld is a member's Assistant over a real store, with history kept
// unless wake is off.
type historyWorld struct {
	t      *testing.T
	dir    string
	db     *failingStore
	member domain.MemberID
	svc    *Service
	wake   bool
	host   *fakeHost
	levels ContextLevels
	// seqs holds every seq the member's logs used.
	seqs []int64
}

// failingStore fails the record step of a reset while fail is set.
type failingStore struct {
	*store.DB
	mu   sync.Mutex
	fail bool
	// lose drops every seq floor write, as a host crash loses the
	// store's last commit.
	lose bool
	// beforeEnqueue runs once before the next prompt is added, and
	// beforeFloor before the next seq floor is stored.
	beforeEnqueue, beforeFloor func()
	// afterEnd runs once after the next conversation end commits.
	afterEnd func()
}

func (f *failingStore) EnqueueAssistantPrompt(ctx context.Context, e *store.AssistantQueueEntry, limit int) (store.AssistantQueueEntry, bool, error) {
	f.mu.Lock()
	hook := f.beforeEnqueue
	f.beforeEnqueue = nil
	f.mu.Unlock()
	if hook != nil {
		hook()
	}
	return f.DB.EnqueueAssistantPrompt(ctx, e, limit)
}

func (f *failingStore) RaiseAssistantSeqFloor(ctx context.Context, member domain.MemberID, seq int64) error {
	f.mu.Lock()
	lose, hook := f.lose, f.beforeFloor
	f.beforeFloor = nil
	f.mu.Unlock()
	if hook != nil {
		hook()
	}
	if lose {
		return nil
	}
	return f.DB.RaiseAssistantSeqFloor(ctx, member, seq)
}

var errInjected = errors.New("injected failure")

func (f *failingStore) failing() bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.fail
}

func (f *failingStore) EndAssistantConversation(ctx context.Context, member domain.MemberID, end store.AssistantConversationEnd) (int64, error) {
	if f.failing() {
		return 0, errInjected
	}
	next, err := f.DB.EndAssistantConversation(ctx, member, end)
	f.mu.Lock()
	hook := f.afterEnd
	f.afterEnd = nil
	f.mu.Unlock()
	if err == nil && hook != nil {
		hook()
	}
	return next, err
}

func (f *failingStore) ResetAssistantSession(ctx context.Context, member domain.MemberID) (int64, error) {
	if f.failing() {
		return 0, errInjected
	}
	return f.DB.ResetAssistantSession(ctx, member)
}

func newHistoryWorld(t *testing.T, wake bool) *historyWorld {
	t.Helper()
	w := &historyWorld{t: t, dir: t.TempDir(), wake: wake, host: &fakeHost{}}
	db, err := storetest.Open(filepath.Join(w.dir, "aether.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	ada := &domain.Member{DisplayName: "Ada", TailnetLogin: "ada@example.com", Color: "#3cb44b", Role: domain.RoleCollaborator}
	if err = db.CreateMember(t.Context(), ada); err != nil {
		t.Fatal(err)
	}
	w.db, w.member = &failingStore{DB: db}, ada.ID
	w.start()
	return w
}

func (w *historyWorld) start() {
	w.t.Helper()
	if w.svc != nil {
		_ = w.svc.Close()
	}
	w.svc = New(Config{Dir: filepath.Join(w.dir, "assistant"), Store: w.db, Host: w.host, Wake: w.wake, Levels: w.levels})
	if err := w.svc.Resume(w.t.Context()); err != nil {
		w.t.Fatal(err)
	}
	w.t.Cleanup(func() { _ = w.svc.Close() })
}

// add appends items to the current conversation as its session would.
func (w *historyWorld) add(items ...acphost.Item) {
	w.t.Helper()
	l, err := w.svc.openItemLog(w.t.Context(), w.member)
	if err != nil {
		w.t.Fatal(err)
	}
	defer func() { _ = l.Close() }()
	for _, it := range items {
		if err = l.Append(&it); err != nil {
			w.t.Fatal(err)
		}
		for _, used := range w.seqs {
			if it.Seq <= used {
				w.t.Fatalf("item seq %d reuses or goes below seq %d", it.Seq, used)
			}
		}
		w.seqs = append(w.seqs, it.Seq)
	}
}

func (w *historyWorld) say(texts ...string) {
	items := make([]acphost.Item, len(texts))
	for i, text := range texts {
		items[i] = acphost.Item{Kind: acphost.KindMessage, Message: &acphost.Message{Role: "user", MessageID: "m" + text, Text: text, Complete: true}}
	}
	w.add(items...)
}

func (w *historyWorld) reset(end conversationEnd) error {
	w.t.Helper()
	m := w.svc.member(w.member)
	m.op.Lock()
	defer m.op.Unlock()
	err := w.svc.resetLocked(w.t.Context(), m, end)
	if err == nil {
		w.noteLog()
	}
	return err
}

func (w *historyWorld) newConversation() {
	w.t.Helper()
	if err := w.reset(conversationEnd{reason: protocol.AssistantConversationNew}); err != nil {
		w.t.Fatal(err)
	}
}

// noteLog records the seqs the current log already holds.
func (w *historyWorld) noteLog() {
	l, err := acphost.OpenLogReadOnly(w.svc.logPath(w.member))
	if errors.Is(err, os.ErrNotExist) {
		return
	}
	if err != nil {
		w.t.Fatal(err)
	}
	defer func() { _ = l.Close() }()
	items, err := l.ReadAfter(0, 0)
	if err != nil {
		w.t.Fatal(err)
	}
	for _, it := range items {
		if !slices.Contains(w.seqs, it.Seq) {
			w.seqs = append(w.seqs, it.Seq)
		}
	}
}

func (w *historyWorld) page(before int64, limit int) HistoryPage {
	w.t.Helper()
	page, err := w.svc.History(w.t.Context(), w.member, before, limit)
	if err != nil {
		w.t.Fatal(err)
	}
	return page
}

func (w *historyWorld) segment(generation int64) []acphost.Item {
	w.t.Helper()
	l, err := acphost.OpenLogReadOnly(w.svc.segmentPath(w.member, generation))
	if err != nil {
		w.t.Fatal(err)
	}
	defer func() { _ = l.Close() }()
	items, err := l.ReadAfter(0, 0)
	if err != nil {
		w.t.Fatal(err)
	}
	return items
}

func (w *historyWorld) rows() []store.AssistantConversation {
	w.t.Helper()
	rows, _, err := w.db.AssistantConversations(w.t.Context(), w.member, 0, 0)
	if err != nil {
		w.t.Fatal(err)
	}
	return rows
}

func texts(items []acphost.Item) []string {
	var out []string
	for _, it := range items {
		if it.Message != nil {
			out = append(out, it.Message.Text)
		}
	}
	return out
}

func firstReset(t *testing.T, items []acphost.Item) *protocol.AssistantConversationMark {
	t.Helper()
	for _, it := range items {
		if it.Kind == acphost.KindReset {
			return it.Conversation
		}
	}
	t.Fatal("no reset item")
	return nil
}

func TestNewConversationKeepsHistoryBehindDivider(t *testing.T) {
	w := newHistoryWorld(t, true)
	w.say("one", "two", "three")
	w.newConversation()
	w.say("four")
	page := w.page(0, 100)
	if got := texts(page.Items); !slices.Equal(got, []string{"one", "two", "three", "four"}) {
		t.Fatalf("history = %v, want both conversations in order", got)
	}
	mark := firstReset(t, page.Items)
	if mark == nil || mark.Generation != 1 || mark.Reason != protocol.AssistantConversationNew || mark.V != 1 {
		t.Fatalf("divider = %+v, want generation 1 for a new conversation", mark)
	}
	if got := texts(w.segment(0)); !slices.Equal(got, []string{"one", "two", "three"}) {
		t.Fatalf("history/0.jsonl holds %v", got)
	}
	if len(page.Conversations) != 2 || page.Conversations[0].Generation != 0 || page.Conversations[0].State != protocol.AssistantConversationClosed ||
		page.Conversations[1].State != protocol.AssistantConversationOpen {
		t.Fatalf("page conversations = %+v", page.Conversations)
	}
	listed, more, err := w.svc.Conversations(t.Context(), w.member, 0, 10)
	if err != nil || more {
		t.Fatal(err, more)
	}
	if len(listed) != 2 || listed[0].Generation != 1 || listed[1].Preview != "one" || listed[1].Items != 3 || listed[1].End != protocol.AssistantConversationNew {
		t.Fatalf("conversations = %+v", listed)
	}
}

func TestAgentSwitchKeepsHistoryBehindDivider(t *testing.T) {
	w := newHistoryWorld(t, true)
	w.say("on claude")
	if err := w.reset(conversationEnd{reason: protocol.AssistantConversationAgentSwitch, agent: "codex"}); err != nil {
		t.Fatal(err)
	}
	w.say("on codex")
	page := w.page(0, 100)
	if got := texts(page.Items); !slices.Equal(got, []string{"on claude", "on codex"}) {
		t.Fatalf("history = %v", got)
	}
	if mark := firstReset(t, page.Items); mark.Reason != protocol.AssistantConversationAgentSwitch || mark.Agent != "codex" {
		t.Fatalf("divider = %+v, want the switch to codex", mark)
	}
	if rows := w.rows(); rows[1].EndReason != "agent_switch" || rows[0].Agent != "codex" {
		t.Fatalf("rows = %+v", rows)
	}
}

func TestAssistantItemSeqNeverReused(t *testing.T) {
	w := newHistoryWorld(t, true)
	historyMaxAge = time.Hour
	t.Cleanup(func() { historyMaxAge = 90 * 24 * time.Hour })
	w.say("a", "b")
	w.newConversation()
	w.say("c")
	if _, _, err := w.svc.DeleteHistory(t.Context(), w.member); err != nil {
		t.Fatal(err)
	}
	w.noteLog()
	w.say("d")
	w.newConversation()
	w.svc.now = func() time.Time { return time.Now().Add(2 * time.Hour) }
	if err := w.svc.retain(t.Context(), w.member); err != nil {
		t.Fatal(err)
	}
	if err := w.db.SetAssistantTemporary(t.Context(), w.member, true); err != nil {
		t.Fatal(err)
	}
	w.say("temporary")
	w.newConversation()
	w.start()
	w.say("after restart")
	if err := w.svc.record(t.Context(), w.svc.member(w.member), acphost.Notice{Title: "notice"}); err != nil {
		t.Fatal(err)
	}
	w.noteLog()
	if len(w.seqs) < 10 {
		t.Fatalf("seqs = %v", w.seqs)
	}
}

func TestHistoryPagesAcrossConversations(t *testing.T) {
	w := newHistoryWorld(t, true)
	var want []string
	for c := range 3 {
		for i := range 5 {
			text := string(rune('a'+c)) + string(rune('0'+i))
			w.say(text)
			want = append(want, text)
		}
		if c < 2 {
			w.newConversation()
		}
	}
	var got []string
	var seen []int64
	before := int64(0)
	for range 20 {
		page := w.page(before, 4)
		if len(page.Items) == 0 {
			break
		}
		if len(page.Levels) != len(page.Items) {
			t.Fatalf("%d levels for %d items", len(page.Levels), len(page.Items))
		}
		got = append(texts(page.Items), got...)
		for _, it := range page.Items {
			seen = append(seen, it.Seq)
		}
		before = page.Items[0].Seq
		if page.OldestSeq != 1 {
			t.Fatalf("oldest seq = %d, want 1", page.OldestSeq)
		}
	}
	if !slices.Equal(got, want) {
		t.Fatalf("paged history = %v, want %v", got, want)
	}
	slices.Sort(seen)
	if len(slices.Compact(seen)) != len(seen) {
		t.Fatalf("a seq showed twice: %v", seen)
	}
}

func TestHistoryRotationRecoversAfterCrash(t *testing.T) {
	w := newHistoryWorld(t, true)
	w.say("kept")
	w.db.fail = true
	if err := w.reset(conversationEnd{reason: protocol.AssistantConversationNew}); !errors.Is(err, errInjected) ||
		!strings.HasPrefix(err.Error(), "assistant: keep the conversation: record it: ") {
		t.Fatalf("reset = %v, want the record step's error", err)
	}
	w.db.fail = false
	if _, err := os.Stat(w.svc.segmentPath(w.member, 0)); err != nil {
		t.Fatalf("segment after the failed record step: %v", err)
	}
	w.start()
	rows := w.rows()
	if len(rows) != 2 || rows[1].State != "closed" || rows[1].LastSeq != w.seqs[0] || rows[0].State != "open" {
		t.Fatalf("rows after recovery = %+v", rows)
	}
	w.noteLog()
	w.say("next")
	if got := texts(w.page(0, 100).Items); !slices.Equal(got, []string{"kept", "next"}) {
		t.Fatalf("history after recovery = %v", got)
	}
}

func TestContextReplacedHookRunsBeforeStopAndNeverBlocks(t *testing.T) {
	w := newHistoryWorld(t, true)
	contextReplacedLimit = 50 * time.Millisecond
	t.Cleanup(func() { contextReplacedLimit = 60 * time.Second })
	type call struct {
		reason     ContextReplaceReason
		generation int64
		discarded  int
		logKept    bool
	}
	var mu sync.Mutex
	var calls []call
	w.svc.OnBeforeContextReplaced(func(ctx context.Context, member domain.MemberID, reason ContextReplaceReason) error {
		row, err := w.svc.stored(ctx, member)
		if err != nil {
			return err
		}
		_, statErr := os.Stat(w.svc.logPath(member))
		mu.Lock()
		calls = append(calls, call{reason, row.Generation, len(w.host.discarded), statErr == nil})
		mu.Unlock()
		return errors.New("the hook failed")
	})
	w.svc.OnBeforeContextReplaced(func(ctx context.Context, _ domain.MemberID, _ ContextReplaceReason) error {
		<-ctx.Done()
		time.Sleep(time.Second)
		return ctx.Err()
	})
	w.say("x")
	start := time.Now()
	w.newConversation()
	if err := w.reset(conversationEnd{reason: protocol.AssistantConversationAgentSwitch, agent: "codex"}); err != nil {
		t.Fatal(err)
	}
	if took := time.Since(start); took > 900*time.Millisecond {
		t.Fatalf("two resets took %v; a hook held them up", took)
	}
	want := []call{{ReplaceNewConversation, 0, 0, true}, {ReplaceAgentSwitch, 1, 1, true}}
	if !slices.Equal(calls, want) {
		t.Fatalf("hook calls = %+v, want %+v", calls, want)
	}
	if rows := w.rows(); len(rows) != 3 {
		t.Fatalf("rows = %+v, want both replacements completed", rows)
	}
}

func TestDeleteHistoryRemovesEveryConversation(t *testing.T) {
	w := newHistoryWorld(t, true)
	var removed [][]int64
	w.svc.OnHistoryRemoved(func(_ context.Context, _ domain.MemberID, generations []int64) error {
		removed = append(removed, generations)
		return nil
	})
	w.say("first")
	w.newConversation()
	w.say("second")
	w.newConversation()
	w.say("current")
	ctx := t.Context()
	card := &store.AssistantCard{ID: "decided", MemberID: w.member, Generation: 2, Method: "run.kill", Params: "{}", Card: "{}", Origin: "{}",
		State: protocol.AssistantCardPending, ExpiresAt: time.Now().Add(time.Hour)}
	if err := w.db.AddAssistantCard(ctx, card); err != nil {
		t.Fatal(err)
	}
	if _, err := w.db.MoveAssistantCard(ctx, w.member, "decided", []string{protocol.AssistantCardPending},
		store.AssistantCardMove{State: protocol.AssistantCardDeclined, Decided: true}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := w.db.EnqueueAssistantPrompt(ctx, &store.AssistantQueueEntry{ID: "q1", MemberID: w.member, Generation: 2, Key: "k", Text: "secret"}, 10); err != nil {
		t.Fatal(err)
	}
	n, size, err := w.svc.DeleteHistory(ctx, w.member)
	if err != nil {
		t.Fatal(err)
	}
	if n != 3 || size <= 0 {
		t.Fatalf("deleted %d conversations of %d bytes, want 3", n, size)
	}
	if entries, _ := os.ReadDir(w.svc.historyDir(w.member)); len(entries) != 0 {
		t.Fatalf("history files left: %v", entries)
	}
	page := w.page(0, 100)
	if got := texts(page.Items); len(got) != 0 {
		t.Fatalf("history after Delete history = %v", got)
	}
	if mark := firstReset(t, page.Items); mark.Reason != protocol.AssistantConversationDeleted {
		t.Fatalf("divider = %+v", mark)
	}
	if _, err = w.db.AssistantCard(ctx, w.member, "decided"); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("decided card after Delete history: %v", err)
	}
	if queue, _ := w.db.AssistantQueue(ctx, w.member); len(queue) != 0 {
		t.Fatalf("queue after Delete history: %+v", queue)
	}
	for _, row := range w.rows()[1:] {
		if row.State != "removed" || row.RemovedBy != "person" || row.LastSeq == 0 {
			t.Fatalf("row after Delete history = %+v", row)
		}
	}
	if len(removed) != 1 || !slices.Equal(removed[0], []int64{0, 1, 2}) {
		t.Fatalf("removed hook got %v", removed)
	}
	if _, _, err = w.svc.DeleteHistory(ctx, w.member); err != nil {
		t.Fatalf("Delete history again: %v", err)
	}
}

func TestHistoryRetentionRemovesOldestWholeAndCounts(t *testing.T) {
	w := newHistoryWorld(t, true)
	var removed []int64
	w.svc.OnHistoryRemoved(func(_ context.Context, _ domain.MemberID, generations []int64) error {
		removed = append(removed, generations...)
		return nil
	})
	t0 := time.Now()
	at := func(d time.Duration) { w.svc.now = func() time.Time { return t0.Add(d) } }
	day := 24 * time.Hour
	at(0)
	w.say("old")
	w.newConversation()
	at(50 * day)
	w.say("middle")
	w.newConversation()
	at(80 * day)
	w.say(strings.Repeat("newest ", 100))
	w.newConversation()
	at(100 * day)
	sizes := w.rows()
	historyMaxBytes = sizes[1].Bytes
	t.Cleanup(func() { historyMaxBytes = 100 << 20 })
	if err := w.svc.retain(t.Context(), w.member); err != nil {
		t.Fatal(err)
	}
	rows := w.rows()
	if rows[3].RemovedBy != "retention" || rows[2].RemovedBy != "retention" || rows[1].State != "closed" || rows[0].State != "open" {
		t.Fatalf("rows after retention = %+v, want the oldest by age and the next by size removed", rows)
	}
	for _, g := range []int64{0, 1} {
		if _, err := os.Stat(w.svc.segmentPath(w.member, g)); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("segment %d after retention: %v", g, err)
		}
	}
	page := w.page(0, 100)
	if got := texts(page.Items); len(got) != 1 || !page.TruncatedBefore {
		t.Fatalf("history = %v truncated %v, want the newest only and a gap before it", got, page.TruncatedBefore)
	}
	if n := len(page.Conversations); n != 4 || page.Conversations[0].RemovedBy != "retention" || page.Conversations[1].RemovedBy != "retention" {
		t.Fatalf("page conversations = %+v, want the two removed ones before the kept", page.Conversations)
	}
	if !slices.Equal(removed, []int64{0, 1}) {
		t.Fatalf("removed hook got %v", removed)
	}
}

func TestTemporaryConversationDeletedAtItsEnd(t *testing.T) {
	w := newHistoryWorld(t, true)
	w.say("kept")
	w.newConversation()
	if err := w.db.SetAssistantTemporary(t.Context(), w.member, true); err != nil {
		t.Fatal(err)
	}
	w.say("temporary secret")
	w.newConversation()
	if _, err := os.Stat(w.svc.segmentPath(w.member, 1)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("temporary segment: %v", err)
	}
	page := w.page(0, 100)
	if got := texts(page.Items); !slices.Equal(got, []string{"kept"}) {
		t.Fatalf("history = %v, want the temporary conversation gone", got)
	}
	var marks []*protocol.AssistantConversationMark
	for _, it := range page.Items {
		if it.Kind == acphost.KindReset {
			marks = append(marks, it.Conversation)
		}
	}
	if len(marks) != 1 || marks[0].Removed != protocol.AssistantRemovedByTemporary {
		t.Fatalf("dividers = %+v, want one saying the temporary conversation was deleted", marks)
	}
	if row := w.rows()[1]; row.State != "removed" || row.RemovedBy != "temporary" || !row.Temporary {
		t.Fatalf("temporary row = %+v", row)
	}
}

func TestClosedConversationKeepsCallsAndTargets(t *testing.T) {
	w := newHistoryWorld(t, true)
	line := 7
	w.add(acphost.Item{Kind: acphost.KindToolCall, ToolCall: &acphost.ToolCall{ID: "t1", Title: "Stop run-1", ToolName: "mcp__aether__run_kill",
		Status: "completed", Locations: []acphost.Location{{Path: "/work/a.go", Line: &line}}, Output: "stopped"}})
	w.newConversation()
	items := w.segment(0)
	tc := items[0].ToolCall
	if tc == nil || tc.ID != "t1" || tc.Title != "Stop run-1" || tc.ToolName != "mcp__aether__run_kill" || tc.Status != "completed" ||
		len(tc.Locations) != 1 || tc.Locations[0].Path != "/work/a.go" {
		t.Fatalf("closed call = %+v", tc)
	}
}

func TestClosedConversationKeepsNoToolResultBody(t *testing.T) {
	w := newHistoryWorld(t, true)
	w.add(acphost.Item{Kind: acphost.KindToolCall, Raw: json.RawMessage(`{"secret":1}`), ToolCall: &acphost.ToolCall{ID: "t1", Title: "Read run-1",
		Status: "completed", Output: "secret output", Content: []acphost.Content{{Type: "text", Text: "secret content"}},
		RawInput: json.RawMessage(`{"secret":2}`), RawOutput: json.RawMessage(`{"secret":3}`)}},
		acphost.Item{Kind: acphost.KindToolCall, ToolCall: &acphost.ToolCall{ID: "t2", Title: "Run a workflow", Status: "completed",
			Task: &acphost.ToolTask{ID: "task-1", Type: "local_workflow", Status: "completed", Workflow: &acphost.Workflow{Name: "review",
				Logs: []string{"secret log"}, Agents: []acphost.WorkflowAgent{{Index: 1, Label: "reader", State: "done",
					Prompt: "secret prompt", Result: "secret result", Error: "secret error"}}}}}})
	w.newConversation()
	raw, err := os.ReadFile(w.svc.segmentPath(w.member, 0))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), "secret") {
		t.Fatalf("closed conversation keeps a result body: %s", raw)
	}
}

func TestHistoryOffStartsAfterLastSeq(t *testing.T) {
	w := newHistoryWorld(t, false)
	w.say("a", "b", "c")
	w.newConversation()
	if _, err := os.Stat(w.svc.historyDir(w.member)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("history directory with history off: %v", err)
	}
	if got := texts(w.page(0, 100).Items); len(got) != 0 {
		t.Fatalf("history with history off = %v, want the old conversation gone", got)
	}
	w.say("d")
	if _, _, err := w.svc.Conversations(t.Context(), w.member, 0, 10); err == nil || err.Error() != "assistant: conversation history is off on this server" {
		t.Fatalf("conversations with history off = %v", err)
	}
}

func TestSeqFloorStoredBeforeLogRemoved(t *testing.T) {
	for _, mode := range []string{"kept", "temporary", "history off"} {
		t.Run(mode, func(t *testing.T) {
			w := newHistoryWorld(t, mode != "history off")
			w.say("one")
			w.newConversation()
			if mode == "temporary" {
				if err := w.db.SetAssistantTemporary(t.Context(), w.member, true); err != nil {
					t.Fatal(err)
				}
			}
			w.say("two", "three")
			w.db.fail = true
			if err := w.reset(conversationEnd{reason: protocol.AssistantConversationNew}); !errors.Is(err, errInjected) {
				t.Fatalf("reset = %v, want the injected record failure", err)
			}
			w.db.fail = false
			if _, err := os.Stat(w.svc.logPath(w.member)); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("live log after the file step: %v", err)
			}
			w.start()
			w.say("after")
			if err := w.svc.record(t.Context(), w.svc.member(w.member), acphost.Notice{Title: "n"}); err != nil {
				t.Fatal(err)
			}
			w.noteLog()
		})
	}
}

func TestEmptyItemLogStartsAboveTheFloor(t *testing.T) {
	for _, mode := range []string{"kept", "history off"} {
		t.Run(mode, func(t *testing.T) {
			w := newHistoryWorld(t, mode == "kept")
			w.say("one", "two")
			w.newConversation()
			// A stop between creating the log and writing its first record
			// leaves it empty: none of its seqs were ever used.
			kept := w.seqs[:0]
			for _, seq := range w.seqs {
				if seq <= 2 {
					kept = append(kept, seq)
				}
			}
			w.seqs = kept
			if err := os.WriteFile(w.svc.logPath(w.member), nil, 0o600); err != nil {
				t.Fatal(err)
			}
			w.start()
			w.say("after")
		})
	}
}

func TestHistoryOffResetClosesTheOpenConversation(t *testing.T) {
	w := newHistoryWorld(t, true)
	w.say("a")
	w.newConversation()
	w.wake = false
	w.start()
	w.say("b")
	w.newConversation()
	w.wake = true
	w.start()
	w.say("c")
	w.newConversation()
	row, err := w.svc.stored(t.Context(), w.member)
	if err != nil {
		t.Fatal(err)
	}
	var open []int64
	for _, r := range w.rows() {
		if r.State == "open" {
			open = append(open, r.Generation)
		}
	}
	if !slices.Equal(open, []int64{row.Generation}) {
		t.Fatalf("open conversations = %v, want only the current generation %d", open, row.Generation)
	}
	listed, _, err := w.svc.Conversations(t.Context(), w.member, 0, 10)
	if err != nil {
		t.Fatal(err)
	}
	seen := map[int64]bool{}
	for _, c := range listed {
		if seen[c.Generation] {
			t.Fatalf("conversation %d listed twice: %+v", c.Generation, listed)
		}
		seen[c.Generation] = true
	}
	if _, _, err = w.svc.DeleteHistory(t.Context(), w.member); err != nil {
		t.Fatal(err)
	}
	for _, r := range w.rows() {
		if r.State != "removed" && r.Generation != row.Generation {
			t.Fatalf("row left after Delete history: %+v", r)
		}
	}
}

func TestStagedItemLogLeavesNoSecondName(t *testing.T) {
	w := newHistoryWorld(t, true)
	w.say("one")
	w.newConversation()
	// A stop after the new log was linked in, before its staging name went.
	if err := os.Link(w.svc.logPath(w.member), w.svc.logPath(w.member)+".1.tmp"); err != nil {
		t.Fatal(err)
	}
	w.start()
	w.say("marker-7f3a")
	w.newConversation()
	if _, _, err := w.svc.DeleteHistory(t.Context(), w.member); err != nil {
		t.Fatal(err)
	}
	err := filepath.WalkDir(filepath.Dir(w.svc.logPath(w.member)), func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		b, err := os.ReadFile(path)
		if err == nil && strings.Contains(string(b), "marker-7f3a") {
			t.Errorf("%s keeps the deleted conversation", path)
		}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
}

func TestSeqFloorSurvivesALostStoreCommit(t *testing.T) {
	for _, mode := range []string{"temporary", "history off"} {
		t.Run(mode, func(t *testing.T) {
			w := newHistoryWorld(t, mode == "temporary")
			if mode == "temporary" {
				if err := w.db.SetAssistantTemporary(t.Context(), w.member, true); err != nil {
					t.Fatal(err)
				}
			}
			w.say("one", "two")
			w.db.lose = true
			w.newConversation()
			// A host crash after the old log was removed, before the next
			// one reached the disk: none of the next log's seqs were used.
			kept := w.seqs[:0]
			for _, seq := range w.seqs {
				if seq <= 2 {
					kept = append(kept, seq)
				}
			}
			w.seqs = kept
			if err := os.Remove(w.svc.logPath(w.member)); err != nil {
				t.Fatal(err)
			}
			w.start()
			w.say("after")
		})
	}
}

func TestPromptAddedAcrossAResetJoinsTheNextConversation(t *testing.T) {
	w := newHistoryWorld(t, true)
	ctx := t.Context()
	w.db.beforeEnqueue = func() {
		if _, err := w.db.DB.ResetAssistantSession(ctx, w.member); err != nil {
			t.Error(err)
		}
	}
	if _, err := w.svc.enqueue(ctx, w.svc.member(w.member), "marker-5c1d", "k1", nil, Door(protocol.AssistantDoorDashboard)); err != nil {
		t.Fatal(err)
	}
	row, err := w.svc.stored(ctx, w.member)
	if err != nil {
		t.Fatal(err)
	}
	rows, err := w.db.AssistantQueue(ctx, w.member)
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 1 || rows[0].Generation != row.Generation || rows[0].Text != "marker-5c1d" {
		t.Fatalf("queue = %+v, want the prompt once, in generation %d", rows, row.Generation)
	}
}

func TestTemporarySwitchDuringAResetDeletesTheConversation(t *testing.T) {
	w := newHistoryWorld(t, true)
	ctx := t.Context()
	w.say("marker-9e2b")
	w.db.beforeFloor = func() {
		if err := w.db.SetAssistantTemporary(ctx, w.member, true); err != nil {
			t.Error(err)
		}
	}
	w.newConversation()
	if _, err := os.Stat(w.svc.segmentPath(w.member, 0)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("history of the conversation switched to Temporary while it ended: %v, want none", err)
	}
	rows := w.rows()
	if len(rows) != 2 || rows[1].Generation != 0 || rows[1].RemovedBy != protocol.AssistantRemovedByTemporary {
		t.Fatalf("rows = %+v, want generation 0 removed as temporary", rows)
	}
	if got := texts(w.page(0, 100).Items); slices.Contains(got, "marker-9e2b") {
		t.Fatalf("history = %v, want the temporary conversation gone", got)
	}
}

func TestEndedConversationTakesNoWritesWhenItsNextLogFails(t *testing.T) {
	w := newHistoryWorld(t, true)
	m := w.svc.member(w.member)
	w.say("one")
	old := m.conversation()
	logPath := w.svc.logPath(w.member)
	w.db.afterEnd = func() {
		if err := os.Mkdir(logPath, 0o700); err != nil {
			t.Error(err)
		}
	}
	if err := w.reset(conversationEnd{reason: protocol.AssistantConversationNew}); err == nil {
		t.Fatal("reset with the next log's path taken succeeded")
	}
	if err := os.Remove(logPath); err != nil {
		t.Fatal(err)
	}
	err := w.svc.noteAction(t.Context(), old, m, protocol.AssistantAction{ConfirmationID: "card-1", Outcome: protocol.AssistantActionSucceeded,
		Summary: "marker-41aa"}, "marker-41aa")
	if !errors.Is(err, errConversationEnded) {
		t.Fatalf("action of the ended conversation = %v, want errConversationEnded", err)
	}
	w.say("after")
	b, err := json.Marshal(w.page(0, 100).Items)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(b), "marker-41aa") {
		t.Fatalf("the next conversation holds the ended one's action: %s", b)
	}
}

func TestTemporaryConversationCardsDeletedAtItsEnd(t *testing.T) {
	w := newHistoryWorld(t, true)
	ctx := t.Context()
	add := func(id string, generation int64, to ...string) {
		t.Helper()
		c := &store.AssistantCard{ID: id, MemberID: w.member, Generation: generation, Method: "run.kill", Params: "{}", Card: "{}", Origin: "{}",
			State: protocol.AssistantCardPending, ExpiresAt: time.Now().Add(time.Hour)}
		if err := w.db.AddAssistantCard(ctx, c); err != nil {
			t.Fatal(err)
		}
		from := protocol.AssistantCardPending
		for _, state := range to {
			if ok, err := w.db.MoveAssistantCard(ctx, w.member, id, []string{from}, store.AssistantCardMove{State: state, Decided: true}); err != nil || !ok {
				t.Fatal(err, ok)
			}
			from = state
		}
	}
	add("kept-declined", 0, protocol.AssistantCardDeclined)
	w.newConversation()
	if err := w.db.SetAssistantTemporary(ctx, w.member, true); err != nil {
		t.Fatal(err)
	}
	add("declined", 1, protocol.AssistantCardDeclined)
	add("pending", 1)
	add("running", 1, protocol.AssistantCardApproved, protocol.AssistantCardRunning)
	w.newConversation()
	exists := func(id string) bool {
		_, err := w.db.AssistantCard(ctx, w.member, id)
		if err != nil && !errors.Is(err, store.ErrNotFound) {
			t.Fatal(err)
		}
		return err == nil
	}
	if exists("declined") || exists("pending") || !exists("running") || !exists("kept-declined") {
		t.Fatal("want only the running card of the temporary conversation and the kept conversation's card left")
	}
	if err := w.svc.finishCard(w.svc.member(w.member), protocol.AssistantAction{ConfirmationID: "running", Outcome: protocol.AssistantActionSucceeded}); err != nil {
		t.Fatal(err)
	}
	if exists("running") {
		t.Fatal("the running card is kept after its call finished")
	}

	add("running-deleted", 2, protocol.AssistantCardApproved, protocol.AssistantCardRunning)
	if _, _, err := w.svc.DeleteHistory(ctx, w.member); err != nil {
		t.Fatal(err)
	}
	if !exists("running-deleted") {
		t.Fatal("Delete history removed a card whose call still runs")
	}
	if err := w.svc.finishCard(w.svc.member(w.member), protocol.AssistantAction{ConfirmationID: "running-deleted", Outcome: protocol.AssistantActionSucceeded}); err != nil {
		t.Fatal(err)
	}
	if exists("running-deleted") {
		t.Fatal("the running card of a deleted conversation is kept after its call finished")
	}
}

// fakeLevels is a context record: start levels and drops per generation.
type fakeLevels map[int64]ContextRecord

func (f fakeLevels) ConversationContext(_ context.Context, _ domain.MemberID, generation int64) (ContextRecord, bool, error) {
	r, ok := f[generation]
	return r, ok, nil
}

func TestFrameLevelFollowsContextDrops(t *testing.T) {
	drop := time.Unix(1_900_000_000, 0).UTC()
	w := newHistoryWorld(t, true)
	w.levels = fakeLevels{1: {Start: "server", Drops: []ContextDrop{{Level: "team", At: drop}}}}
	w.start()
	w.say("no record")
	w.newConversation()
	w.add(
		acphost.Item{Kind: acphost.KindMessage, Time: drop.Add(-2 * time.Second), Message: &acphost.Message{Role: "user", MessageID: "a", Text: "before"}},
		acphost.Item{Kind: acphost.KindMessage, Time: drop.Add(500 * time.Millisecond), Message: &acphost.Message{Role: "user", MessageID: "b", Text: "same second"}},
		acphost.Item{Kind: acphost.KindNotice, Time: drop.Add(time.Minute), Notice: &acphost.Notice{Title: "server notice"}},
		acphost.Item{Kind: acphost.KindMessage, Time: drop.Add(time.Minute), Message: &acphost.Message{Role: "user", MessageID: "c", Text: "after"}},
	)
	page := w.page(0, 100)
	got := map[string]string{}
	for i, it := range page.Items {
		switch {
		case it.Message != nil:
			got[it.Message.Text] = page.Levels[i]
		case it.Notice != nil:
			got[it.Notice.Title] = page.Levels[i]
		}
	}
	want := map[string]string{"no record": "outside", "before": "server", "same second": "team", "server notice": "server", "after": "team"}
	for k, v := range want {
		if got[k] != v {
			t.Fatalf("levels = %v, want %v", got, want)
		}
	}
}

var errNoHistory = errors.New("memStore: no conversation history")

func (m *memStore) RaiseAssistantSeqFloor(_ context.Context, id domain.MemberID, seq int64) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	row := m.rows[id]
	if row == nil {
		row = &store.AssistantSession{MemberID: id}
		m.rows[id] = row
	}
	row.LastSeq = max(row.LastSeq, seq)
	return nil
}

func (*memStore) EndAssistantConversation(context.Context, domain.MemberID, store.AssistantConversationEnd) (int64, error) {
	return 0, errNoHistory
}

func (*memStore) AssistantConversations(context.Context, domain.MemberID, int64, int) ([]store.AssistantConversation, bool, error) {
	return nil, false, errNoHistory
}

func (*memStore) RemoveAssistantConversations(context.Context, domain.MemberID, []int64, string) error {
	return errNoHistory
}

func (*memStore) DeleteAssistantHistory(context.Context, domain.MemberID) error { return errNoHistory }
