package collab

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/acphost"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/events"
	"github.com/cloudfield-ai/cloudfield/internal/ptyhost"
	"github.com/cloudfield-ai/cloudfield/internal/store"
	"github.com/cloudfield-ai/cloudfield/internal/store/storetest"
)

// heldSession stands in for a session that holds every message it is sent
// until it ends: it answers queued, and says why it holds what it holds.
type heldSession struct {
	mu        sync.Mutex
	cause     string
	held      map[string]func(error)
	redeliver []bool
	ended     bool
	// onTakeBack runs after takeBack took a message out of the hold.
	onTakeBack func()
}

func (h *heldSession) inject(ctx context.Context, _ domain.RunID, _ domain.MemberID, prompt domain.AgentPrompt, _ bool, delivered func(error)) (string, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.ended {
		return "", ptyhost.ErrNoSession
	}
	h.held[prompt.MessageID] = delivered
	h.redeliver = append(h.redeliver, Redelivered(ctx))
	return acphost.OutcomeQueued, nil
}

func (h *heldSession) awaiting(_ domain.RunID, id string) string {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.held[id] == nil {
		return ""
	}
	return h.cause
}

func (h *heldSession) takeBack(_ domain.RunID, id string) bool {
	h.mu.Lock()
	_, ok := h.held[id]
	delete(h.held, id)
	after := h.onTakeBack
	h.mu.Unlock()
	if ok && after != nil {
		after()
	}
	return ok
}

type heldFixture struct {
	db      *store.DB
	bus     events.Bus
	session *heldSession
	ws      *domain.Workspace
	owner   *domain.Member
	other   *domain.Member
	run     *domain.Run
}

func newHeldFixture(t *testing.T) *heldFixture {
	t.Helper()
	ctx := context.Background()
	db, err := storetest.Open(filepath.Join(t.TempDir(), "collab.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	f := &heldFixture{db: db, session: &heldSession{cause: store.CauseSandbox, held: map[string]func(error){}},
		ws:    &domain.Workspace{Name: "proj", BaseBranch: domain.DefaultBaseBranch},
		owner: &domain.Member{DisplayName: "Ada", TailnetLogin: "ada@example.com", Role: domain.RoleCollaborator},
		other: &domain.Member{DisplayName: "Lin", TailnetLogin: "lin@example.com", Role: domain.RoleCollaborator},
	}
	if err = db.CreateWorkspace(ctx, f.ws); err != nil {
		t.Fatal(err)
	}
	for _, m := range []*domain.Member{f.owner, f.other} {
		if err = db.CreateMember(ctx, m); err != nil {
			t.Fatal(err)
		}
		if err = db.GrantWorkspace(ctx, f.ws.ID, m.ID, ""); err != nil {
			t.Fatal(err)
		}
	}
	f.run = &domain.Run{WorkspaceID: f.ws.ID, MemberID: f.owner.ID, Task: "task", Harness: "claude", Mode: domain.LaunchACP, Status: domain.RunNeedsAttention}
	if err = db.CreateRun(ctx, f.run); err != nil {
		t.Fatal(err)
	}
	return f
}

// service is a server process over the fixture's store; ready starts its
// settling of what an earlier one left queued.
func (f *heldFixture) service(t *testing.T) *Service {
	t.Helper()
	return f.serviceWith(t, func(*Config) {})
}

// serviceWith is service with what change sets in its configuration.
func (f *heldFixture) serviceWith(t *testing.T, change func(*Config)) *Service {
	t.Helper()
	ready := make(chan struct{})
	close(ready)
	cfg := Config{
		Store: f.db, Runs: f.db, Workspaces: f.db, Bus: f.bus, Ready: ready, WorkerInterval: time.Hour,
		Inject: f.session.inject, Awaiting: f.session.awaiting, TakeBackHeld: f.session.takeBack,
		Reattached: func(domain.RunID) ([]string, Reattach) { return nil, Restored },
	}
	change(&cfg)
	svc, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if err = svc.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = svc.Close() })
	return svc
}

func (f *heldFixture) send(t *testing.T, svc *Service, body string) *store.RoomMessage {
	t.Helper()
	result, err := svc.Post(context.Background(), MessageInput{WorkspaceID: f.ws.ID, RunID: f.run.ID, ActorID: f.owner.ID,
		Kind: store.RoomMessageSteerRequest, Body: body, IdempotencyKey: body})
	if err != nil {
		t.Fatal(err)
	}
	return result.Message
}

func (f *heldFixture) row(t *testing.T, id string) *store.RoomMessage {
	t.Helper()
	msg, err := f.db.GetRoomMessage(context.Background(), id)
	if err != nil {
		t.Fatal(err)
	}
	return msg
}

