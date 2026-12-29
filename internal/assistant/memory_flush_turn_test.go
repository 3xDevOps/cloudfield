package assistant

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	acp "github.com/coder/acp-go-sdk"

	"github.com/cloudfield-ai/cloudfield/internal/acphost"
	"github.com/cloudfield-ai/cloudfield/internal/acphost/acpmock"
	"github.com/cloudfield-ai/cloudfield/internal/coordtransport"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/memstore"
	"github.com/cloudfield-ai/cloudfield/internal/preference"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/scheduler"
	"github.com/cloudfield-ai/cloudfield/internal/store"
)

const flushFailed = "Saving what I learned before the new conversation failed: "

// flushWorld is a queueWorld with assistant-sandbox and assistant-memory as
// given, whose agent runs onFlush as it receives the flush prompt.
type flushWorld struct {
	*queueWorld
	mem *fakeMemory

	mu       sync.Mutex
	onFlush  func()
	requests []string
	writeErr error
	writes   int
}

func newFlushWorld(t *testing.T, sandbox, memory bool) *flushWorld {
	t.Helper()
	w := &flushWorld{queueWorld: newIdleWorld(t), mem: newFakeMemory()}
	prefs := preference.New(w.db, filepath.Join(t.TempDir(), "preference-tombstones"))
	w.configure = func(c *Config) {
		c.Sandbox, c.Memory, c.MemoryStore, c.Preferences = sandbox, memory, w.mem, prefs
	}
	w.host.onRequest = func(method string, params json.RawMessage) {
		if method == acp.AgentMethodSessionPrompt && strings.Contains(string(params), "Save with the memory tools") {
			method = "flush"
		}
		w.mu.Lock()
		w.requests = append(w.requests, method)
		on := w.onFlush
		w.mu.Unlock()
		if method == "flush" && on != nil {
			on()
		}
	}
	return w
}

// talk starts the service and runs one turn of the member's.
func (w *flushWorld) talk() {
	w.t.Helper()
	w.start()
	w.until(w.prompt("hello", "k1").ID, protocol.AssistantQueueDone)
}

// write saves a lesson through the member's tool socket, as the agent's
// memory tool does.
func (w *flushWorld) write() {
	var res protocol.AssistantMyMemoryWriteResult
	err := w.call(protocol.MethodAssistantMyMemoryWrite,
		protocol.AssistantMyMemoryWriteParams{Path: "lessons/flushed.md", Kind: "lesson", Body: "kept from the conversation"}, &res)
	w.mu.Lock()
	defer w.mu.Unlock()
	w.writes++
	w.writeErr = err
}

// call calls method through the member's tool socket, as the agent does.
func (w *flushWorld) call(method string, params, result any) error {
	sock := filepath.Join(scheduler.AssistantSocketDir(w.dir, w.member), scheduler.AssistantToolSocket)
	return coordtransport.Call(context.Background(), sock, method, params, result)
}

func (w *flushWorld) flushes() int {
	w.mu.Lock()
	defer w.mu.Unlock()
	n := 0
	for _, r := range w.requests {
		if r == "flush" {
			n++
		}
	}
	return n
}

// notices are the titles of the flush notices in the member's item log.
func (w *flushWorld) notices() []string {
	w.t.Helper()
	var out []string
	path := w.svc.logPath(w.member)
	if _, err := os.Stat(path); errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	for _, it := range items(w.t, path) {
		if it.Kind == acphost.KindNotice && it.Notice != nil && strings.HasPrefix(it.Notice.Title, flushFailed) {
			out = append(out, it.Notice.Title)
		}
	}
	return out
}

func (w *flushWorld) reset() {
	w.t.Helper()
	if _, err := w.svc.Reset(w.t.Context(), w.member); err != nil {
		w.t.Fatal(err)
	}
	if g, err := w.svc.Generation(w.t.Context(), w.member); err != nil || g != 1 {
		w.t.Fatalf("generation after New conversation = %d, %v, want 1", g, err)
	}
}

