// Package collab owns the durable run-room service. Room messages are stored
// before any attempt to reach a live PTY.
package collab

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"path"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/acphost"
	"github.com/cloudfield-ai/cloudfield/internal/control"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/events"
	"github.com/cloudfield-ai/cloudfield/internal/permissions"
	"github.com/cloudfield-ai/cloudfield/internal/ptyhost"
	"github.com/cloudfield-ai/cloudfield/internal/store"
)

const (
	// SteeringDelay is the overlap grace period for steering from a session
	// that does not currently hold the controller lease.
	SteeringDelay = 45 * time.Second
	// QueuedBehindTurnAfter is how long a steer waits behind its agent's
	// running turn before the session's history says so, and whether its
	// sender can deliver it now. The scheduler's behindTurnAfter, also 10
	// minutes, is when a quiet turn holding a message needs a member.
	QueuedBehindTurnAfter = 10 * time.Minute
	// DefaultBodyLimit bounds one room message body in bytes.
	DefaultBodyLimit = 64 << 10
	// DefaultAttachmentLimit bounds the number of attachment references on
	// a message. Individual reference limits are enforced as well.
	DefaultAttachmentLimit  = 8
	DefaultAttachmentBytes  = 512
	DefaultIdempotencyBytes = 256
	DefaultAnchorBytes      = 2048
	DefaultPageSize         = store.DefaultCollaborationPageSize
)

var (
	ErrInvalidRequest    = errors.New("collab: invalid request")
	ErrNotMember         = errors.New("collab: member is not in the workspace")
	ErrInvalidAttachment = errors.New("collab: invalid attachment reference")
	ErrInvalidAnchor     = errors.New("collab: invalid anchor")
	ErrQuestionNotFound  = errors.New("collab: question not found")
	ErrNoInjector        = errors.New("collab: no PTY injector")
	// ErrUnauthorizedDecision means the caller did not present the current
	// connected controller's member, session, and generation together.
	ErrUnauthorizedDecision = errors.New("collab: moderation requires the current controller lease")
	ErrClosed               = errors.New("collab: service closed")
)

// Receipt is the durable result of an attempted steer delivery.
type Receipt string

const (
	ReceiptSent      Receipt = "sent"
	ReceiptNotSent   Receipt = "not_sent"
	ReceiptUncertain Receipt = "uncertain"
)

// Injector is the scheduler's actor-aware canonical steering seam. It owns
// PTY acceptance and records the timeline/co-author effects exactly once after
// acceptance. The outcome is empty for a terminal run. delivered follows a
// "queued" outcome as acphost.Session.Prompt says.
type Injector func(ctx context.Context, run domain.RunID, actor domain.MemberID, prompt domain.AgentPrompt, steer bool, delivered func(error)) (string, error)

// AttachmentValidator accepts only an opaque reference to an image or file
// already known to the upload service. A validator is required whenever
// attachments are supplied; the room service never interprets a reference as
// a filesystem path.
type AttachmentValidator func(context.Context, domain.WorkspaceID, domain.RunID, string) error

// AnchorValidator performs any repository/transcript existence check for an
// anchor. The service still applies cheap shape and host-path checks first.
type AnchorValidator func(context.Context, domain.WorkspaceID, domain.RunID, *store.RoomAnchor) error

type Runs interface {
	GetRun(context.Context, domain.RunID) (*domain.Run, error)
	GetMember(context.Context, domain.MemberID) (*domain.Member, error)
	GetWorkspace(context.Context, domain.WorkspaceID) (*domain.Workspace, error)
}

// Workspaces is optional and is used by the overdue worker after a restart.
type Workspaces interface {
	ListWorkspaces(context.Context) ([]*domain.Workspace, error)
}

// ClassifyReceipt maps delivery outcomes to the wire contract. Missing terminal
// sessions, unsupported images, and explicit pre-delivery failures prove no
// write occurred; other errors are uncertain.
func ClassifyReceipt(err error) Receipt {
	if err == nil {
		return ReceiptSent
	}
	if errors.Is(err, ptyhost.ErrNoSession) || errors.Is(err, ptyhost.ErrSessionEnded) || errors.Is(err, acphost.ErrUnsupportedImage) || errors.Is(err, domain.ErrPromptNotSent) {
		return ReceiptNotSent
	}
	return ReceiptUncertain
}

