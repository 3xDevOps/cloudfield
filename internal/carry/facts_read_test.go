package carry_test

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"slices"
	"testing"

	"github.com/3xDevOps/cloudfield/internal/carry"
	"github.com/3xDevOps/cloudfield/internal/carry/reason"
	"github.com/3xDevOps/cloudfield/internal/class"
	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/protocol"
	"github.com/3xDevOps/cloudfield/internal/store"
)

// factFixture is a member's session with an open question, a saved level
// with step 2 on but not accepted, and the level's grant.
type factFixture struct {
	*fixture
	steps *store.DB
	run   *domain.Run
	q     *store.Question
	call  carry.Call
}

func newFactFixture(t *testing.T) *factFixture {
	t.Helper()
	ctx := context.Background()
	f := &factFixture{fixture: newFixture(t)}
	f.steps = f.db.WithStepsOn([]int{1, 2})
	f.run = f.fixture.run(t, f.owner.ID)
	f.q = &store.Question{RunID: f.run.ID, WorkspaceID: f.ws.ID, OwnerMemberID: f.owner.ID, Source: "ask", IdempotencyKey: "q1",
		Text: "which way?", Options: []store.QuestionOption{{ID: "left", Label: "Left"}, {ID: "right", Label: "Right"}}, State: protocol.QuestionOpen}
	if _, err := f.db.CreateQuestion(ctx, f.q, 10); err != nil {
		t.Fatal(err)
	}
	if _, err := f.steps.SaveLevel(ctx, store.LevelChange{Member: f.owner.ID, Level: store.LevelKeepMoving, StepsOn: []int{1, 2},
		SourceRef: "settings", Writer: store.GrantWriter{By: f.owner.ID, Via: "dashboard"}, FirstSave: true}); err != nil {
		t.Fatal(err)
	}
	if err := f.db.GrantWorkspace(ctx, f.ws.ID, f.owner.ID, ""); err != nil {
		t.Fatal(err)
	}
	if wrote, err := f.steps.EnsureLevelGrant(ctx, f.owner.ID, f.ws.ID); err != nil || !wrote {
		t.Fatalf("the level's grant: %v, %v", wrote, err)
	}
	f.call = carry.Call{Member: f.owner.ID, Run: f.run.ID, Method: "question.answer", Item: f.q.ID, Option: "left"}
	return f
}

// unread reads every fact no record holds as a fixed value.
func unread(stored class.Verdict) carry.Unread {
	return carry.Unread{
		Question: func(_ context.Context, q *store.Question) (class.QuestionFacts, class.Verdict, error) {
			return class.QuestionFacts{Run: q.RunID, Source: q.Source, HasOptions: true}, stored, nil
		},
		Controller:   func(context.Context, *domain.Run) (domain.MemberID, error) { return "", nil },
		Held:         func(context.Context, carry.Call) (bool, error) { return false, nil },
		BringNext:    func(context.Context, carry.Call) (reason.Reason, error) { return "", nil },
		Stuck:        func(context.Context, carry.Call) (reason.Reason, error) { return "", nil },
		Budget:       func(context.Context, carry.Call) (int, int, error) { return 1, 5, nil },
		LevelVerdict: func(context.Context, carry.Call) (string, error) { return carry.LevelNone, nil },
	}
}

