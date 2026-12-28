package carry_test

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/carry"
	"github.com/cloudfield-ai/cloudfield/internal/carry/reason"
	"github.com/cloudfield-ai/cloudfield/internal/class"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/grant"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/store"
)

// factFixture is a carried tree whose child session, confined, has an
// open question, and the member's saved level with step 2 on but not
// accepted, and the level's grant.
type factFixture struct {
	*fixture
	steps *store.DB
	root  *domain.Run
	run   *domain.Run
	q     *store.Question
	call  carry.Call
}

func newFactFixture(t *testing.T) *factFixture {
	t.Helper()
	ctx := context.Background()
	f := &factFixture{fixture: newFixture(t)}
	f.steps = f.db.WithStepsOn([]int{1, 2})
	f.root = f.confined(t, f.owner.ID)
	if _, err := f.db.SetCarriedTree(ctx, store.CarryWrite{Member: f.owner.ID, Run: f.root.ID, To: store.CarriedCarried,
		Source: store.CarrySourcePerson, Device: "dev-laptop", At: f.now}); err != nil {
		t.Fatal(err)
	}
	f.run = &domain.Run{WorkspaceID: f.ws.ID, MemberID: f.owner.ID, HomeMemberID: f.owner.ID, ParentRunID: f.root.ID,
		Task: "write the tests", Harness: "claude", Mode: domain.LaunchTUI, Status: domain.RunRunning, Branch: "login-tests"}
	if err := f.db.CreateRun(ctx, f.run); err != nil {
		t.Fatal(err)
	}
	if _, _, err := f.db.ReserveChild(ctx, &domain.ChildReservation{RunID: f.run.ID, ParentRunID: f.root.ID, RootRunID: f.root.ID,
		TreeKey: string(f.root.ID), WorkspaceID: f.ws.ID, OwnerID: f.owner.ID, AccountID: f.owner.ID, Harness: "claude",
		Mode: domain.LaunchTUI, Purpose: "tests", Task: "write the tests", IdempotencyKey: "tests", RequestHash: "tests"}); err != nil {
		t.Fatal(err)
	}
	f.marks.Mark(f.run.ID, true)
	f.start(t, f.run.ID, "sb-"+string(f.run.ID), true, "")
	f.q = &store.Question{RunID: f.run.ID, WorkspaceID: f.ws.ID, OwnerMemberID: f.owner.ID, Source: "ask", IdempotencyKey: "q1",
		Text: "which way?", Options: []store.QuestionOption{{ID: "left", Label: "Left"}, {ID: "right", Label: "Right"}}, State: protocol.QuestionOpen}
	if _, err := f.db.CreateQuestion(ctx, f.q, 10); err != nil {
		t.Fatal(err)
	}
	f.level(t, store.LevelKeepMoving, nil)
	if err := f.db.GrantWorkspace(ctx, f.ws.ID, f.owner.ID, ""); err != nil {
		t.Fatal(err)
	}
	if wrote, err := f.steps.EnsureLevelGrant(ctx, f.owner.ID, f.ws.ID); err != nil || !wrote {
		t.Fatalf("the level's grant: %v, %v", wrote, err)
	}
	f.call = carry.Call{Member: f.owner.ID, Run: f.run.ID, Method: "question.answer", Item: f.q.ID, Option: "left"}
	return f
}

