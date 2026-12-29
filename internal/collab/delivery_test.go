package collab

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/acphost"
	"github.com/cloudfield-ai/cloudfield/internal/control"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/ptyhost"
	"github.com/cloudfield-ai/cloudfield/internal/store"
)

// contextStore refuses a cancelled context, as the database/sql store does.
type contextStore struct{ *collabStore }

func (s contextStore) TransitionRoomMessage(ctx context.Context, id string, state store.RoomMessageState, deliveredAt *time.Time, failure *store.RoomMessageFailure) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	return s.collabStore.TransitionRoomMessage(ctx, id, state, deliveredAt, failure)
}

// sweepOnInsertStore runs the overdue sweep as soon as Post's steer row
// exists, before Post can take it for delivery.
type sweepOnInsertStore struct {
	*collabStore
	once    sync.Once
	sweep   func()
	swept   chan struct{}
	claimed chan struct{}
}

func (s *sweepOnInsertStore) CreateRoomMessage(ctx context.Context, m *store.RoomMessage) error {
	err := s.collabStore.CreateRoomMessage(ctx, m)
	s.sweepNow()
	return err
}

func (s *sweepOnInsertStore) CreateClaimedRoomMessage(ctx context.Context, m *store.RoomMessage) (bool, error) {
	created, err := s.collabStore.CreateClaimedRoomMessage(ctx, m)
	s.sweepNow()
	return created, err
}

func (s *sweepOnInsertStore) ClaimRoomMessage(ctx context.Context, id string, now time.Time, force bool, by string) (bool, error) {
	ok, err := s.collabStore.ClaimRoomMessage(ctx, id, now, force, by)
	if ok {
		select {
		case s.claimed <- struct{}{}:
		default:
		}
	}
	return ok, err
}

// sweepNow cannot wait for the sweep to finish: a sweep that claimed the row
// then waits for the run admission that Post holds.
func (s *sweepOnInsertStore) sweepNow() {
	s.once.Do(func() {
		go func() {
			defer close(s.swept)
			s.sweep()
		}()
		select {
		case <-s.claimed:
		case <-s.swept:
		}
	})
}

