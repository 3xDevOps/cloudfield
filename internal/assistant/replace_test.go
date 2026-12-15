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
)

// floorStore refuses every seq floor write when fail is set, and runs
// afterReset once after the next reset.
type floorStore struct {
	*memStore
	fail       bool
	afterReset func()
}

func (f *floorStore) ResetAssistantSession(ctx context.Context, id domain.MemberID) (int64, error) {
	generation, err := f.memStore.ResetAssistantSession(ctx, id)
	if hook := f.afterReset; err == nil && hook != nil {
		f.afterReset = nil
		hook()
	}
	return generation, err
}

func (f *floorStore) RaiseAssistantSeqFloor(ctx context.Context, id domain.MemberID, seq int64) error {
	if f.fail {
		return errors.New("store unavailable")
	}
	return f.memStore.RaiseAssistantSeqFloor(ctx, id, seq)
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

func (w *replaceWorld) reset(reason ContextReplaceReason) error {
	w.m.op.Lock()
	defer w.m.op.Unlock()
	return w.svc.resetLocked(w.t.Context(), w.m, reason)
}

func (w *replaceWorld) lastSeq() int64 {
	w.t.Helper()
	l, err := acphost.OpenLogReadOnly(w.svc.logPath(w.m.id))
	if err != nil {
		w.t.Fatal(err)
	}
	defer func() { _ = l.Close() }()
	return l.LastSeq()
}

func TestItemSeqsContinueAcrossConversations(t *testing.T) {
	w := newReplaceWorld(t)
	if err := w.reset(ReplaceNewConversation); err != nil {
		t.Fatal(err)
	}
	w.add(2)
	if err := w.reset(ReplaceAgentSwitch); err != nil {
		t.Fatal(err)
	}
	if err := w.reset(ReplaceNewConversation); err != nil {
		t.Fatal(err)
	}
	w.add(1)
	if got := w.lastSeq(); got != 3 {
		t.Fatalf("last seq = %d, want 3: the third conversation's item follows the first's two", got)
	}
	row, err := w.db.GetAssistantSession(t.Context(), "m1")
	if err != nil || row.LastSeq != 2 {
		t.Fatalf("stored floor = %+v, %v, want 2", row, err)
	}
	if err = os.Remove(w.svc.logPath(w.m.id)); err != nil {
		t.Fatal(err)
	}
	if err = w.reset(ReplaceNewConversation); err != nil {
		t.Fatal(err)
	}
	if got := w.lastSeq(); got != 2 {
		t.Fatalf("log after a reset without one continues after %d, want the stored floor 2", got)
	}
}

func TestFailedSeqFloorLeavesTheConversationWhole(t *testing.T) {
	w := newReplaceWorld(t)
	w.add(2)
	before, err := os.ReadFile(w.svc.logPath(w.m.id))
	if err != nil {
		t.Fatal(err)
	}
	w.db.fail = true
	if err = w.reset(ReplaceNewConversation); err == nil {
		t.Fatal("new conversation with the seq floor refused succeeded")
	}
	after, err := os.ReadFile(w.svc.logPath(w.m.id))
	if err != nil || !bytes.Equal(after, before) {
		t.Fatalf("item log after the refusal changed or is gone: %v", err)
	}
	if generation, _ := w.svc.Generation(t.Context(), "m1"); generation != 0 {
		t.Fatalf("generation after the refusal = %d, want 0", generation)
	}
	staged, err := filepath.Glob(w.svc.logPath(w.m.id) + acphost.LogTempPattern)
	if err != nil || len(staged) != 0 {
		t.Fatalf("staged logs after the refusal = %v, %v, want none", staged, err)
	}
}

func TestContextReplacedHookRunsBeforeStopAndNeverBlocks(t *testing.T) {
	w := newReplaceWorld(t)
	contextReplacedLimit = 50 * time.Millisecond
	t.Cleanup(func() { contextReplacedLimit = 60 * time.Second })
	type call struct {
		reason     ContextReplaceReason
		generation int64
		discarded  int
		lastSeq    int64
	}
	var mu sync.Mutex
	var calls []call
	w.svc.OnBeforeContextReplaced(func(ctx context.Context, member domain.MemberID, reason ContextReplaceReason) error {
		generation, err := w.svc.Generation(ctx, member)
		if err != nil {
			return err
		}
		mu.Lock()
		calls = append(calls, call{reason, generation, len(w.host.discarded), w.lastSeq()})
		mu.Unlock()
		return errors.New("the hook failed")
	})
	w.svc.OnBeforeContextReplaced(func(ctx context.Context, _ domain.MemberID, _ ContextReplaceReason) error {
		<-ctx.Done()
		time.Sleep(time.Second)
		return ctx.Err()
	})
	w.add(1)
	start := time.Now()
	if err := w.reset(ReplaceNewConversation); err != nil {
		t.Fatal(err)
	}
	w.add(1)
	if err := w.reset(ReplaceAgentSwitch); err != nil {
		t.Fatal(err)
	}
	if took := time.Since(start); took > 900*time.Millisecond {
		t.Fatalf("two resets took %v; a hook held them up", took)
	}
	want := []call{{ReplaceNewConversation, 0, 0, 1}, {ReplaceAgentSwitch, 1, 1, 2}}
	if !slices.Equal(calls, want) {
		t.Fatalf("hook calls = %+v, want %+v", calls, want)
	}
	if generation, _ := w.svc.Generation(t.Context(), "m1"); generation != 2 {
		t.Fatalf("generation = %d, want both replacements completed", generation)
	}
}

func TestConnectorTurnSeesNoViewContextWhileReplaced(t *testing.T) {
	w := newReplaceWorld(t)
	m := inTurn(w.m)
	m.mu.Lock()
	m.view, m.viewSource = &protocol.AssistantViewContext{Route: protocol.AssistantViewEntry{Name: "run", RunID: "run-1"}}, "prompt"
	m.origin = ConnectorOrigin("ChatGPT", "con-1", "con-1", []string{"write"})
	m.mu.Unlock()
	var during []protocol.AssistantViewContextResult
	w.svc.OnBeforeContextReplaced(func(context.Context, domain.MemberID, ContextReplaceReason) error {
		during = append(during, w.svc.turnView(m))
		return nil
	})
	if err := w.reset(ReplaceNewConversation); err != nil {
		t.Fatal(err)
	}
	if len(during) != 1 || during[0].ViewContext != nil {
		t.Fatalf("view read while the conversation is replaced in a connector turn = %+v, want none", during)
	}
}

func TestEndedConversationTakesNoWritesWhenItsNextLogFails(t *testing.T) {
	w := newReplaceWorld(t)
	w.add(1)
	old := w.m.conversation()
	logPath := w.svc.logPath(w.m.id)
	w.db.afterReset = func() {
		if err := errors.Join(os.Remove(logPath), os.Mkdir(logPath, 0o700)); err != nil {
			t.Error(err)
		}
	}
	if err := w.reset(ReplaceNewConversation); err == nil {
		t.Fatal("reset with the next log's path taken succeeded")
	}
	if err := os.Remove(logPath); err != nil {
		t.Fatal(err)
	}
	err := w.svc.noteAction(t.Context(), old, w.m, protocol.AssistantAction{ConfirmationID: "card-1", Outcome: protocol.AssistantActionSucceeded,
		Summary: "marker-41aa"}, "marker-41aa")
	if !errors.Is(err, errConversationEnded) {
		t.Fatalf("action of the ended conversation = %v, want errConversationEnded", err)
	}
	if _, statErr := os.Stat(logPath); !errors.Is(statErr, os.ErrNotExist) {
		t.Fatalf("item log after the ended conversation's action: %v, want none written", statErr)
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
	l, err := acphost.OpenLogReadOnly(w.svc.logPath(w.member))
	if err != nil {
		t.Fatal(err)
	}
	last := l.LastSeq()
	if last == 0 {
		t.Fatal("the first conversation wrote no item")
	}
	_ = l.Close()
	if live, startErr := w.svc.ensure(t.Context(), w.member, "codex"); startErr != nil || live == nil {
		t.Fatalf("start codex = %v, %v", live, startErr)
	}
	if !slices.Equal(reasons, []ContextReplaceReason{ReplaceAgentSwitch}) {
		t.Fatalf("hook reasons = %v, want one agent switch", reasons)
	}
	row, err := w.db.GetAssistantSession(t.Context(), w.member)
	if err != nil || row.Agent != "codex" || row.LastSeq != last {
		t.Fatalf("session after the switch = %+v, %v, want codex with floor %d", row, err, last)
	}
}