func (f *factFixture) level(t *testing.T, l store.Level, accept []int) {
	t.Helper()
	first, err := f.db.MemberLevel(context.Background(), f.owner.ID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.steps.SaveLevel(context.Background(), store.LevelChange{Member: f.owner.ID, Level: l, StepsOn: []int{1, 2}, Accept: accept,
		SourceRef: "settings", Writer: store.GrantWriter{By: f.owner.ID, Via: "dashboard"}, FirstSave: first == nil}); err != nil {
		t.Fatal(err)
	}
}

func (f *factFixture) writer() store.GrantWriter {
	return store.GrantWriter{By: f.owner.ID, Via: "dashboard"}
}

// seen is the versions of the question, the grant and the ceiling as they
// are now.
func (f *factFixture) seen(t *testing.T) *carry.Seen {
	t.Helper()
	ctx := context.Background()
	g, err := f.db.GetGrant(ctx, f.owner.ID, f.ws.ID)
	if err != nil {
		t.Fatal(err)
	}
	c, err := f.db.GetCeiling(ctx, f.ws.ID)
	if err != nil {
		t.Fatal(err)
	}
	q, err := f.db.QuestionByID(ctx, f.q.ID)
	if err != nil {
		t.Fatal(err)
	}
	return &carry.Seen{Question: q.Version, Grant: g.Version, Ceiling: c.Version}
}

// unread reads every fact no record holds as one that lets the answer
// through, stored as the question's verdict.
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

// sentinels reads every fact no record holds as a value no default gives.
func sentinels(stored class.Verdict) carry.Unread {
	u := unread(stored)
	u.Controller = func(context.Context, *domain.Run) (domain.MemberID, error) { return "m-sentinel", nil }
	u.Held = func(context.Context, carry.Call) (bool, error) { return true, nil }
	u.BringNext = func(context.Context, carry.Call) (reason.Reason, error) { return reason.AssistantBring, nil }
	u.Stuck = func(context.Context, carry.Call) (reason.Reason, error) { return reason.Repeat, nil }
	u.Budget = func(context.Context, carry.Call) (int, int, error) { return 3, 7, nil }
	u.LevelVerdict = func(context.Context, carry.Call) (string, error) { return carry.LevelCard, nil }
	return u
}

// TestAnAnswersFactsAreReadFromTheStoreAsTheyAreNow: the reader gives the
// session, the tree it is carried in, its question and its options, the
// member's level and what it withholds while a step is not accepted, the
// level's grant, what the workspace's ceiling lets it hold and the Pause
// that holds, the rest as Unread reads it, and no widening rule.
func TestAnAnswersFactsAreReadFromTheStoreAsTheyAreNow(t *testing.T) {
	f := newFactFixture(t)
	ctx := context.Background()
	stored := class.Of(class.Outward, class.Reason{Code: reason.Method})
	read := carry.NewQuestionReader(f.svc, f.steps, sentinels(stored)).Read
	got, err := read(ctx, f.call)
	if err != nil {
		t.Fatal(err)
	}
	g, err := f.db.GetGrant(ctx, f.owner.ID, f.ws.ID)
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
	case com.Member != f.owner.ID || com.Workspace != f.ws.ID || com.Run != f.run.ID || com.Tree != f.root.ID || com.Need != domain.QuestionNeed(f.q.ID):
		t.Fatalf("ids %+v", com)
	case !com.State.Carried || com.State.Mode != carry.ModeConfined:
		t.Fatalf("carried state %+v", com.State)
	case !slices.Equal(com.StepsOn, []int{1, 2}) || com.ItemKind != class.ItemQuestion:
		t.Fatalf("steps %v, item %q", com.StepsOn, com.ItemKind)
	case com.Level != string(store.LevelKeepMoving) || len(withheld) == 0 || !slices.Equal(com.Withheld, withheld):
		t.Fatalf("level %q withholds %v; want %v", com.Level, com.Withheld, withheld)
	case !com.HasGrant || com.GrantVersion != g.Version || !slices.Equal(com.GrantCaps, g.Capabilities):
		t.Fatalf("grant %v v%d %v; want v%d %v", com.HasGrant, com.GrantVersion, com.GrantCaps, g.Version, g.Capabilities)
	case !slices.Equal(com.Ceiling, store.GrantHolds(g, store.LevelKeepMoving, []int{1, 2})) || com.Pause != carry.PauseNone:
		t.Fatalf("ceiling %v, pause %q", com.Ceiling, com.Pause)
	case !reflect.DeepEqual(com.Class, stored) || com.BudgetUsed != 3 || com.BudgetLimit != 7 || com.LevelVerdict != carry.LevelCard ||
		!com.Held || com.BringNext != reason.AssistantBring || com.Stuck != reason.Repeat:
		t.Fatalf("unread facts %+v", com)
	case com.Widening != nil:
		t.Fatalf("widening rules %+v; want none", com.Widening)
	}
	var own carry.QuestionOwn
	if err = json.Unmarshal(got.Own, &own); err != nil {
		t.Fatal(err)
	}
	if own.ID != f.q.ID || !own.Open || !slices.Equal(own.Options, []string{"left", "right"}) || own.Question.Run != f.run.ID ||
		own.Run.ID != f.run.ID || own.Run.Owner != f.owner.ID || own.Run.Workspace != f.ws.ID || own.Run.Controller != "m-sentinel" ||
		!own.Run.Carry.Carried || !own.Run.Carry.Confined {
		t.Fatalf("own facts %+v", own)
	}

	f.call.Method = "run.input.respond"
	if _, err = read(ctx, f.call); err == nil {
		t.Fatal("a permission reply read question facts")
	}
	f.call.Method = "question.answer"
	f.call.Run = f.root.ID
	if _, err = read(ctx, f.call); err == nil {
		t.Fatal("a call naming the tree's root read the facts of its child's question")
	}
}

