package assistant

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/acphost"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/store"
)

// floorStore refuses every seq floor write when fail is set and the next
// reset when failReset is set. Like the real store, it refuses a floor
// write whose context ended. onReset, when set, runs before each reset.
type floorStore struct {
	*memStore
	fail, failReset, failQueue bool
	onReset                    func()
}

func (f *floorStore) DeleteAssistantQueue(ctx context.Context, id domain.MemberID) error {
	if f.failQueue {
		return errors.New("store unavailable")
	}
	return f.memStore.DeleteAssistantQueue(ctx, id)
}

func (f *floorStore) ResetAssistantSession(ctx context.Context, id domain.MemberID) (int64, error) {
	if f.onReset != nil {
		f.onReset()
	}
	if f.failReset {
		f.failReset = false
		return 0, errors.New("store unavailable")
	}
	return f.memStore.ResetAssistantSession(ctx, id)
}

func (f *floorStore) RaiseAssistantSeqFloor(ctx context.Context, id domain.MemberID, seq int64) error {
	if err := ctx.Err(); err != nil {
		return err
	}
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

// add appends n items to the member's item log, created as the service's
// writers create it.
func (w *replaceWorld) add(n int) {
	w.t.Helper()
	if err := w.svc.ensureLog(w.t.Context(), w.m.id); err != nil {
		w.t.Fatal(err)
	}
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
	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("item log after a reset: %v, want it removed", err)
	}
	if err := w.reset(t.Context(), ReplaceNewConversation); err != nil {
		t.Fatal(err)
	}
	if row, err := w.db.GetAssistantSession(t.Context(), "m1"); err != nil || row.LastSeq != 3 {
		t.Fatalf("stored floor after a reset without a log = %+v, %v, want 3", row, err)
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
	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("item log after a reset: %v, want it removed", err)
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

// With assistant-sandbox and assistant-wake off, New conversation after a
// restart discards an item log it cannot read and withdraws the open cards.
func TestNewConversationDiscardsAnUnreadableLogWithTheOptionsOff(t *testing.T) {
	w := newReplaceWorld(t)
	w.add(2)
	path := w.svc.logPath(w.m.id)
	f, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = f.WriteString("{not json\n"); err != nil {
		t.Fatal(err)
	}
	if err = f.Close(); err != nil {
		t.Fatal(err)
	}
	card := &store.AssistantCard{ID: "card-1", MemberID: "m1", Method: protocol.MethodRunPause, Params: "{}", Card: "{}", Origin: "{}",
		State: protocol.AssistantCardPending}
	if err = w.db.AddAssistantCard(t.Context(), card); err != nil {
		t.Fatal(err)
	}
	svc := New(Config{Dir: w.svc.cfg.Dir, Store: w.db, Host: w.host})
	t.Cleanup(func() { _ = svc.Close() })
	w.svc, w.m = svc, svc.member("m1")
	if err = w.reset(t.Context(), ReplaceNewConversation); err != nil {
		t.Fatalf("new conversation over an unreadable item log = %v", err)
	}
	if l, err := acphost.OpenLogReadOnly(path); err == nil {
		_ = l.Close()
	} else if !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("item log after the new conversation: %v, want it readable or removed", err)
	}
	if c, err := w.db.AssistantCard(t.Context(), "m1", "card-1"); err != nil || c.State == protocol.AssistantCardPending {
		t.Fatalf("card after the new conversation = %+v, %v, want it withdrawn", c, err)
	}
	if g, err := svc.Generation(t.Context(), "m1"); err != nil || g != 1 {
		t.Fatalf("generation after the new conversation = %d, %v, want 1", g, err)
	}
}

// floorWrites counts seq floor writes and refuses each while fail is set.
type floorWrites struct {
	Store
	n    atomic.Int64
	fail atomic.Bool
}

func (f *floorWrites) RaiseAssistantSeqFloor(ctx context.Context, id domain.MemberID, seq int64) error {
	f.n.Add(1)
	if f.fail.Load() {
		return errors.New("store unavailable")
	}
	return f.Store.RaiseAssistantSeqFloor(ctx, id, seq)
}

func TestStreamWritesTheSeqFloorOnceABlock(t *testing.T) {
	w := newIdleWorld(t)
	writes := &floorWrites{}
	w.wrap = func(st Store) Store { writes.Store = st; return writes }
	w.start()
	m := w.svc.member(w.member)
	stream, err := w.svc.Subscribe(t.Context(), w.member, lastSeq(t, w.svc.logPath(w.member)), 0)
	if err != nil {
		t.Fatal(err)
	}
	defer stream.Cancel()
	const n = 4 * seqBlock
	before := writes.n.Load()
	for i := range n {
		if err = w.svc.note(t.Context(), m, acphost.Notice{Title: fmt.Sprint("n", i)}); err != nil {
			t.Fatal(err)
		}
		select {
		case _, ok := <-stream.Items:
			if !ok {
				t.Fatalf("the stream ended after %d items", i)
			}
		case <-time.After(10 * time.Second):
			t.Fatalf("item %d did not reach the viewer", i)
		}
	}
	if got := writes.n.Load() - before; got > n/seqBlock+1 {
		t.Fatalf("floor writes for %d streamed items = %d, want at most %d", n, got, n/seqBlock+1)
	}
}

func TestHistoryCoversTheOldestSeqOfAnEmptyPage(t *testing.T) {
	w := newReplaceWorld(t)
	w.add(1)
	page, err := w.svc.History("m1", 1, 10)
	if err != nil || len(page.Items) != 0 || page.OldestSeq != 1 {
		t.Fatalf("page = %+v, %v, want no items and oldest seq 1", page, err)
	}
	if row, err := w.db.GetAssistantSession(t.Context(), "m1"); err != nil || row.LastSeq < 1 {
		t.Fatalf("stored floor = %+v, %v, want at least 1", row, err)
	}
}

func TestTurnReplyNeedsNoFloorWrite(t *testing.T) {
	w := newIdleWorld(t)
	writes := &floorWrites{}
	w.wrap = func(st Store) Store { writes.Store = st; return writes }
	w.start()
	writes.fail.Store(true)
	e, err := w.svc.Prompt(t.Context(), w.member, "run echo hi", "k0", nil, ConnectorOrigin("ChatGPT", "con-1", "grant-1", []string{"write"}))
	if err != nil {
		t.Fatal(err)
	}
	if got := w.until(e.ID, protocol.AssistantQueueDone); got.Reply != "hi\n" {
		t.Fatalf("turn with floor writes refused = %+v, want its reply", got)
	}
}

func TestMinItemLineBoundsEveryItemLine(t *testing.T) {
	b, err := json.Marshal(acphost.Item{Seq: 1})
	if err != nil {
		t.Fatal(err)
	}
	if len(b)+1 < minItemLine {
		t.Fatalf("the shortest item line is %d bytes (%s), below minItemLine %d", len(b)+1, b, minItemLine)
	}
}

// newSandboxWorld is newReplaceWorld with assistant-sandbox on.
func newSandboxWorld(t *testing.T) *replaceWorld {
	w := newReplaceWorld(t)
	svc := New(Config{Dir: w.svc.cfg.Dir, Store: w.db, Host: w.host, Sandbox: true})
	t.Cleanup(func() { _ = svc.Close() })
	w.svc, w.m = svc, svc.member("m1")
	return w
}

// Seqs an item log gave out above the stored floor stay below the next
// conversation's when the log cannot be read.
func TestUnreadableLogAboveTheStoredFloorStartsTheNextOneAboveIt(t *testing.T) {
	w := newSandboxWorld(t)
	w.add(20)
	path := w.svc.logPath(w.m.id)
	corrupt(t, path)
	if err := w.reset(t.Context(), ReplaceNewConversation); err != nil {
		t.Fatal(err)
	}
	if got := items(t, path); len(got) == 0 || got[0].Seq <= 20 {
		t.Fatalf("items of the new conversation = %+v, want them above seq 20", got)
	}
}

// discardFails is fakeHost whose DiscardAssistantState fails while fail
// is set.
type discardFails struct {
	*fakeHost
	fail bool
}

func (h *discardFails) DiscardAssistantState(ctx context.Context, member domain.MemberID) error {
	if h.fail {
		return errors.New("container removal failed")
	}
	return h.fakeHost.DiscardAssistantState(ctx, member)
}

// oldConversation fails the test unless the unreadable log of the old
// conversation, with its agent session, is what the member has: no notice
// and no new conversation.
func oldConversation(t *testing.T, w *replaceWorld, path string) {
	t.Helper()
	if l, err := acphost.OpenLogReadOnly(path); err == nil || errors.Is(err, os.ErrNotExist) {
		if l != nil {
			_ = l.Close()
		}
		t.Fatalf("item log after the failure: %v, want the unreadable one back", err)
	}
	if kept, _ := filepath.Glob(path + keptSuffix + "*"); len(kept) != 0 {
		t.Fatalf("ended logs left = %v, want none", kept)
	}
	if row, err := w.db.GetAssistantSession(t.Context(), "m1"); err != nil || row.Generation != 0 || row.HarnessSessionID != "h1" {
		t.Fatalf("session after the failure = %+v, %v, want generation 0 with its agent session", row, err)
	}
}

// toldOnce fails the test unless the committed new conversation opens with
// the one notice that the previous one was discarded.
func toldOnce(t *testing.T, w *replaceWorld, path string) {
	t.Helper()
	var told int
	got := items(t, path)
	for _, it := range got {
		if it.Kind == acphost.KindNotice && it.Notice.Title == unreadableConversation {
			told++
		}
	}
	if told != 1 || got[0].Notice == nil || got[0].Notice.Title != unreadableConversation {
		t.Fatalf("items of the new conversation = %+v, want it to open with one notice", got)
	}
	if row, err := w.db.GetAssistantSession(t.Context(), "m1"); err != nil || row.Generation != 1 || row.HarnessSessionID != "" {
		t.Fatalf("session = %+v, %v, want generation 1 with no agent session", row, err)
	}
}

// unreadableWorld is newSandboxWorld whose member's conversation has an
// agent session and an item log that cannot be read.
func unreadableWorld(t *testing.T) (*replaceWorld, string) {
	w := newSandboxWorld(t)
	if err := w.db.PutAssistantSession(t.Context(), &store.AssistantSession{MemberID: "m1", Agent: "claude", HarnessSessionID: "h1"}); err != nil {
		t.Fatal(err)
	}
	w.add(2)
	path := w.svc.logPath(w.m.id)
	corrupt(t, path)
	return w, path
}

// unreadableReset fails the test unless err reaches a client as the one
// plain sentence, with neither the read error nor a path.
func unreadableReset(t *testing.T, err error) {
	t.Helper()
	var perr *protocol.Error
	if !errors.As(err, &perr) || perr.Message != "The previous conversation could not be read, and New conversation did not finish. Try again." {
		t.Fatalf("failed new conversation = %v, want the plain sentence alone", err)
	}
	if perr.Reason() != protocol.ErrorReasonNewConversationUnfinished {
		t.Fatalf("failed new conversation has data %s, want reason %q", perr.Data, protocol.ErrorReasonNewConversationUnfinished)
	}
}

func TestFailedStateDiscardOverAnUnreadableLogKeepsTheOldConversation(t *testing.T) {
	w, path := unreadableWorld(t)
	host := &discardFails{fakeHost: w.host, fail: true}
	svc := New(Config{Dir: w.svc.cfg.Dir, Store: w.db, Host: host, Sandbox: true})
	t.Cleanup(func() { _ = svc.Close() })
	w.svc, w.m = svc, svc.member("m1")
	unreadableReset(t, w.reset(t.Context(), ReplaceNewConversation))
	oldConversation(t, w, path)
	host.fail = false
	if err := w.reset(t.Context(), ReplaceNewConversation); err != nil {
		t.Fatalf("new conversation again = %v", err)
	}
	toldOnce(t, w, path)
}

func TestFailedGenerationWriteOverAnUnreadableLogKeepsTheOldConversation(t *testing.T) {
	w, path := unreadableWorld(t)
	w.db.failReset = true
	unreadableReset(t, w.reset(t.Context(), ReplaceNewConversation))
	oldConversation(t, w, path)
	if err := w.reset(t.Context(), ReplaceNewConversation); err != nil {
		t.Fatalf("new conversation again = %v", err)
	}
	toldOnce(t, w, path)
}

func TestFailedSeqFloorOverAnUnreadableLogKeepsItsCauseInTheServerLog(t *testing.T) {
	w, path := unreadableWorld(t)
	w.db.fail = true
	unreadableReset(t, w.reset(t.Context(), ReplaceNewConversation))
	oldConversation(t, w, path)
}

// After the generation commits, New conversation has finished: a write
// that fails then is not the person's to retry.
func TestNewConversationOverAnUnreadableLogFinishesOnceCommitted(t *testing.T) {
	w, path := unreadableWorld(t)
	w.db.onReset = func() {
		if err := os.Mkdir(path, 0o700); err != nil {
			t.Error(err)
		}
	}
	if err := w.reset(t.Context(), ReplaceNewConversation); err != nil {
		t.Fatalf("new conversation whose notice could not be written = %v, want it finished", err)
	}
	if g := w.generation(); g != 1 {
		t.Fatalf("generation = %d, want 1", g)
	}
}

// A start after a stop at any step of New conversation over an unreadable
// log finishes it: the old conversation back before the generation
// commits, the new one opening with one notice after.
func TestRestartFinishesDiscardOfADamagedItem(t *testing.T) {
	w, path := unreadableWorld(t)
	kept := path + keptSuffix + "0"
	if err := os.Rename(path, kept); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(kept, []byte(`{"seq":1,"kind":"message","message":false}`+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := w.db.ResetAssistantSession(t.Context(), "m1"); err != nil {
		t.Fatal(err)
	}
	svc := New(Config{Dir: w.svc.cfg.Dir, Store: w.db, Host: w.host, Sandbox: true})
	t.Cleanup(func() { _ = svc.Close() })
	if err := svc.Resume(t.Context()); err != nil {
		t.Fatal(err)
	}
	toldOnce(t, w, path)
}

func TestStartFinishesNewConversationOverAnUnreadableLog(t *testing.T) {
	w, path := unreadableWorld(t)
	kept := path + keptSuffix + "0"
	unreadable, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	start := func() {
		t.Helper()
		svc := New(Config{Dir: w.svc.cfg.Dir, Store: w.db, Host: w.host, Sandbox: true})
		t.Cleanup(func() { _ = svc.Close() })
		if startErr := svc.Resume(t.Context()); startErr != nil {
			t.Fatal(startErr)
		}
	}
	if err = os.Rename(path, kept); err != nil {
		t.Fatal(err)
	}
	start()
	oldConversation(t, w, path)
	if err = os.Rename(path, kept); err != nil {
		t.Fatal(err)
	}
	if _, err = w.db.ResetAssistantSession(t.Context(), "m1"); err != nil {
		t.Fatal(err)
	}
	start()
	toldOnce(t, w, path)
	if err = os.WriteFile(kept, unreadable, 0o600); err != nil {
		t.Fatal(err)
	}
	start()
	toldOnce(t, w, path)
	if _, err = os.Stat(kept); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("ended log after the start: %v, want it gone", err)
	}
}

// told counts the notices in the item log at path that the previous
// conversation was discarded.
func told(t *testing.T, path string) int {
	t.Helper()
	n := 0
	for _, it := range items(t, path) {
		if it.Kind == acphost.KindNotice && it.Notice.Title == unreadableConversation {
			n++
		}
	}
	return n
}

// restart starts the service again over w's store, as a server start does.
func restart(t *testing.T, w *replaceWorld) {
	t.Helper()
	svc := New(Config{Dir: w.svc.cfg.Dir, Store: w.db, Host: w.host, Sandbox: true})
	t.Cleanup(func() { _ = svc.Close() })
	if err := svc.Resume(t.Context()); err != nil {
		t.Fatal(err)
	}
	w.svc, w.m = svc, svc.member("m1")
}

func TestNoticeThatFailsIsWrittenByTheNextStart(t *testing.T) {
	w, path := unreadableWorld(t)
	w.db.onReset = func() {
		if err := os.Mkdir(path, 0o700); err != nil {
			t.Error(err)
		}
	}
	if err := w.reset(t.Context(), ReplaceNewConversation); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	restart(t, w)
	if n := told(t, path); n != 1 {
		t.Fatalf("notices after the start = %d, want the one the failed write owed", n)
	}
}

func TestStartTellsOnceWhenItemsCameBeforeTheNotice(t *testing.T) {
	w, path := unreadableWorld(t)
	kept := path + keptSuffix + "0"
	unreadable, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if err = os.Rename(path, kept); err != nil {
		t.Fatal(err)
	}
	if _, err = w.db.ResetAssistantSession(t.Context(), "m1"); err != nil {
		t.Fatal(err)
	}
	w.add(2)
	for range 2 {
		restart(t, w)
		if err = os.WriteFile(kept, unreadable, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	restart(t, w)
	if n := told(t, path); n != 1 {
		t.Fatalf("notices after three starts = %d, want 1", n)
	}
}

func TestStartLeavesAnEndedLogItCouldNotRead(t *testing.T) {
	w, path := unreadableWorld(t)
	kept := path + keptSuffix + "0"
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(kept, 0o700); err != nil {
		t.Fatal(err)
	}
	if _, err := w.db.ResetAssistantSession(t.Context(), "m1"); err != nil {
		t.Fatal(err)
	}
	restart(t, w)
	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("item log after the start: %v, want no notice written", err)
	}
	if _, err := os.Stat(kept); err != nil {
		t.Fatalf("ended log after the start: %v, want it kept for the next start", err)
	}
}

func TestFailureBeforeTheLogIsReadKeepsItsCauseInTheServerLog(t *testing.T) {
	w, _ := unreadableWorld(t)
	w.db.failQueue = true
	unreadableReset(t, w.reset(t.Context(), ReplaceNewConversation))
	r := newReplaceWorld(t)
	r.add(1)
	r.db.failQueue = true
	if err := r.reset(t.Context(), ReplaceNewConversation); err == nil || err.Error() != "assistant: store unavailable" {
		t.Fatalf("failed new conversation over a readable log = %v, want the store's error", err)
	}
}

// listFails is agentLister whose agent list fails while fail is set.
type listFails struct {
	agentLister
	fail *atomic.Bool
}

func (l listFails) Call(ctx context.Context, method string, params json.RawMessage) (json.RawMessage, *protocol.Error) {
	if method == protocol.MethodAgentList && l.fail.Load() {
		return nil, &protocol.Error{Code: protocol.CodeInternal, Message: "agent list unavailable"}
	}
	return l.agentLister.Call(ctx, method, params)
}

func TestCommittedNewConversationSucceedsWhenMeasuringFails(t *testing.T) {
	w := newQueueWorld(t)
	w.host.measure = func(domain.MemberID) error { return errors.New("measure failed") }
	if _, err := w.svc.Reset(t.Context(), w.member); err != nil {
		t.Fatalf("committed new conversation = %v, want success", err)
	}
	if g, err := w.svc.Generation(t.Context(), w.member); err != nil || g != 1 {
		t.Fatalf("generation = %d, %v, want 1", g, err)
	}
}

func TestCommittedNewConversationSaysItStartedWhenStatusFails(t *testing.T) {
	w := newIdleWorld(t)
	fail := &atomic.Bool{}
	w.caller = listFails{fail: fail}
	w.start()
	fail.Store(true)
	_, err := w.svc.Reset(t.Context(), w.member)
	var perr *protocol.Error
	if err == nil || errors.As(err, &perr) || !strings.Contains(err.Error(), "the new conversation started") {
		t.Fatalf("committed new conversation whose status read failed = %v, want an error a client reads as started", err)
	}
	if g, err := w.svc.Generation(t.Context(), w.member); err != nil || g != 1 {
		t.Fatalf("generation = %d, %v, want 1", g, err)
	}
}

func TestResetUnreadableKeepsAReadableConversation(t *testing.T) {
	w := newQueueWorld(t)
	path := w.svc.logPath(w.member)
	before, err := os.ReadFile(path)
	if err != nil || len(before) == 0 {
		t.Fatalf("item log of the first conversation = %d bytes, %v", len(before), err)
	}
	status, kept, err := w.svc.ResetUnreadable(t.Context(), w.member)
	if err != nil || !kept || status.State == "" {
		t.Fatalf("ResetUnreadable over a readable log = %+v, kept %v, %v, want the status and kept", status, kept, err)
	}
	if after, err := os.ReadFile(path); err != nil || !bytes.Equal(after, before) {
		t.Fatalf("item log after ResetUnreadable over a readable log changed: %v", err)
	}
	if g, err := w.svc.Generation(t.Context(), w.member); err != nil || g != 0 {
		t.Fatalf("generation = %d, %v, want 0", g, err)
	}
}

func TestResetUnreadableStartsANewConversationOverAnUnreadableLog(t *testing.T) {
	w := newQueueWorld(t)
	w.crash()
	corrupt(t, w.svc.logPath(w.member))
	w.boot()
	_, kept, err := w.svc.ResetUnreadable(t.Context(), w.member)
	if err != nil || kept {
		t.Fatalf("ResetUnreadable over an unreadable log = kept %v, %v, want a new conversation", kept, err)
	}
	if g, err := w.svc.Generation(t.Context(), w.member); err != nil || g != 1 {
		t.Fatalf("generation = %d, %v, want 1", g, err)
	}
}

func TestReadsOfAnUnreadableLogGiveOneSentence(t *testing.T) {
	w := newReplaceWorld(t)
	w.add(2)
	path := w.svc.logPath(w.m.id)
	corrupt(t, path)
	checkUnreadableReads(t, w)
}

func TestDamagedItemIsUnreadable(t *testing.T) {
	w := newReplaceWorld(t)
	w.add(2)
	if err := os.WriteFile(w.svc.logPath(w.m.id), []byte(`{"seq":1,"kind":"message","message":false}`+"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	checkUnreadableReads(t, w)
	if w.svc.logReadable(w.m.id) {
		t.Fatal("reset would keep the damaged conversation")
	}
}

func checkUnreadableReads(t *testing.T, w *replaceWorld) {
	t.Helper()
	plain := func(what string, err error) {
		t.Helper()
		var perr *protocol.Error
		if !errors.As(err, &perr) || perr.Message != "This conversation could not be read. Start a new conversation." {
			t.Fatalf("%s over an unreadable log = %v, want the plain sentence alone", what, err)
		}
		if perr.Reason() != protocol.ErrorReasonConversationUnreadable {
			t.Fatalf("%s over an unreadable log has data %s, want reason %q", what, perr.Data, protocol.ErrorReasonConversationUnreadable)
		}
	}
	_, err := w.svc.History("m1", 0, 10)
	plain("history", err)
	_, err = w.svc.Item("m1", 1)
	plain("item", err)
	_, err = w.svc.Subscribe(t.Context(), "m1", 0, 0)
	plain("subscribe", err)
}

// corrupt appends a line no reader parses to the item log at path.
func corrupt(t *testing.T, path string) {
	t.Helper()
	f, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = f.WriteString("{not json\n"); err != nil {
		t.Fatal(err)
	}
	if err = f.Close(); err != nil {
		t.Fatal(err)
	}
}

// With an Assistant option on, New conversation after a restart discards an
// item log it cannot read, tells the person once, settles the cards and
// prompts of the discarded conversation, and numbers the next
// conversation's items above every seq that went to a viewer or a caller.
func TestNewConversationDiscardsAnUnreadableLogWithAnOptionOn(t *testing.T) {
	for _, option := range []string{"assistant-sandbox", "assistant-wake"} {
		t.Run(option, func(t *testing.T) {
			w := newIdleWorld(t)
			w.configure = func(c *Config) { c.Sandbox, c.Wake = option == "assistant-sandbox", option == "assistant-wake" }
			w.start()
			m := w.svc.member(w.member)
			path := w.svc.logPath(w.member)
			if _, err := w.svc.History(w.member, 0, 100); err != nil {
				t.Fatal(err)
			}
			stream, err := w.svc.Subscribe(t.Context(), w.member, lastSeq(t, path), 0)
			if err != nil {
				t.Fatal(err)
			}
			if err = w.svc.note(t.Context(), m, acphost.Notice{Title: "live"}); err != nil {
				t.Fatal(err)
			}
			var given int64
			for given == 0 {
				select {
				case it, ok := <-stream.Items:
					if !ok {
						t.Fatal("the stream ended before the live notice")
					}
					if it.Kind == acphost.KindNotice && it.Notice.Title == "live" {
						given = it.Seq
					}
				case <-time.After(10 * time.Second):
					t.Fatal("the live notice did not reach the viewer")
				}
			}
			stream.Cancel()
			seq, err := w.svc.recordScreen(t.Context(), m, protocol.Screen{Kind: protocol.ScreenMemoryKind, State: "active", WorkspaceID: "ws1",
				Memory: &protocol.ScreenMemory{EntryID: "mem-1", Path: "preferences/reviews.md", Version: 1, State: "active"}})
			if err != nil || seq <= given {
				t.Fatalf("screen = %d, %v, want a seq above %d", seq, err, given)
			}
			given = seq
			w.crash()
			corrupt(t, path)
			w.boot()
			card := &store.AssistantCard{ID: "card-1", MemberID: w.member, Method: protocol.MethodRunPause, Params: "{}", Card: "{}", Origin: "{}",
				State: protocol.AssistantCardPending}
			if err = w.db.AddAssistantCard(t.Context(), card); err != nil {
				t.Fatal(err)
			}
			if _, _, err = w.db.EnqueueAssistantPrompt(t.Context(), &store.AssistantQueueEntry{ID: "turn-held", MemberID: w.member,
				Key: "k-held", Text: "run echo later", Origin: `{"door":"dashboard"}`}, maxQueued); err != nil {
				t.Fatal(err)
			}
			if _, err = w.svc.Reset(t.Context(), w.member); err != nil {
				t.Fatalf("new conversation over an unreadable item log = %v", err)
			}
			got := items(t, path)
			var told int
			for _, it := range got {
				if it.Seq <= given {
					t.Fatalf("item %+v of the new conversation reuses a seq at or below %d", it, given)
				}
				if it.Kind == acphost.KindNotice && it.Notice.Title == unreadableConversation {
					told++
					text := it.Notice.Title + "\n" + it.Notice.Description
					if it.Notice.Description != "Your new conversation starts empty." || strings.Contains(text, "invalid character") ||
						strings.Contains(text, path) || strings.Contains(text, filepath.Base(path)) {
						t.Fatalf("notice %+v, want the plain sentence with neither the read error nor the log's path", it.Notice)
					}
				}
			}
			if told != 1 {
				t.Fatalf("items of the new conversation = %+v, want one notice that the previous one was discarded", got)
			}
			if c, err := w.db.AssistantCard(t.Context(), w.member, "card-1"); err != nil || c.State != protocol.AssistantCardWithdrawn ||
				c.Error != errSessionEnded.Error() {
				t.Fatalf("card after the new conversation = %+v, %v, want it withdrawn with its reason", c, err)
			}
			if q, err := w.db.AssistantQueue(t.Context(), w.member); err != nil || len(q) != 0 {
				t.Fatalf("queue after the new conversation = %+v, %v, want it empty", q, err)
			}
			if g, err := w.svc.Generation(t.Context(), w.member); err != nil || g != 1 {
				t.Fatalf("generation after the new conversation = %d, %v, want 1: a new context", g, err)
			}
		})
	}
}

// With assistant-sandbox and assistant-wake off, New conversation over an
// item log it cannot read writes no notice into the next conversation.
func TestNewConversationOverAnUnreadableLogTellsNothingWithTheOptionsOff(t *testing.T) {
	w := newReplaceWorld(t)
	w.add(2)
	path := w.svc.logPath(w.m.id)
	if _, err := w.svc.History("m1", 0, 10); err != nil {
		t.Fatal(err)
	}
	corrupt(t, path)
	if err := w.reset(t.Context(), ReplaceNewConversation); err != nil {
		t.Fatalf("new conversation over an unreadable item log = %v", err)
	}
	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("item log after the new conversation: %v, want it removed and nothing written", err)
	}
}

func TestFailedLogReplaceKeepsTheGeneration(t *testing.T) {
	w := newReplaceWorld(t)
	w.add(2)
	path := w.svc.logPath(w.m.id)
	old := w.m.conversation()
	card := &store.AssistantCard{ID: "card-1", MemberID: "m1", Method: protocol.MethodRunPause, Params: "{}", Card: "{}", Origin: "{}",
		State: protocol.AssistantCardPending}
	if err := w.db.AddAssistantCard(t.Context(), card); err != nil {
		t.Fatal(err)
	}
	// The removal lands, then fails all the same.
	removeLog = func(p string) error {
		return errors.Join(os.Remove(p), errors.New("sync failed"))
	}
	t.Cleanup(func() { removeLog = os.Remove })
	if err := w.reset(t.Context(), ReplaceNewConversation); err == nil {
		t.Fatal("new conversation whose log could not be replaced succeeded")
	}
	if g := w.generation(); g != 0 {
		t.Fatalf("generation after the failed replace = %d, want 0", g)
	}
	if w.m.conversation() != old || old.Err() != nil {
		t.Fatal("the failed replacement ended the conversation")
	}
	if len(w.host.discarded) != 0 {
		t.Fatalf("agent state discarded for %v after the failed replace, want kept", w.host.discarded)
	}
	if c, err := w.db.AssistantCard(t.Context(), "m1", "card-1"); err != nil || c.State != protocol.AssistantCardPending {
		t.Fatalf("card after the failed replace = %+v, %v, want it pending", c, err)
	}
	if got := items(t, path); len(got) != 2 || got[1].Seq != 2 {
		t.Fatalf("items after the failed replace = %+v, want the conversation's two", got)
	}
	if kept, _ := filepath.Glob(path + keptSuffix + "*"); len(kept) != 0 {
		t.Fatalf("ended logs left = %v, want none", kept)
	}
	removeLog = os.Remove
	if err := w.reset(t.Context(), ReplaceNewConversation); err != nil {
		t.Fatal(err)
	}
	if g := w.generation(); g != 1 {
		t.Fatalf("generation after the repeat = %d, want 1", g)
	}
	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("item log after the repeat: %v, want it removed", err)
	}
}

func TestFailedGenerationWriteKeepsTheTranscript(t *testing.T) {
	w := newReplaceWorld(t)
	w.add(2)
	path := w.svc.logPath(w.m.id)
	old := w.m.conversation()
	w.db.failReset = true
	if err := w.reset(t.Context(), ReplaceNewConversation); err == nil {
		t.Fatal("new conversation whose generation write failed succeeded")
	}
	if g := w.generation(); g != 0 {
		t.Fatalf("generation after the failed write = %d, want 0", g)
	}
	if got := items(t, path); len(got) != 2 || got[1].Seq != 2 {
		t.Fatalf("items after the failed write = %+v, want the conversation's two", got)
	}
	if kept, _ := filepath.Glob(path + keptSuffix + "*"); len(kept) != 0 {
		t.Fatalf("ended logs left = %v, want none", kept)
	}
	err := w.svc.noteAction(t.Context(), old, w.m, protocol.AssistantAction{ConfirmationID: "card-1", Outcome: protocol.AssistantActionSucceeded,
		Summary: "still current"}, "")
	if err != nil {
		t.Fatalf("action of the conversation still current = %v", err)
	}
	if got := items(t, path); len(got) != 3 || got[2].Seq != 3 {
		t.Fatalf("items after the action = %+v, want it third", got)
	}
}

func TestStartFinishesAnInterruptedReplacement(t *testing.T) {
	for _, committed := range []bool{false, true} {
		w := newReplaceWorld(t)
		w.add(2)
		path := w.svc.logPath(w.m.id)
		kept := path + keptSuffix + "0"
		if err := errors.Join(os.Link(path, kept), os.Remove(path)); err != nil {
			t.Fatal(err)
		}
		if committed {
			if _, err := w.db.ResetAssistantSession(t.Context(), "m1"); err != nil {
				t.Fatal(err)
			}
		}
		svc := New(Config{Dir: w.svc.cfg.Dir, Store: w.db, Host: w.host})
		t.Cleanup(func() { _ = svc.Close() })
		if err := svc.Resume(t.Context()); err != nil {
			t.Fatal(err)
		}
		if committed {
			if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("committed: item log after the start: %v, want it removed", err)
			}
		} else if got := items(t, path); len(got) != 2 {
			t.Fatalf("not committed: items after the start = %+v, want the conversation's two", got)
		}
		if _, err := os.Stat(kept); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("committed %v: ended log after the start: %v, want it gone", committed, err)
		}
	}
}

func TestEndedConversationTakesNoWrites(t *testing.T) {
	w := newReplaceWorld(t)
	w.add(1)
	old := w.m.conversation()
	action := func() error {
		return w.svc.noteAction(t.Context(), old, w.m, protocol.AssistantAction{ConfirmationID: "card-1", Outcome: protocol.AssistantActionSucceeded,
			Summary: "marker-41aa"}, "marker-41aa")
	}
	waiting := make(chan error, 1)
	w.svc.OnBeforeContextReplaced(func(context.Context, domain.MemberID, ContextReplaceReason) error {
		go func() { waiting <- action() }()
		// Long enough for the action to wait for the lock the reset holds.
		time.Sleep(50 * time.Millisecond)
		return nil
	})
	if err := w.reset(t.Context(), ReplaceNewConversation); err != nil {
		t.Fatal(err)
	}
	if err := <-waiting; !errors.Is(err, errConversationEnded) {
		t.Fatalf("action that waited through the reset = %v, want errConversationEnded", err)
	}
	if err := action(); !errors.Is(err, errConversationEnded) {
		t.Fatalf("action of the ended conversation = %v, want errConversationEnded", err)
	}
	b, err := os.ReadFile(w.svc.logPath(w.m.id))
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		t.Fatal(err)
	}
	if bytes.Contains(b, []byte("marker-41aa")) {
		t.Fatalf("the next conversation holds the ended one's action: %s", b)
	}
}

