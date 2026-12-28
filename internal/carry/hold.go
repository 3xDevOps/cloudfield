package carry

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/store"
)

// The codes of a need whose push is not held, besides grant.CouldPass's
// own.
const (
	// CodeCarryRequest: a carried session's own request goes to the person.
	CodeCarryRequest = "carry_request"
	// CodeNeedKind: only an open question or a permission request is held.
	CodeNeedKind = "need_kind"
	// CodeUnwired: the server reads no wake status, event route or grant.
	CodeUnwired = "unwired"
	// CodeNoWake: a wake cannot run for the member now.
	CodeNoWake = "no_wake"
	// CodeNotRouted: the need's member event is not routed to a wake.
	CodeNotRouted = "not_routed"
	// CodeTooLate: the claim time is not after now.
	CodeTooLate = "too_late"
	// CodeOutsideTree: the member's agents do not read the carried
	// session, so their Assistant cannot answer it.
	CodeOutsideTree = "outside_tree"
)

const (
	claimWithin = 5 * time.Minute
	capWithin   = 15 * time.Minute
	// owedWithin is how long after its release a need not yet pushed is
	// read again at a start.
	owedWithin = 24 * time.Hour
)

// HoldStore is what a hold reads and writes.
type HoldStore interface {
	QuestionByID(ctx context.Context, id string) (*store.Question, error)
	InsertCarryHold(ctx context.Context, h *store.CarryHold) error
	GetCarryHold(ctx context.Context, member domain.MemberID, needKey string) (*store.CarryHold, error)
	HoldCarryToCap(ctx context.Context, member domain.MemberID, needKey string) (bool, error)
	ReleaseCarryHolds(ctx context.Context, r store.CarryHoldRelease) ([]*store.CarryHold, error)
	MarkCarryHoldPushed(ctx context.Context, member domain.MemberID, needKey string, at time.Time) error
	CarryHoldOwed(ctx context.Context, member domain.MemberID, needKey string) (bool, error)
	OwedCarryHoldRuns(ctx context.Context, since time.Time) ([]domain.RunID, error)
	DueCarryHolds(ctx context.Context, now time.Time, limit int) ([]*store.CarryHold, error)
	CarriedTreeOf(ctx context.Context, member domain.MemberID, run domain.RunID) (*store.CarriedTree, error)
}

// WakeStatus is whether the Assistant's status holds every wake of a
// member now: signed out, no wake turns, a usage limit, a spent budget, a
// hold or Pause.
type WakeStatus interface {
	WakeHeld(ctx context.Context, member domain.MemberID) (bool, error)
}

// EventRoutes records the member event of a need when it has none, and
// reports whether it is routed open, to a wake.
type EventRoutes interface {
	RoutedOpen(ctx context.Context, member domain.MemberID, item HoldItem) (bool, error)
}

// Passer is grant.CouldPass: whether the member's Assistant could answer
// item alone, and the code when it could not.
type Passer interface {
	CouldPass(ctx context.Context, member domain.MemberID, item HoldItem) (bool, string)
}

// HoldNeed is a need the push path is about to announce: Key is its domain
// need key, Question the question's id for a question, Request the request
// for a permission request, Since when it arose (zero for a request).
type HoldNeed struct {
	Key      string
	Question string
	Request  *domain.RunInputRequest
	Since    time.Time
}

// HoldItem is a need as the decision's reads see it.
type HoldItem struct {
	Key      string
	Run      *domain.Run
	Question *store.Question
	Request  *domain.RunInputRequest
}

// HoldDecision is when a need's push goes, the zero time for now, and the
// code of why it does not wait, empty while it waits.
type HoldDecision struct {
	Until time.Time
	Code  string
}

// Holder decides whether a need's push waits while the member's Assistant
// may answer it, and releases it. Recheck has the push path read run
// again; Now defaults to time.Now.
type Holder struct {
	Store HoldStore
	// Carry decides which agents read a carried session; nil reads every
	// session as readable.
	Carry   *Service
	Wakes   WakeStatus
	Events  EventRoutes
	Passes  Passer
	Recheck func(run domain.RunID)
	Now     func() time.Time
}

// Wired reports whether h reads the wake status, event routes and grant a
// hold needs; one that does not holds nothing.
func (h *Holder) Wired() bool { return h.Wakes != nil && h.Events != nil && h.Passes != nil }

func (h *Holder) now() time.Time {
	if h.Now == nil {
		return time.Now()
	}
	return h.Now()
}

// Hold is Decide's time.
func (h *Holder) Hold(ctx context.Context, member domain.MemberID, run *domain.Run, need HoldNeed) (time.Time, error) {
	d, err := h.Decide(ctx, member, run, need)
	return d.Until, err
}