// TestAnAnswersFactsAreReadFromTheStoreAsTheyAreNow: the reader gives the
// session, its question and its options, the member's level and what it
// withholds while a step is not accepted, the level's grant, the
// workspace's ceiling and the Pause that holds, and the rest as Unread
// reads it.
func TestAnAnswersFactsAreReadFromTheStoreAsTheyAreNow(t *testing.T) {
	f := newFactFixture(t)
	ctx := context.Background()
	stored := class.Of(class.Plain, class.Reason{Code: reason.Method})
	read := carry.NewQuestionReader(f.svc, f.steps, unread(stored)).Read
	got, err := read(ctx, f.call)
	if err != nil {
		t.Fatal(err)
	}
	g, err := f.db.GetGrant(ctx, f.owner.ID, f.ws.ID)
	if err != nil {
		t.Fatal(err)
	}
	ceiling, err := f.db.GetCeiling(ctx, f.ws.ID)
	if err != nil {
		t.Fatal(err)
	}
	com := got.Common
	withheld := slices.DeleteFunc(store.Preset(store.LevelKeepMoving, []int{1, 2}), func(c store.GrantCapability) bool {
		return slices.Contains(store.LevelCapabilities(store.LevelKeepMoving, []int{1, 2}, nil), c)
	})
	switch {
	case got.Call != f.call || got.Version != (carry.AnswerQuestions{}).Version():
		t.Fatalf("facts of call %+v version %d", got.Call, got.Version)
	case com.Member != f.owner.ID || com.Workspace != f.ws.ID || com.Run != f.run.ID || com.Tree != f.run.ID || com.Need != f.q.ID:
		t.Fatalf("ids %+v", com)
	case !slices.Equal(com.StepsOn, []int{1, 2}) || com.ItemKind != class.ItemQuestion:
		t.Fatalf("steps %v, item %q", com.StepsOn, com.ItemKind)
	case com.Level != string(store.LevelKeepMoving) || len(withheld) == 0 || !slices.Equal(com.Withheld, withheld):
		t.Fatalf("level %q withholds %v; want %v", com.Level, com.Withheld, withheld)
	case !com.HasGrant || com.GrantVersion != g.Version || !slices.Equal(com.GrantCaps, g.Capabilities):
		t.Fatalf("grant %v v%d %v; want v%d %v", com.HasGrant, com.GrantVersion, com.GrantCaps, g.Version, g.Capabilities)
	case !slices.Equal(com.Ceiling, ceiling.Capabilities) || com.Pause != carry.PauseNone:
		t.Fatalf("ceiling %v, pause %q", com.Ceiling, com.Pause)
	case !reflect.DeepEqual(com.Class, stored) || com.BudgetUsed != 1 || com.BudgetLimit != 5 || com.LevelVerdict != carry.LevelNone || com.Held:
		t.Fatalf("unread facts %+v", com)
	}
	var own carry.QuestionOwn
	if err = json.Unmarshal(got.Own, &own); err != nil {
		t.Fatal(err)
	}
	if own.ID != f.q.ID || !own.Open || !slices.Equal(own.Options, []string{"left", "right"}) || own.Question.Run != f.run.ID ||
		own.Run.ID != f.run.ID || own.Run.Owner != f.owner.ID || own.Run.Workspace != f.ws.ID {
		t.Fatalf("own facts %+v", own)
	}

	if _, err = f.db.PauseScope(ctx, store.ServerScope, store.GrantWriter{By: f.other.ID, Via: "dashboard"}); err != nil {
		t.Fatal(err)
	}
	if got, err = read(ctx, f.call); err != nil || got.Common.Pause != carry.PauseServer {
		t.Fatalf("with the server paused: %q, %v", got.Common.Pause, err)
	}
	if _, err = f.db.PauseScope(ctx, store.WorkspaceScope(f.ws.ID), store.GrantWriter{By: f.other.ID, Via: "dashboard"}); err != nil {
		t.Fatal(err)
	}
	if got, err = read(ctx, f.call); err != nil || got.Common.Pause != carry.PauseWorkspace {
		t.Fatalf("with the workspace paused: %q, %v", got.Common.Pause, err)
	}
	if _, err = f.db.PauseDelegates(ctx, f.owner.ID, store.GrantWriter{By: f.owner.ID, Via: "dashboard"}); err != nil {
		t.Fatal(err)
	}
	if got, err = read(ctx, f.call); err != nil || got.Common.Pause != carry.PauseMember {
		t.Fatalf("with the member paused: %q, %v", got.Common.Pause, err)
	}
	if _, err = f.db.RevokeGrant(ctx, f.owner.ID, f.ws.ID, store.GrantWriter{By: f.owner.ID, Via: "dashboard"}); err != nil {
		t.Fatal(err)
	}
	if got, err = read(ctx, f.call); err != nil || got.Common.HasGrant || got.Common.GrantCaps != nil {
		t.Fatalf("with the grant revoked: %v %v, %v", got.Common.HasGrant, got.Common.GrantCaps, err)
	}
	f.call.Method = "run.input.respond"
	if _, err = read(ctx, f.call); err == nil {
		t.Fatal("a permission reply read question facts")
	}
}

// TestTheContextLevelReadsAsACardWithNoReader: with no context level read
// the facts read LevelCard.
func TestTheContextLevelReadsAsACardWithNoReader(t *testing.T) {
	f := newFactFixture(t)
	u := unread(class.Verdict{})
	u.LevelVerdict = nil
	got, err := carry.NewQuestionReader(f.svc, f.steps, u).Read(context.Background(), f.call)
	if err != nil || got.Common.LevelVerdict != carry.LevelCard {
		t.Fatalf("context level %q, %v; want card", got.Common.LevelVerdict, err)
	}
}

// failing fails the one read it names.
type failing struct {
	*store.DB
	fail string
}

var errRead = errors.New("disk I/O error")