func (w *flushWorld) stored() *memstore.Entry {
	w.mem.mu.Lock()
	defer w.mem.mu.Unlock()
	for _, quarantined := range []bool{false, true} {
		if e := w.mem.byPath(w.member, memstore.KindLesson, "flushed", quarantined); e != nil {
			return e
		}
	}
	return nil
}

// written is how many writes the agent made and the last one's error.
func (w *flushWorld) written() (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.writes, w.writeErr
}

// puts is how many entries the memory store stored.
func (w *flushWorld) puts() int {
	w.mem.mu.Lock()
	defer w.mem.mu.Unlock()
	return w.mem.puts
}

func TestNewConversationGivesTheAssistantATurnToSaveToMemory(t *testing.T) {
	w := newFlushWorld(t, true, true)
	var origin Origin
	var entry string
	w.onFlush = func() {
		o, e := w.svc.member(w.member).turn()
		w.mu.Lock()
		origin, entry = o, e
		w.mu.Unlock()
		w.write()
	}
	w.talk()
	w.reset()
	if n, err := w.written(); w.flushes() != 1 || n != 1 || err != nil || w.puts() != 1 {
		t.Fatalf("flush prompts = %d, writes %d, write = %v, stored %d, want one flush whose one write passed", w.flushes(), n, err, w.puts())
	}
	w.mu.Lock()
	gotOrigin, gotEntry := origin, entry
	w.mu.Unlock()
	if gotOrigin.Door != protocol.AssistantDoorDashboard || gotEntry != flushEntry {
		t.Fatalf("flush turn = %q from %+v, want the flush entry from the dashboard door", gotEntry, gotOrigin)
	}
	e := w.stored()
	if e == nil || e.SourceKind != memstore.SourceMessage {
		t.Fatalf("stored entry = %+v, want the flush's lesson from its message", e)
	}
	if got := w.sent(); got[len(got)-1] != flushPrompt {
		t.Fatalf("prompts = %q, want the flush prompt last", got)
	}
	if n := w.notices(); len(n) != 0 {
		t.Fatalf("notices after a flush that worked = %q", n)
	}
}

func TestFailedMemoryFlushOpensTheNewConversationWithItsNotice(t *testing.T) {
	t.Run("fails", func(t *testing.T) {
		w := newFlushWorld(t, true, true)
		// Past acphost's 1.5s grace after which a prompt counts as taken,
		// so the turn fails, not the prompt.
		w.host.failPrompts = 2 * time.Second
		w.start()
		w.until(w.prompt("hello", "k1").ID, protocol.AssistantQueueFailed)
		w.reset()
		if n := w.notices(); len(n) != 1 || n[0] != flushFailed+errFlushNotFinished.Error() {
			t.Fatalf("notices = %q, want one saying it did not finish", n)
		}
	})
	t.Run("stopped", func(t *testing.T) {
		w := newFlushWorld(t, true, true)
		// The agent ends the flush turn as stopped at session/cancel.
		w.host.failPrompts = 2 * time.Second
		w.onFlush = func() { go func() { _ = w.svc.Cancel(context.Background(), w.member) }() }
		w.start()
		w.until(w.prompt("hello", "k1").ID, protocol.AssistantQueueFailed)
		w.reset()
		if n := w.notices(); len(n) != 1 || n[0] != flushFailed+errFlushStopped.Error() {
			t.Fatalf("notices = %q, want one saying it was stopped", n)
		}
	})
	t.Run("agent exits", func(t *testing.T) {
		w := newFlushWorld(t, true, true)
		w.onFlush = func() {
			time.Sleep(1700 * time.Millisecond)
			execs := w.host.started()
			_ = execs[len(execs)-1].agentOut.Close()
		}
		w.talk()
		w.reset()
		if n := w.notices(); len(n) != 1 || n[0] != flushFailed+errFlushSessionEnded.Error() {
			t.Fatalf("notices = %q, want one saying the session ended", n)
		}
	})
	t.Run("result unreadable", func(t *testing.T) {
		w := newFlushWorld(t, true, true)
		w.onFlush = func() {
			path := w.svc.logPath(w.member)
			fi, err := os.Stat(path)
			if err != nil {
				t.Error(err)
				return
			}
			if err = os.WriteFile(path, make([]byte, fi.Size()), 0o600); err != nil {
				t.Error(err)
			}
		}
		w.talk()
		w.reset()
		if n := w.notices(); len(n) != 1 || n[0] != flushFailed+errFlushNotFinished.Error() {
			t.Fatalf("notices = %q, want one with the fixed text", n)
		}
	})
	t.Run("times out", func(t *testing.T) {
		w := newFlushWorld(t, true, true)
		cancelled := make(chan struct{})
		var once sync.Once
		onRequest := w.host.onRequest
		w.host.onRequest = func(method string, params json.RawMessage) {
			if method == acp.AgentMethodSessionCancel {
				once.Do(func() { close(cancelled) })
			}
			onRequest(method, params)
		}
		w.onFlush = func() { <-cancelled }
		w.talk()
		fl := w.svc.memoryFlush(w.svc.flushTurn)
		fl.limit = 100 * time.Millisecond
		w.svc.replaced.hooks = nil
		w.svc.OnBeforeContextReplaced(fl.hook)
		w.reset()
		if n := w.notices(); len(n) != 1 || n[0] != flushFailed+errFlushTimedOut.Error() {
			t.Fatalf("notices = %q, want one saying it ran out of time", n)
		}
	})
}