// Config wires one room service. Store and Runs are required; the rest are
// optional only for the corresponding degraded paths.
type Config struct {
	Store      store.CollaborationStore
	Runs       Runs
	Workspaces Workspaces
	Bus        events.Bus
	Control    *control.Service
	Inject     Injector
	// SteerQueued sends a steer queued behind its agent's running turn into
	// that turn, as scheduler.Scheduler.SteerQueued says.
	SteerQueued func(ctx context.Context, run domain.RunID, messageID string) (string, error)
	// BehindTurns lists, by run, the steers queued behind running turns
	// since a time and not told yet, and NoticeQueued records a steer's
	// notice once while it is still queued. With both, a steer queued behind
	// a turn for QueuedBehindTurnAfter is told in the session's history.
	BehindTurns    func(before time.Time) map[domain.RunID][]acphost.Behind
	NoticeQueued   func(run domain.RunID, messageID string, n acphost.Notice) (bool, error)
	Attachments    AttachmentValidator
	Anchor         AnchorValidator
	Now            func() time.Time
	WorkerInterval time.Duration
	// Ready, when supplied, closes only after scheduler recovery has restored
	// persisted runs and their PTY sessions. The overdue worker waits for it
	// before claiming any steer, leaving messages durably queued during boot.
	Ready <-chan struct{}
	// Reattached reports whether this server process adopted a run's
	// session from the agent's keeper, and the tags of what reached the
	// agent if so. With it, steers an earlier server process left queued
	// behind an agent turn are settled once Ready closes and each run's
	// reattach is decided: delivered, sent again, or not sent.
	Reattached func(domain.RunID) (delivered []string, state Reattach)
	// Asleep reports whether Inject would wait for run to wake, and Wake
	// wakes it for a message of actor's. With both, a message an earlier
	// server process left, one whose 45 seconds ended and an approved one
	// wake their session before they are delivered, not within the
	// session's control admission.
	Asleep func(run domain.RunID) bool
	Wake   func(ctx context.Context, run domain.RunID, actor domain.MemberID) error
	// Awaiting says why the session itself still holds a message Inject
	// answered as queued, as one of the store's causes, and TakeBackHeld
	// takes one out of that hold, reporting whether it was in it. With
	// both, a held message is stored with its cause, is held again after a
	// restart and can be taken back by its author.
	Awaiting     func(run domain.RunID, messageID string) string
	TakeBackHeld func(run domain.RunID, messageID string) bool
	// LetGo has run's session let go of the room messages ids names that
	// it holds for its agent, as scheduler.Scheduler.LetGoMessages says,
	// and reports whether it held any. Protect calls it once their rows
	// are cancelled.
	LetGo            func(run domain.RunID, ids []string) bool
	BodyLimit        int
	AttachmentLimit  int
	AttachmentBytes  int
	IdempotencyBytes int
	AnchorBytes      int
}

type MessageInput struct {
	WorkspaceID    domain.WorkspaceID
	RunID          domain.RunID
	ActorID        domain.MemberID
	Kind           store.RoomMessageKind
	Body           string
	Mentions       []store.RoomMention
	Attachments    []string
	Anchor         *store.RoomAnchor
	CorrelationID  string
	IdempotencyKey string
	// ControllerSessionID and ControllerGeneration are required together to
	// prove that a steer came from the current controller session.
	ControllerSessionID  string
	ControllerGeneration uint64
	// A steer held for moderation is delivered as an ordinary next prompt.
	Steer bool
	// Wake wakes the session of a steer. Set, the steer is stored and the
	// people it mentions are told before it is called, and it is delivered
	// after.
	Wake func(context.Context) error
}

// Result contains the persisted message and, for steering, the delivery
// receipt. The zero receipt means the message was room-only.
type Result struct {
	Message *store.RoomMessage
	Receipt Receipt
	Outcome string
	// NotDelivered is why a repeat with steer of a message queued behind the
	// agent's turn sent nothing; Message is then the row as stored.
	NotDelivered string
}

type Status struct {
	WorkspaceID   domain.WorkspaceID
	RunID         domain.RunID
	Protected     bool
	Controller    control.Snapshot
	HasController bool
	QueuedSteers  int
}

// Service is restart-safe because all queued state is in CollaborationStore;
// only the overdue worker goroutine is ephemeral.
// Reattach is what became of the agent session an earlier server process
// left with a run.
type Reattach int

const (
	// Restored: this server process restored the session or started a new
	// one, or the run is gone.
	Restored Reattach = iota
	// Adopted: this server process took the session over from the agent's
	// keeper.
	Adopted
	// Undecided: the run is paused, and reattaches once it resumes.
	Undecided
)