func TestImmediateSteerIsNeverClaimedByTheOverdueSweep(t *testing.T) {
	st, clock, ws, owner, _, run := setupCollab(t)
	controlService := control.New(control.Config{Now: clock.Now})
	lease, _, err := controlService.Acquire(string(run.ID), string(owner.ID), "tab", false)
	if err != nil {
		t.Fatal(err)
	}
	raced := &sweepOnInsertStore{collabStore: st, swept: make(chan struct{}), claimed: make(chan struct{}, 1)}
	var injects, steers atomic.Int32
	service, err := New(Config{
		Store: raced, Runs: st, Workspaces: st, Control: controlService, Now: clock.Now,
		Inject: func(_ context.Context, _ domain.RunID, _ domain.MemberID, _ domain.AgentPrompt, steer bool, _ func(error)) (string, error) {
			injects.Add(1)
			if steer {
				steers.Add(1)
			}
			return "", nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	raced.sweep = func() {
		if _, sweepErr := service.DeliverDue(context.Background(), 0); sweepErr != nil {
			t.Errorf("DeliverDue: %v", sweepErr)
		}
	}
	result, err := service.Post(context.Background(), MessageInput{
		WorkspaceID: ws.ID, RunID: run.ID, ActorID: owner.ID, Kind: store.RoomMessageSteerRequest,
		Body: "ship it", IdempotencyKey: "immediate", Steer: true,
		ControllerSessionID: lease.SessionID, ControllerGeneration: lease.Generation,
	})
	if err != nil {
		t.Fatalf("Post: %v", err)
	}
	<-raced.swept
	if result.Receipt != ReceiptSent || result.Message.State != store.RoomMessageSent || injects.Load() != 1 || steers.Load() != 1 {
		t.Fatalf("receipt %q state %q, %d injects of which %d as steer; want sent, delivered once as a steer", result.Receipt, result.Message.State, injects.Load(), steers.Load())
	}
}

func TestDeliveredMessageSettlesAfterTheCallerGoesAway(t *testing.T) {
	st, clock, ws, owner, _, run := setupCollab(t)
	controlService := control.New(control.Config{Now: clock.Now})
	lease, _, err := controlService.Acquire(string(run.ID), string(owner.ID), "tab", false)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	service, err := New(Config{
		Store: contextStore{st}, Runs: st, Workspaces: st, Control: controlService, Now: clock.Now,
		Inject: func(context.Context, domain.RunID, domain.MemberID, domain.AgentPrompt, bool, func(error)) (string, error) {
			cancel()
			return "", nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	result, err := service.Post(ctx, MessageInput{
		WorkspaceID: ws.ID, RunID: run.ID, ActorID: owner.ID, Kind: store.RoomMessageSteerRequest,
		Body: "ship it", IdempotencyKey: "caller-gone",
		ControllerSessionID: lease.SessionID, ControllerGeneration: lease.Generation,
	})
	if err != nil {
		t.Fatalf("Post: %v", err)
	}
	stored, err := st.GetRoomMessage(context.Background(), result.Message.ID)
	if err != nil {
		t.Fatal(err)
	}
	if result.Receipt != ReceiptSent || stored.State != store.RoomMessageSent {
		t.Fatalf("receipt %q, stored state %q, want both sent", result.Receipt, stored.State)
	}
}

func TestNotSentSteerRecordsTheDeliveryError(t *testing.T) {
	for _, tc := range []struct {
		err  error
		code string
		want string
	}{
		{fmt.Errorf("%w: scheduler: stat attached file: %w", domain.ErrPromptNotSent, &fs.PathError{Op: "stat", Path: "/srv/homes/member/files/shot.png", Err: fs.ErrNotExist}),
			"prompt_not_sent", "agent prompt was not sent: scheduler: stat attached file: stat shot.png: file does not exist"},
		{fmt.Errorf("%w: inject requires a running or needs-attention session", ptyhost.ErrNoSession), "session_unavailable", ""},
		{fmt.Errorf("%w: wake the session: container start refused", domain.ErrPromptNotSent), "prompt_not_sent", ""},
		{acphost.ErrUnsupportedImage, "unsupported_image", ""},
		{fmt.Errorf("%w: %w", acphost.ErrNotTaken, errors.New("store: database is locked")), "prompt_not_sent", "the server did not hand the message to the agent"},
		{fmt.Errorf("%w: %w", acphost.ErrNotTaken, store.ErrProtected), "session_protected", store.ProtectedFailure.Message},
	} {
		st, clock, ws, owner, _, run := setupCollab(t)
		pty := &collabPTY{err: tc.err}
		service, err := New(Config{Store: st, Runs: st, Workspaces: st, Inject: pty.Inject, Control: control.New(control.Config{Now: clock.Now}), Now: clock.Now})
		if err != nil {
			t.Fatal(err)
		}
		result, err := service.Post(context.Background(), MessageInput{WorkspaceID: ws.ID, RunID: run.ID, ActorID: owner.ID, Kind: store.RoomMessageSteerRequest, Body: "hello", IdempotencyKey: tc.code})
		if err != nil {
			t.Fatal(err)
		}
		f := result.Message.Failure
		want := cmp.Or(tc.want, tc.err.Error())
		if result.Message.State != store.RoomMessageNotSent || f == nil || f.Code != tc.code || f.Message != want ||
			errors.Is(tc.err, acphost.ErrNotTaken) && strings.Contains(f.Message, "acphost:") {
			t.Fatalf("inject error %q: state %s failure %+v, want not_sent with code %s and the error", tc.err, result.Message.State, f, tc.code)
		}
	}
}

func TestHeldSteerTheServerCouldNotHandOverRecordsWhy(t *testing.T) {
	for _, tc := range []struct {
		err  error
		code string
		want string
	}{
		{acphost.ErrUnsupportedImage, "unsupported_image", ""},
		{fmt.Errorf("%w: scheduler: read prompt image: gone", domain.ErrPromptNotSent), "prompt_not_sent", ""},
		{fmt.Errorf("%w: the agent is not installed", ptyhost.ErrNoSession), "session_unavailable", ""},
		{errors.New("the agent refused the prompt"), "agent_refused", ""},
		{fmt.Errorf("%w: %w", acphost.ErrNotTaken, errors.New("store: database is locked")), "prompt_not_sent", "the server did not hand the message to the agent"},
		{fmt.Errorf("%w: %w", acphost.ErrNotTaken, store.ErrProtected), "session_protected", store.ProtectedFailure.Message},
	} {
		st, clock, ws, owner, _, run := setupCollab(t)
		service, err := New(Config{
			Store: st, Runs: st, Workspaces: st, Control: control.New(control.Config{Now: clock.Now}), Now: clock.Now,
			Inject: func(_ context.Context, _ domain.RunID, _ domain.MemberID, _ domain.AgentPrompt, _ bool, delivered func(error)) (string, error) {
				delivered(tc.err)
				return acphost.OutcomeQueued, nil
			},
		})
		if err != nil {
			t.Fatal(err)
		}
		result, err := service.Post(context.Background(), MessageInput{WorkspaceID: ws.ID, RunID: run.ID, ActorID: owner.ID, Kind: store.RoomMessageSteerRequest, Body: "hello", IdempotencyKey: tc.code})
		if err != nil {
			t.Fatal(err)
		}
		got, err := st.GetRoomMessage(context.Background(), result.Message.ID)
		if err != nil {
			t.Fatal(err)
		}
		if got.State != store.RoomMessageNotSent || got.Failure == nil || got.Failure.Code != tc.code || got.Failure.Message != cmp.Or(tc.want, tc.err.Error()) ||
			errors.Is(tc.err, acphost.ErrNotTaken) && strings.Contains(got.Failure.Message, "acphost:") {
			t.Fatalf("held steer settled with %q: state %s failure %+v, want not_sent with code %s", tc.err, got.State, got.Failure, tc.code)
		}
	}
}

func TestSteerRedeliveredAfterTheRestartKeepsWhyItWasNotSent(t *testing.T) {
	st, clock, ws, _, other, run := setupCollab(t)
	st.messages["unsent"] = &store.RoomMessage{
		ID: "unsent", WorkspaceID: ws.ID, RunID: run.ID, ActorID: other.ID,
		Kind: store.RoomMessageSteerRequest, Body: "after this turn",
		State: store.RoomMessageSent, AgentDelivery: store.AgentQueued, CreatedAt: clock.Now(), UpdatedAt: clock.Now(),
	}
	clock.Add(time.Second)
	injectErr := fmt.Errorf("%w: inject requires a running or needs-attention session", ptyhost.ErrNoSession)
	service, err := New(Config{
		Store: st, Runs: st, Workspaces: st, Now: clock.Now, WorkerInterval: time.Hour,
		Inject: func(context.Context, domain.RunID, domain.MemberID, domain.AgentPrompt, bool, func(error)) (string, error) {
			return "", injectErr
		},
		Reattached: func(domain.RunID) ([]string, Reattach) { return nil, Adopted },
	})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	if err = service.Start(ctx); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = service.Close() })
	var got *store.RoomMessage
	for deadline := time.Now().Add(time.Second); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
		if got, err = st.GetRoomMessage(ctx, "unsent"); err != nil {
			t.Fatal(err)
		}
		if got.State == store.RoomMessageNotSent {
			break
		}
	}
	if got.State != store.RoomMessageNotSent || got.Failure == nil || got.Failure.Code != "session_unavailable" || got.Failure.Message != injectErr.Error() {
		t.Fatalf("redelivered steer = %q %+v, want not_sent with the delivery error", got.State, got.Failure)
	}
}

func TestDelayedSteerRecordsWhyItWasNotSent(t *testing.T) {
	for _, tc := range []struct {
		code   string
		change func(*collabStore, *domain.Run, *domain.Member)
	}{
		{"session_protected", func(_ *collabStore, run *domain.Run, _ *domain.Member) { run.Protected = true }},
		{"access_revoked", func(st *collabStore, _ *domain.Run, other *domain.Member) { delete(st.members, other.ID) }},
		{"steer_denied", func(st *collabStore, run *domain.Run, _ *domain.Member) {
			st.workspaces[run.WorkspaceID].SteerOthers = domain.SteerOthersAdminsOnly
		}},
	} {
		st, clock, ws, _, other, run := setupCollab(t)
		pty := &collabPTY{}
		service, err := New(Config{Store: st, Runs: st, Workspaces: st, Inject: pty.Inject, Control: control.New(control.Config{Now: clock.Now}), Now: clock.Now})
		if err != nil {
			t.Fatal(err)
		}
		posted, err := service.Post(context.Background(), MessageInput{WorkspaceID: ws.ID, RunID: run.ID, ActorID: other.ID, Kind: store.RoomMessageSteerRequest, Body: "later", IdempotencyKey: tc.code})
		if err != nil || posted.Message.DeliverAfter == nil {
			t.Fatalf("post = %+v, %v; want a delayed steer", posted.Message, err)
		}
		tc.change(st, run, other)
		clock.Add(SteeringDelay + time.Second)
		if _, deliverErr := service.DeliverDue(context.Background(), 0); deliverErr != nil {
			t.Fatal(deliverErr)
		}
		got, err := st.GetRoomMessage(context.Background(), posted.Message.ID)
		if err != nil {
			t.Fatal(err)
		}
		if got.State != store.RoomMessageNotSent || got.Failure == nil || got.Failure.Code != tc.code || got.Failure.Message == "" || pty.Calls() != 0 {
			t.Fatalf("%s: state %s failure %+v, %d injects; want not_sent with the reason and nothing sent", tc.code, got.State, got.Failure, pty.Calls())
		}
	}
}

// lostAfterClaim fails every read of the run once a message is claimed, as
// a deadline does that passes between the claim and the delivery.
type lostAfterClaim struct {
	*collabStore
	lost atomic.Bool
}

func (s *lostAfterClaim) ClaimRoomMessage(ctx context.Context, id string, now time.Time, force bool, by string) (bool, error) {
	claimed, err := s.collabStore.ClaimRoomMessage(ctx, id, now, force, by)
	s.lost.Store(true)
	return claimed, err
}

func (s *lostAfterClaim) CreateClaimedRoomMessage(ctx context.Context, m *store.RoomMessage) (bool, error) {
	created, err := s.collabStore.CreateClaimedRoomMessage(ctx, m)
	s.lost.Store(true)
	return created, err
}

func (s *lostAfterClaim) GetRun(ctx context.Context, id domain.RunID) (*domain.Run, error) {
	if s.lost.Load() {
		return nil, context.DeadlineExceeded
	}
	return s.collabStore.GetRun(ctx, id)
}

// A message is claimed, which stores it uncertain, before the server checks
// once more that it may be delivered. A failure there reached no agent, and
// nothing settles an uncertain message later, so it is stored not sent with
// the reason: for one sent at once and for one delivered after its delay.
func TestClaimedMessageTheServerNeverDeliveredIsNotSent(t *testing.T) {
	for _, delayed := range []bool{false, true} {
		st, clock, ws, owner, other, run := setupCollab(t)
		lost := &lostAfterClaim{collabStore: st}
		pty := &collabPTY{}
		service, err := New(Config{Store: lost, Runs: lost, Workspaces: st, Inject: pty.Inject, Control: control.New(control.Config{Now: clock.Now}), Now: clock.Now})
		if err != nil {
			t.Fatal(err)
		}
		actor := owner
		if delayed {
			actor = other
		}
		posted, err := service.Post(context.Background(), MessageInput{WorkspaceID: ws.ID, RunID: run.ID, ActorID: actor.ID, Kind: store.RoomMessageSteerRequest, Body: "hello", IdempotencyKey: "k"})
		if err != nil {
			t.Fatalf("delayed %t: post: %v", delayed, err)
		}
		if delayed {
			clock.Add(SteeringDelay + time.Second)
			if _, dueErr := service.DeliverDue(context.Background(), 0); dueErr != nil {
				t.Fatalf("deliver due: %v", dueErr)
			}
		}
		got, err := st.GetRoomMessage(context.Background(), posted.Message.ID)
		if err != nil {
			t.Fatal(err)
		}
		if got.State != store.RoomMessageNotSent || got.Failure == nil || got.Failure.Code != "prompt_not_sent" ||
			!strings.Contains(got.Failure.Message, context.DeadlineExceeded.Error()) || pty.Calls() != 0 {
			t.Fatalf("delayed %t: state %s failure %+v, %d injects; want not_sent with the error and nothing sent", delayed, got.State, got.Failure, pty.Calls())
		}
	}
}
