package wake

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/memberevent"
	"github.com/3xDevOps/cloudfield/internal/protocol"
	"github.com/3xDevOps/cloudfield/internal/push"
	"github.com/3xDevOps/cloudfield/internal/store"
	"github.com/3xDevOps/cloudfield/internal/store/storetest"
)

var t0 = time.Date(2026, 12, 15, 9, 0, 0, 0, time.UTC)

// hookStore is the store with a hook before each step the consumer takes,
// so a test can write a Pause or a revoke at that boundary.
type hookStore struct {
	*store.DB
	mu     sync.Mutex
	before func(step string)
}

func (s *hookStore) hook(step string) {
	s.mu.Lock()
	f := s.before
	s.mu.Unlock()
	if f != nil {
		f(step)
	}
}

func (s *hookStore) ClaimWake(ctx context.Context, batch string, at time.Time) (*store.Wake, error) {
	s.hook("claim")
	return s.DB.ClaimWake(ctx, batch, at)
}

func (s *hookStore) StartWake(ctx context.Context, batch string, at time.Time, limit int) (store.WakeStart, error) {
	s.hook("start")
	return s.DB.StartWake(ctx, batch, at, limit)
}

func (s *hookStore) WakeState(ctx context.Context, member domain.MemberID, batch string) (*store.WakeState, error) {
	s.hook("pack")
	return s.DB.WakeState(ctx, member, batch)
}

type fakeRunner struct {
	mu      sync.Mutex
	specs   []Spec
	sent    map[string]int
	stopped []string
	// run replaces a turn that starts, sends, picks every event of its
	// batch and ends done.
	run     func(ctx context.Context, spec Spec) (Result, error)
	pickAll func(batch string)
}

func (f *fakeRunner) RunOneOff(ctx context.Context, _ domain.MemberID, spec Spec) (Result, error) {
	f.mu.Lock()
	f.specs = append(f.specs, spec)
	run := f.run
	f.mu.Unlock()
	if run != nil {
		return run(ctx, spec)
	}
	if err := f.send(spec); err != nil {
		return Result{}, err
	}
	f.pickAll(spec.Batch)
	return Result{Agent: "claude", Ended: EndedDone, Reply: "prepared"}, nil
}

// send starts the turn's exec and sends its prompt, as a one-off does.
func (f *fakeRunner) send(spec Spec) error {
	if err := spec.Started("exec-" + spec.Batch); err != nil {
		return err
	}
	if err := spec.Sent(); err != nil {
		return err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.sent == nil {
		f.sent = map[string]int{}
	}
	f.sent[spec.Batch]++
	return nil
}

func (f *fakeRunner) StopOneOffExec(_ context.Context, _ domain.MemberID, identity string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.stopped = append(f.stopped, identity)
	return nil
}

func (f *fakeRunner) calls() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.specs)
}

func (f *fakeRunner) prompts() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	n := 0
	for _, c := range f.sent {
		n += c
	}
	return n
}

type fakeAgents struct {
	mu       sync.Mutex
	agent    string
	signedIn map[string]bool
}

func (f *fakeAgents) AssistantAgent(context.Context, domain.MemberID) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.agent, nil
}

func (f *fakeAgents) AssistantSignedIn(_ context.Context, _ domain.MemberID, agent string) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.signedIn[agent], nil
}

func (f *fakeAgents) set(agent string, signedIn map[string]bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.agent, f.signedIn = agent, signedIn
}

type opened struct {
	member domain.MemberID
	batch  string
	level  string
	tree   domain.RunID
}

type fakeContexts struct {
	mu     sync.Mutex
	opened []opened
}

func (f *fakeContexts) OpenWake(_ context.Context, member domain.MemberID, batch, level string, tree domain.RunID) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.opened = append(f.opened, opened{member, batch, level, tree})
	return nil
}

type fakeNotify struct {
	mu    sync.Mutex
	sent  []push.AssistantWakePush
	topic map[string]int
}

func (f *fakeNotify) AssistantWake(_ context.Context, _ domain.MemberID, p push.AssistantWakePush) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.sent = append(f.sent, p)
	if f.topic == nil {
		f.topic = map[string]int{}
	}
	f.topic[p.Topic]++
	return nil
}