type Service struct {
	cfg        Config
	now        func() time.Time
	mu         sync.Mutex
	running    bool
	closed     bool
	stop       context.CancelFunc
	workerDone chan struct{}
	// stopping closes once the server that started the service stops.
	stopping   <-chan struct{}
	overdueErr error
	dropQueued sync.Once
	// bootAt is when Start ran; steers queued before it are an earlier
	// server process's.
	bootAt time.Time
	// replaying keeps new prompts behind the last held message of their run.
	replaying map[domain.RunID]chan struct{}
	waker     Waker
	// wakeTyped holds the notices whose line a wake typed and whose claim
	// the store then failed: the next try claims one without typing again.
	wakeTyped map[string]struct{}
	// heldMu orders each read of why the session holds a message with the
	// write of it, so the last write follows the session's last change.
	heldMu sync.Mutex
	// waking holds, by message id, a channel closed once the wake wakeFirst
	// makes for the message ends.
	waking sync.Map
	// wakes holds the runs wakeAsleep wakes, and wakers its goroutines.
	wakes  sync.Map
	wakers sync.WaitGroup
}

// OverdueDeliveryError reports the latest overdue worker failure, kept after
// the worker retries.
func (s *Service) OverdueDeliveryError() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.overdueErr
}
func (s *Service) recordOverdueError(err error) {
	s.mu.Lock()
	s.overdueErr = err
	s.mu.Unlock()
	slog.Warn("collab: overdue delivery failed", "error", err)
}

// New creates a room service. It does not start the overdue worker; call Start
// once the process has attached its lifecycle context.
func New(cfg Config) (*Service, error) {
	if cfg.Store == nil || cfg.Runs == nil {
		return nil, fmt.Errorf("%w: store and sessions are required", ErrInvalidRequest)
	}
	if cfg.Now == nil {
		cfg.Now = func() time.Time { return time.Now().UTC() }
	}
	if cfg.WorkerInterval <= 0 {
		cfg.WorkerInterval = time.Second
	}
	if cfg.BodyLimit <= 0 {
		cfg.BodyLimit = DefaultBodyLimit
	}
	if cfg.AttachmentLimit <= 0 {
		cfg.AttachmentLimit = DefaultAttachmentLimit
	}
	if cfg.AttachmentBytes <= 0 {
		cfg.AttachmentBytes = DefaultAttachmentBytes
	}
	if cfg.IdempotencyBytes <= 0 {
		cfg.IdempotencyBytes = DefaultIdempotencyBytes
	}
	if cfg.AnchorBytes <= 0 {
		cfg.AnchorBytes = DefaultAnchorBytes
	}
	return &Service{cfg: cfg, now: cfg.Now}, nil
}

// Start settles the steers an earlier server process left queued behind an
// agent turn, performs an immediate overdue sweep and then keeps sweeping
// until ctx is cancelled. Call it before the scheduler opens agent sessions.
// Calling Start more than once is harmless.
func (s *Service) Start(ctx context.Context) error {
	if ctx == nil {
		return fmt.Errorf("%w: nil context", ErrInvalidRequest)
	}
	var dropErr error
	s.dropQueued.Do(func() {
		s.bootAt = s.now()
		if dropErr = s.unconfirm(ctx); dropErr != nil {
			return
		}
		if s.cfg.Reattached == nil {
			dropErr = s.dropAgentQueued(ctx)
		} else {
			var queued []*store.RoomMessage
			queued, dropErr = s.cfg.Store.ListAgentQueuedRoomMessages(ctx, s.bootAt)
			if dropErr == nil {
				s.beginReplay(queued, nil)
			}
		}
	})
	if dropErr != nil {
		return dropErr
	}
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return ErrClosed
	}
	if s.running {
		s.mu.Unlock()
		return nil
	}
	workerCtx, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	s.running = true
	s.stop = cancel
	s.stopping = workerCtx.Done()
	s.workerDone = done
	s.mu.Unlock()

	go func() {
		defer func() {
			s.wakers.Wait()
			s.mu.Lock()
			s.running = false
			s.stop = nil
			if s.workerDone == done {
				s.workerDone = nil
			}
			close(done)
			s.mu.Unlock()
		}()
		if ready := s.cfg.Ready; ready != nil {
			select {
			case <-ready:
			case <-workerCtx.Done():
				return
			}
		}
		undecided, settled, unsaved := false, map[string]bool{}, map[string]error{}
		if s.cfg.Reattached != nil {
			var err error
			if undecided, err = s.settleAgentQueued(workerCtx, settled, unsaved); err != nil {
				s.recordOverdueError(err)
			}
		}
		if _, err := s.DeliverDue(workerCtx, store.MaxCollaborationPageSize); err != nil {
			s.recordOverdueError(fmt.Errorf("initial overdue delivery: %w", err))
		}
		interval := s.cfg.WorkerInterval
		if interval <= 0 {
			interval = time.Second
		}
		t := time.NewTicker(interval)
		defer t.Stop()
		for {
			select {
			case <-workerCtx.Done():
				return
			case <-t.C:
				if undecided {
					var err error
					if undecided, err = s.settleAgentQueued(workerCtx, settled, unsaved); err != nil {
						s.recordOverdueError(err)
					}
				}
				if _, err := s.DeliverDue(workerCtx, store.MaxCollaborationPageSize); err != nil {
					s.recordOverdueError(fmt.Errorf("periodic overdue delivery: %w", err))
				}
				if err := s.noticeBehindTurn(workerCtx); err != nil {
					s.recordOverdueError(err)
				}
			}
		}
	}()
	return nil
}