// Decide returns until when member's need waits. A need with a row waits
// while it is holding, its until has not passed and its question did not
// change; one whose until passed or whose question changed is released.
// A need with no row is held only when it is an open question or a
// permission request outside a carry request, the member's agents read its
// session, a wake can run, its event
// is routed to a wake, the grant could pass it and its claim time is
// after now. Any read error means push now.
func (h *Holder) Decide(ctx context.Context, member domain.MemberID, run *domain.Run, need HoldNeed) (HoldDecision, error) {
	row, err := h.Store.GetCarryHold(ctx, member, need.Key)
	if err == nil {
		return h.held(ctx, row, need)
	}
	if !errors.Is(err, store.ErrNotFound) {
		return HoldDecision{}, err
	}
	item := HoldItem{Key: need.Key, Run: run, Request: need.Request}
	switch {
	case need.Request != nil && (need.Request.SessionID == domain.CarrySessionID || strings.HasPrefix(need.Request.ID, domain.CarryRequestPrefix)):
		return HoldDecision{Code: CodeCarryRequest}, nil
	case need.Request != nil && need.Request.Kind != "permission", need.Request == nil && need.Question == "":
		return HoldDecision{Code: CodeNeedKind}, nil
	case !h.Wired():
		return HoldDecision{Code: CodeUnwired}, nil
	case !h.Carry.Readable(ctx, Viewer{Member: member}, run.ID):
		return HoldDecision{Code: CodeOutsideTree}, nil
	}
	if need.Question != "" {
		if item.Question, err = h.Store.QuestionByID(ctx, need.Question); err != nil {
			return HoldDecision{}, fmt.Errorf("carry: read question %s to hold its push: %w", need.Question, err)
		}
	}
	held, err := h.Wakes.WakeHeld(ctx, member)
	if err != nil || held {
		return HoldDecision{Code: codeUnless(err, CodeNoWake)}, err
	}
	open, err := h.Events.RoutedOpen(ctx, member, item)
	if err != nil || !open {
		return HoldDecision{Code: codeUnless(err, CodeNotRouted)}, err
	}
	if pass, code := h.Passes.CouldPass(ctx, member, item); !pass {
		return HoldDecision{Code: code}, nil
	}
	now := h.now()
	row = &store.CarryHold{MemberID: member, NeedKey: need.Key, RunID: run.ID, AroseAt: need.Since}
	if row.AroseAt.IsZero() {
		row.AroseAt = now
	}
	row.ClaimBy, row.CapAt = row.AroseAt.Add(claimWithin), row.AroseAt.Add(capWithin)
	if q := item.Question; q != nil {
		row.ItemVersion = q.Version
		if q.Deadline != nil {
			half := q.Deadline.Sub(row.AroseAt) / 2
			row.ClaimBy, row.CapAt = row.AroseAt.Add(min(claimWithin, half)), row.AroseAt.Add(min(capWithin, half))
		}
	}
	if !row.ClaimBy.After(now) {
		return HoldDecision{Code: CodeTooLate}, nil
	}
	row.UntilAt = row.ClaimBy
	if err = h.Store.InsertCarryHold(ctx, row); errors.Is(err, store.ErrConflict) {
		return h.Decide(ctx, member, run, need)
	}
	if err != nil {
		return HoldDecision{}, err
	}
	return HoldDecision{Until: row.UntilAt}, nil
}

func codeUnless(err error, code string) string {
	if err != nil {
		return ""
	}
	return code
}

// held decides for a need that has a row. A holding need whose tree its
// member no longer carries is released, whether or not carry.set
// released it.
func (h *Holder) held(ctx context.Context, row *store.CarryHold, need HoldNeed) (HoldDecision, error) {
	if row.State != store.CarryHolding {
		return HoldDecision{Code: row.ReleasedWhy}, nil
	}
	why := Release("")
	tree, treeErr := h.Store.CarriedTreeOf(ctx, row.MemberID, row.RunID)
	if treeErr != nil && !errors.Is(treeErr, store.ErrNotFound) {
		return HoldDecision{}, fmt.Errorf("carry: read the carried tree of a held push: %w", treeErr)
	}
	if tree != nil && tree.State != store.CarriedCarried {
		why = ReleaseCarryChanged
	}
	if why == "" && need.Question != "" {
		q, err := h.Store.QuestionByID(ctx, need.Question)
		if err != nil {
			return HoldDecision{}, fmt.Errorf("carry: read question %s of a held push: %w", need.Question, err)
		}
		if q.Version > row.ItemVersion {
			why = ReleaseReplaced
		}
	}
	if why == "" && !row.UntilAt.After(h.now()) {
		why = dueRelease(row)
	}
	if why == "" {
		return HoldDecision{Until: row.UntilAt}, nil
	}
	if _, err := h.Store.ReleaseCarryHolds(ctx, store.CarryHoldRelease{Member: row.MemberID, NeedKey: row.NeedKey,
		Why: string(why), At: h.now()}); err != nil {
		return HoldDecision{}, err
	}
	return HoldDecision{Code: string(why)}, nil
}

// dueRelease is the release of a hold whose until passed: its claim time
// with no wake sent, else its cap.
func dueRelease(row *store.CarryHold) Release {
	if row.UntilAt.Before(row.CapAt) {
		return ReleaseClaimTimeout
	}
	return ReleaseCap
}

// WakePrompted moves the hold of member's need to its cap: a wake holding
// its event was sent its prompt.
func (h *Holder) WakePrompted(ctx context.Context, member domain.MemberID, needKey string) error {
	_, err := h.Store.HoldCarryToCap(ctx, member, needKey)
	return err
}

// Pushed records that the push path announced member's need.
func (h *Holder) Pushed(ctx context.Context, member domain.MemberID, needKey string, at time.Time) error {
	return h.Store.MarkCarryHoldPushed(ctx, member, needKey, at)
}

// OwedRuns lists the sessions of the needs released within owedWithin
// that are not yet pushed.
func (h *Holder) OwedRuns(ctx context.Context) ([]domain.RunID, error) {
	return h.Store.OwedCarryHoldRuns(ctx, h.now().Add(-owedWithin))
}

// Owed reports whether member's need was released and is not yet pushed.
func (h *Holder) Owed(ctx context.Context, member domain.MemberID, needKey string) (bool, error) {
	return h.Store.CarryHoldOwed(ctx, member, needKey)
}
