package carry

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"time"

	"github.com/3xDevOps/cloudfield/internal/carry/reason"
	"github.com/3xDevOps/cloudfield/internal/class"
	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/protocol"
	"github.com/3xDevOps/cloudfield/internal/store"
)

// FactStore is what QuestionReader reads from the store.
type FactStore interface {
	GetRun(ctx context.Context, id domain.RunID) (*domain.Run, error)
	QuestionByID(ctx context.Context, id string) (*store.Question, error)
	MemberLevel(ctx context.Context, member domain.MemberID) (*store.MemberLevel, error)
	GetGrant(ctx context.Context, member domain.MemberID, ws domain.WorkspaceID) (*store.Grant, error)
	GetCeiling(ctx context.Context, ws domain.WorkspaceID) (*store.Ceiling, error)
	GetPause(ctx context.Context, member domain.MemberID) (*store.Pause, error)
	GetScopePause(ctx context.Context, scope string) (*store.ScopedPause, error)
	StepsOn() []int
}

// Unread reads the facts of a call that no store record holds. A read
// with no function gives an error, so its call becomes a card.
type Unread struct {
	// Question is the question's classed facts and the verdict stored for it.
	Question func(ctx context.Context, q *store.Question) (class.QuestionFacts, class.Verdict, error)
	// Controller is who controls the session now, "" for nobody.
	Controller   func(ctx context.Context, run *domain.Run) (domain.MemberID, error)
	Held         func(ctx context.Context, c Call) (bool, error)
	BringNext    func(ctx context.Context, c Call) (reason.Reason, error)
	Stuck        func(ctx context.Context, c Call) (reason.Reason, error)
	Budget       func(ctx context.Context, c Call) (used, limit int, err error)
	LevelVerdict func(ctx context.Context, c Call) (string, error)
}

// QuestionReader reads the facts of an answer to a question as they are
// now: from the store the session, the question, the member's level and
// its withheld capabilities, the grant in the session's workspace, which
// counts as none when revoked, expired or not written by a level, what
// the workspace's ceiling lets it hold, the Pause that holds and the
// tree's carried state; the rest from Unread.
// It reads no widening rule, so none lifts a call.
type QuestionReader struct {
	svc    *Service
	db     FactStore
	unread Unread
	now    func() time.Time
}

// NewQuestionReader reads with svc's carried state, db and unread.
func NewQuestionReader(svc *Service, db FactStore, unread Unread) *QuestionReader {
	return &QuestionReader{svc: svc, db: db, unread: unread, now: time.Now}
}

var errUnread = errors.New("no record holds this fact")

// ErrFactsChanged fails a read whose facts changed while they were read,
// or are not at the versions the call's decision saw.
var ErrFactsChanged = errors.New("carry: the facts changed while they were read")