func TestCancelledResetWaitingForTheLockReplacesNothing(t *testing.T) {
	w := newReplaceWorld(t)
	w.add(1)
	var mu sync.Mutex
	calls := 0
	w.svc.OnBeforeContextReplaced(func(context.Context, domain.MemberID, ContextReplaceReason) error {
		mu.Lock()
		calls++
		mu.Unlock()
		return nil
	})
	ctx, cancel := context.WithCancel(t.Context())
	w.m.op.Lock()
	done := make(chan error, 1)
	go func() {
		_, err := w.svc.Reset(ctx, "m1")
		done <- err
	}()
	time.Sleep(20 * time.Millisecond)
	cancel()
	w.m.op.Unlock()
	if err := <-done; !errors.Is(err, context.Canceled) {
		t.Fatalf("reset cancelled while it waited = %v, want context.Canceled", err)
	}
	mu.Lock()
	defer mu.Unlock()
	if calls != 0 || w.generation() != 0 || len(items(t, w.svc.logPath(w.m.id))) != 1 {
		t.Fatalf("hook calls %d generation %d, want no hook and the conversation unchanged", calls, w.generation())
	}
}

func TestNoticeAppendsToALogInADirectoryThatTakesNoNewFile(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root creates files in any directory")
	}
	w := newReplaceWorld(t)
	w.add(2)
	if err := w.reset(t.Context(), ReplaceNewConversation); err != nil {
		t.Fatal(err)
	}
	w.add(1)
	dir := filepath.Dir(w.svc.logPath(w.m.id))
	if err := os.Chmod(dir, 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(dir, 0o700) })
	if err := w.svc.record(t.Context(), w.m, acphost.Notice{Title: "n"}); err != nil {
		t.Fatalf("notice to an existing log = %v", err)
	}
	if got := lastSeq(t, w.svc.logPath(w.m.id)); got != 4 {
		t.Fatalf("last seq = %d, want the notice at 4", got)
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
	if err := w.reset(t.Context(), ReplaceNewConversation); err != nil {
		t.Fatal(err)
	}
	if len(during) != 1 || during[0].ViewContext != nil {
		t.Fatalf("view read while the conversation is replaced in a connector turn = %+v, want none", during)
	}
}

