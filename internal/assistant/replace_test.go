package assistant

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/acphost"
	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/protocol"
	"github.com/3xDevOps/cloudfield/internal/store"
)

// floorStore refuses every seq floor write when fail is set, and runs
// afterFloor once after the next one. Like the real store, it refuses a
// write whose context ended.
type floorStore struct {
	*memStore
	fail       bool
	afterFloor func()
}

func (f *floorStore) RaiseAssistantSeqFloor(ctx context.Context, id domain.MemberID, seq int64) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if f.fail {
		return errors.New("store unavailable")
	}
	if err := f.memStore.RaiseAssistantSeqFloor(ctx, id, seq); err != nil {
		return err
	}
	if hook := f.afterFloor; hook != nil {
		f.afterFloor = nil
		hook()
	}
	return nil
}

type replaceWorld struct {
	t    *testing.T
	svc  *Service
	db   *floorStore
	host *fakeHost
	m    *member
}

func newReplaceWorld(t *testing.T) *replaceWorld {
	w := &replaceWorld{t: t, db: &floorStore{memStore: newMemStore()}, host: &fakeHost{}}
	w.svc = New(Config{Dir: filepath.Join(t.TempDir(), "assistant"), Store: w.db, Host: w.host})
	t.Cleanup(func() { _ = w.svc.Close() })
	w.m = w.svc.member("m1")
	return w
}

func (w *replaceWorld) add(n int) {
	w.t.Helper()
	l, err := acphost.OpenLog(w.svc.logPath(w.m.id))
	if err != nil {
		w.t.Fatal(err)
	}
	defer func() { _ = l.Close() }()
	for range n {
		if err = l.Append(&acphost.Item{Kind: acphost.KindNotice, Notice: &acphost.Notice{Title: "n"}}); err != nil {
			w.t.Fatal(err)
		}
	}
}

func (w *replaceWorld) reset(ctx context.Context, reason ContextReplaceReason) error {
	w.m.op.Lock()
	defer w.m.op.Unlock()
	return w.svc.resetLocked(ctx, w.m, reason)
}

func (w *replaceWorld) generation() int64 {
	w.t.Helper()
	generation, err := w.svc.Generation(w.t.Context(), w.m.id)
	if err != nil {
		w.t.Fatal(err)
	}
	return generation
}

// items reads the member's item log, oldest first.
func items(t *testing.T, path string) []acphost.Item {
	t.Helper()
	l, err := acphost.OpenLogReadOnly(path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = l.Close() }()
	page, err := l.History(0x7fffffffffffffff, 1000)
	if err != nil {
		t.Fatal(err)
	}
	return page.Items
}

func lastSeq(t *testing.T, path string) int64 {
	t.Helper()
	l, err := acphost.OpenLogReadOnly(path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = l.Close() }()
	return l.LastSeq()
}