// A message the session holds is stored with why. A restart does not drop
// it: the session is asked to hold it again, told the sender is already
// recorded, and the row follows what the session waits for now. When the
// session ends, it is not sent.
func TestAHeldMessageKeepsItsCauseAndSurvivesARestart(t *testing.T) {
	f := newHeldFixture(t)
	svc := f.service(t)
	sent := f.send(t, svc, "run the tests again")
	if sent.State != store.RoomMessageSent || sent.AgentDelivery != store.AgentQueued || sent.Cause != store.CauseSandbox {
		t.Fatalf("held message = %s, %q, cause %q; want it sent, queued for the agent, waiting for the sandbox", sent.State, sent.AgentDelivery, sent.Cause)
	}
	if err := svc.Close(); err != nil {
		t.Fatal(err)
	}

	f.session.mu.Lock()
	f.session.held, f.session.redeliver, f.session.cause = map[string]func(error){}, nil, store.CauseAgentNotRunning
	f.session.mu.Unlock()
	time.Sleep(10 * time.Millisecond)
	f.service(t)
	waitHeld := func(want string) {
		t.Helper()
		var got *store.RoomMessage
		for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
			if got = f.row(t, sent.ID); got.Cause == want {
				break
			}
		}
		if got.State != store.RoomMessageSent || got.AgentDelivery != store.AgentQueued || got.Cause != want {
			t.Fatalf("after the restart the message is %s, %q, cause %q; want it still held, cause %q", got.State, got.AgentDelivery, got.Cause, want)
		}
	}
	waitHeld(store.CauseAgentNotRunning)
	f.session.mu.Lock()
	again, delivered := f.session.redeliver, f.session.held[sent.ID]
	f.session.mu.Unlock()
	if len(again) != 1 || !again[0] || delivered == nil {
		t.Fatalf("the session was handed the message %v times after the restart; want once, marked as sent again", again)
	}

	delivered(acphost.ErrClosed)
	if got := f.row(t, sent.ID); got.State != store.RoomMessageNotSent {
		t.Fatalf("after the session ended the message is %s; want not sent, for its author to send again", got.State)
	}
}

// A held message the next server process hands to the session again still
// says why it waits while the session has it.
func TestAHeldMessageKeepsItsCauseWhileHandedOverAgain(t *testing.T) {
	f := newHeldFixture(t)
	svc := f.service(t)
	f.send(t, svc, "run the tests again")
	if err := svc.Close(); err != nil {
		t.Fatal(err)
	}
	f.session.mu.Lock()
	f.session.held = map[string]func(error){}
	f.session.mu.Unlock()
	time.Sleep(10 * time.Millisecond)
	handed := make(chan string, 1)
	f.serviceWith(t, func(cfg *Config) {
		cfg.Inject = func(ctx context.Context, run domain.RunID, actor domain.MemberID, prompt domain.AgentPrompt, steer bool, delivered func(error)) (string, error) {
			handed <- f.row(t, prompt.MessageID).Cause
			return f.session.inject(ctx, run, actor, prompt, steer, delivered)
		}
	})
	select {
	case cause := <-handed:
		if cause != store.CauseSandbox {
			t.Fatalf("while handed over again the message waits for %q, want the sandbox", cause)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the message was not handed over again")
	}
}

// Only its author takes a held message back, and only while the session
// still holds it.
func TestAHeldMessageIsTakenBackByItsAuthorOnly(t *testing.T) {
	f := newHeldFixture(t)
	svc := f.service(t)
	ctx := context.Background()
	sent := f.send(t, svc, "use the staging key")
	if _, err := svc.TakeBack(ctx, f.ws.ID, f.run.ID, sent.ID, f.other.ID); !errors.Is(err, store.ErrConflict) {
		t.Fatalf("take back by another member = %v; want a conflict", err)
	}
	if f.session.awaiting(f.run.ID, sent.ID) == "" {
		t.Fatal("a refused take back took the message out of the session's hold")
	}
	taken, err := svc.TakeBack(ctx, f.ws.ID, f.run.ID, sent.ID, f.owner.ID)
	if err != nil || taken.State != store.RoomMessageCancelled {
		t.Fatalf("take back by the author = %+v, %v; want the message cancelled", taken, err)
	}
	if f.session.awaiting(f.run.ID, sent.ID) != "" {
		t.Fatal("the session still holds a message its author took back")
	}

	// The session handed the next one to its agent before the call.
	onItsWay := f.send(t, svc, "and push")
	f.session.takeBack(f.run.ID, onItsWay.ID)
	if _, err = svc.TakeBack(ctx, f.ws.ID, f.run.ID, onItsWay.ID, f.owner.ID); !errors.Is(err, store.ErrConflict) {
		t.Fatalf("take back of a message on its way to the agent = %v; want a conflict", err)
	}
	if got := f.row(t, onItsWay.ID); got.State != store.RoomMessageSent {
		t.Fatalf("a refused take back left the message %s; want it as it was", got.State)
	}
}

// A message the session lets go, as to an agent that queues it behind its
// turn, no longer says it is held, and one the session holds for another
// reason says that one; each change reaches the room's readers.
func TestAHeldMessageFollowsTheSessionsHold(t *testing.T) {
	f := newHeldFixture(t)
	inproc, err := events.NewInProc(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = inproc.Close() })
	bus := &failingCollabBus{Bus: inproc}
	f.bus = bus
	svc := f.service(t)
	first, second := f.send(t, svc, "run the tests again"), f.send(t, svc, "then push")
	f.session.mu.Lock()
	delete(f.session.held, first.ID)
	f.session.cause = store.CauseAgentNotRunning
	f.session.mu.Unlock()
	published := bus.successes
	if err = svc.HoldChanged(f.run.ID, []string{first.ID, second.ID}); err != nil {
		t.Fatalf("HoldChanged: %v", err)
	}
	if got := f.row(t, first.ID); got.State != store.RoomMessageSent || got.AgentDelivery != store.AgentQueued || got.Cause != "" {
		t.Fatalf("the message the session let go is %s, %q, cause %q; want it queued for the agent with no cause", got.State, got.AgentDelivery, got.Cause)
	}
	if got := f.row(t, second.ID); got.Cause != store.CauseAgentNotRunning {
		t.Fatalf("the message still held has cause %q; want %q", got.Cause, store.CauseAgentNotRunning)
	}
	if bus.successes-published != 2 {
		t.Fatalf("the hold's change published %d messages; want both", bus.successes-published)
	}
	if _, err = svc.TakeBack(context.Background(), f.ws.ID, f.run.ID, first.ID, f.owner.ID); !errors.Is(err, store.ErrConflict) {
		t.Fatalf("take back of the message the session let go = %v; want a conflict", err)
	}
}