func (s failing) GetRun(ctx context.Context, id domain.RunID) (*domain.Run, error) {
	if s.fail == "run" {
		return nil, errRead
	}
	return s.DB.GetRun(ctx, id)
}

func (s failing) QuestionByID(ctx context.Context, id string) (*store.Question, error) {
	if s.fail == "question" {
		return nil, errRead
	}
	return s.DB.QuestionByID(ctx, id)
}

func (s failing) MemberLevel(ctx context.Context, m domain.MemberID) (*store.MemberLevel, error) {
	if s.fail == "level" {
		return nil, errRead
	}
	return s.DB.MemberLevel(ctx, m)
}

func (s failing) GetGrant(ctx context.Context, m domain.MemberID, ws domain.WorkspaceID) (*store.Grant, error) {
	if s.fail == "grant" {
		return nil, errRead
	}
	return s.DB.GetGrant(ctx, m, ws)
}

func (s failing) GetCeiling(ctx context.Context, ws domain.WorkspaceID) (*store.Ceiling, error) {
	if s.fail == "ceiling" {
		return nil, errRead
	}
	return s.DB.GetCeiling(ctx, ws)
}

func (s failing) GetPause(ctx context.Context, m domain.MemberID) (*store.Pause, error) {
	if s.fail == "member pause" {
		return nil, errRead
	}
	return s.DB.GetPause(ctx, m)
}

func (s failing) GetScopePause(ctx context.Context, scope string) (*store.ScopedPause, error) {
	if s.fail == scope {
		return nil, errRead
	}
	return s.DB.GetScopePause(ctx, scope)
}

// TestEveryFactThatCannotBeReadFailsTheRead: a failed store read, and a
// fact no record holds, each fail the read, so the answer becomes a card
// and never reads an unread fact as its empty value.
func TestEveryFactThatCannotBeReadFailsTheRead(t *testing.T) {
	f := newFactFixture(t)
	ctx := context.Background()
	stores := []string{"run", "question", "level", "grant", "ceiling", "member pause", store.WorkspaceScope(f.ws.ID), store.ServerScope}
	for _, fail := range stores {
		_, err := carry.NewQuestionReader(f.svc, failing{DB: f.steps, fail: fail}, unread(class.Verdict{})).Read(ctx, f.call)
		if !errors.Is(err, errRead) {
			t.Errorf("a failed read of the %s: %v; want it to fail the read", fail, err)
		}
	}
	unset := map[string]func(*carry.Unread){
		"question's class": func(u *carry.Unread) { u.Question = nil },
		"controller":       func(u *carry.Unread) { u.Controller = nil },
		"hold":             func(u *carry.Unread) { u.Held = nil },
		"bring next":       func(u *carry.Unread) { u.BringNext = nil },
		"stuck rule":       func(u *carry.Unread) { u.Stuck = nil },
		"budget":           func(u *carry.Unread) { u.Budget = nil },
	}
	for what, drop := range unset {
		u := unread(class.Verdict{})
		drop(&u)
		if _, err := carry.NewQuestionReader(f.svc, f.steps, u).Read(ctx, f.call); err == nil {
			t.Errorf("with no reader of the %s the read passed", what)
		}
	}
	failed := map[string]func(*carry.Unread){
		"question's class": func(u *carry.Unread) {
			u.Question = func(context.Context, *store.Question) (class.QuestionFacts, class.Verdict, error) {
				return class.QuestionFacts{}, class.Verdict{}, errRead
			}
		},
		"controller": func(u *carry.Unread) {
			u.Controller = func(context.Context, *domain.Run) (domain.MemberID, error) { return "", errRead }
		},
		"hold": func(u *carry.Unread) {
			u.Held = func(context.Context, carry.Call) (bool, error) { return false, errRead }
		},
		"bring next": func(u *carry.Unread) {
			u.BringNext = func(context.Context, carry.Call) (reason.Reason, error) { return "", errRead }
		},
		"stuck rule": func(u *carry.Unread) {
			u.Stuck = func(context.Context, carry.Call) (reason.Reason, error) { return "", errRead }
		},
		"budget": func(u *carry.Unread) {
			u.Budget = func(context.Context, carry.Call) (int, int, error) { return 0, 0, errRead }
		},
		"context level": func(u *carry.Unread) {
			u.LevelVerdict = func(context.Context, carry.Call) (string, error) { return "", errRead }
		},
	}
	for what, fail := range failed {
		u := unread(class.Verdict{})
		fail(&u)
		if _, err := carry.NewQuestionReader(f.svc, f.steps, u).Read(ctx, f.call); !errors.Is(err, errRead) {
			t.Errorf("a failed read of the %s: %v; want it to fail the read", what, err)
		}
	}
}