// TestTheServersPauseIsNamedBeforeTheWorkspacesAndTheMembers: the Pause
// read is the one the Decider names first: the server's, the
// workspace's, then the member's.
func TestTheServersPauseIsNamedBeforeTheWorkspacesAndTheMembers(t *testing.T) {
	f := newFactFixture(t)
	ctx := context.Background()
	read := carry.NewQuestionReader(f.svc, f.steps, unread(class.Verdict{})).Read
	steps := []struct {
		pause func() error
		want  string
	}{
		{func() error { _, err := f.db.PauseDelegates(ctx, f.owner.ID, f.writer()); return err }, carry.PauseMember},
		{func() error {
			_, err := f.db.PauseScope(ctx, store.WorkspaceScope(f.ws.ID), store.GrantWriter{By: f.other.ID, Via: "dashboard"})
			return err
		}, carry.PauseWorkspace},
		{func() error {
			_, err := f.db.PauseScope(ctx, store.ServerScope, store.GrantWriter{By: f.other.ID, Via: "dashboard"})
			return err
		}, carry.PauseServer},
	}
	for _, s := range steps {
		if err := s.pause(); err != nil {
			t.Fatal(err)
		}
		if got, err := read(ctx, f.call); err != nil || got.Common.Pause != s.want {
			t.Fatalf("pause %q, %v; want %q", got.Common.Pause, err, s.want)
		}
	}
}

// TestTheMembersPauseIsReadWithNoGrant: a member with no grant in the
// workspace who paused their Assistant reads as paused.
func TestTheMembersPauseIsReadWithNoGrant(t *testing.T) {
	f := newFactFixture(t)
	ctx := context.Background()
	if _, err := f.db.PauseDelegates(ctx, f.other.ID, store.GrantWriter{By: f.other.ID, Via: "dashboard"}); err != nil {
		t.Fatal(err)
	}
	c := f.call
	c.Member = f.other.ID
	got, err := carry.NewQuestionReader(f.svc, f.steps, unread(class.Verdict{})).Read(ctx, c)
	if err != nil || got.Common.HasGrant || got.Common.Pause != carry.PauseMember {
		t.Fatalf("Pause %q, grant %v, %v; want the member's Pause and no grant", got.Common.Pause, got.Common.HasGrant, err)
	}
}

// TestTheJudgePassesAnAnswerOnlyWhatTheLevelHoldsUnderTheCeiling: on the
// facts read, the answer.questions judge passes a listed option in a
// carried, confined child; a ceiling that leaves the grant's level less
// than answer.questions' whole step, as How I work shows it, is the
// workspace's cap.
func TestTheJudgePassesAnAnswerOnlyWhatTheLevelHoldsUnderTheCeiling(t *testing.T) {
	f := newFactFixture(t)
	ctx := context.Background()
	cond := carry.AnswerQuestions{Read: carry.NewQuestionReader(f.svc, f.steps, unread(class.Of(class.Plain, class.Reason{Code: reason.Method}))).Read}
	check := func() carry.Verdict {
		t.Helper()
		facts, err := cond.Facts(ctx, f.call)
		if err != nil {
			t.Fatal(err)
		}
		return cond.Check(f.call, facts)
	}
	if v := check(); v.Kind != carry.VerdictPass {
		t.Fatalf("verdict %+v; want a pass", v)
	}
	if _, err := f.db.SetCeiling(ctx, f.ws.ID, []store.GrantCapability{store.CapObserve, store.CapAnswerQuestions}, 0,
		store.GrantWriter{By: f.other.ID, Via: "dashboard"}); err != nil {
		t.Fatal(err)
	}
	if v := check(); v.Kind == carry.VerdictPass || v.Code != reason.WorkspaceCap {
		t.Fatalf("under a cap without answer.permissions: %+v; want the workspace's cap", v)
	}
}

// TestOnlyALiveGrantALevelWroteCounts: a grant that is revoked, expired
// or set by hand counts as none; with every step accepted the level
// withholds nothing.
func TestOnlyALiveGrantALevelWroteCounts(t *testing.T) {
	f := newFactFixture(t)
	ctx := context.Background()
	read := func(db carry.FactStore) carry.Common {
		t.Helper()
		got, err := carry.NewQuestionReader(f.svc, db, unread(class.Verdict{})).Read(ctx, f.call)
		if err != nil {
			t.Fatal(err)
		}
		return got.Common
	}
	f.level(t, store.LevelKeepMoving, []int{2})
	if com := read(f.steps); len(com.Withheld) != 0 {
		t.Fatalf("with step 2 accepted the level withholds %v", com.Withheld)
	}
	past := time.Now().Add(-time.Minute)
	if com := read(grantAs{DB: f.steps, alter: func(g *store.Grant) { g.ExpiresAt = &past }}); com.HasGrant || com.GrantCaps != nil {
		t.Fatalf("an expired grant counted: %+v", com)
	}
	if com := read(grantAs{DB: f.steps, alter: func(g *store.Grant) { g.Revoked = true }}); com.HasGrant || com.GrantCaps != nil {
		t.Fatalf("a grant a level wrote, read as revoked, counted: %+v", com)
	}
	level, err := f.db.GetGrant(ctx, f.owner.ID, f.ws.ID)
	if err != nil {
		t.Fatal(err)
	}
	revoked, err := f.db.RevokeGrant(ctx, f.owner.ID, f.ws.ID, f.writer())
	if err != nil {
		t.Fatal(err)
	}
	if com := read(f.steps); com.HasGrant || com.GrantCaps != nil {
		t.Fatalf("a revoked grant a level wrote counted: %+v", com)
	}
	if _, err = f.db.SetGrant(ctx, store.GrantChange{Member: f.owner.ID, Workspace: f.ws.ID, Capabilities: level.Capabilities,
		BaseVersion: revoked.Version, Writer: f.writer()}); err != nil {
		t.Fatal(err)
	}
	if com := read(f.steps); com.HasGrant || com.GrantCaps != nil {
		t.Fatalf("a grant set by hand counted as the level's: %+v", com)
	}
}