func TestItemSeqsContinueAcrossConversations(t *testing.T) {
	w := newReplaceWorld(t)
	path := w.svc.logPath(w.m.id)
	for _, step := range []func() error{
		func() error { return w.reset(t.Context(), ReplaceNewConversation) },
		func() error { w.add(2); return w.reset(t.Context(), ReplaceAgentSwitch) },
		func() error { return w.reset(t.Context(), ReplaceNewConversation) },
	} {
		if err := step(); err != nil {
			t.Fatal(err)
		}
	}
	w.add(1)
	if got := lastSeq(t, path); got != 3 {
		t.Fatalf("last seq = %d, want 3: the third conversation's item follows the first's two", got)
	}
	if err := w.reset(t.Context(), ReplaceNewConversation); err != nil {
		t.Fatal(err)
	}
	if row, err := w.db.GetAssistantSession(t.Context(), "m1"); err != nil || row.LastSeq != 3 {
		t.Fatalf("stored floor = %+v, %v, want 3", row, err)
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := w.svc.record(t.Context(), w.m, acphost.Notice{Title: "after"}); err != nil {
		t.Fatal(err)
	}
	if got := items(t, path); len(got) != 1 || got[0].Seq != 4 {
		t.Fatalf("items written to a missing log = %+v, want one at seq 4 above the stored floor", got)
	}
}

func TestMissingLogStartsAboveTheFloorWhenAnAdapterStarts(t *testing.T) {
	w := newQueueWorld(t)
	path := w.svc.logPath(w.member)
	last := lastSeq(t, path)
	if last == 0 {
		t.Fatal("the first conversation wrote no item")
	}
	if _, err := w.svc.Reset(t.Context(), w.member); err != nil {
		t.Fatal(err)
	}
	w.crash()
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	w.start()
	got := items(t, path)
	if len(got) == 0 || got[0].Seq <= last {
		t.Fatalf("items after a start without a log = %+v, want them above seq %d", got, last)
	}
}

func TestFailedSeqFloorLeavesTheConversationWhole(t *testing.T) {
	w := newReplaceWorld(t)
	w.add(2)
	before, err := os.ReadFile(w.svc.logPath(w.m.id))
	if err != nil {
		t.Fatal(err)
	}
	old := w.m.conversation()
	w.db.fail = true
	if err = w.reset(t.Context(), ReplaceNewConversation); err == nil {
		t.Fatal("new conversation with the seq floor refused succeeded")
	}
	after, err := os.ReadFile(w.svc.logPath(w.m.id))
	if err != nil || !bytes.Equal(after, before) {
		t.Fatalf("item log after the refusal changed or is gone: %v", err)
	}
	if g := w.generation(); g != 0 {
		t.Fatalf("generation after the refusal = %d, want 0", g)
	}
	if len(w.host.discarded) != 0 {
		t.Fatalf("agent state discarded for %v after the refusal, want kept", w.host.discarded)
	}
	if w.m.conversation() != old || old.Err() != nil {
		t.Fatal("the refused replacement ended the conversation")
	}
	staged, err := filepath.Glob(w.svc.logPath(w.m.id) + acphost.LogTempPattern)
	if err != nil || len(staged) != 0 {
		t.Fatalf("staged logs after the refusal = %v, %v, want none", staged, err)
	}
}

func TestFailedLogReplaceKeepsTheGeneration(t *testing.T) {
	w := newReplaceWorld(t)
	w.add(2)
	path := w.svc.logPath(w.m.id)
	old := w.m.conversation()
	// A non-empty directory at the log's path refuses the rename.
	w.db.afterFloor = func() {
		if err := errors.Join(os.Rename(path, path+".kept"), os.Mkdir(path, 0o700), os.WriteFile(filepath.Join(path, "x"), nil, 0o600)); err != nil {
			t.Error(err)
		}
	}
	if err := w.reset(t.Context(), ReplaceNewConversation); err == nil {
		t.Fatal("new conversation whose log could not be replaced succeeded")
	}
	if g := w.generation(); g != 0 {
		t.Fatalf("generation after the failed replace = %d, want 0", g)
	}
	if w.m.conversation() != old || old.Err() != nil {
		t.Fatal("the failed replacement ended the conversation")
	}
	if err := errors.Join(os.RemoveAll(path), os.Rename(path+".kept", path)); err != nil {
		t.Fatal(err)
	}
	if err := w.reset(t.Context(), ReplaceNewConversation); err != nil {
		t.Fatal(err)
	}
	if g := w.generation(); g != 1 {
		t.Fatalf("generation after the repeat = %d, want 1", g)
	}
	if got := items(t, path); len(got) != 0 {
		t.Fatalf("items of the new generation = %+v, want none of the one before", got)
	}
}

func TestEndedConversationTakesNoWrites(t *testing.T) {
	w := newReplaceWorld(t)
	w.add(1)
	old := w.m.conversation()
	if err := w.reset(t.Context(), ReplaceNewConversation); err != nil {
		t.Fatal(err)
	}
	err := w.svc.noteAction(t.Context(), old, w.m, protocol.AssistantAction{ConfirmationID: "card-1", Outcome: protocol.AssistantActionSucceeded,
		Summary: "marker-41aa"}, "marker-41aa")
	if !errors.Is(err, errConversationEnded) {
		t.Fatalf("action of the ended conversation = %v, want errConversationEnded", err)
	}
	b, err := json.Marshal(items(t, w.svc.logPath(w.m.id)))
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(b, []byte("marker-41aa")) {
		t.Fatalf("the next conversation holds the ended one's action: %s", b)
	}
}

func TestReplacementFinishesAfterItsCallerStopsWaiting(t *testing.T) {
	w := newReplaceWorld(t)
	contextReplacedLimit = time.Second
	t.Cleanup(func() { contextReplacedLimit = 60 * time.Second })
	var mu sync.Mutex
	calls := 0
	for range 2 {
		w.svc.OnBeforeContextReplaced(func(context.Context, domain.MemberID, ContextReplaceReason) error {
			time.Sleep(40 * time.Millisecond)
			mu.Lock()
			calls++
			mu.Unlock()
			return nil
		})
	}
	w.add(1)
	ctx, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
	defer cancel()
	if err := w.reset(ctx, ReplaceNewConversation); err != nil {
		t.Fatalf("replacement whose caller stopped waiting = %v, want it finished", err)
	}
	if ctx.Err() == nil {
		t.Fatal("the hooks finished within the caller's deadline; the test proves nothing")
	}
	if calls != 2 || w.generation() != 1 || lastSeq(t, w.svc.logPath(w.m.id)) != 1 {
		t.Fatalf("calls %d generation %d, want both hooks and one completed replacement", calls, w.generation())
	}
}

func TestContextReplacedHookRunsBeforeStopAndNeverBlocks(t *testing.T) {
	w := newIdleWorld(t)
	w.caller = twoAgents{}
	w.start()
	m := w.svc.member(w.member)
	contextReplacedLimit = 50 * time.Millisecond
	t.Cleanup(func() { contextReplacedLimit = 60 * time.Second })
	type call struct {
		reason   ContextReplaceReason
		live     bool
		entered  time.Time
		deadline time.Time
	}
	var mu sync.Mutex
	var calls []call
	note := func(ctx context.Context, reason ContextReplaceReason) {
		deadline, _ := ctx.Deadline()
		mu.Lock()
		calls = append(calls, call{reason, m.live() != nil, time.Now(), deadline})
		mu.Unlock()
	}
	w.svc.OnBeforeContextReplaced(func(ctx context.Context, _ domain.MemberID, reason ContextReplaceReason) error {
		note(ctx, reason)
		return errors.New("the hook failed")
	})
	w.svc.OnBeforeContextReplaced(func(ctx context.Context, _ domain.MemberID, reason ContextReplaceReason) error {
		note(ctx, reason)
		<-ctx.Done()
		time.Sleep(time.Second)
		return ctx.Err()
	})
	path := w.svc.logPath(w.member)
	last := lastSeq(t, path)
	start := time.Now()
	if live, err := w.svc.ensure(t.Context(), w.member, "codex"); err != nil || live == nil {
		t.Fatalf("start codex = %v, %v", live, err)
	}
	if got := items(t, path); len(got) == 0 || got[0].Seq <= last {
		t.Fatalf("codex's items = %+v, want the first above seq %d", got, last)
	}
	if _, err := w.svc.Reset(t.Context(), w.member); err != nil {
		t.Fatal(err)
	}
	if took := time.Since(start); took > 1800*time.Millisecond {
		t.Fatalf("two replacements took %v; a hook held them up", took)
	}
	mu.Lock()
	defer mu.Unlock()
	reasons := []ContextReplaceReason{ReplaceAgentSwitch, ReplaceAgentSwitch, ReplaceNewConversation, ReplaceNewConversation}
	if len(calls) != len(reasons) {
		t.Fatalf("hook calls = %+v, want both hooks on the switch and on New conversation", calls)
	}
	for i, c := range calls {
		if c.reason != reasons[i] || !c.live {
			t.Fatalf("hook call %d = %+v, want %s with the session still live", i, c, reasons[i])
		}
	}
	for _, i := range []int{1, 3} {
		if !calls[i].entered.After(calls[i-1].entered) || !calls[i].deadline.After(calls[i-1].deadline) {
			t.Fatalf("hook calls = %+v, want the second hook to run after the first failed, under its own limit", calls)
		}
	}
}

// twoAgents is agentLister with Codex ready beside Claude Code.
type twoAgents struct{ agentLister }

func (a twoAgents) Call(ctx context.Context, method string, params json.RawMessage) (json.RawMessage, *protocol.Error) {
	if method == protocol.MethodAgentList {
		return json.RawMessage(`{"agents":[{"name":"claude","display_name":"Claude Code"},{"name":"codex","display_name":"Codex"}]}`), nil
	}
	return a.agentLister.Call(ctx, method, params)
}

func TestStartingAnotherAgentTellsHooksAndContinuesSeqs(t *testing.T) {
	w := newIdleWorld(t)
	w.caller = twoAgents{}
	w.start()
	var reasons []ContextReplaceReason
	w.svc.OnBeforeContextReplaced(func(_ context.Context, _ domain.MemberID, reason ContextReplaceReason) error {
		reasons = append(reasons, reason)
		return nil
	})
	path := w.svc.logPath(w.member)
	last := lastSeq(t, path)
	if last == 0 {
		t.Fatal("the first conversation wrote no item")
	}
	if live, err := w.svc.ensure(t.Context(), w.member, "codex"); err != nil || live == nil {
		t.Fatalf("start codex = %v, %v", live, err)
	}
	if !slices.Equal(reasons, []ContextReplaceReason{ReplaceAgentSwitch}) {
		t.Fatalf("hook reasons = %v, want one agent switch", reasons)
	}
	row, err := w.db.GetAssistantSession(t.Context(), w.member)
	if err != nil || row.Agent != "codex" || row.LastSeq != last {
		t.Fatalf("session after the switch = %+v, %v, want codex with floor %d", row, err, last)
	}
	if got := items(t, path); len(got) == 0 || got[0].Seq != last+1 {
		t.Fatalf("codex's items = %+v, want the first at seq %d", got, last+1)
	}
}

func TestSwitchStartsNothingOnceTheAssistantIsOff(t *testing.T) {
	w := newIdleWorld(t)
	w.caller = twoAgents{}
	w.start()
	started := len(w.host.started())
	w.svc.OnBeforeContextReplaced(func(context.Context, domain.MemberID, ContextReplaceReason) error {
		return w.db.PutAssistantSettings(context.Background(), w.member, store.AssistantSettings{Off: true})
	})
	if _, err := w.svc.ensure(t.Context(), w.member, "codex"); !errors.Is(err, ErrOff) {
		t.Fatalf("switch after the assistant was turned off = %v, want ErrOff", err)
	}
	if n := len(w.host.started()); n != started {
		t.Fatalf("adapters started = %d, want %d: none after the assistant was turned off", n, started)
	}
}