// droppingQueue runs drop as the replacement deletes the member's queue.
type droppingQueue struct {
	Store
	drop func()
}

func (d droppingQueue) DeleteAssistantQueue(ctx context.Context, member domain.MemberID) error {
	d.drop()
	return d.Store.DeleteAssistantQueue(ctx, member)
}

// cancelledOnce is closed at the first session/cancel w's agent receives.
func (w *flushWorld) cancelledOnce() <-chan struct{} {
	cancelled := make(chan struct{})
	var once sync.Once
	onRequest := w.host.onRequest
	w.host.onRequest = func(method string, params json.RawMessage) {
		if method == acp.AgentMethodSessionCancel {
			once.Do(func() { close(cancelled) })
		}
		onRequest(method, params)
	}
	return cancelled
}

// flushWithin replaces the flush hook with one whose turn has limit and
// returns only when the agent ends it; ended reports that it returned.
func (w *flushWorld) flushWithin(limit time.Duration, ended *atomic.Bool) {
	fl := w.svc.memoryFlush(func(ctx context.Context, m *member, prompt string) error {
		defer ended.Store(true)
		return w.svc.flushTurn(context.WithoutCancel(ctx), m, prompt)
	})
	fl.limit = limit
	w.svc.replaced.hooks = nil
	w.svc.OnBeforeContextReplaced(fl.hook)
}

// The flush turn ends before the replacement drops the queue, so a turn
// that ends after the flush's limit leaves the new conversation's queue
// free.
func TestTimedOutMemoryFlushLeavesTheQueueFree(t *testing.T) {
	w := newFlushWorld(t, true, true)
	var ended, endedFirst atomic.Bool
	w.wrap = func(st Store) Store {
		return droppingQueue{Store: st, drop: func() { endedFirst.Store(ended.Load()) }}
	}
	cancelled := w.cancelledOnce()
	w.onFlush = func() {
		<-cancelled
		time.Sleep(500 * time.Millisecond)
	}
	w.talk()
	w.flushWithin(100*time.Millisecond, &ended)
	w.reset()
	if !endedFirst.Load() {
		t.Fatal("the queue was dropped while the flush turn ran")
	}
	w.until(w.prompt("hello again", "k2").ID, protocol.AssistantQueueDone)
}