// grantAs reads the grant as alter changes it.
type grantAs struct {
	*store.DB
	alter func(*store.Grant)
}

func (s grantAs) DelegateAuthority(ctx context.Context, m domain.MemberID, ws domain.WorkspaceID) (*store.Authority, error) {
	a, err := s.DB.DelegateAuthority(ctx, m, ws)
	if err == nil && a.Grant != nil {
		s.alter(a.Grant)
	}
	return a, err
}

// TestFactsAreReadOnlyForTheVersionsTheDecisionSaw: a call that names
// the versions its decision saw reads facts only while the question, the
// grant and the ceiling are at them, and the grant is the level's.
func TestFactsAreReadOnlyForTheVersionsTheDecisionSaw(t *testing.T) {
	f := newFactFixture(t)
	ctx := context.Background()
	read := carry.NewQuestionReader(f.svc, f.steps, unread(class.Verdict{})).Read
	f.call.Seen = f.seen(t)
	if _, err := read(ctx, f.call); err != nil {
		t.Fatalf("at the versions seen: %v", err)
	}
	for name, bump := range map[string]func(*carry.Seen){
		"the question": func(s *carry.Seen) { s.Question++ },
		"your grant":   func(s *carry.Seen) { s.Grant-- },
		"your ceiling": func(s *carry.Seen) { s.Ceiling++ },
	} {
		c := f.call
		s := *f.call.Seen
		bump(&s)
		c.Seen = &s
		if _, err := read(ctx, c); !errors.Is(err, carry.ErrFactsChanged) || named(err) != name {
			t.Errorf("another version of %s than seen: %v (named %q); want ErrFactsChanged naming it", name, err, named(err))
		}
	}
	g, err := f.db.GetGrant(ctx, f.owner.ID, f.ws.ID)
	if err != nil {
		t.Fatal(err)
	}
	if g, err = f.db.SetGrant(ctx, store.GrantChange{Member: f.owner.ID, Workspace: f.ws.ID, Capabilities: g.Capabilities,
		BaseVersion: g.Version, Writer: f.writer()}); err != nil {
		t.Fatal(err)
	}
	f.call.Seen.Grant = g.Version
	if _, err = read(ctx, f.call); !errors.Is(err, carry.ErrFactsChanged) || named(err) != "your grant" {
		t.Fatalf("a grant set by hand at the version seen: %v (named %q); want ErrFactsChanged naming your grant", err, named(err))
	}
}

// named is the fixed name err gives the record whose read failed, "" with
// none.
func named(err error) string {
	var fe *carry.FactError
	if errors.As(err, &fe) {
		return fe.Name
	}
	return ""
}