// Close stops the overdue worker and waits for it to finish. It is safe to
// call before Start and from multiple callers.
func (s *Service) Close() error {
	s.mu.Lock()
	if s.closed {
		done := s.workerDone
		s.mu.Unlock()
		if done != nil {
			<-done
		}
		return nil
	}
	s.closed = true
	stop := s.stop
	done := s.workerDone
	s.mu.Unlock()
	if stop != nil {
		stop()
	}
	if done != nil {
		<-done
	}
	return nil
}

func (s *Service) Post(ctx context.Context, in MessageInput) (Result, error) {
	if err := s.validateInput(ctx, &in); err != nil {
		return Result{}, err
	}
	if domain.ViaFrom(ctx) == domain.ViaAgentMail {
		return Result{}, fmt.Errorf("%w: a connector client named %q cannot post: the name marks the server's mail wake notices", ErrInvalidRequest, domain.ViaAgentMail)
	}
	run, actor, ws, err := s.scope(ctx, in.WorkspaceID, in.RunID, in.ActorID)
	if err != nil {
		return Result{}, err
	}
	if in.Kind == store.RoomMessageReply {
		if err := s.validateReply(ctx, in, ws); err != nil {
			return Result{}, err
		}
	}
	// Idempotency is an observation path: a retry must still return its
	// durable result after the author's mutable permission has been revoked.
	// A retry with steer of a message queued behind the agent's turn is the
	// exception: it delivers the message now, which a steer's checks gate.
	// One taken by another Deliver now goes the same way, so it answers once
	// that hand-over, which holds the run's admission, settles.
	if lookup, ok := s.cfg.Store.(interface {
		GetRoomMessageByIdempotency(context.Context, domain.MemberID, domain.RunID, string) (*store.RoomMessage, error)
	}); ok {
		if prior, lookupErr := lookup.GetRoomMessageByIdempotency(ctx, actor.ID, run.ID, in.IdempotencyKey); lookupErr == nil {
			if in.Steer && behindTurn(prior) {
				if in.Body == prior.Body && slices.Equal(in.Attachments, prior.Attachments) {
					return s.deliverNow(ctx, in, prior)
				}
				// What its author approved sending may be the repeat's text.
				result, err := s.observeExisting(ctx, prior)
				result.NotDelivered = "the repeat's text or attachments differ from the stored message"
				return result, err
			}
			return s.observeExisting(ctx, prior)
		}
	}
	if err := s.checkMentions(ctx, &in, run); err != nil {
		return Result{}, err
	}
	if in.Kind != store.RoomMessageSteerRequest {
		msg := &store.RoomMessage{
			WorkspaceID: ws.ID, RunID: run.ID, ActorID: actor.ID, Kind: in.Kind,
			Body: in.Body, Mentions: in.Mentions, Attachments: append([]string(nil), in.Attachments...),
			Anchor: cloneAnchor(in.Anchor), CorrelationID: in.CorrelationID,
			IdempotencyKey: in.IdempotencyKey, Via: domain.ViaFrom(ctx),
		}
		now := s.now()
		msg.State = store.RoomMessageSent
		msg.DeliveredAt = &now
		if err := s.cfg.Store.CreateRoomMessage(ctx, msg); err != nil {
			return Result{}, err
		}
		s.publishMentions(ctx, msg.Mentions)
		if err := s.publishMessage(ctx, msg); err != nil {
			return Result{}, err
		}
		return Result{Message: msg, Receipt: ReceiptSent}, nil
	}

	if in.Wake == nil {
		// A paused keeper may need a separate wake before it can replay.
		// Refuse before storing a new message so retry cannot overtake it.
		wait, cancel := context.WithTimeout(ctx, 2*time.Second)
		err := s.waitForReplay(wait, run.ID)
		cancel()
		if errors.Is(err, context.DeadlineExceeded) && ctx.Err() == nil {
			return Result{}, fmt.Errorf("collab: the session is recovering messages after a restart, try again: %w", store.ErrConflict)
		}
		if err != nil {
			return Result{}, err
		}
	}

	var (
		msg              *store.RoomMessage
		immediate        *Result
		immediateFailure *store.RoomMessageFailure
		wakes            bool
	)
	createSteer := func(current control.Snapshot, hasController bool) error {
		freshRun, freshActor, freshWS, err := s.scope(ctx, in.WorkspaceID, in.RunID, in.ActorID)
		if err != nil {
			return err
		}
		if err := mayPostSteer(freshRun, freshActor, freshWS); err != nil {
			return err
		}
		run, actor, ws = freshRun, freshActor, freshWS
		msg = &store.RoomMessage{
			WorkspaceID: ws.ID, RunID: run.ID, ActorID: actor.ID, Kind: in.Kind,
			Body: in.Body, Mentions: in.Mentions, Attachments: append([]string(nil), in.Attachments...),
			Anchor: cloneAnchor(in.Anchor), CorrelationID: in.CorrelationID,
			IdempotencyKey: in.IdempotencyKey, Via: domain.ViaFrom(ctx),
		}
		if inControl(in, current, hasController, actor, run) {
			// Delivery stays inside this admission so the lease cannot
			// change first.
			created, err := s.cfg.Store.CreateClaimedRoomMessage(ctx, msg)
			if err != nil || !created {
				return err
			}
			if wakes = in.Wake != nil; wakes {
				return nil
			}
			s.publishMentions(ctx, msg.Mentions)
			receipt, outcome, failure := s.deliver(ctx, msg, actor, run, func(fn func() error) error { return fn() }, in.Steer)
			immediate, immediateFailure = &Result{Receipt: receipt, Outcome: outcome}, failure
			return nil
		}
		due := s.now().Add(SteeringDelay)
		msg.DeliverAfter = &due
		if err := s.cfg.Store.CreateRoomMessage(ctx, msg); err != nil {
			return err
		}
		wakes = in.Wake != nil && msg.State == store.RoomMessageQueued
		return nil
	}
	if s.cfg.Control != nil {
		if err := s.cfg.Control.AdmitSnapshot(string(run.ID), createSteer); err != nil {
			return Result{}, err
		}
	} else if err := createSteer(control.Snapshot{}, false); err != nil {
		return Result{}, err
	}
	if wakes {
		return s.wakeFirst(ctx, in, msg, actor, run)
	}
	if immediate != nil {
		settleCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), agentDeliveryTimeout)
		defer cancel()
		return s.settleResult(settleCtx, msg, immediate.Receipt, immediate.Outcome, immediateFailure)
	}
	s.publishMentions(ctx, msg.Mentions)
	if err := s.publishMessage(ctx, msg); err != nil {
		return Result{}, err
	}
	if msg.DeliverAfter != nil {
		return Result{Message: msg}, nil
	}
	return s.deliverResult(ctx, msg, actor, run, false, "", nil, in.Steer)
}