// Until the replacement ends, the socket serves a flush turn past its
// limit only memory and the guides.
func TestTimedOutFlushTurnReachesOnlyMemoryUntilTheReplacementEnds(t *testing.T) {
	w := newFlushWorld(t, true, true)
	dropping, release := make(chan struct{}), make(chan struct{})
	w.wrap = func(st Store) Store {
		return droppingQueue{Store: st, drop: func() {
			close(dropping)
			<-release
		}}
	}
	cancelled := w.cancelledOnce()
	w.onFlush = func() { <-cancelled }
	w.talk()
	var ended atomic.Bool
	w.flushWithin(100*time.Millisecond, &ended)
	reset := make(chan error, 1)
	go func() {
		_, err := w.svc.Reset(context.Background(), w.member)
		reset <- err
	}()
	<-dropping
	want := func(method string) string { return refuseFlushOther(method).Message }
	viewErr := w.call(protocol.MethodAssistantViewContext, struct{}{}, &protocol.AssistantViewContextResult{})
	listErr := w.call(protocol.MethodRunList, struct{}{}, nil)
	close(release)
	if err := <-reset; err != nil {
		t.Fatal(err)
	}
	if viewErr == nil || !strings.Contains(viewErr.Error(), want(protocol.MethodAssistantViewContext)) {
		t.Fatalf("view context as the queue is dropped = %v, want the flush's refusal", viewErr)
	}
	if listErr == nil || !strings.Contains(listErr.Error(), want(protocol.MethodRunList)) {
		t.Fatalf("run.list as the queue is dropped = %v, want the flush's refusal", listErr)
	}
}

// A memory write of the member's own turn that New conversation finds in
// progress records into the live session, so the flush that waits for it
// still leaves its notice when the session ends before the write's chip.
func TestMemoryFlushNoticeWhenTheSessionEndsAfterTheMembersWrite(t *testing.T) {
	limit := hookLimit
	hookLimit = func(ctx context.Context) (context.Context, context.CancelFunc) {
		return context.WithTimeout(ctx, 5*time.Second)
	}
	t.Cleanup(func() { hookLimit = limit })
	w := newFlushWorld(t, true, true)
	hooking := make(chan struct{})
	reset := make(chan error, 1)
	var once sync.Once
	ending := &endingMemory{fakeMemory: w.mem, after: func() {
		once.Do(func() {
			go func() {
				_, err := w.svc.Reset(context.Background(), w.member)
				reset <- err
			}()
			<-hooking
			// Long enough for the flush to wait for the memory lock.
			time.Sleep(200 * time.Millisecond)
			live := w.svc.member(w.member).live()
			execs := w.host.started()
			_ = execs[len(execs)-1].agentOut.Close()
			select {
			case <-live.acp.Done():
			case <-time.After(5 * time.Second):
			}
		})
	}}
	configure := w.configure
	w.configure = func(c *Config) {
		configure(c)
		c.MemoryStore = ending
	}
	onRequest := w.host.onRequest
	w.host.onRequest = func(method string, params json.RawMessage) {
		if method == acp.AgentMethodSessionPrompt && strings.Contains(string(params), "remember this") {
			w.write()
		}
		onRequest(method, params)
	}
	w.start()
	w.svc.replaced.hooks = append([]func(context.Context, domain.MemberID, ContextReplaceReason) error{
		func(context.Context, domain.MemberID, ContextReplaceReason) error {
			close(hooking)
			return nil
		}}, w.svc.replaced.hooks...)
	w.prompt("remember this", "k1")
	if err := <-reset; err != nil {
		t.Fatal(err)
	}
	if g, err := w.svc.Generation(t.Context(), w.member); err != nil || g != 1 {
		t.Fatalf("generation after New conversation = %d, %v, want 1", g, err)
	}
	if n := w.notices(); len(n) != 1 || n[0] != flushFailed+errFlushSessionEnded.Error() {
		t.Fatalf("notices = %q, want one saying the session ended", n)
	}
	if w.stored() == nil {
		t.Fatal("the write stored before the session ended is gone")
	}
	w.until(w.prompt("hello again", "k2").ID, protocol.AssistantQueueDone)
}