// TestAChangeWhileTheFactsAreReadFailsTheRead: a write between the
// reader's reads, to the question, the carried tree, the grant, the
// ceiling, the level or a Pause, fails the read, so no answer is judged on
// facts that never held together.
func TestAChangeWhileTheFactsAreReadFailsTheRead(t *testing.T) {
	for name, write := range map[string]func(*factFixture, context.Context) error{
		"question defaulted: the question": func(f *factFixture, ctx context.Context) error {
			_, _, err := f.db.CloseQuestion(ctx, store.QuestionClose{ID: f.q.ID, To: protocol.QuestionDefaulted, Kind: "default", Answer: "left", At: time.Now()})
			return err
		},
		"tree taken over: this session's carried state": func(f *factFixture, ctx context.Context) error {
			_, err := f.db.SetCarriedTree(ctx, store.CarryWrite{Member: f.owner.ID, Run: f.root.ID, To: store.CarriedTakenOver,
				Source: store.CarrySourcePerson, Device: "dev-phone", Version: 1, At: f.now})
			return err
		},
		"grant revoked: your grant": func(f *factFixture, ctx context.Context) error {
			_, err := f.db.RevokeGrant(ctx, f.owner.ID, f.ws.ID, f.writer())
			return err
		},
		"ceiling capped: your ceiling": func(f *factFixture, ctx context.Context) error {
			_, err := f.db.SetCeiling(ctx, f.ws.ID, []store.GrantCapability{store.CapObserve}, 0, store.GrantWriter{By: f.other.ID, Via: "dashboard"})
			return err
		},
		"level lowered: your Assistant level": func(f *factFixture, ctx context.Context) error {
			_, err := f.steps.SaveLevel(ctx, store.LevelChange{Member: f.owner.ID, Level: store.LevelAnswerRoutine, StepsOn: []int{1, 2},
				SourceRef: "settings", Writer: f.writer()})
			return err
		},
		"member paused: your Pause": func(f *factFixture, ctx context.Context) error {
			_, err := f.db.PauseDelegates(ctx, f.owner.ID, f.writer())
			return err
		},
		"workspace paused: the workspace's Pause": func(f *factFixture, ctx context.Context) error {
			_, err := f.db.PauseScope(ctx, store.WorkspaceScope(f.ws.ID), store.GrantWriter{By: f.other.ID, Via: "dashboard"})
			return err
		},
		"server paused: the server's Pause": func(f *factFixture, ctx context.Context) error {
			_, err := f.db.PauseScope(ctx, store.ServerScope, store.GrantWriter{By: f.other.ID, Via: "dashboard"})
			return err
		},
		"step accepted: the accepted steps": func(f *factFixture, ctx context.Context) error {
			_, err := f.steps.SaveLevel(ctx, store.LevelChange{Member: f.owner.ID, Level: store.LevelKeepMoving, StepsOn: []int{1, 2}, Accept: []int{2},
				SourceRef: "settings", Writer: f.writer()})
			return err
		},
		"session ended: the session": func(f *factFixture, ctx context.Context) error {
			_, err := f.db.UpdateRunStatus(ctx, f.run.ID, domain.RunCompleted, "", "", nil, nil)
			return err
		},
	} {
		t.Run(name, func(t *testing.T) {
			f := newFactFixture(t)
			ctx := context.Background()
			u := unread(class.Verdict{})
			u.Budget = func(ctx context.Context, _ carry.Call) (int, int, error) {
				if err := write(f, ctx); err != nil {
					t.Fatal(err)
				}
				return 1, 5, nil
			}
			_, err := carry.NewQuestionReader(f.svc, f.steps, u).Read(ctx, f.call)
			if want := name[strings.Index(name, ": ")+2:]; !errors.Is(err, carry.ErrFactsChanged) || named(err) != want {
				t.Fatalf("read = %v (named %q); want ErrFactsChanged naming %s", err, named(err), want)
			}
		})
	}
}

// TestAPauseThatChangesWhileAnotherHoldsIsTheOneNamed: a Pause put on or
// lifted between the reader's reads, while a Pause of a scope after it
// (the server's, the workspace's, then the member's) holds throughout, is
// the record the failed read names.
func TestAPauseThatChangesWhileAnotherHoldsIsTheOneNamed(t *testing.T) {
	type scope struct {
		name     string
		on, lift func(*factFixture, context.Context) error
	}
	admin := func(f *factFixture) store.GrantWriter { return store.GrantWriter{By: f.other.ID, Via: "dashboard"} }
	member := scope{"your Pause",
		func(f *factFixture, ctx context.Context) error {
			_, err := f.db.PauseDelegates(ctx, f.owner.ID, f.writer())
			return err
		},
		func(f *factFixture, ctx context.Context) error {
			_, err := f.db.ResumeDelegates(ctx, f.owner.ID, f.writer())
			return err
		}}
	workspace := scope{"the workspace's Pause",
		func(f *factFixture, ctx context.Context) error {
			_, err := f.db.PauseScope(ctx, store.WorkspaceScope(f.ws.ID), admin(f))
			return err
		},
		func(f *factFixture, ctx context.Context) error {
			_, err := f.db.ResumeScope(ctx, store.WorkspaceScope(f.ws.ID), admin(f))
			return err
		}}
	server := scope{"the server's Pause",
		func(f *factFixture, ctx context.Context) error {
			_, err := f.db.PauseScope(ctx, store.ServerScope, admin(f))
			return err
		},
		func(f *factFixture, ctx context.Context) error {
			_, err := f.db.ResumeScope(ctx, store.ServerScope, admin(f))
			return err
		}}
	for _, c := range []struct {
		changes, holds scope
		lifted         bool
	}{
		{server, workspace, true}, {server, member, true}, {workspace, member, true},
		{server, workspace, false}, {server, member, false}, {workspace, member, false},
	} {
		verb := "put on"
		if c.lifted {
			verb = "lifted"
		}
		t.Run(c.changes.name+" "+verb+" while "+c.holds.name+" holds", func(t *testing.T) {
			f := newFactFixture(t)
			ctx := context.Background()
			write := c.changes.on
			if c.lifted {
				write = c.changes.lift
				if err := c.changes.on(f, ctx); err != nil {
					t.Fatal(err)
				}
			}
			if err := c.holds.on(f, ctx); err != nil {
				t.Fatal(err)
			}
			u := unread(class.Verdict{})
			u.Budget = func(ctx context.Context, _ carry.Call) (int, int, error) {
				if err := write(f, ctx); err != nil {
					t.Fatal(err)
				}
				return 1, 5, nil
			}
			_, err := carry.NewQuestionReader(f.svc, f.steps, u).Read(ctx, f.call)
			if !errors.Is(err, carry.ErrFactsChanged) || named(err) != c.changes.name {
				t.Fatalf("read = %v (named %q); want ErrFactsChanged naming %s", err, named(err), c.changes.name)
			}
		})
	}
}