func (s *Service) waitForReplay(ctx context.Context, run domain.RunID) error {
	s.mu.Lock()
	replay, stopping := s.replaying[run], s.stopping
	s.mu.Unlock()
	if replay != nil {
		select {
		case <-replay:
		case <-ctx.Done():
			return ctx.Err()
		case <-stopping:
			return ErrClosed
		}
	}
	return nil
}

func (s *Service) observeExisting(ctx context.Context, msg *store.RoomMessage) (Result, error) {
	if msg.Kind != store.RoomMessageSteerRequest && msg.State == store.RoomMessageQueued {
		now := s.now()
		if err := s.cfg.Store.TransitionRoomMessage(ctx, msg.ID, store.RoomMessageSent, &now, nil); err != nil && !errors.Is(err, store.ErrConflict) {
			return Result{}, err
		}
		stored, err := s.cfg.Store.GetRoomMessage(ctx, msg.ID)
		if err != nil {
			return Result{}, err
		}
		msg = stored
		if err := s.publishMessage(ctx, msg); err != nil {
			return Result{}, err
		}
	}
	return Result{Message: msg, Receipt: receiptForState(msg.State)}, nil
}

func (s *Service) validateInput(ctx context.Context, in *MessageInput) error {
	if in.WorkspaceID == "" || in.RunID == "" || in.ActorID == "" || !in.Kind.Valid() || strings.TrimSpace(in.IdempotencyKey) == "" {
		return fmt.Errorf("%w: workspace, session, actor, kind, and idempotency key are required", ErrInvalidRequest)
	}
	if len(in.Body) > s.cfg.BodyLimit || strings.TrimSpace(in.Body) == "" && (in.Kind != store.RoomMessageSteerRequest || len(in.Attachments) == 0) {
		return fmt.Errorf("%w: body is required unless steering with attachments, and must not exceed %d bytes", ErrInvalidRequest, s.cfg.BodyLimit)
	}
	if strings.ContainsRune(in.Body, 0) {
		return fmt.Errorf("%w: body must not contain a NUL byte", ErrInvalidRequest)
	}
	if len(in.IdempotencyKey) > s.cfg.IdempotencyBytes {
		return fmt.Errorf("%w: idempotency key is too long", ErrInvalidRequest)
	}
	if len(in.Attachments) > s.cfg.AttachmentLimit {
		return fmt.Errorf("%w: too many attachments", ErrInvalidAttachment)
	}
	aggregateBytes := len(in.Body)
	for _, ref := range in.Attachments {
		if ref == "" || len(ref) > s.cfg.AttachmentBytes || strings.ContainsAny(ref, "\x00\r\n") || s.cfg.Attachments == nil {
			return ErrInvalidAttachment
		}
		if err := s.cfg.Attachments(ctx, in.WorkspaceID, in.RunID, ref); err != nil {
			return ErrInvalidAttachment
		}
		aggregateBytes += len(ref) + 3
	}
	// Framing adds a fixed overhead on both sides of the terminal limit, so
	// compare payload sizes without allocating a serialized prompt.
	if aggregateBytes > s.cfg.BodyLimit+s.cfg.AttachmentLimit*(s.cfg.AttachmentBytes+3) {
		return fmt.Errorf("%w: serialized message is too large", ErrInvalidRequest)
	}
	if in.Anchor != nil {
		if err := validateAnchor(in.Anchor, s.cfg.AnchorBytes); err != nil {
			return err
		}
		if s.cfg.Anchor != nil {
			if err := s.cfg.Anchor(ctx, in.WorkspaceID, in.RunID, in.Anchor); err != nil {
				return ErrInvalidAnchor
			}
		}
	}
	return nil
}