func (f *fakeNotify) count(topic string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.topic[topic]
}

func (f *fakeNotify) total() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.sent)
}

type harness struct {
	t        *testing.T
	ctx      context.Context
	db       *store.DB
	st       *hookStore
	rec      *memberevent.Recorder
	c        *Consumer
	runner   *fakeRunner
	agents   *fakeAgents
	contexts *fakeContexts
	notify   *fakeNotify
	member   domain.MemberID
	ws       *domain.Workspace
	run      *domain.Run

	mu        sync.Mutex
	now       time.Time
	handled   map[string]map[string]bool
	heldSince *time.Time
	n         int
}

func newHarness(t *testing.T) *harness {
	t.Helper()
	h := &harness{t: t, ctx: context.Background(), now: t0, handled: map[string]map[string]bool{},
		runner: &fakeRunner{}, agents: &fakeAgents{agent: "claude", signedIn: map[string]bool{"claude": true}},
		contexts: &fakeContexts{}, notify: &fakeNotify{}}
	db, err := storetest.Open(filepath.Join(t.TempDir(), "aether.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	h.db, h.st = db, &hookStore{DB: db}
	h.ws = &domain.Workspace{Name: "proj"}
	if err = db.CreateWorkspace(h.ctx, h.ws); err != nil {
		t.Fatal(err)
	}
	m := &domain.Member{DisplayName: "ada", TailnetLogin: "ada@example.com", Color: "#e6194b", Role: domain.RoleCollaborator}
	if err = db.CreateMember(h.ctx, m); err != nil {
		t.Fatal(err)
	}
	h.member = m.ID
	if err = db.GrantWorkspace(h.ctx, h.ws.ID, m.ID, ""); err != nil {
		t.Fatal(err)
	}
	if err = db.MarkAssistantFirstPrompt(h.ctx, m.ID, t0); err != nil {
		t.Fatal(err)
	}
	h.run = h.session(m.ID)
	h.rec = &memberevent.Recorder{Store: db, Now: h.clock, Wake: true,
		Level: func(context.Context, domain.MemberID, string, *domain.Run) (string, error) { return "own", nil },
		Held: func(context.Context, domain.MemberID) (bool, error) {
			h.mu.Lock()
			defer h.mu.Unlock()
			return h.heldSince != nil, nil
		}}
	h.runner.pickAll = func(batch string) {
		st, err := db.WakeState(h.ctx, h.member, batch)
		if err != nil {
			t.Error(err)
			return
		}
		for _, e := range st.Events {
			h.pick(batch, e.NeedKey)
		}
	}
	h.c = h.consumer()
	return h
}

// consumer is a new consumer on h's store, as a server start makes one.
func (h *harness) consumer() *Consumer {
	h.t.Helper()
	c, err := New(Config{Store: h.st, Runner: h.runner, Agents: h.agents, Contexts: h.contexts, Notify: h.notify, Eligible: h.rec,
		Pack: func(_ context.Context, _ domain.MemberID, s *store.WakeState) (string, error) {
			return fmt.Sprintf("pack of %s with %d events", s.Batch.ID, len(s.Events)), nil
		},
		Handled: func(_ context.Context, _ domain.MemberID, batch string) (map[string]bool, error) {
			h.mu.Lock()
			defer h.mu.Unlock()
			out := map[string]bool{}
			for k := range h.handled[batch] {
				out[k] = true
			}
			return out, nil
		},
		HeldSince: func(context.Context, domain.MemberID) (*time.Time, error) {
			h.mu.Lock()
			defer h.mu.Unlock()
			return h.heldSince, nil
		},
		Limits: store.DefaultBudgetLimits, Now: h.clock})
	if err != nil {
		h.t.Fatal(err)
	}
	return c
}

func (h *harness) clock() time.Time {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.now
}

func (h *harness) advance(d time.Duration) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.now = h.now.Add(d)
}

func (h *harness) session(member domain.MemberID) *domain.Run {
	h.t.Helper()
	r := &domain.Run{WorkspaceID: h.ws.ID, MemberID: member, Task: "fix the auth bug", Harness: "claude", Mode: domain.LaunchACP, Status: domain.RunRunning}
	if err := h.db.CreateRun(h.ctx, r); err != nil {
		h.t.Fatal(err)
	}
	return r
}

// question records a blocking question of h's session and returns its need.
func (h *harness) question() string {
	h.t.Helper()
	h.mu.Lock()
	h.n++
	n := h.n
	h.mu.Unlock()
	q := &store.Question{RunID: h.run.ID, Source: store.QuestionFromAsk, IdempotencyKey: fmt.Sprintf("k-%d", n), Text: fmt.Sprintf("keep token %d?", n),
		Urgency: "blocking", CreatedAt: h.clock()}
	if _, err := h.db.CreateQuestion(h.ctx, q, 0); err != nil {
		h.t.Fatal(err)
	}
	need := domain.QuestionNeed(q.ID)
	if err := h.rec.Record(h.ctx, memberevent.Event{Member: h.member, NeedKey: need, Kind: memberevent.KindQuestion, RunID: h.run.ID,
		Payload: store.MemberEventPayload{Urgency: "blocking"}}); err != nil {
		h.t.Fatal(err)
	}
	return need
}

// pick records that batch's turn handled need, as the door does.
func (h *harness) pick(batch, need string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.handled[batch] == nil {
		h.handled[batch] = map[string]bool{}
	}
	h.handled[batch][need] = true
}

// tick lets the batches close and runs one pass of the consumer to the
// end of every turn it started.
func (h *harness) tick() {
	h.t.Helper()
	h.advance(3 * time.Minute)
	if err := h.rec.CloseBatches(h.ctx); err != nil {
		h.t.Fatal(err)
	}
	if err := h.c.Tick(h.ctx); err != nil {
		h.t.Fatal(err)
	}
	h.c.Wait()
}

func (h *harness) event(need string) *store.MemberEvent {
	h.t.Helper()
	e, err := h.db.GetMemberEvent(h.ctx, h.member, need)
	if err != nil {
		h.t.Fatal(err)
	}
	return e
}

func (h *harness) wakes() []*store.Wake {
	h.t.Helper()
	w, err := h.db.MemberWakes(h.ctx, h.member, t0.Add(-time.Hour))
	if err != nil {
		h.t.Fatal(err)
	}
	return w
}

func (h *harness) lastWake() *store.Wake {
	h.t.Helper()
	w := h.wakes()
	if len(w) == 0 {
		h.t.Fatal("no wake")
	}
	return w[len(w)-1]
}

func (h *harness) charges() int {
	h.t.Helper()
	use, err := h.db.BudgetUse(h.ctx, h.member, h.clock())
	if err != nil {
		h.t.Fatal(err)
	}
	return use.Wakes
}

func (h *harness) status() *protocol.AssistantWakeStatus {
	h.t.Helper()
	s, err := h.c.Status(h.ctx, h.member)
	if err != nil {
		h.t.Fatal(err)
	}
	return s
}

// blockRun makes every turn start, send and then wait until released or
// cancelled; it returns a channel that closes once the turn has sent and
// a release function.
func (h *harness) blockRun() (<-chan Spec, func()) {
	sent := make(chan Spec, 16)
	release := make(chan struct{})
	h.runner.mu.Lock()
	h.runner.run = func(ctx context.Context, spec Spec) (Result, error) {
		if err := h.runner.send(spec); err != nil {
			return Result{}, err
		}
		sent <- spec
		select {
		case <-release:
			return Result{Agent: "claude", Ended: EndedDone}, nil
		case <-ctx.Done():
			return Result{Agent: "claude", Ended: EndedCancelled}, nil
		}
	}
	h.runner.mu.Unlock()
	return sent, sync.OnceFunc(func() { close(release) })
}

// startTick is tick without waiting for the turns it started.
func (h *harness) startTick() {
	h.t.Helper()
	h.advance(3 * time.Minute)
	if err := h.rec.CloseBatches(h.ctx); err != nil {
		h.t.Fatal(err)
	}
	if err := h.c.Tick(h.ctx); err != nil {
		h.t.Fatal(err)
	}
}

var errStartFailed = errors.New("scheduler: create the Assistant container: no space left on device")