// A change of the session's hold that lands while its author takes the
// message back leaves it taken back, not queued where nothing delivers it.
func TestATakeBackRacingAHoldChangeTakesTheMessageBack(t *testing.T) {
	f := newHeldFixture(t)
	svc := f.service(t)
	sent := f.send(t, svc, "use the staging key")
	changed := make(chan error, 1)
	f.session.mu.Lock()
	f.session.onTakeBack = func() {
		go func() { changed <- svc.HoldChanged(f.run.ID, []string{sent.ID}) }()
		select {
		case err := <-changed:
			changed <- err
		case <-time.After(200 * time.Millisecond):
		}
	}
	f.session.mu.Unlock()
	taken, err := svc.TakeBack(context.Background(), f.ws.ID, f.run.ID, sent.ID, f.owner.ID)
	if err != nil || taken.State != store.RoomMessageCancelled {
		t.Fatalf("take back during a change of the hold = %+v, %v; want the message cancelled", taken, err)
	}
	if err = <-changed; err != nil {
		t.Fatalf("HoldChanged: %v", err)
	}
	if got := f.row(t, sent.ID); got.State != store.RoomMessageCancelled {
		t.Fatalf("after both the message is %s; want cancelled", got.State)
	}
}

func TestHeldMessagesBeforeReplay(t *testing.T) {
	f := newHeldFixture(t)
	old := f.service(t)
	first := f.send(t, old, "first")
	f.send(t, old, "second")
	if err := old.Close(); err != nil {
		t.Fatal(err)
	}
	f.session.mu.Lock()
	f.session.held = map[string]func(error){}
	f.session.mu.Unlock()
	ready := make(chan struct{})
	state := Undecided
	order := make(chan string, 3)
	svc := f.serviceWith(t, func(cfg *Config) {
		cfg.Ready = ready
		cfg.Reattached = func(domain.RunID) ([]string, Reattach) { return nil, state }
		cfg.Inject = func(ctx context.Context, run domain.RunID, actor domain.MemberID, prompt domain.AgentPrompt, steer bool, delivered func(error)) (string, error) {
			order <- prompt.Text
			return f.session.inject(ctx, run, actor, prompt, steer, delivered)
		}
	})
	if _, err := svc.TakeBack(t.Context(), f.ws.ID, f.run.ID, first.ID, f.owner.ID); !errors.Is(err, store.ErrConflict) || !strings.Contains(err.Error(), "try again") {
		t.Fatalf("take back before replay = %v", err)
	}
	if pending, err := svc.settleAgentQueued(t.Context(), map[string]bool{}, map[string]error{}); err != nil || !pending {
		t.Fatalf("first replay pending = %v, %v", pending, err)
	}
	third := MessageInput{WorkspaceID: f.ws.ID, RunID: f.run.ID, ActorID: f.owner.ID, Kind: store.RoomMessageSteerRequest, Body: "third", IdempotencyKey: "third"}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	if _, err := svc.Post(ctx, third); !errors.Is(err, store.ErrConflict) || !strings.Contains(err.Error(), "try again") {
		t.Fatalf("post while keeper undecided = %v, want retryable conflict", err)
	}
	state = Restored
	done := make(chan error, 1)
	go func() {
		_, err := svc.Post(t.Context(), third)
		done <- err
	}()
	select {
	case err := <-done:
		t.Fatalf("new post passed the held messages: %v", err)
	case <-time.After(100 * time.Millisecond):
	}
	close(ready)
	for _, want := range []string{"first", "second", "third"} {
		select {
		case got := <-order:
			if got != want {
				t.Fatalf("delivered %q, want %q", got, want)
			}
		case <-time.After(5 * time.Second):
			t.Fatalf("still waiting for %q", want)
		}
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}