func receiptForState(state store.RoomMessageState) Receipt {
	switch state {
	case store.RoomMessageSent:
		return ReceiptSent
	case store.RoomMessageNotSent:
		return ReceiptNotSent
	case store.RoomMessageUncertain:
		return ReceiptUncertain
	default:
		return ""
	}
}
func validateAnchor(a *store.RoomAnchor, max int) error {
	if a == nil || len(a.Kind) > 64 || len(a.Path) > max || strings.ContainsRune(a.Kind, '\x00') || strings.ContainsRune(a.Path, '\x00') || a.StartLine < 0 || a.EndLine < 0 || a.EndLine != 0 && a.StartLine > a.EndLine || a.TranscriptOffset < 0 {
		return ErrInvalidAnchor
	}
	if strings.HasPrefix(a.Path, "/") || strings.HasPrefix(a.Path, "\\") || path.IsAbs(a.Path) {
		return ErrInvalidAnchor
	}
	for _, part := range strings.FieldsFunc(a.Path, func(r rune) bool { return r == '/' || r == '\\' }) {
		if part == ".." {
			return ErrInvalidAnchor
		}
	}
	return nil
}

func cloneAnchor(a *store.RoomAnchor) *store.RoomAnchor {
	if a == nil {
		return nil
	}
	copy := *a
	return &copy
}

func (s *Service) scope(ctx context.Context, workspace domain.WorkspaceID, runID domain.RunID, actorID domain.MemberID) (*domain.Run, *domain.Member, *domain.Workspace, error) {
	run, err := s.cfg.Runs.GetRun(ctx, runID)
	if err != nil {
		return nil, nil, nil, err
	}
	if run.WorkspaceID != workspace {
		return nil, nil, nil, ErrNotMember
	}
	ws, err := s.cfg.Runs.GetWorkspace(ctx, workspace)
	if err != nil {
		return nil, nil, nil, err
	}
	actor, err := s.cfg.Runs.GetMember(ctx, actorID)
	if err != nil {
		return nil, nil, nil, err
	}
	if actor.Pending {
		return nil, nil, nil, ErrNotMember
	}
	return run, actor, ws, nil
}

func (s *Service) validateReply(ctx context.Context, in MessageInput, ws *domain.Workspace) error {
	if in.CorrelationID == "" {
		return ErrQuestionNotFound
	}
	q, err := s.cfg.Store.GetRoomMessage(ctx, in.CorrelationID)
	if err != nil {
		return fmt.Errorf("%w: %v", ErrQuestionNotFound, err)
	}
	if q.WorkspaceID != ws.ID || q.RunID != in.RunID || q.Kind != store.RoomMessageQuestion {
		return ErrQuestionNotFound
	}
	return nil
}