// Read is a Reader for question.answer. It reads these records before
// and after the rest: the question's state, version and options; the
// session's owner, home member, adoption and whether it ended; the tree's
// carried state and row version; the member's level and accepted steps;
// the grant's version and whether a level wrote it; the ceiling's version
// and what it lets the grant hold; and the Pause that holds. Versions only
// grow, so equal reads held together between them; a difference fails the
// read with ErrFactsChanged, which, like every failed read, is a
// read_error card: "I couldn't check this: a fact it depends on could
// not be read."
func (r *QuestionReader) Read(ctx context.Context, c Call) (CallFacts, error) {
	if c.Method != "question.answer" {
		return CallFacts{}, fmt.Errorf("carry: no question facts for %s", c.Method)
	}
	rec, err := r.records(ctx, c)
	if err != nil {
		return CallFacts{}, err
	}
	q, run, com := rec.q, rec.run, rec.key.Common
	if r.unread.Question == nil {
		return CallFacts{}, fmt.Errorf("carry: read the question's class: %w", errUnread)
	}
	facts, stored, err := r.unread.Question(ctx, q)
	if err != nil {
		return CallFacts{}, fmt.Errorf("carry: read the question's class: %w", err)
	}
	com.Class = stored
	controller, err := read1(r.unread.Controller, ctx, run, "the session's controller")
	if err != nil {
		return CallFacts{}, err
	}
	if com.Held, err = readCall(r.unread.Held, ctx, c, "the need's hold"); err != nil {
		return CallFacts{}, err
	}
	if com.BringNext, err = readCall(r.unread.BringNext, ctx, c, "the code that brings the next need"); err != nil {
		return CallFacts{}, err
	}
	if com.Stuck, err = readCall(r.unread.Stuck, ctx, c, "the stuck rule"); err != nil {
		return CallFacts{}, err
	}
	if r.unread.Budget == nil {
		return CallFacts{}, fmt.Errorf("carry: read the need's budget: %w", errUnread)
	}
	if com.BudgetUsed, com.BudgetLimit, err = r.unread.Budget(ctx, c); err != nil {
		return CallFacts{}, fmt.Errorf("carry: read the need's budget: %w", err)
	}
	if com.LevelVerdict, err = readCall(r.unread.LevelVerdict, ctx, c, "the context level"); err != nil {
		return CallFacts{}, err
	}
	own, err := json.Marshal(QuestionOwn{ID: q.ID, Open: q.State == protocol.QuestionOpen, Question: facts, Options: rec.key.Options,
		Run: class.RunFacts{ID: run.ID, Workspace: run.WorkspaceID, Owner: run.MemberID, Controller: controller,
			AdoptionNeeded: run.AdoptionNeeded, Terminal: run.Status.Terminal(), Carry: com.carryFacts()}})
	if err != nil {
		return CallFacts{}, fmt.Errorf("carry: write the question's facts: %w", err)
	}
	again, err := r.records(ctx, c)
	if err != nil {
		return CallFacts{}, err
	}
	if !reflect.DeepEqual(rec.key, again.key) {
		return CallFacts{}, fmt.Errorf("carry: read the facts of question %s: %w", q.ID, ErrFactsChanged)
	}
	return CallFacts{Call: c, Common: com, Own: own, Version: answerVersion}, nil
}

// records are a call's store records as read once: in key, the facts
// they give and the versions they were read at.
type records struct {
	key recordKey
	q   *store.Question
	run *domain.Run
}

type recordKey struct {
	Common
	QuestionState string
	Options       []string
	Owner, Home   domain.MemberID
	Adoption      bool
	Terminal      bool
	Accept        []int
	// ByLevel is whether a level wrote the grant, counted or not.
	ByLevel bool
	// The versions of the question, the carried tree (0 with none), the
	// grant (0 with none) and the ceiling.
	QuestionVersion, TreeVersion, GrantRowVersion, CeilingVersion int
}

// records reads c's records: the question, which must be of c's session,
// the session, its tree's carried state, the member's level and grant,
// the ceiling and the Pause that holds; with c.Seen, only at its versions
// and only with a grant a level wrote.
func (r *QuestionReader) records(ctx context.Context, c Call) (records, error) {
	q, err := r.db.QuestionByID(ctx, c.Item)
	if err != nil {
		return records{}, fmt.Errorf("carry: read question %s: %w", c.Item, err)
	}
	if q.RunID != c.Run {
		return records{}, fmt.Errorf("carry: question %s is of session %s, not %s", q.ID, q.RunID, c.Run)
	}
	run, err := r.db.GetRun(ctx, c.Run)
	if err != nil {
		return records{}, fmt.Errorf("carry: read session %s: %w", c.Run, err)
	}
	k := recordKey{Common: Common{Member: c.Member, Workspace: run.WorkspaceID, Run: run.ID, Tree: run.ID, Need: domain.QuestionNeed(q.ID),
		StepsOn: r.db.StepsOn(), ItemKind: class.ItemQuestion},
		QuestionState: q.State, QuestionVersion: q.Version, Owner: run.MemberID, Home: run.HomeMemberID,
		Adoption: run.AdoptionNeeded, Terminal: run.Status.Terminal()}
	for _, o := range q.Options {
		k.Options = append(k.Options, o.ID)
	}
	st, row, err := r.svc.stateOf(ctx, run)
	if err != nil {
		return records{}, err
	}
	k.State = st
	if row != nil {
		k.Tree, k.TreeVersion = row.RootRunID, row.Version
	}
	if err = r.levelAndGrant(ctx, &k); err != nil {
		return records{}, err
	}
	if s := c.Seen; s != nil && (!k.ByLevel || k.QuestionVersion != s.Question || k.GrantRowVersion != s.Grant || k.CeilingVersion != s.Ceiling) {
		return records{}, fmt.Errorf("carry: question %s v%d, grant v%d, ceiling v%d, decided at v%d, v%d, v%d: %w",
			q.ID, k.QuestionVersion, k.GrantRowVersion, k.CeilingVersion, s.Question, s.Grant, s.Ceiling, ErrFactsChanged)
	}
	if k.Pause, err = r.pause(ctx, c.Member, run.WorkspaceID); err != nil {
		return records{}, err
	}
	return records{key: k, q: q, run: run}, nil
}

