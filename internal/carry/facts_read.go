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
	// DelegateAuthority reads the grant, the ceiling and the three Pauses
	// in one transaction; with no grant it holds no ceiling or member's
	// Pause, which GetPause then reads.
	DelegateAuthority(ctx context.Context, member domain.MemberID, ws domain.WorkspaceID) (*store.Authority, error)
	GetPause(ctx context.Context, member domain.MemberID) (*store.Pause, error)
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

// Read is a Reader for question.answer. It reads the store records
// before and after the Unread reads and compares what it took from them
// each time: the call's ids and the steps on; the question's state,
// version and options; the session's owner, home member, adoption and
// whether it ended; the tree's carried state and row version; the
// member's level, accepted steps and what the level withholds; the
// grant's version, whether a level wrote it, whether it counts and its
// capabilities; the ceiling's version and what it lets the grant hold;
// and the Pause that holds. A difference fails the read with
// ErrFactsChanged, which, like every failed read, is a read_error card:
// "I couldn't check this: a fact it depends on could not be read."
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
	// grant (0 with none) and the ceiling (0 with no grant).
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
	if err = r.levelAndAuthority(ctx, &k); err != nil {
		return records{}, err
	}
	if s := c.Seen; s != nil && (!k.ByLevel || k.QuestionVersion != s.Question || k.GrantRowVersion != s.Grant || k.CeilingVersion != s.Ceiling) {
		return records{}, fmt.Errorf("carry: question %s v%d, grant v%d, ceiling v%d, decided at v%d, v%d, v%d: %w",
			q.ID, k.QuestionVersion, k.GrantRowVersion, k.CeilingVersion, s.Question, s.Grant, s.Ceiling, ErrFactsChanged)
	}
	return records{key: k, q: q, run: run}, nil
}

// levelAndAuthority reads into k the member's level and the
// capabilities it withholds, then in one read their grant in k's
// workspace, which counts only when a level wrote it and it is neither
// revoked nor expired, what the ceiling lets that grant hold (what the
// level that holds under it, as grant.Holds walks it, holds of the
// grant) and the Pause that holds, in the Decider's order: the server's,
// the workspace's, the member's, or none.
func (r *QuestionReader) levelAndAuthority(ctx context.Context, k *recordKey) error {
	level, err := r.db.MemberLevel(ctx, k.Member)
	if err != nil {
		return fmt.Errorf("carry: read the level of %s: %w", k.Member, err)
	}
	if level != nil {
		k.Level, k.Accept = string(level.Level), level.Accept
		preset, held := store.Preset(level.Level, k.StepsOn), store.LevelCapabilities(level.Level, k.StepsOn, level.Accept)
		k.Withheld = slices.DeleteFunc(preset, func(c store.GrantCapability) bool { return slices.Contains(held, c) })
	}
	a, err := r.db.DelegateAuthority(ctx, k.Member, k.Workspace)
	if err != nil {
		return fmt.Errorf("carry: read the grant, ceiling and Pauses of %s in %s: %w", k.Member, k.Workspace, err)
	}
	if a.Grant == nil {
		if a.Pause, err = r.db.GetPause(ctx, k.Member); err != nil {
			return fmt.Errorf("carry: read the Pause of %s: %w", k.Member, err)
		}
	}
	switch {
	case a.ServerPause != nil:
		k.Pause = PauseServer
	case a.WorkspacePause != nil:
		k.Pause = PauseWorkspace
	case a.Pause != nil:
		k.Pause = PauseMember
	default:
		k.Pause = PauseNone
	}
	g := a.Grant
	if g == nil {
		return nil
	}
	k.CeilingVersion, k.GrantRowVersion, k.ByLevel = a.Ceiling.Version, g.Version, g.Level != ""
	if !k.ByLevel || g.Revoked || g.ExpiresAt != nil && !r.now().Before(*g.ExpiresAt) {
		return nil
	}
	capsOf := func(l store.Level) []store.GrantCapability { return store.GrantHolds(g, l, k.StepsOn) }
	k.HasGrant, k.GrantVersion, k.GrantCaps = true, g.Version, g.Capabilities
	k.Ceiling = capsOf(store.UnderCeiling(g.Level, a.Ceiling, capsOf))
	return nil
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