// TestFactsReadWhileOtherRecordsChangeReadClean: writes that change no
// record the facts come from, to the session's activity and to another
// member's Pause, never fail reads made meanwhile.
func TestFactsReadWhileOtherRecordsChangeReadClean(t *testing.T) {
	f := newFactFixture(t)
	ctx := context.Background()
	read := carry.NewQuestionReader(f.svc, f.steps, unread(class.Verdict{})).Read
	stop := make(chan struct{})
	wrote := make(chan error, 1)
	go func() {
		other := store.GrantWriter{By: f.other.ID, Via: "dashboard"}
		activity := []domain.RunActivity{domain.ActivityWorking, domain.ActivityWaitingCI}
		for i := 0; ; i++ {
			select {
			case <-stop:
				wrote <- nil
				return
			default:
			}
			if _, err := f.db.UpdateRunStatus(ctx, f.run.ID, domain.RunRunning, "", activity[i%2], nil, nil); err != nil {
				wrote <- err
				return
			}
			var err error
			if i%2 == 0 {
				_, err = f.db.PauseDelegates(ctx, f.other.ID, other)
			} else {
				_, err = f.db.ResumeDelegates(ctx, f.other.ID, other)
			}
			if err != nil {
				wrote <- err
				return
			}
		}
	}()
	errs := make(chan error, 8)
	for range 8 {
		go func() {
			for range 10 {
				if _, err := read(ctx, f.call); err != nil {
					errs <- err
					return
				}
			}
			errs <- nil
		}()
	}
	for range 8 {
		if err := <-errs; err != nil {
			t.Errorf("a read while other records changed: %v", err)
		}
	}
	close(stop)
	if err := <-wrote; err != nil {
		t.Fatal(err)
	}
}

// pauseDance moves a Pause from scope to scope while the facts are read,
// so that one holds at every moment: after its first read of the
// authority the workspace is paused and the member resumed; after its
// second, the server is paused and the workspace resumed.
type pauseDance struct {
	*store.DB
	t     *testing.T
	f     *factFixture
	reads int
}

func (s *pauseDance) step(n int) {
	ctx := context.Background()
	admin := store.GrantWriter{By: s.f.other.ID, Via: "dashboard"}
	var err error
	switch n {
	case 1:
		if _, err = s.PauseScope(ctx, store.WorkspaceScope(s.f.ws.ID), admin); err == nil {
			_, err = s.ResumeDelegates(ctx, s.f.owner.ID, s.f.writer())
		}
	case 2:
		if _, err = s.PauseScope(ctx, store.ServerScope, admin); err == nil {
			_, err = s.ResumeScope(ctx, store.WorkspaceScope(s.f.ws.ID), admin)
		}
	}
	if err != nil {
		s.t.Fatal(err)
	}
}

func (s *pauseDance) DelegateAuthority(ctx context.Context, m domain.MemberID, ws domain.WorkspaceID) (*store.Authority, error) {
	a, err := s.DB.DelegateAuthority(ctx, m, ws)
	s.reads++
	s.step(s.reads)
	return a, err
}

// TestAPauseThatHoldsThroughoutTheReadIsSeen: while a Pause moves from
// the member to the workspace to the server, one holding at every moment,
// the read names a Pause or fails; it never reads none.
func TestAPauseThatHoldsThroughoutTheReadIsSeen(t *testing.T) {
	f := newFactFixture(t)
	ctx := context.Background()
	if _, err := f.db.PauseDelegates(ctx, f.owner.ID, f.writer()); err != nil {
		t.Fatal(err)
	}
	got, err := carry.NewQuestionReader(f.svc, &pauseDance{DB: f.steps, t: t, f: f}, unread(class.Verdict{})).Read(ctx, f.call)
	if err == nil && got.Common.Pause == carry.PauseNone {
		t.Fatal("the read named no Pause while one held throughout")
	}
}

// levelFlip reads the member's level as carry from its second read on,
// which with steps 1 and 2 on withholds what keep_moving does, with every
// other record as it is.
type levelFlip struct {
	*store.DB
	reads int
}

func (s *levelFlip) MemberLevel(ctx context.Context, m domain.MemberID) (*store.MemberLevel, error) {
	l, err := s.DB.MemberLevel(ctx, m)
	if s.reads++; s.reads > 1 && l != nil {
		raised := *l
		raised.Level = store.LevelCarry
		return &raised, err
	}
	return l, err
}