// levelAndGrant reads into k the member's level, the capabilities it
// withholds, their grant in k's workspace, which counts only when a
// level wrote it and it is neither revoked nor expired, and what the
// ceiling lets that grant hold: what the level that holds under it, as
// grant.Holds walks it, holds of the grant.
func (r *QuestionReader) levelAndGrant(ctx context.Context, k *recordKey) error {
	level, err := r.db.MemberLevel(ctx, k.Member)
	if err != nil {
		return fmt.Errorf("carry: read the level of %s: %w", k.Member, err)
	}
	if level != nil {
		k.Level, k.Accept = string(level.Level), level.Accept
		preset, held := store.Preset(level.Level, k.StepsOn), store.LevelCapabilities(level.Level, k.StepsOn, level.Accept)
		k.Withheld = slices.DeleteFunc(preset, func(c store.GrantCapability) bool { return slices.Contains(held, c) })
	}
	ceiling, err := r.db.GetCeiling(ctx, k.Workspace)
	if err != nil {
		return fmt.Errorf("carry: read the ceiling of %s: %w", k.Workspace, err)
	}
	k.CeilingVersion = ceiling.Version
	g, err := r.db.GetGrant(ctx, k.Member, k.Workspace)
	switch {
	case errors.Is(err, store.ErrNotFound):
		return nil
	case err != nil:
		return fmt.Errorf("carry: read the grant of %s in %s: %w", k.Member, k.Workspace, err)
	}
	k.GrantRowVersion, k.ByLevel = g.Version, g.Level != ""
	if !k.ByLevel || g.Revoked || g.ExpiresAt != nil && !r.now().Before(*g.ExpiresAt) {
		return nil
	}
	capsOf := func(l store.Level) []store.GrantCapability { return store.GrantHolds(g, l, k.StepsOn) }
	k.HasGrant, k.GrantVersion, k.GrantCaps = true, g.Version, g.Capabilities
	k.Ceiling = capsOf(store.UnderCeiling(g.Level, ceiling, capsOf))
	return nil
}

// pause names the Pause that holds for member in ws, in the Decider's
// order: the server's, the workspace's, theirs, or none.
func (r *QuestionReader) pause(ctx context.Context, member domain.MemberID, ws domain.WorkspaceID) (string, error) {
	for _, s := range []struct{ scope, name string }{{store.ServerScope, PauseServer}, {store.WorkspaceScope(ws), PauseWorkspace}} {
		p, err := r.db.GetScopePause(ctx, s.scope)
		if err != nil {
			return "", fmt.Errorf("carry: read the Pause of %s: %w", s.scope, err)
		}
		if p != nil {
			return s.name, nil
		}
	}
	p, err := r.db.GetPause(ctx, member)
	if err != nil {
		return "", fmt.Errorf("carry: read the Pause of %s: %w", member, err)
	}
	if p != nil {
		return PauseMember, nil
	}
	return PauseNone, nil
}

func read1[A, T any](f func(context.Context, A) (T, error), ctx context.Context, a A, what string) (T, error) {
	var zero T
	if f == nil {
		return zero, fmt.Errorf("carry: read %s: %w", what, errUnread)
	}
	v, err := f(ctx, a)
	if err != nil {
		return zero, fmt.Errorf("carry: read %s: %w", what, err)
	}
	return v, nil
}

func readCall[T any](f func(context.Context, Call) (T, error), ctx context.Context, c Call, what string) (T, error) {
	return read1(f, ctx, c, what)
}