func (s *Service) authorizeDecision(run domain.RunID, actor domain.MemberID, session string, generation uint64) error {
	if s.cfg.Control == nil || s.cfg.Control.ValidateMember(string(run), actor, session, generation) != nil {
		return ErrUnauthorizedDecision
	}
	return nil
}

// settleRoomMessage records how msg's delivery ended and publishes it. A
// message the session holds for its agent was recorded as it left the
// delivery's admission, so it is only published.
func (s *Service) settleRoomMessage(ctx context.Context, msg *store.RoomMessage, receipt Receipt, agentQueued bool, notSent *store.RoomMessageFailure) error {
	if !agentQueued {
		if err := s.recordReceipt(ctx, msg, receipt, notSent); err != nil {
			return err
		}
	}
	stored, err := s.cfg.Store.GetRoomMessage(ctx, msg.ID)
	if err != nil {
		return err
	}
	return s.publishMessage(ctx, stored)
}

func (s *Service) recordReceipt(ctx context.Context, msg *store.RoomMessage, receipt Receipt, notSent *store.RoomMessageFailure) error {
	var (
		state     store.RoomMessageState
		delivered *time.Time
		failure   *store.RoomMessageFailure
	)
	switch receipt {
	case ReceiptSent:
		state = store.RoomMessageSent
		now := s.now()
		delivered = &now
	case ReceiptNotSent:
		state = store.RoomMessageNotSent
		failure = notSent
	case ReceiptUncertain:
		state = store.RoomMessageUncertain
		failure = &store.RoomMessageFailure{Code: "write_uncertain", Message: "delivery outcome uncertain", Retryable: true}
	default:
		state = store.RoomMessageSent
		failure = &store.RoomMessageFailure{Code: "write_uncertain", Message: "delivery outcome uncertain", Retryable: true}
	}
	err := s.cfg.Store.TransitionRoomMessage(ctx, msg.ID, state, delivered, failure)
	if !errors.Is(err, store.ErrConflict) {
		return err
	}
	// deliver records a message waiting for the agent before handing it
	// over, so one it handed over is sent already; the agent's delivery
	// settles it.
	var settled bool
	var settleErr error
	switch receipt {
	case ReceiptSent:
		stored, getErr := s.cfg.Store.GetRoomMessage(ctx, msg.ID)
		if getErr != nil {
			return getErr
		}
		settled = stored.State == store.RoomMessageSent
	case ReceiptNotSent:
		settled, settleErr = s.cfg.Store.SettleRoomMessageAgentDelivery(ctx, msg.ID, failure)
	case ReceiptUncertain:
		settled, settleErr = s.cfg.Store.MarkRoomMessageAgentUncertain(ctx, msg.ID, failure)
	}
	if settleErr != nil || settled {
		return settleErr
	}
	return err
}

// List returns a bounded, newest-first room page after validating run scope.
func (s *Service) List(ctx context.Context, workspace domain.WorkspaceID, run domain.RunID, before string, limit int) (*store.RoomMessagePage, error) {
	if workspace == "" {
		return nil, ErrInvalidRequest
	}
	if _, err := s.cfg.Runs.GetWorkspace(ctx, workspace); err != nil {
		return nil, err
	}
	if run != "" {
		r, err := s.cfg.Runs.GetRun(ctx, run)
		if err != nil {
			return nil, err
		}
		if r.WorkspaceID != workspace {
			return nil, ErrNotMember
		}
	}
	if limit <= 0 || limit > store.MaxCollaborationPageSize {
		limit = DefaultPageSize
	}
	return s.cfg.Store.ListRoomMessages(ctx, workspace, run, before, limit)
}

// Status returns a bounded summary and never includes storage paths.
func (s *Service) Status(ctx context.Context, workspace domain.WorkspaceID, run domain.RunID) (Status, error) {
	r, err := s.cfg.Runs.GetRun(ctx, run)
	if err != nil {
		return Status{}, err
	}
	if r.WorkspaceID != workspace {
		return Status{}, ErrNotMember
	}
	if _, err := s.cfg.Runs.GetWorkspace(ctx, workspace); err != nil {
		return Status{}, err
	}
	result := Status{WorkspaceID: workspace, RunID: run, Protected: r.Protected}
	if s.cfg.Control != nil {
		result.Controller, result.HasController = s.cfg.Control.Status(string(run))
	}
	before := ""
	seen := make(map[string]struct{})
	for {
		if before != "" {
			if _, exists := seen[before]; exists {
				break
			}
			seen[before] = struct{}{}
		}
		page, err := s.cfg.Store.ListRoomMessages(ctx, workspace, run, before, store.MaxCollaborationPageSize)
		if err != nil {
			return Status{}, err
		}
		for _, msg := range page.Items {
			if msg.Kind == store.RoomMessageSteerRequest && msg.State == store.RoomMessageQueued {
				result.QueuedSteers++
			}
		}
		next := page.NextBefore
		if next == "" || len(page.Items) == 0 || next == before {
			break
		}
		before = next
	}
	return result, nil
}