// A server stop ends the service before the transports wait for their
// handlers, so a New conversation held by its flush returns.
func TestServerStopEndsAMemoryFlush(t *testing.T) {
	w := newFlushWorld(t, true, true)
	flushing, stuck := make(chan struct{}), make(chan struct{})
	w.onFlush = func() {
		close(flushing)
		<-stuck
	}
	w.talk()
	t.Cleanup(func() { close(stuck) })
	reset := make(chan error, 1)
	go func() {
		_, err := w.svc.Reset(context.Background(), w.member)
		reset <- err
	}()
	<-flushing
	start := time.Now()
	w.svc.BeginClose()
	select {
	case <-reset:
	case <-time.After(10 * time.Second):
		t.Fatalf("New conversation still runs %s after the stop began", time.Since(start))
	}
	if err := w.svc.Close(); err != nil {
		t.Fatal(err)
	}
}

func TestFlushTurnRaisesNoCard(t *testing.T) {
	for _, rule := range []bool{false, true} {
		w := newFlushWorld(t, true, true)
		var saveErr error
		var cards []protocol.AssistantConfirmation
		w.onFlush = func() {
			ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
			defer cancel()
			sock := filepath.Join(scheduler.AssistantSocketDir(w.dir, w.member), scheduler.AssistantToolSocket)
			err := coordtransport.Call(ctx, sock, protocol.MethodEnvSave, struct{}{}, nil)
			open, cerr := w.svc.openCards(context.Background(), w.member)
			w.mu.Lock()
			saveErr, cards = errors.Join(err, cerr), open
			w.mu.Unlock()
		}
		w.talk()
		if rule {
			if _, err := w.db.AddAssistantRule(t.Context(), w.member, store.AssistantRuleKey{Method: protocol.MethodEnvSave}, "w", "s"); err != nil {
				t.Fatal(err)
			}
		}
		w.reset()
		rules, err := w.db.AssistantRules(t.Context(), w.member)
		if err != nil {
			t.Fatal(err)
		}
		w.mu.Lock()
		gotErr, gotCards := saveErr, cards
		w.mu.Unlock()
		if want := refuseFlushOther(protocol.MethodEnvSave).Message; gotErr == nil || !strings.Contains(gotErr.Error(), want) || len(gotCards) != 0 {
			t.Fatalf("rule %v: env.save = %v, cards %+v; want %q and no card", rule, gotErr, gotCards, want)
		}
		if rule && rules[0].Uses != 0 {
			t.Fatalf("rule used %d times in the flush turn", rules[0].Uses)
		}
	}
}

// endingMemory ends the Assistant's session after each stored entry, before
// its chip is recorded.
type endingMemory struct {
	*fakeMemory
	after func()
}

func (e *endingMemory) PutMemoryEntry(ctx context.Context, member domain.MemberID, w memstore.Write) (memstore.Entry, error) {
	entry, err := e.fakeMemory.PutMemoryEntry(ctx, member, w)
	e.after()
	return entry, err
}

func TestMemoryFlushNoticeWhenTheSessionEndsAfterAWrite(t *testing.T) {
	limit := hookLimit
	hookLimit = func(ctx context.Context) (context.Context, context.CancelFunc) {
		return context.WithTimeout(ctx, 5*time.Second)
	}
	t.Cleanup(func() { hookLimit = limit })
	w := newFlushWorld(t, true, true)
	ending := &endingMemory{fakeMemory: w.mem, after: func() {
		live := w.svc.member(w.member).live()
		execs := w.host.started()
		_ = execs[len(execs)-1].agentOut.Close()
		select {
		case <-live.acp.Done():
		case <-time.After(5 * time.Second):
		}
	}}
	configure := w.configure
	w.configure = func(c *Config) {
		configure(c)
		c.MemoryStore = ending
	}
	w.onFlush = w.write
	w.talk()
	w.reset()
	if n := w.notices(); len(n) != 1 || n[0] != flushFailed+errFlushSessionEnded.Error() {
		t.Fatalf("notices = %q, want one saying the session ended", n)
	}
	if w.stored() == nil {
		t.Fatal("the write stored before the session ended is gone")
	}
}