// TestALevelChangeAloneBetweenTheReadsFailsTheRead: a level read
// otherwise the second time, with the grant and every other record the
// same, fails the read.
func TestALevelChangeAloneBetweenTheReadsFailsTheRead(t *testing.T) {
	f := newFactFixture(t)
	if _, err := carry.NewQuestionReader(f.svc, &levelFlip{DB: f.steps}, unread(class.Verdict{})).Read(context.Background(), f.call); !errors.Is(err, carry.ErrFactsChanged) || named(err) != "your Assistant level" {
		t.Fatalf("read = %v (named %q); want ErrFactsChanged naming your Assistant level", err, named(err))
	}
}

// TestTheDecisionCardsACapOnTheFactsItWasMadeOn: through the Decider and
// the real reader, an answer passes; a cap written between the decision's
// read and the facts' gives the card for facts that could not be read; a
// cap written before the decision gives the card that names it.
func TestTheDecisionCardsACapOnTheFactsItWasMadeOn(t *testing.T) {
	f := newFactFixture(t)
	ctx := context.Background()
	reader := carry.NewQuestionReader(f.svc, f.steps, unread(class.Of(class.Plain, class.Reason{Code: reason.Method})))
	capped := []store.GrantCapability{store.CapObserve, store.CapAnswerQuestions}
	var between func()
	d := &grant.Decider{Store: f.steps, Now: time.Now, Conditions: func(c store.GrantCapability) (carry.Condition, bool) {
		if between != nil {
			between()
		}
		return carry.AnswerQuestions{Read: reader.Read}, c == store.CapAnswerQuestions
	}}
	call := grant.Call{Origin: grant.Origin{Name: "phone", Running: true}, Member: f.owner.ID, Method: protocol.MethodQuestionAnswer,
		Params: json.RawMessage(`{"question_id":"` + f.q.ID + `","option_id":"left"}`), Confirmed: true}
	if got, err := d.Decide(ctx, call); err != nil || got.Kind != grant.Pass || !got.Judged {
		t.Fatalf("Decide = %+v, %v; want a pass the carry judge made", got, err)
	}
	between = func() {
		between = nil
		if _, err := f.db.SetCeiling(ctx, f.ws.ID, capped, 0, store.GrantWriter{By: f.other.ID, Via: "dashboard"}); err != nil {
			t.Fatal(err)
		}
	}
	got, err := d.Decide(ctx, call)
	if !errors.Is(err, carry.ErrFactsChanged) || got.Kind != grant.CardOnly || got.NotAlone != "I couldn't check this: your ceiling changed while I read it." {
		t.Fatalf("with a cap written between the reads: %+v, %v; want the card that names the ceiling as changed", got, err)
	}
	got, err = d.Decide(ctx, call)
	if err != nil || got.Kind != grant.CardOnly || got.NotAlone != "This workspace's admin capped Assistants at Ask me everything, so this one is yours." {
		t.Fatalf("with the cap written before: %+v, %v; want the card that names it", got, err)
	}
}

