package memberevent

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/grant"
	"github.com/3xDevOps/cloudfield/internal/protocol"
	"github.com/3xDevOps/cloudfield/internal/store"
)

// Event is one need a producer saw for Member. Run is the session it is
// about as the producer read it; with Run nil, RunID names a session the
// recorder reads, and neither is set for a card. UsageLimit is whether the
// scheduler recorded that the run stopped on its usage limit.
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
	DelegateEngagedMembers(ctx context.Context) ([]domain.MemberID, error)
	UsesAssistant(ctx context.Context, member domain.MemberID) (bool, error)
	AssistantWakeMembers(ctx context.Context) ([]domain.MemberID, error)
	AssistantSettings(ctx context.Context, member domain.MemberID) (store.AssistantSettings, error)
	WakeHold(ctx context.Context, member domain.MemberID) (*store.WakeHold, error)
	GetPause(ctx context.Context, member domain.MemberID) (*store.Pause, error)
	GetGrant(ctx context.Context, member domain.MemberID, workspace domain.WorkspaceID) (*store.Grant, error)
	DelegateAuthority(ctx context.Context, member domain.MemberID, workspace domain.WorkspaceID) (*store.Authority, error)
	GetRun(ctx context.Context, id domain.RunID) (*domain.Run, error)
	GetWorkspace(ctx context.Context, id domain.WorkspaceID) (*domain.Workspace, error)
}

var _ Store = (*store.DB)(nil)

// Recorder records and routes events.
type Recorder struct {
	Store Store
	Now   func() time.Time
	// Wake is the assistant-wake server option: with it on, every own
	// session of a member who uses the Assistant is recorded, and routed by
	// Eligible.
	Wake bool
	// Level is the context level an event of kind on run brings, in its
	// text form; nil, or "" for a kind it does not know, is outside.
	Level func(ctx context.Context, member domain.MemberID, kind string, run *domain.Run) (string, error)
	// Held reports whether member is held since turning the Assistant off;
	// nil holds nobody.
	Held func(ctx context.Context, member domain.MemberID) (bool, error)
}

// outside is the lowest context level, which an event with no known level
// counts at.
const outside = "outside"

// New returns a recorder on st.
func New(st Store) *Recorder { return &Recorder{Store: st, Now: time.Now} }

// Record routes e and records it once per need, for a member who uses
// grants, or with Wake on the Assistant; for anyone else it does nothing.
// A need recorded before stays as it was routed, unless e settles it: then
// an open, inbox, woken or over-budget event becomes handled, out of its
// batch, whoever the member is now. A needs-input report in a workspace
// with questions on records nothing: coord files its question with the
// report, and that question's event is the need's one.
func (r *Recorder) Record(ctx context.Context, e Event) error {
	if e.Payload.Settled != "" {
		moved, err := r.Store.SettleMemberEvent(ctx, e.Member, e.NeedKey, r.Now())
		if err != nil || moved {
			return err
		}
	}
	engaged, err := r.Store.DelegateEngaged(ctx, e.Member)
	if err != nil {
		return fmt.Errorf("record event %s: %w", e.NeedKey, err)
	}
	if !engaged && r.Wake {
		if engaged, err = r.Store.UsesAssistant(ctx, e.Member); err != nil {
			return fmt.Errorf("record event %s: %w", e.NeedKey, err)
		}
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
	if e.Kind == KindReport && e.Run != nil {
		// Read after now: a change from here on is later than the event,
		// which a wake then finds superseded.
		cur, cerr := r.Store.GetRun(ctx, e.Run.ID)
		if cerr != nil {
			return fmt.Errorf("record event %s: read session %s: %w", e.NeedKey, e.Run.ID, cerr)
		}
		was, is := e.Run.StatusChangedAt, cur.StatusChangedAt
		if (was == nil) != (is == nil) || was != nil && !was.Equal(*is) {
			return nil
		}
	}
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
	ev := &store.MemberEvent{MemberID: e.Member, NeedKey: e.NeedKey, Kind: e.Kind, CreatedAt: now}
	if run := e.Run; run != nil {
		ev.RunID = run.ID
		if r.Wake {
			if ev.TreeRoot, ev.Level, err = r.place(ctx, e.Member, e.Kind, run); err != nil {
				return fmt.Errorf("record event %s: %w", e.NeedKey, err)
			}
			if f.Own {
				el, eerr := r.Eligible(ctx, e.Member, run.WorkspaceID)
				if eerr != nil {
					return fmt.Errorf("record event %s: %w", e.NeedKey, eerr)
				}
				f.Eligibility = &el
			}
		}
	}
	route := Decide(f)
	f.Payload.Route = route.Reason
	ev.Priority, ev.Payload, ev.State = Priority(f), f.Payload, route.State
	created, err := r.Store.RecordMemberEvent(ctx, ev)
	if err != nil || created || route.State != store.MemberEventHandled {
		return err
	}
	_, err = r.Store.SettleMemberEvent(ctx, e.Member, e.NeedKey, now)
	return err
}

// place is the tree root of run and the context level an event of kind on
// it brings.
func (r *Recorder) place(ctx context.Context, member domain.MemberID, kind string, run *domain.Run) (domain.RunID, string, error) {
	root := run.RootRunID
	if root == "" {
		root = run.ID
	}
	level := ""
	if r.Level != nil {
		var err error
		if level, err = r.Level(ctx, member, kind, run); err != nil {
			return "", "", fmt.Errorf("context level: %w", err)
		}
	}
	if level == "" {
		level = outside
	}
	return root, level, nil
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

// Members lists the members whose own sessions are followed for events:
// every member who uses grants, and with Wake on every member who uses
// the Assistant.
func (r *Recorder) Members(ctx context.Context) ([]domain.MemberID, error) {
	members, err := r.Store.DelegateEngagedMembers(ctx)
	if err != nil || !r.Wake {
		return members, err
	}
	more, err := r.Store.AssistantWakeMembers(ctx)
	if err != nil {
		return nil, err
	}
	for _, m := range more {
		if !slices.Contains(members, m) {
			members = append(members, m)
		}
	}
	return members, nil
}

// Follows reports whether member's own sessions in ws are followed for
// events: their grant observes, or with Wake on they use the Assistant,
// whether or not it may wake now, so a need that waits is still counted.
func (r *Recorder) Follows(ctx context.Context, member domain.MemberID, ws domain.WorkspaceID) (bool, error) {
	if ok, err := r.Observes(ctx, member, ws); err != nil || ok || !r.Wake {
		return ok, err
	}
	return r.Store.UsesAssistant(ctx, member)
}

// Waking reports whether the assistant-wake server option is on.
func (r *Recorder) Waking() bool { return r.Wake }

// CloseBatches closes every wake batch whose close time has come.
func (r *Recorder) CloseBatches(ctx context.Context) error {
	_, err := r.Store.CloseWakeBatches(ctx, r.Now())
	return err
}
