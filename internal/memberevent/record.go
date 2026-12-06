package memberevent

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/grant"
	"github.com/3xDevOps/cloudfield/internal/protocol"
	"github.com/3xDevOps/cloudfield/internal/store"
)

// Event is one need a producer saw for Member. Run is the session it is
// about as the producer read it; with Run nil, RunID names a session the
// recorder reads, and neither is set for a card. UsageLimit is whether the
// scheduler recorded that the run's agent stopped on its usage limit.
type Event struct {
	Member     domain.MemberID
	NeedKey    string
	Kind       string
	Run        *domain.Run
	RunID      domain.RunID
	UsageLimit bool
	Payload    store.MemberEventPayload
}

// Store is what the recorder reads and writes.
type Store interface {
	store.MemberEventStore
	DelegateEngaged(ctx context.Context, member domain.MemberID) (bool, error)
	DelegateAuthority(ctx context.Context, member domain.MemberID, workspace domain.WorkspaceID) (*store.Authority, error)
	GetRun(ctx context.Context, id domain.RunID) (*domain.Run, error)
	GetWorkspace(ctx context.Context, id domain.WorkspaceID) (*domain.Workspace, error)
}

// Recorder records and routes events.
type Recorder struct {
	Store Store
	Now   func() time.Time
}

// New returns a recorder on st.
func New(st Store) *Recorder { return &Recorder{Store: st, Now: time.Now} }

// Record routes e and records it once per need, for a member who uses
// grants; for anyone else it does nothing. A need recorded before stays as
// it was routed, unless e settles it: then an open or inbox event becomes
// handled. A needs-input report in a workspace with questions on records
// nothing: coord files its question with the report, and that question's
// event is the need's one.
func (r *Recorder) Record(ctx context.Context, e Event) error {
	engaged, err := r.Store.DelegateEngaged(ctx, e.Member)
	if err != nil {
		return fmt.Errorf("record event %s: %w", e.NeedKey, err)
	}
	if !engaged {
		return nil
	}
	if e.Run == nil && e.RunID != "" {
		if e.Run, err = r.Store.GetRun(ctx, e.RunID); err != nil {
			return fmt.Errorf("record event %s: read session %s: %w", e.NeedKey, e.RunID, err)
		}
	}
	now := r.Now()
	f := Facts{Kind: e.Kind, Own: true, UsageLimit: e.UsageLimit, Payload: e.Payload}
	if run := e.Run; run != nil {
		f.Own = run.MemberID == e.Member && !run.AdoptionNeeded
		f.Payload.WorkspaceID = run.WorkspaceID
		if e.Kind == KindReport {
			f.Payload.ReasonPrefix = ReasonPrefix(run.Reason)
		}
		if e.Kind == KindReport && !f.Payload.Finished && f.Payload.ReasonPrefix == domain.NeedsInputReasonPrefix {
			ws, werr := r.Store.GetWorkspace(ctx, run.WorkspaceID)
			if werr != nil {
				return fmt.Errorf("record event %s: read workspace %s: %w", e.NeedKey, run.WorkspaceID, werr)
			}
			if ws.Questions {
				return nil
			}
		}
		if c, ok := Capability(f); ok && f.Own {
			a, aerr := r.Store.DelegateAuthority(ctx, e.Member, run.WorkspaceID)
			switch {
			case errors.Is(aerr, store.ErrNotFound):
			case aerr != nil:
				return fmt.Errorf("record event %s: %w", e.NeedKey, aerr)
			default:
				if d := grant.Holds(a, run.WorkspaceID, c, now); d.Kind == grant.Pass {
					f.Inside, f.Payload.GrantID, f.Payload.GrantVersion = true, d.GrantID, d.GrantVersion
				}
			}
		}
	}
	route := Decide(f)
	f.Payload.Route = route.Reason
	ev := &store.MemberEvent{MemberID: e.Member, NeedKey: e.NeedKey, Kind: e.Kind, Priority: Priority(f),
		Payload: f.Payload, State: route.State, CreatedAt: now}
	if e.Run != nil {
		ev.RunID = e.Run.ID
	}
	created, err := r.Store.RecordMemberEvent(ctx, ev)
	if err != nil || created || route.State != store.MemberEventHandled {
		return err
	}
	for _, from := range []string{store.MemberEventOpen, store.MemberEventInbox} {
		moved, merr := r.Store.MoveMemberEvent(ctx, e.Member, e.NeedKey, from, store.MemberEventHandled, now)
		if merr != nil || moved {
			return merr
		}
	}
	return nil
}

// QuestionEvent is question q as its owner's event: open, or settled once
// closed.
func QuestionEvent(q *store.Question) Event {
	p := store.MemberEventPayload{Urgency: q.Urgency, InPerson: q.InPerson, Deadline: q.Deadline}
	if q.State != protocol.QuestionOpen {
		p.Settled = q.State
	}
	return Event{Member: q.OwnerMemberID, NeedKey: domain.QuestionNeed(q.ID), Kind: KindQuestion, RunID: q.RunID, Payload: p}
}

// Observes reports whether member's grant in workspace ws lets their
// delegate observe now (grant.Observes).
func (r *Recorder) Observes(ctx context.Context, member domain.MemberID, ws domain.WorkspaceID) (bool, error) {
	a, err := r.Store.DelegateAuthority(ctx, member, ws)
	if errors.Is(err, store.ErrNotFound) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("read the grant of %s in %s: %w", member, ws, err)
	}
	return grant.Observes(a, r.Now()), nil
}

// CloseBatches closes every wake batch whose close time has come.
func (r *Recorder) CloseBatches(ctx context.Context) error {
	_, err := r.Store.CloseWakeBatches(ctx, r.Now())
	return err
}
