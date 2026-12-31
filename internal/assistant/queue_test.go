package assistant

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/cloudfield-ai/cloudfield/internal/acphost/acpmock"
	"github.com/cloudfield-ai/cloudfield/internal/assistant/tools"
	"github.com/cloudfield-ai/cloudfield/internal/coordtransport"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/runtime"
	"github.com/cloudfield-ai/cloudfield/internal/scheduler"
	"github.com/cloudfield-ai/cloudfield/internal/store"
	"github.com/cloudfield-ai/cloudfield/internal/store/storetest"
)

// queueWorld is a member's assistant over a real store, its adapters mock
// agents a mockHost starts as the scheduler starts adapters.
type queueWorld struct {
	t      *testing.T
	dir    string
	db     *store.DB
	member domain.MemberID
	svc    *Service
	host   *mockHost
	// from is the first of host's adapters the service started.
	from int
	// crash ends the service as a server that stops at once does.
	crash func()
	// wrap, when set before boot, stands between the service and db.
	wrap func(Store) Store
	// configure, when set before boot, changes the service's config.
	configure func(*Config)
	// caller, when set before boot, answers the service's calls in place
	// of agentLister.
	caller tools.Caller
	// access is the server's assistant-access option.
	access bool
	// actions is the server's assistant-actions option.
	actions bool
}

func newQueueWorld(t *testing.T) *queueWorld {
	t.Helper()
	w := newIdleWorld(t)
	w.start()
	return w
}

// newIdleWorld is a queueWorld whose service has not started yet.
func newIdleWorld(t *testing.T) *queueWorld {
	return newIdleWorldWithStore(t, storetest.Open)
}