func TestPromptDuringMemoryFlushIsRefused(t *testing.T) {
	w := newFlushWorld(t, true, true)
	var sendErr error
	var rows []store.AssistantQueueEntry
	w.onFlush = func() {
		sent := make(chan error, 1)
		go func() {
			_, err := w.svc.Prompt(context.Background(), w.member, "sent meanwhile", "k2", nil, Door(protocol.AssistantDoorDashboard))
			sent <- err
		}()
		var err error
		select {
		case err = <-sent:
		case <-time.After(3 * time.Second):
			err = errors.New("no answer within 3s")
		}
		queued, qerr := w.db.AssistantQueue(context.Background(), w.member)
		w.mu.Lock()
		sendErr, rows = errors.Join(err, qerr), queued
		w.mu.Unlock()
	}
	w.talk()
	w.reset()
	w.mu.Lock()
	gotErr, gotRows := sendErr, rows
	w.mu.Unlock()
	if !errors.Is(gotErr, errNewConversationStarting) {
		t.Fatalf("prompt during the flush = %v, want %q", gotErr, errNewConversationStarting.Message)
	}
	if slices.ContainsFunc(gotRows, func(r store.AssistantQueueEntry) bool { return r.Key == "k2" }) {
		t.Fatalf("queue during the flush = %+v, want no row for the refused prompt", gotRows)
	}
	e := w.until(w.prompt("sent meanwhile", "k2").ID, protocol.AssistantQueueDone)
	after, err := w.db.AssistantQueue(t.Context(), w.member)
	if err != nil {
		t.Fatal(err)
	}
	if i := slices.IndexFunc(after, func(r store.AssistantQueueEntry) bool { return r.ID == e.ID }); i < 0 || after[i].Generation != 1 {
		t.Fatalf("queue after the replacement = %+v, want the prompt in the new conversation", after)
	}
}

func TestMemoryFlushStopsTheRunningTurnFirst(t *testing.T) {
	w := newFlushWorld(t, true, true)
	var stoppedFirst bool
	w.onFlush = func() {
		items, err := w.svc.member(w.member).live().acp.Log().ReadBefore(math.MaxInt64, 0)
		ended := err == nil && slices.ContainsFunc(items, func(it acphost.Item) bool {
			return it.Kind == acphost.KindTurnEnd && it.StopReason == string(acp.StopReasonCancelled)
		})
		w.mu.Lock()
		stoppedFirst = ended
		w.mu.Unlock()
		w.write()
	}
	w.start()
	w.prompt(acpmock.PromptWait, "k1")
	w.eventually("the turn runs", func() bool {
		live := w.svc.member(w.member).live()
		return live != nil && live.acp.State().TurnInFlight
	})
	w.reset()
	w.mu.Lock()
	requests, ended := slices.Clone(w.requests), stoppedFirst
	w.mu.Unlock()
	cancel, flush := slices.Index(requests, acp.AgentMethodSessionCancel), slices.Index(requests, "flush")
	if n, err := w.written(); cancel < 0 || flush < cancel || !ended || n != 1 || err != nil || w.puts() != 1 {
		t.Fatalf("requests = %v, stopped turn ended first %v, writes %d, write = %v, stored %d; want the turn ended before the flush and its one write stored",
			requests, ended, n, err, w.puts())
	}
}