func TestReplacementFinishesAfterItsCallerStopsWaiting(t *testing.T) {
	w := newReplaceWorld(t)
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
	path := w.svc.logPath(w.m.id)
	if _, err := os.Stat(path); calls != 2 || w.generation() != 1 || !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("calls %d generation %d, want both hooks and one completed replacement", calls, w.generation())
	}
}

func TestContextReplacedHookRunsBeforeStopAndNeverBlocks(t *testing.T) {
	w := newIdleWorld(t)
	w.caller = twoAgents{}
	w.start()
	m := w.svc.member(w.member)
	// Each hook's limit is a context only the test ends: limits[i] ends the
	// limit of the i-th hook call.
	var mu sync.Mutex
	var limits []context.CancelFunc
	hookLimit = func(ctx context.Context) (context.Context, context.CancelFunc) {
		hctx, cancel := context.WithCancel(ctx)
		mu.Lock()
		limits = append(limits, cancel)
		mu.Unlock()
		return hctx, cancel
	}
	t.Cleanup(func() {
		hookLimit = func(ctx context.Context) (context.Context, context.CancelFunc) {
			return context.WithTimeout(ctx, contextReplacedLimit)
		}
	})
	type call struct {
		reason     ContextReplaceReason
		live       bool
		limitEnded bool
		generation int64
		limit      int
	}
	var calls []call
	note := func(ctx context.Context, reason ContextReplaceReason) {
		live := m.live() != nil
		// A reader of the conversation is not held up by the replacement.
		generation, err := w.svc.Generation(ctx, w.member)
		if err != nil {
			t.Error(err)
		}
		mu.Lock()
		calls = append(calls, call{reason, live, ctx.Err() != nil, generation, len(limits)})
		mu.Unlock()
	}
	w.svc.OnBeforeContextReplaced(func(ctx context.Context, _ domain.MemberID, reason ContextReplaceReason) error {
		note(ctx, reason)
		return errors.New("the hook failed")
	})
	// The second hook never returns until the test ends.
	stuck, release := make(chan struct{}, 2), make(chan struct{})
	t.Cleanup(func() { close(release) })
	var returned atomic.Int32
	w.svc.OnBeforeContextReplaced(func(ctx context.Context, _ domain.MemberID, reason ContextReplaceReason) error {
		note(ctx, reason)
		stuck <- struct{}{}
		<-release
		returned.Add(1)
		return ctx.Err()
	})
	path := w.svc.logPath(w.member)
	last := lastSeq(t, path)
	// replace runs f, ends the second hook's limit once it is stuck, and
	// waits for f, which no hook may hold past its limit.
	replace := func(f func() error) {
		t.Helper()
		done := make(chan error, 1)
		go func() { done <- f() }()
		select {
		case <-stuck:
		case err := <-done:
			t.Fatalf("replacement ended (%v) before the second hook ran", err)
		case <-time.After(time.Minute):
			t.Fatal("the second hook was not called")
		}
		mu.Lock()
		limits[len(limits)-1]()
		mu.Unlock()
		select {
		case err := <-done:
			if err != nil {
				t.Fatal(err)
			}
		case <-time.After(time.Minute):
			t.Fatal("a hook that never returns held the replacement past its limit")
		}
	}
	replace(func() error {
		if live, err := w.svc.ensure(context.Background(), w.member, "codex"); err != nil || live == nil {
			return fmt.Errorf("start codex = %v, %w", live, err)
		}
		return nil
	})
	if got := items(t, path); len(got) == 0 || got[0].Seq <= last {
		t.Fatalf("codex's items = %+v, want the first above seq %d", got, last)
	}
	replace(func() error {
		_, err := w.svc.Reset(context.Background(), w.member)
		return err
	})
	if returned.Load() != 0 {
		t.Fatal("the stuck hook returned; the test proves nothing")
	}
	mu.Lock()
	defer mu.Unlock()
	reasons := []ContextReplaceReason{ReplaceAgentSwitch, ReplaceAgentSwitch, ReplaceNewConversation, ReplaceNewConversation}
	if len(calls) != len(reasons) || len(limits) != len(reasons) {
		t.Fatalf("hook calls = %+v under %d limits, want both hooks on the switch and on New conversation, each under its own", calls, len(limits))
	}
	for i, c := range calls {
		if c.reason != reasons[i] || !c.live || c.generation != int64(i/2) || c.limitEnded || c.limit != i+1 {
			t.Fatalf("hook call %d = %+v, want %s with the session still live, generation %d and its own limit running", i, c, reasons[i], i/2)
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

func TestSwitchFinishesForACallerThatStoppedWaiting(t *testing.T) {
	w := newIdleWorld(t)
	w.caller = twoAgents{}
	w.start()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	w.svc.OnBeforeContextReplaced(func(context.Context, domain.MemberID, ContextReplaceReason) error {
		cancel()
		return nil
	})
	if live, err := w.svc.ensure(ctx, w.member, "codex"); err != nil || live == nil || live.agent != "codex" {
		t.Fatalf("switch whose caller stopped waiting = %v, %v, want codex started", live, err)
	}
	row, err := w.db.GetAssistantSession(t.Context(), w.member)
	if err != nil || row.Agent != "codex" || row.Generation != 1 {
		t.Fatalf("session after the switch = %+v, %v, want codex in generation 1", row, err)
	}
}

func TestResetUnreadableClearsADamagedItem(t *testing.T) {
	w := newQueueWorld(t)
	w.crash()
	if err := os.WriteFile(w.svc.logPath(w.member), []byte(`{"seq":1,"kind":"message","message":false}`+"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	w.boot()
	w.svc.cfg.Sandbox = true
	if _, kept, err := w.svc.ResetUnreadable(t.Context(), w.member); err != nil || kept {
		t.Fatalf("reset damaged conversation = kept %v, %v", kept, err)
	}
	if told, err := w.svc.toldDiscarded(w.member); err != nil || !told {
		t.Fatalf("discard notice = %v, %v", told, err)
	}
}