func newIdleWorldWithStore(t *testing.T, open func(string) (*store.DB, error)) *queueWorld {
	t.Helper()
	// The tool socket's path must fit in a sockaddr_un.
	dir, err := os.MkdirTemp("", "queue-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	w := &queueWorld{t: t, dir: dir, host: &mockHost{}}
	db, err := open(filepath.Join(t.TempDir(), "cloudfield.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	ada := &domain.Member{DisplayName: "Ada", TailnetLogin: "ada@example.com", Color: "#3cb44b", Role: domain.RoleCollaborator}
	if err = db.CreateMember(t.Context(), ada); err != nil {
		t.Fatal(err)
	}
	w.db, w.member = db, ada.ID
	return w
}

// start starts the service as a server start does, with a fresh agent.
func (w *queueWorld) start() {
	w.t.Helper()
	w.boot()
	if live, err := w.svc.ensure(w.t.Context(), w.member, "claude"); err != nil || live == nil {
		w.t.Fatalf("start the assistant = %v, %v", live, err)
	}
}

// boot starts the service as a server start does, and starts no agent.
func (w *queueWorld) boot() {
	w.t.Helper()
	w.from = len(w.host.started())
	var st Store = w.db
	if w.wrap != nil {
		st = w.wrap(st)
	}
	var caller tools.Caller = agentLister{}
	if w.caller != nil {
		caller = w.caller
	}
	cfg := Config{Dir: w.dir, Store: st, Host: w.host,
		Caller: func(domain.MemberID) tools.Caller { return caller }, Access: w.access, Actions: w.actions}
	if w.configure != nil {
		w.configure(&cfg)
	}
	svc := New(cfg)
	w.svc = svc
	w.crash = func() {
		svc.mu.Lock()
		svc.closing = true
		svc.mu.Unlock()
		svc.cancel()
		for _, e := range w.host.started() {
			_, _ = e.Stop(context.Background(), 0)
		}
		svc.wg.Wait()
	}
	w.t.Cleanup(w.crash)
	// Resume first, as the server does: a started adapter's idle report
	// would send a waiting entry before Resume marks the lost turns.
	if err := svc.Resume(w.t.Context()); err != nil {
		w.t.Fatal(err)
	}
}

// agentLister lists Claude Code as the member's agent, and two of its
// models.
type agentLister struct{}

func (agentLister) Call(_ context.Context, method string, _ json.RawMessage) (json.RawMessage, *protocol.Error) {
	if method == protocol.MethodAgentList {
		return json.RawMessage(`{"agents":[{"name":"claude","display_name":"Claude Code"}]}`), nil
	}
	if method == protocol.MethodAgentModels {
		return json.RawMessage(`{"models":[{"id":"opus","name":"Opus 5.5"},{"id":"sonnet","name":"Sonnet 5.5"}],"source":"agent"}`), nil
	}
	return json.RawMessage(`{}`), nil
}

// mockHost starts each adapter as a mock agent in process.
type mockHost struct {
	fakeHost
	mu    sync.Mutex
	execs []*mockExec
	// hold, when set, runs before each adapter starts.
	hold func()
	// prepared counts the containers asked for the next start. running
	// and ready model the container the adapters run in and the one kept
	// ready: a start takes the ready one, and StopAssistantContainers
	// destroys both.
	prepared       int
	running, ready bool
	// lastModel is the model last set on any adapter, which a loaded
	// session reports.
	lastModel atomic.Pointer[string]
	// holdSetOption, when set, keeps the options of adapters started after
	// unanswered until it is closed.
	holdSetOption chan struct{}
	// removeErr, when set, is what every adapter's Stop and Status return
	// once StopAssistantContainers removed its container, which ends the
	// adapter too: the runtime forgets an exec with its container.
	// keepRecord keeps the container's record and the adapter's connection
	// instead, as a stopped VM keeps its record.
	removeErr  error
	keepRecord bool
	removed    bool
	// launch, when set, is what AssistantAdapter returns.
	launch *scheduler.AssistantLaunch
	// onRequest, when set, gets each request an adapter receives.
	onRequest func(method string, params json.RawMessage)
	// install makes each start install the adapter first. startErr, when
	// set, refuses each start before it makes a container.
	install  bool
	startErr error
	// created counts the execs created, started or not.
	created int
	// sessions gives each adapter a session id of its own.
	sessions bool
	// removals counts StopAssistantContainers calls; removing, when set,
	// runs in each before it removes anything.
	removals int
	removing func(context.Context) error
	// write, when set, runs before each write to an adapter, and its error
	// fails the write.
	write func(p []byte) error
	// attaching, when set, runs in each adapter's Attachment.
	attaching func(*mockExec)
	// titled, when set, answers each RecordAssistantTitle.
	titled func(agent, sessionID string) error
	// failPrompts, when set, makes each adapter fail every prompt after it.
	failPrompts time.Duration
}

func (h *mockHost) RecordAssistantTitle(_ domain.MemberID, agent, sessionID string) error {
	h.mu.Lock()
	titled := h.titled
	h.mu.Unlock()
	if titled == nil {
		return nil
	}
	return titled(agent, sessionID)
}

func (h *mockHost) AssistantContainerRemoved(context.Context, runtime.ID) (bool, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.removed, nil
}

func (h *mockHost) PrepareAssistantContainer(context.Context, domain.MemberID) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.prepared++
	h.ready = true
	return nil
}

func (h *mockHost) StopAssistantContainers(ctx context.Context, _ domain.MemberID) error {
	h.mu.Lock()
	h.removals++
	removing := h.removing
	h.mu.Unlock()
	if removing != nil {
		if err := removing(ctx); err != nil {
			return err
		}
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	h.running, h.ready, h.removed = false, false, !h.keepRecord
	if h.removeErr != nil {
		for _, e := range h.execs {
			if !e.gone.Load() {
				e.goneErr = h.removeErr
				e.gone.Store(true)
			}
			if !h.keepRecord {
				_ = e.agentOut.Close()
				_ = e.agentIn.Close()
			}
		}
	}
	return nil
}

func (h *mockHost) containers() (running, ready bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.running, h.ready
}

func (h *mockHost) preparedCount() int {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.prepared
}

func (h *mockHost) AssistantAdapter(string) (scheduler.AssistantLaunch, error) {
	if h.launch != nil {
		return *h.launch, nil
	}
	return scheduler.AssistantLaunch{Argv: []string{"acpmock"}, Mode: "auto"}, nil
}

func (*mockHost) AssistantLoginFound(domain.MemberID, string) (bool, error) { return true, nil }

func (h *mockHost) StartAssistantExec(_ context.Context, _ domain.MemberID, _, model string, spec runtime.ExecSpec, installing func()) (runtime.ManagedExec, error) {
	h.mu.Lock()
	hold, holdSetOption, install, startErr := h.hold, h.holdSetOption, h.install, h.startErr
	sessions, write, attaching, failPrompts := h.sessions, h.write, h.attaching, h.failPrompts
	h.mu.Unlock()
	if startErr != nil {
		return nil, startErr
	}
	if hold != nil {
		hold()
	}
	if install {
		installing()
	}
	fix, err := acpmock.Load("claude")
	if err != nil {
		return nil, err
	}
	fix.LastModel, fix.HoldSetOption, fix.OnRequest, fix.FailPromptsAfter = &h.lastModel, holdSetOption, h.onRequest, failPrompts
	agentIn, hostOut := io.Pipe()
	hostIn, agentOut := io.Pipe()
	e := &mockExec{agent: acpmock.New(fix), stdin: hostOut, stdout: hostIn, agentIn: agentIn, agentOut: agentOut, done: make(chan struct{}),
		identity: runtime.ExecIdentity{ContainerID: "c", ExecID: spec.CreationKey, CreationKey: spec.CreationKey, ClaimToken: "t"}}
	e.sessionID, e.write, e.model, e.attaching = fix.SessionID(), write, model, attaching
	if sessions {
		e.sessionID = uuid.NewString()
		if fix.SessionNew, err = json.Marshal(map[string]string{"sessionId": e.sessionID}); err != nil {
			return nil, err
		}
		e.agent = acpmock.New(fix)
	}
	h.mu.Lock()
	h.created++
	h.mu.Unlock()
	if spec.Created != nil {
		if err = spec.Created(e.identity); err != nil {
			return nil, err
		}
	}
	go func() {
		e.agent.Serve(agentIn, agentOut)
		_ = agentOut.Close()
		close(e.done)
	}()
	h.mu.Lock()
	h.execs = append(h.execs, e)
	h.running, h.ready, h.removed = true, false, false
	h.mu.Unlock()
	return e, nil
}

func (h *mockHost) started() []*mockExec {
	h.mu.Lock()
	defer h.mu.Unlock()
	return slices.Clone(h.execs)
}

type mockExec struct {
	identity  runtime.ExecIdentity
	sessionID string
	write     func(p []byte) error
	// model is the model the adapter was started on.
	model    string
	agent    *acpmock.Agent
	stdin    *io.PipeWriter
	stdout   *io.PipeReader
	agentIn  *io.PipeReader
	agentOut *io.PipeWriter
	done     chan struct{}
	// goneErr is what Stop and Status return once gone is set. It is
	// written once, before gone, so they read it without h.mu.
	goneErr error
	gone    atomic.Bool
	// stopErr, when set, is what Stop returns, leaving the adapter running.
	stopErr error
	// attaching, when set, runs in Attachment, which answers nil once the
	// adapter is detached, as the runtimes' do. detaches counts Detach calls.
	attaching func(*mockExec)
	detached  atomic.Bool
	detaches  atomic.Int32
}

func (e *mockExec) Identity() runtime.ExecIdentity { return e.identity }
func (e *mockExec) Attachment() runtime.Attachment {
	if e.attaching != nil {
		e.attaching(e)
	}
	if e.detached.Load() {
		return nil
	}
	return e
}
func (e *mockExec) Stdin() io.WriteCloser {
	if e.write != nil {
		return gatedStdin{e.stdin, e.write}
	}
	return e.stdin
}
func (e *mockExec) Stdout() io.Reader                        { return e.stdout }
func (e *mockExec) Stderr() io.Reader                        { return strings.NewReader("") }
func (e *mockExec) Resize(context.Context, uint, uint) error { return errors.New("no terminal") }
func (e *mockExec) Close() error                             { return nil }
func (e *mockExec) Detach() error {
	e.detaches.Add(1)
	e.detached.Store(true)
	return nil
}

type gatedStdin struct {
	io.WriteCloser
	before func(p []byte) error
}

func (g gatedStdin) Write(p []byte) (int, error) {
	if err := g.before(p); err != nil {
		return 0, err
	}
	return g.WriteCloser.Write(p)
}

func (e *mockExec) Status(context.Context) (runtime.ExecState, error) {
	if e.gone.Load() {
		return runtime.ExecState{}, e.goneErr
	}
	if e.stopErr != nil {
		return runtime.ExecState{Running: true}, nil
	}
	select {
	case <-e.done:
		return runtime.ExecState{Exited: true}, nil
	default:
		return runtime.ExecState{Running: true}, nil
	}
}

func (e *mockExec) stopped() bool {
	select {
	case <-e.done:
		return true
	default:
		return false
	}
}

func (e *mockExec) Wait(ctx context.Context) (runtime.ExitStatus, error) {
	select {
	case <-e.done:
		return runtime.ExitStatus{}, nil
	case <-ctx.Done():
		return runtime.ExitStatus{}, ctx.Err()
	}
}

func (e *mockExec) Stop(ctx context.Context, _ time.Duration) (runtime.ExitStatus, error) {
	if e.gone.Load() {
		return runtime.ExitStatus{}, e.goneErr
	}
	if e.stopErr != nil {
		return runtime.ExitStatus{}, e.stopErr
	}
	_ = e.agentOut.Close()
	_ = e.agentIn.Close()
	return e.Wait(ctx)
}

func (w *queueWorld) prompt(text, key string) Entry {
	w.t.Helper()
	e, err := w.svc.Prompt(w.t.Context(), w.member, text, key, nil, Door(protocol.AssistantDoorPhone))
	if err != nil {
		w.t.Fatalf("prompt %q: %v", text, err)
	}
	return e
}

// until waits for entry id to reach state.
func (w *queueWorld) until(id, state string) Entry {
	w.t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for {
		e, err := w.svc.Entry(w.t.Context(), w.member, id)
		if err != nil {
			w.t.Fatal(err)
		}
		if e.State == state {
			return e
		}
		if time.Now().After(deadline) {
			w.t.Fatalf("entry %s is %s (%s), want %s", id, e.State, e.Error, state)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func (w *queueWorld) sent() []string {
	var out []string
	var prompts []json.RawMessage
	for _, e := range w.host.started()[w.from:] {
		prompts = append(prompts, e.agent.Prompts()...)
	}
	for _, raw := range prompts {
		var blocks []struct {
			Text string `json:"text"`
		}
		if err := json.Unmarshal(raw, &blocks); err == nil && len(blocks) > 0 {
			out = append(out, blocks[0].Text)
		}
	}
	return out
}

func TestQueueRunsPromptsInOrderWithinItsCap(t *testing.T) {
	w := newQueueWorld(t)
	running := w.prompt(acpmock.PromptWait, "k0")
	if running.State != protocol.AssistantQueueRunning || running.Origin.Door != protocol.AssistantDoorPhone || !strings.HasPrefix(running.ID, "turn-") {
		t.Fatalf("first prompt = %+v, want it running from the phone", running)
	}
	one := w.prompt("run echo one", "k1")
	if one.State != protocol.AssistantQueueQueued {
		t.Fatalf("prompt during a turn = %+v, want it queued", one)
	}
	if again := w.prompt("run echo one", "k1"); again.ID != one.ID {
		t.Fatalf("re-sent key = %s, want the entry it made, %s", again.ID, one.ID)
	}
	gone := w.prompt("run echo gone", "k2")
	var last Entry
	for _, key := range []string{"k3", "k4", "k5"} {
		last = w.prompt("run echo "+key, key)
	}
	if _, err := w.svc.Prompt(t.Context(), w.member, "run echo six", "k6", nil, Door("")); !errors.Is(err, ErrQueueFull) ||
		err.Error() != "assistant: 5 prompts are already queued; wait or remove one" {
		t.Fatalf("sixth queued prompt = %v, want the queue full", err)
	}
	if err := w.svc.RemoveQueued(t.Context(), w.member, gone.ID); err != nil {
		t.Fatal(err)
	}
	if again := w.prompt("run echo gone", "k2"); again.ID != gone.ID || again.State != protocol.AssistantQueueRemoved {
		t.Fatalf("re-sent key of a removed prompt = %+v, want its removed entry", again)
	}
	if err := w.svc.RemoveQueued(t.Context(), w.member, gone.ID); !errors.Is(err, ErrNoEntry) {
		t.Fatalf("second removal = %v, want ErrNoEntry", err)
	}
	if err := w.svc.RemoveQueued(t.Context(), w.member, running.ID); !errors.Is(err, ErrNoEntry) {
		t.Fatalf("removing the running prompt = %v, want ErrNoEntry", err)
	}
	st, err := w.svc.queueOf(t.Context(), w.member, 0)
	if err != nil || len(st) != 5 || st[0].ID != running.ID || st[1].ID != one.ID {
		t.Fatalf("queue = %+v, %v, want the running prompt, then four waiting", st, err)
	}

	if err := w.svc.Cancel(t.Context(), w.member); err != nil {
		t.Fatal(err)
	}
	if e := w.until(running.ID, protocol.AssistantQueueFailed); e.Error != "you stopped this turn" {
		t.Fatalf("stopped turn = %+v", e)
	}
	if again := w.prompt(acpmock.PromptWait, "k0"); again.ID != running.ID {
		t.Fatalf("re-sent key of the stopped turn = %+v, want its entry, not a new turn", again)
	}
	done := w.until(one.ID, protocol.AssistantQueueDone)
	if done.Reply != "one\n" || done.MessageID == "" {
		t.Fatalf("queued turn = %+v, want its reply and prompt message", done)
	}
	w.until(last.ID, protocol.AssistantQueueDone)
	if got := w.sent(); !slices.Equal(got, []string{acpmock.PromptWait, "run echo one", "run echo k3", "run echo k4", "run echo k5"}) {
		t.Fatalf("prompts the agent got = %q, want them in order without the removed one", got)
	}
}

func TestQueueMarksATurnARestartLostInterruptedAndRunsTheRest(t *testing.T) {
	w := newQueueWorld(t)
	lost := w.prompt(acpmock.PromptWait, "k0")
	after := w.prompt("run echo after", "k1")
	w.crash()
	w.start()
	if e := w.until(lost.ID, protocol.AssistantQueueInterrupted); e.Error != restartedWhileTurnRan {
		t.Fatalf("turn a restart lost = %+v", e)
	}
	if e := w.until(after.ID, protocol.AssistantQueueDone); e.Reply != "after\n" {
		t.Fatalf("waiting prompt after a restart = %+v, want it run", e)
	}
	if got := w.sent(); !slices.Equal(got, []string{"run echo after"}) {
		t.Fatalf("prompts the new agent got = %q, want only the waiting one", got)
	}
	if again := w.prompt(acpmock.PromptWait, "k0"); again.ID != lost.ID || again.State != protocol.AssistantQueueInterrupted {
		t.Fatalf("re-sent key of the lost turn = %+v, want its interrupted entry", again)
	}
}

func TestQueueRecordsTheCardsATurnRaised(t *testing.T) {
	w := newQueueWorld(t)
	running := w.prompt(acpmock.PromptWait, "k0")
	m := w.svc.member(w.member)
	done := make(chan error, 1)
	go func() {
		done <- w.svc.approver(m)(t.Context(), protocol.AssistantConfirmation{Method: protocol.MethodRunKill, Summary: "Stop session r1"})
	}()
	c := pendingCards(t, w.svc, m)[0]
	if c.Origin.Door != protocol.AssistantDoorPhone {
		t.Fatalf("card = %+v, want the phone turn's origin", c)
	}
	if err := w.svc.Confirm(t.Context(), w.member, c.ID, false); err != nil {
		t.Fatal(err)
	}
	if err := wait(t, done); !errors.Is(err, errDeclined) {
		t.Fatalf("declined card = %v", err)
	}
	if e, err := w.svc.Entry(t.Context(), w.member, running.ID); err != nil || !slices.Equal(e.Cards, []string{c.ID}) {
		t.Fatalf("entry = %+v, %v, want its card", e, err)
	}
}

func TestDoorNamesOnlyCloudfieldClients(t *testing.T) {
	for door, want := range map[string]string{"phone": "phone", "desktop": "desktop", "": "dashboard", "connector": "dashboard", "connector:ChatGPT con-1": "dashboard"} {
		if got := Door(door); got.Door != want || got.parks() || got.Grant != "" {
			t.Errorf("Door(%q) = %+v, want %s", door, got, want)
		}
	}
}

func TestQueueEndsWithItsConversation(t *testing.T) {
	w := newQueueWorld(t)
	m := w.svc.member(w.member)
	if _, err := w.db.ResetAssistantSession(t.Context(), w.member); err != nil {
		t.Fatal(err)
	}
	// What a prompt that read the conversation before a reset leaves.
	stale, _, err := w.db.EnqueueAssistantPrompt(t.Context(), &store.AssistantQueueEntry{ID: "turn-stale", MemberID: w.member, Generation: 0,
		Key: "k0", Text: "run echo stale", Origin: `{"door":"dashboard"}`}, maxQueued)
	if err != nil {
		t.Fatal(err)
	}
	if err = w.svc.advance(t.Context(), m, ""); err != nil {
		t.Fatal(err)
	}
	if e := w.until(stale.ID, protocol.AssistantQueueRemoved); e.Error != errQueueReset.Error() {
		t.Fatalf("prompt of an earlier conversation = %+v", e)
	}
	if got := w.sent(); len(got) != 0 {
		t.Fatalf("prompts the agent got = %q, want none", got)
	}
}

// holdsQueueRead holds the first read of the waiting prompts once armed,
// as advance makes it after it read the conversation, until released.
type holdsQueueRead struct {
	Store
	armed   atomic.Bool
	held    chan struct{}
	release chan struct{}
}

func (h *holdsQueueRead) AssistantQueue(ctx context.Context, member domain.MemberID, states ...string) ([]store.AssistantQueueEntry, error) {
	if slices.Equal(states, []string{protocol.AssistantQueueQueued}) && h.armed.CompareAndSwap(true, false) {
		close(h.held)
		<-h.release
	}
	return h.Store.AssistantQueue(ctx, member, states...)
}

func TestAPromptSentAfterNewConversationIsNotRemoved(t *testing.T) {
	w := newIdleWorld(t)
	h := &holdsQueueRead{held: make(chan struct{}), release: make(chan struct{})}
	w.wrap = func(st Store) Store { h.Store = st; return h }
	w.start()
	m := w.svc.member(w.member)
	h.armed.Store(true)
	advanced := make(chan error, 1)
	go func() { advanced <- w.svc.advance(t.Context(), m, "") }()
	<-h.held
	if _, err := w.svc.Reset(t.Context(), w.member); err != nil {
		t.Fatal(err)
	}
	after, err := w.svc.enqueue(t.Context(), m, "run echo after", "k0", nil, Door(protocol.AssistantDoorPhone), "")
	if err != nil {
		t.Fatal(err)
	}
	close(h.release)
	if err = wait(t, advanced); err != nil {
		t.Fatal(err)
	}
	if e := w.until(after.ID, protocol.AssistantQueueDone); e.Reply != "after\n" {
		t.Fatalf("prompt sent after New conversation = %+v, want it run", e)
	}
	if got := w.sent(); !slices.Equal(got, []string{"run echo after"}) {
		t.Fatalf("prompts the agent got = %q, want the one sent after New conversation", got)
	}
}

func TestQueueLeavesAPromptQueuedWhenTheServiceCloses(t *testing.T) {
	w := newQueueWorld(t)
	m := w.svc.member(w.member)
	held, _, err := w.db.EnqueueAssistantPrompt(t.Context(), &store.AssistantQueueEntry{ID: "turn-held", MemberID: w.member,
		Key: "k0", Text: "run echo later", Origin: `{"door":"dashboard"}`}, maxQueued)
	if err != nil {
		t.Fatal(err)
	}
	w.svc.cancel()
	_ = w.svc.advance(t.Context(), m, "")
	if e := w.until(held.ID, protocol.AssistantQueueQueued); e.Error != "" {
		t.Fatalf("prompt the closing service did not send = %+v, want it still queued", e)
	}
}

// TestAConnectorTurnLeavesNoOriginBehind: once a turn ends, a call is decided
// with no origin.
func TestAConnectorTurnLeavesNoOriginBehind(t *testing.T) {
	w := newQueueWorld(t)
	m := w.svc.member(w.member)
	e, err := w.svc.Prompt(t.Context(), w.member, "run echo hi", "k0", nil, ConnectorOrigin("ChatGPT", "con-1", "grant-1", []string{"write"}))
	if err != nil {
		t.Fatal(err)
	}
	if got := w.until(e.ID, protocol.AssistantQueueDone); got.Origin.Grant != "grant-1" || got.Reply != "hi\n" {
		t.Fatalf("connector turn = %+v", got)
	}
	// The entry is stored as done before endEntry clears the member's origin.
	deadline := time.Now().Add(10 * time.Second)
	for {
		origin, entry := m.turn()
		if origin.Door == "" && origin.Grant == "" && entry == "" {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("origin after the connector turn ended = %+v, %q, want none", origin, entry)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func TestNewConversationDeletesTheQueue(t *testing.T) {
	w := newQueueWorld(t)
	running := w.prompt(acpmock.PromptWait, "k0")
	queued := w.prompt("run echo later", "k1")
	m := w.svc.member(w.member)
	m.op.Lock()
	err := w.svc.dropQueue(t.Context(), m)
	m.op.Unlock()
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{running.ID, queued.ID} {
		if _, err := w.svc.Entry(t.Context(), w.member, id); !errors.Is(err, ErrNoEntry) {
			t.Fatalf("entry %s after New conversation = %v, want it deleted with its text", id, err)
		}
	}
}

func TestARemovedPromptKeepsItsKey(t *testing.T) {
	w := newQueueWorld(t)
	w.prompt(acpmock.PromptWait, "k0")
	gone := w.prompt("run echo gone", "k1")
	if err := w.svc.RemoveQueued(t.Context(), w.member, gone.ID); err != nil {
		t.Fatal(err)
	}
	held, created, err := w.db.EnqueueAssistantPrompt(t.Context(), &store.AssistantQueueEntry{ID: "turn-again", MemberID: w.member, Key: "k1",
		Text: "run echo gone", Origin: `{"door":"dashboard"}`}, maxQueued)
	if err != nil || created || held.ID != gone.ID {
		t.Fatalf("the removed prompt's key after a restart = %+v, %v, %v, want its removed entry", held, created, err)
	}
}

func TestAFailedPromptAndItsRetryCanBothBeDismissed(t *testing.T) {
	w := newQueueWorld(t)
	add := func(id string) {
		t.Helper()
		if _, created, err := w.db.EnqueueAssistantPrompt(t.Context(), &store.AssistantQueueEntry{ID: id, MemberID: w.member, Key: "k1",
			Text: "deploy status?", Origin: `{"door":"dashboard"}`}, maxQueued); err != nil || !created {
			t.Fatalf("enqueue %s = %v, %v", id, created, err)
		}
		for _, to := range []string{protocol.AssistantQueueRunning, protocol.AssistantQueueFailed} {
			from := map[string]string{protocol.AssistantQueueRunning: protocol.AssistantQueueQueued, protocol.AssistantQueueFailed: protocol.AssistantQueueRunning}[to]
			if ok, err := w.db.MoveAssistantQueueEntry(t.Context(), w.member, id, []string{from}, store.AssistantQueueMove{State: to, Error: "no agent"}); err != nil || !ok {
				t.Fatalf("move %s to %s = %v, %v", id, to, ok, err)
			}
		}
	}
	add("turn-first")
	add("turn-retry")
	for _, id := range []string{"turn-first", "turn-retry"} {
		if err := w.svc.RemoveQueued(t.Context(), w.member, id); err != nil {
			t.Fatalf("dismiss %s = %v", id, err)
		}
	}
}

func TestAnEntryListsEachCardOnce(t *testing.T) {
	w := newQueueWorld(t)
	e := w.prompt(acpmock.PromptWait, "k0")
	for range 2 {
		if err := w.db.AddAssistantQueueCard(t.Context(), w.member, e.ID, "CARD1"); err != nil {
			t.Fatal(err)
		}
	}
	if got, err := w.svc.Entry(t.Context(), w.member, e.ID); err != nil || !slices.Equal(got.Cards, []string{"CARD1"}) {
		t.Fatalf("cards = %v, %v, want one", got.Cards, err)
	}
}

// TestATurnsEndStopsItsAdapterAndStartsTheNext: the adapter that ran a turn
// is stopped once the turn ends, a new one is started for the next turn, and
// the next prompt goes to it. Each start asks for a container for the next.
func TestATurnsEndStopsItsAdapterAndStartsTheNext(t *testing.T) {
	w := newQueueWorld(t)
	first := w.prompt("run echo one", "k0")
	w.until(first.ID, protocol.AssistantQueueDone)
	deadline := time.Now().Add(10 * time.Second)
	for len(w.host.started()) < 2 || w.svc.member(w.member).live() == nil {
		if time.Now().After(deadline) {
			t.Fatalf("%d adapters started, want the next one live", len(w.host.started()))
		}
		time.Sleep(5 * time.Millisecond)
	}
	if !w.host.started()[0].stopped() {
		t.Fatal("the adapter whose turn ended still runs")
	}
	for w.host.preparedCount() < 2 {
		if time.Now().After(deadline) {
			t.Fatalf("%d containers prepared, want one after each of the 2 starts", w.host.preparedCount())
		}
		time.Sleep(5 * time.Millisecond)
	}
	second := w.prompt("run echo two", "k1")
	if e := w.until(second.ID, protocol.AssistantQueueDone); e.Reply != "two\n" {
		t.Fatalf("next turn = %+v", e)
	}
	if got := w.host.started()[1].agent.Prompts(); len(got) != 1 {
		t.Fatalf("the new adapter got %d prompts, want the next turn's", len(got))
	}
}

// TestACallBeforeTheTurnsOriginIsSetIsUnattended: after an adapter ends
// mid-turn, a call on the tool socket while the next entry runs but its
// adapter still starts is unattended, so it parks.
func TestACallBeforeTheTurnsOriginIsSetIsUnattended(t *testing.T) {
	w := newQueueWorld(t)
	ws := &domain.Workspace{Name: "api", BaseBranch: domain.DefaultBaseBranch}
	if err := w.db.CreateWorkspace(t.Context(), ws); err != nil {
		t.Fatal(err)
	}
	run := &domain.Run{WorkspaceID: ws.ID, MemberID: w.member, Task: "fix the login redirect", Harness: "claude", Mode: domain.LaunchACP, Status: domain.RunRunning}
	if err := w.db.CreateRun(t.Context(), run); err != nil {
		t.Fatal(err)
	}
	first := w.prompt(acpmock.PromptWait, "k0")
	if _, err := w.host.started()[0].Stop(t.Context(), 0); err != nil {
		t.Fatal(err)
	}
	w.until(first.ID, protocol.AssistantQueueFailed)
	// endTurn may have started the next adapter under the queue lock that
	// ended the entry; stop it so the prompt below starts the one held.
	m := w.svc.member(w.member)
	m.queue.Lock()
	restarted := m.live() != nil
	m.queue.Unlock()
	if restarted {
		m.op.Lock()
		err := w.svc.stop(t.Context(), m)
		m.op.Unlock()
		if err != nil {
			t.Fatal(err)
		}
	}

	spy := &pauseSpy{reached: make(chan struct{}), run: `{"run":{"id":"` + string(run.ID) + `","member_id":"` + string(w.member) + `","status":"running"}}`}
	w.svc.cfg.Caller = func(domain.MemberID) tools.Caller { return spy }
	starting, release := make(chan struct{}), make(chan struct{})
	w.host.mu.Lock()
	w.host.hold = sync.OnceFunc(func() {
		close(starting)
		<-release
	})
	w.host.mu.Unlock()
	next := make(chan error, 1)
	go func() {
		_, err := w.svc.Prompt(t.Context(), w.member, "run echo next", "k1", nil, Door(protocol.AssistantDoorPhone))
		next <- err
	}()
	<-starting
	m.mu.Lock()
	running := m.running
	m.mu.Unlock()
	if running == "" {
		close(release)
		t.Fatal("the next adapter starts with no entry running, want the next entry's start")
	}
	sock := filepath.Join(scheduler.AssistantSocketDir(w.dir, w.member), scheduler.AssistantToolSocket)
	called := make(chan error, 1)
	go func() {
		called <- coordtransport.Call(t.Context(), sock, protocol.MethodRunPause, protocol.RunIDParams{RunID: string(run.ID)}, nil)
	}()
	select {
	case <-spy.reached:
		close(release)
		t.Fatal("run.pause while the next turn's adapter starts reached the server, want it parked")
	case err := <-called:
		close(release)
		if err == nil || !strings.Contains(err.Error(), "no running turn of your Assistant vouches for it") {
			t.Fatalf("run.pause while the next turn's adapter starts = %v, want it parked", err)
		}
	}
	if err := wait(t, next); err != nil {
		t.Fatal(err)
	}
}

// pauseSpy is agentLister that answers run.get with run, and closes
// reached when run.pause reaches it.
type pauseSpy struct {
	agentLister
	run     string
	reached chan struct{}
	once    sync.Once
}

func (p *pauseSpy) Call(ctx context.Context, method string, params json.RawMessage) (json.RawMessage, *protocol.Error) {
	switch method {
	case protocol.MethodRunGet:
		return json.RawMessage(p.run), nil
	case protocol.MethodRunPause:
		p.once.Do(func() { close(p.reached) })
	}
	return p.agentLister.Call(ctx, method, params)
}

// TestADroppedTurnLeavesNoOriginForTheNext: after the queue is dropped mid-turn,
// a call while the next entry's adapter starts has no turn.
func TestADroppedTurnLeavesNoOriginForTheNext(t *testing.T) {
	w := newQueueWorld(t)
	w.prompt(acpmock.PromptWait, "k0")
	m := w.svc.member(w.member)
	m.op.Lock()
	err := w.svc.dropQueue(t.Context(), m)
	m.op.Unlock()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.host.started()[0].Stop(t.Context(), 0); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(10 * time.Second)
	for {
		m.mu.Lock()
		gone := m.sess == nil
		m.mu.Unlock()
		if gone {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("session did not end")
		}
		time.Sleep(5 * time.Millisecond)
	}
	starting, release := make(chan struct{}), make(chan struct{})
	w.host.mu.Lock()
	w.host.hold = sync.OnceFunc(func() {
		close(starting)
		<-release
	})
	w.host.mu.Unlock()
	go func() {
		_, _ = w.svc.Prompt(t.Context(), w.member, "run echo next", "k1", nil, Door(protocol.AssistantDoorDesktop))
	}()
	<-starting
	origin, entry := m.turn()
	close(release)
	if entry != "" {
		t.Errorf("turn() while the next adapter starts = door %q, entry %q; want no turn", origin.Door, entry)
	}
}
