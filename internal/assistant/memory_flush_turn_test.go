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

	acp "github.com/coder/acp-go-sdk"

	"github.com/3xDevOps/cloudfield/internal/acphost"
	"github.com/3xDevOps/cloudfield/internal/acphost/acpmock"
	"github.com/3xDevOps/cloudfield/internal/coordtransport"
	"github.com/3xDevOps/cloudfield/internal/memstore"
	"github.com/3xDevOps/cloudfield/internal/preference"
	"github.com/3xDevOps/cloudfield/internal/protocol"
	"github.com/3xDevOps/cloudfield/internal/scheduler"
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

func TestNewConversationGivesTheAssistantATurnToSaveToMemory(t *testing.T) {
	w := newFlushWorld(t, true, true)
	w.onFlush = w.write
	w.talk()
	w.reset()
	if n, err := w.written(); w.flushes() != 1 || n != 1 || err != nil {
		t.Fatalf("flush prompts = %d, writes %d, write = %v, want one flush whose write passed", w.flushes(), n, err)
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
		if n := w.notices(); len(n) != 1 || !strings.Contains(n[0], "Prompt failed: ") || !strings.Contains(n[0], "the model is overloaded") {
			t.Fatalf("notices = %q, want one naming the agent's error", n)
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
		if n := w.notices(); len(n) != 1 || n[0] != flushFailed+errSessionEndedInTurn.Error() {
			t.Fatalf("notices = %q, want one saying the session ended", n)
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
		if n := w.notices(); len(n) != 1 || !strings.Contains(n[0], "stopped after 100ms") {
			t.Fatalf("notices = %q, want one naming the limit", n)
		}
	})
}

func TestMemoryFlushStopsTheRunningTurnFirst(t *testing.T) {
	w := newFlushWorld(t, true, true)
	w.onFlush = w.write
	w.start()
	w.prompt(acpmock.PromptWait, "k1")
	w.eventually("the turn runs", func() bool {
		live := w.svc.member(w.member).live()
		return live != nil && live.acp.State().TurnInFlight
	})
	w.reset()
	w.mu.Lock()
	requests := slices.Clone(w.requests)
	w.mu.Unlock()
	cancel, flush := slices.Index(requests, acp.AgentMethodSessionCancel), slices.Index(requests, "flush")
	if _, err := w.written(); cancel < 0 || flush < cancel || err != nil {
		t.Fatalf("requests = %v, write = %v, want the turn cancelled before the flush and its write passed", requests, err)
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
		})
	}
}