func TestAgentSwitchGivesTheAssistantATurnToSaveToMemory(t *testing.T) {
	w := newFlushWorld(t, true, true)
	w.caller = twoAgents{}
	w.onFlush = w.write
	w.talk()
	if live, err := w.svc.ensure(t.Context(), w.member, "codex"); err != nil || live == nil {
		t.Fatalf("start codex = %v, %v", live, err)
	}
	if _, err := w.written(); w.flushes() != 1 || err != nil || w.stored() == nil {
		t.Fatalf("flush prompts = %d, write = %v, want one flush whose lesson is stored", w.flushes(), err)
	}
}

func TestFlushTurnReadsNoViewContext(t *testing.T) {
	w := newFlushWorld(t, true, true)
	view := func() (protocol.AssistantViewContextResult, error) {
		w.svc.member(w.member).holdView(&protocol.AssistantViewContext{Route: protocol.AssistantViewEntry{Name: "run", RunID: "run-1"}},
			viewFromPrompt, time.Now())
		var res protocol.AssistantViewContextResult
		err := w.call(protocol.MethodAssistantViewContext, struct{}{}, &res)
		return res, err
	}
	var personRes protocol.AssistantViewContextResult
	var personErr, flushErr error
	onRequest := w.host.onRequest
	w.host.onRequest = func(method string, params json.RawMessage) {
		if method == acp.AgentMethodSessionPrompt && strings.Contains(string(params), "where am I") {
			res, err := view()
			w.mu.Lock()
			personRes, personErr = res, err
			w.mu.Unlock()
		}
		onRequest(method, params)
	}
	w.onFlush = func() {
		_, err := view()
		w.mu.Lock()
		flushErr = err
		w.mu.Unlock()
	}
	w.start()
	w.until(w.prompt("where am I", "k1").ID, protocol.AssistantQueueDone)
	w.reset()
	w.mu.Lock()
	defer w.mu.Unlock()
	if personErr != nil || personRes.ViewContext == nil || personRes.ViewContext.Route.RunID != "run-1" {
		t.Fatalf("view context in the member's turn = %+v, %v, want run-1", personRes, personErr)
	}
	if want := refuseFlushOther(protocol.MethodAssistantViewContext).Message; flushErr == nil || !strings.Contains(flushErr.Error(), want) {
		t.Fatalf("view context in the flush turn = %v, want %q", flushErr, want)
	}
}

func TestNoMemoryFlush(t *testing.T) {
	for _, c := range []struct {
		name            string
		sandbox, memory bool
		temporary       bool
	}{
		{name: "sandbox off", memory: true},
		{name: "memory off", sandbox: true},
		{name: "temporary conversation", sandbox: true, memory: true, temporary: true},
	} {
		t.Run(c.name, func(t *testing.T) {
			w := newFlushWorld(t, c.sandbox, c.memory)
			var replacing atomic.Bool
			w.wrap = func(st Store) Store {
				return droppingQueue{Store: st, drop: func() { replacing.Store(w.svc.member(w.member).replacing.Load()) }}
			}
			w.onFlush = w.write
			w.talk()
			if c.temporary {
				if err := w.db.SetAssistantTemporary(t.Context(), w.member, true); err != nil {
					t.Fatal(err)
				}
			}
			before := len(w.sent())
			w.reset()
			if n, _ := w.written(); w.flushes() != 0 || n != 0 || len(w.sent()) != before || len(w.notices()) != 0 {
				t.Fatalf("flush prompts %d, writes %d, prompts %q, notices %q: want none", w.flushes(), n, w.sent(), w.notices())
			}
			if c.temporary {
				return
			}
			if replacing.Load() {
				t.Fatal("the replacement refused prompts and other tools")
			}
			if hooks, refused := len(w.svc.replaced.hooks), w.svc.toolServer(w.svc.member(w.member)).Refused; hooks != 0 || refused != nil {
				t.Fatalf("%d hooks before a replacement, tool refusals set %v: want none", hooks, refused != nil)
			}
		})
	}
}