func (s *Service) scopeRunActor(ctx context.Context, runID domain.RunID, actorID domain.MemberID) (*domain.Run, *domain.Member, *domain.Workspace, error) {
	run, err := s.cfg.Runs.GetRun(ctx, runID)
	if err != nil {
		return nil, nil, nil, err
	}
	actor, err := s.cfg.Runs.GetMember(ctx, actorID)
	if err != nil {
		return nil, nil, nil, err
	}
	if actor.Pending {
		return nil, nil, nil, ErrNotMember
	}
	ws, err := s.cfg.Runs.GetWorkspace(ctx, run.WorkspaceID)
	if err != nil {
		return nil, nil, nil, err
	}
	return run, actor, ws, nil
}

// Protect fences the live controller and, in the transaction that protects
// the session, cancels every message of a member other than its owner and
// admins that waits for its agent, wherever the session holds it: a
// person's message reaches the agent only through a store write that takes
// it while it waits. Publication occurs after that
// safety boundary; publication failures are returned after the durable
// change.
func (s *Service) Protect(ctx context.Context, runID domain.RunID, by domain.MemberID) error {
	run, actor, ws, err := s.scopeRunActor(ctx, runID, by)
	if err != nil {
		return err
	}
	if err := permissions.Check(permissions.Protect, permissions.ActorOf(actor), permissions.Target{Workspace: ws.ID, Owner: run.MemberID}); err != nil {
		return err
	}
	protector, ok := s.cfg.Store.(store.RunProtectionStore)
	if !ok {
		return fmt.Errorf("%w: store cannot protect sessions", ErrInvalidRequest)
	}
	var cancelled []*store.RoomMessage
	commit := func() error {
		var err error
		cancelled, err = protector.SetRunProtectedAndCancelQueuedSteerRequests(ctx, runID, true, by, s.now())
		return err
	}
	if s.cfg.Control != nil {
		if _, err := s.cfg.Control.AdmitRevoke(string(runID), control.RevocationPermission, commit); err != nil {
			return err
		}
	} else if err := commit(); err != nil {
		return err
	}
	if s.cfg.LetGo != nil && len(cancelled) > 0 {
		ids := make([]string, len(cancelled))
		for i, msg := range cancelled {
			ids[i] = msg.ID
		}
		s.cfg.LetGo(runID, ids)
	}
	errs := []error{s.publishProtected(ctx, run, by)}
	for _, msg := range cancelled {
		errs = append(errs, s.publishMessage(ctx, msg))
	}
	return errors.Join(errs...)
}

// Purge is the explicit cancellation operation used by cleanup. It fences
// delivery admission while the queued-only CAS runs, then publishes winners.
func (s *Service) Purge(ctx context.Context, runID domain.RunID, by domain.MemberID) error {
	run, actor, ws, err := s.scopeRunActor(ctx, runID, by)
	if err != nil {
		return err
	}
	if err := permissions.Check(permissions.Protect, permissions.ActorOf(actor), permissions.Target{Workspace: ws.ID, Owner: run.MemberID}); err != nil {
		return err
	}
	return s.cancelQueued(ctx, runID, by)
}
func (s *Service) cancelQueued(ctx context.Context, runID domain.RunID, by domain.MemberID) error {
	var msgs []*store.RoomMessage
	commit := func() error {
		var err error
		msgs, err = s.cfg.Store.CancelQueuedSteerRequests(ctx, runID, by, s.now())
		return err
	}
	if s.cfg.Control != nil {
		if _, err := s.cfg.Control.AdmitRevoke(string(runID), control.RevocationRevoked, commit); err != nil {
			return err
		}
	} else if err := commit(); err != nil {
		return err
	}
	var publicationErrs []error
	for _, msg := range msgs {
		if err := s.publishMessage(ctx, msg); err != nil {
			publicationErrs = append(publicationErrs, err)
		}
	}
	if len(publicationErrs) != 0 {
		return errors.Join(publicationErrs...)
	}
	return nil
}