// TestACardNamesTheRecordItCouldNotRead: through the Decider, a store
// record that cannot be read gives the card that names it by its fixed
// name, never the read's error; a fact no record holds gives the card
// for facts that could not be read.
func TestACardNamesTheRecordItCouldNotRead(t *testing.T) {
	f := newFactFixture(t)
	ctx := context.Background()
	decide := func(db carry.FactStore, u carry.Unread) grant.Decision {
		t.Helper()
		reader := carry.NewQuestionReader(f.svc, db, u)
		d := &grant.Decider{Store: f.steps, Now: time.Now, Conditions: func(c store.GrantCapability) (carry.Condition, bool) {
			return carry.AnswerQuestions{Read: reader.Read}, c == store.CapAnswerQuestions
		}}
		got, err := d.Decide(ctx, grant.Call{Origin: grant.Origin{Name: "phone", Running: true}, Member: f.owner.ID, Method: protocol.MethodQuestionAnswer,
			Params: json.RawMessage(`{"question_id":"` + f.q.ID + `","option_id":"left"}`), Confirmed: true})
		if !errors.Is(err, errRead) || got.Kind != grant.CardOnly {
			t.Fatalf("Decide = %+v, %v; want a card and the read's error beside it", got, err)
		}
		return got
	}
	plain := unread(class.Of(class.Plain, class.Reason{Code: reason.Method}))
	if got := decide(failing{DB: f.steps, fail: "run"}, plain); got.NotAlone != "I couldn't check this: the session could not be read." || strings.Contains(got.NotAlone, errRead.Error()) {
		t.Fatalf("with the session unread the card says %q; want it to name the session and nothing of the error", got.NotAlone)
	}
	budgetless := plain
	budgetless.Budget = func(context.Context, carry.Call) (int, int, error) { return 0, 0, errRead }
	if got := decide(f.steps, budgetless); got.NotAlone != "I couldn't check this: a fact it depends on could not be read." {
		t.Fatalf("with the need's budget unread the card says %q; want the card for facts that could not be read", got.NotAlone)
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

func (s failing) DelegateAuthority(ctx context.Context, m domain.MemberID, ws domain.WorkspaceID) (*store.Authority, error) {
	if s.fail == "authority" {
		return nil, errRead
	}
	return s.DB.DelegateAuthority(ctx, m, ws)
}

func (s failing) GetPause(ctx context.Context, m domain.MemberID) (*store.Pause, error) {
	if s.fail == "member pause" {
		return nil, errRead
	}
	return s.DB.GetPause(ctx, m)
}

// carryFailing fails the one carried-state read it names.
type carryFailing struct {
	store.CarryStore
	fail string
}

func (s carryFailing) CarriedTreeOf(ctx context.Context, m domain.MemberID, run domain.RunID) (*store.CarriedTree, error) {
	if s.fail == "tree" {
		return nil, errRead
	}
	return s.CarryStore.CarriedTreeOf(ctx, m, run)
}

func (s carryFailing) NewestCarrySandbox(ctx context.Context, run domain.RunID) (store.CarrySandbox, error) {
	if s.fail == "sandbox" {
		return store.CarrySandbox{}, errRead
	}
	return s.CarryStore.NewestCarrySandbox(ctx, run)
}

func (s carryFailing) CarryTreeOwner(ctx context.Context, run domain.RunID) (domain.RunID, domain.MemberID, error) {
	if s.fail == "tree owner" {
		return "", "", errRead
	}
	return s.CarryStore.CarryTreeOwner(ctx, run)
}

func (s carryFailing) CarryLifted(ctx context.Context, m domain.MemberID, run domain.RunID) (store.CarryLift, bool, error) {
	if s.fail == "lift" {
		return store.CarryLift{}, false, errRead
	}
	return s.CarryStore.CarryLifted(ctx, m, run)
}

type failingCI struct{}

func (failingCI) Fallback(context.Context, domain.RunID) (reason.Reason, bool, error) {
	return "", false, errRead
}

// TestEveryFactThatCannotBeReadFailsTheRead: a failed store read, a
// failed read of the carried state, and a fact no record holds, each fail
// the read, so the answer becomes a card and never reads an unread fact as
// its empty value.
func TestEveryFactThatCannotBeReadFailsTheRead(t *testing.T) {
	f := newFactFixture(t)
	ctx := context.Background()
	for fail, name := range map[string]string{"run": "the session", "question": "the question", "level": "your Assistant level", "authority": "your grant"} {
		_, err := carry.NewQuestionReader(f.svc, failing{DB: f.steps, fail: fail}, unread(class.Verdict{})).Read(ctx, f.call)
		if !errors.Is(err, errRead) || named(err) != name {
			t.Errorf("a failed read of the %s: %v (named %q); want it to fail the read naming %s", fail, err, named(err), name)
		}
	}
	noGrant := f.call
	noGrant.Member = f.other.ID
	if _, err := carry.NewQuestionReader(f.svc, failing{DB: f.steps, fail: "member pause"}, unread(class.Verdict{})).Read(ctx, noGrant); !errors.Is(err, errRead) || named(err) != "your Pause" {
		t.Errorf("a failed read of the Pause of a member with no grant: %v (named %q); want it to fail the read naming your Pause", err, named(err))
	}
	for _, fail := range []string{"tree", "sandbox", "tree owner", "lift", "ci"} {
		svc := carry.NewService(carryFailing{CarryStore: f.db, fail: fail}, f.marks, f.sink)
		svc.SetSessions(f.sessions)
		if fail == "ci" {
			svc.SetCI(failingCI{})
		}
		_, err := carry.NewQuestionReader(svc, f.steps, unread(class.Verdict{})).Read(ctx, f.call)
		if !errors.Is(err, errRead) || named(err) != "this session's carried state" {
			t.Errorf("a failed read of the %s: %v (named %q); want it to fail the read naming this session's carried state", fail, err, named(err))
		}
	}
	unset := map[string]func(*carry.Unread){
		"question's class": func(u *carry.Unread) { u.Question = nil },
		"controller":       func(u *carry.Unread) { u.Controller = nil },
		"hold":             func(u *carry.Unread) { u.Held = nil },
		"bring next":       func(u *carry.Unread) { u.BringNext = nil },
		"stuck rule":       func(u *carry.Unread) { u.Stuck = nil },
		"budget":           func(u *carry.Unread) { u.Budget = nil },
		"context level":    func(u *carry.Unread) { u.LevelVerdict = nil },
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
		if _, err := carry.NewQuestionReader(f.svc, f.steps, u).Read(ctx, f.call); !errors.Is(err, errRead) || named(err) != "" {
			t.Errorf("a failed read of the %s: %v (named %q); want it to fail the read with no record named", what, err, named(err))
		}
	}
}
