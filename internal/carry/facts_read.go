package carry

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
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
// with no function gives an error, so its call becomes a card; only
// LevelVerdict, unset, reads as LevelCard.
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
// counts as none when revoked or expired, the workspace's ceiling, the
// Pause that holds and the tree's carried state; the rest from Unread.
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

// Read is a Reader for question.answer.
func (r *QuestionReader) Read(ctx context.Context, c Call) (CallFacts, error) {
	if c.Method != "question.answer" {
		return CallFacts{}, fmt.Errorf("carry: no question facts for %s", c.Method)
	}
	q, err := r.db.QuestionByID(ctx, c.Item)
	if err != nil {
		return CallFacts{}, fmt.Errorf("carry: read question %s: %w", c.Item, err)
	}
	run, err := r.db.GetRun(ctx, c.Run)
	if err != nil {
		return CallFacts{}, fmt.Errorf("carry: read session %s: %w", c.Run, err)
	}
	com := Common{Member: c.Member, Workspace: run.WorkspaceID, Run: run.ID, Tree: run.ID, Need: q.ID,
		StepsOn: r.db.StepsOn(), ItemKind: class.ItemQuestion}
	st, row, err := r.svc.stateOf(ctx, run)
	if err != nil {
		return CallFacts{}, err
	}
	com.State = st
	if row != nil {
		com.Tree = row.RootRunID
	}
	if err = r.levelAndGrant(ctx, &com); err != nil {
		return CallFacts{}, err
	}
	if com.Pause, err = r.pause(ctx, c.Member, run.WorkspaceID); err != nil {
		return CallFacts{}, err
	}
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
	com.LevelVerdict = LevelCard
	if r.unread.LevelVerdict != nil {
		if com.LevelVerdict, err = r.unread.LevelVerdict(ctx, c); err != nil {
			return CallFacts{}, fmt.Errorf("carry: read the context level: %w", err)
		}
	}
	options := make([]string, 0, len(q.Options))
	for _, o := range q.Options {
		options = append(options, o.ID)
	}
	own, err := json.Marshal(QuestionOwn{ID: q.ID, Open: q.State == protocol.QuestionOpen, Question: facts, Options: options,
		Run: class.RunFacts{ID: run.ID, Workspace: run.WorkspaceID, Owner: run.MemberID, Controller: controller,
			AdoptionNeeded: run.AdoptionNeeded, Terminal: run.Status.Terminal(), Carry: com.carryFacts()}})
	if err != nil {
		return CallFacts{}, fmt.Errorf("carry: write the question's facts: %w", err)
	}
	return CallFacts{Call: c, Common: com, Own: own, Version: answerVersion}, nil
}

// levelAndGrant reads the member's level, the capabilities it withholds,
// their grant in com's workspace and its ceiling into com.
func (r *QuestionReader) levelAndGrant(ctx context.Context, com *Common) error {
	level, err := r.db.MemberLevel(ctx, com.Member)
	if err != nil {
		return fmt.Errorf("carry: read the level of %s: %w", com.Member, err)
	}
	if level != nil {
		com.Level = string(level.Level)
		preset, held := store.Preset(level.Level, com.StepsOn), store.LevelCapabilities(level.Level, com.StepsOn, level.Accept)
		com.Withheld = slices.DeleteFunc(preset, func(c store.GrantCapability) bool { return slices.Contains(held, c) })
	}
	g, err := r.db.GetGrant(ctx, com.Member, com.Workspace)
	switch {
	case errors.Is(err, store.ErrNotFound):
	case err != nil:
		return fmt.Errorf("carry: read the grant of %s in %s: %w", com.Member, com.Workspace, err)
	case !g.Revoked && (g.ExpiresAt == nil || r.now().Before(*g.ExpiresAt)):
		com.HasGrant, com.GrantVersion, com.GrantCaps = true, g.Version, g.Capabilities
	}
	ceiling, err := r.db.GetCeiling(ctx, com.Workspace)
	if err != nil {
		return fmt.Errorf("carry: read the ceiling of %s: %w", com.Workspace, err)
	}
	com.Ceiling = ceiling.Capabilities
	return nil
}

// pause names the Pause that holds for member in ws: theirs, the
// workspace's, the server's, or none.
func (r *QuestionReader) pause(ctx context.Context, member domain.MemberID, ws domain.WorkspaceID) (string, error) {
	if p, err := r.db.GetPause(ctx, member); err != nil || p != nil {
		if err != nil {
			return "", fmt.Errorf("carry: read the Pause of %s: %w", member, err)
		}
		return PauseMember, nil
	}
	for _, s := range []struct{ scope, name string }{{store.WorkspaceScope(ws), PauseWorkspace}, {store.ServerScope, PauseServer}} {
		p, err := r.db.GetScopePause(ctx, s.scope)
		if err != nil {
			return "", fmt.Errorf("carry: read the Pause of %s: %w", s.scope, err)
		}
		if p != nil {
			return s.name, nil
		}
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
