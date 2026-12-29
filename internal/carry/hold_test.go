package carry_test

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/carry"
	"github.com/cloudfield-ai/cloudfield/internal/carry/carrytest"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/github"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/store"
)

// holdDB is the store with its questions planted.
type holdDB struct {
	*store.DB
	mu        sync.Mutex
	questions map[string]*store.Question
}

func (d *holdDB) QuestionByID(_ context.Context, id string) (*store.Question, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	q, ok := d.questions[id]
	if !ok {
		return nil, store.ErrNotFound
	}
	copied := *q
	return &copied, nil
}

type holdFix struct {
	*fixture
	db       *holdDB
	facts    *carrytest.Holds
	holder   *carry.Holder
	run      *domain.Run
	mu       sync.Mutex
	rechecks []domain.RunID
}

func newHoldFix(t *testing.T) *holdFix {
	t.Helper()
	f := &holdFix{fixture: newFixture(t)}
	f.db = &holdDB{DB: f.fixture.db, questions: map[string]*store.Question{}}
	f.facts = carrytest.NewHolds(carrytest.HoldFacts{Open: true, Pass: true})
	f.run = f.fixture.run(t, f.owner.ID)
	f.holder = &carry.Holder{Store: f.db, Wakes: f.facts, Events: f.facts, Passes: f.facts,
		Recheck: func(run domain.RunID) {
			f.mu.Lock()
			defer f.mu.Unlock()
			f.rechecks = append(f.rechecks, run)
		},
		Now: func() time.Time { return f.now }}
	return f
}

// question plants an open question of f.run asked at arose, and returns its
// need.
func (f *holdFix) question(id string, arose time.Time, deadline time.Duration) carry.HoldNeed {
	q := &store.Question{ID: id, RunID: f.run.ID, OwnerMemberID: f.owner.ID, State: protocol.QuestionOpen, Version: 1, CreatedAt: arose}
	if deadline > 0 {
		at := arose.Add(deadline)
		q.Deadline = &at
	}
	f.db.mu.Lock()
	f.db.questions[id] = q
	f.db.mu.Unlock()
	return carry.HoldNeed{Key: domain.QuestionNeed(id), Question: id, Since: arose}
}

func (f *holdFix) row(t *testing.T, key string) *store.CarryHold {
	t.Helper()
	h, err := f.db.GetCarryHold(context.Background(), f.owner.ID, key)
	if err != nil {
		t.Fatalf("hold row of %s: %v", key, err)
	}
	return h
}

func (f *holdFix) noRow(t *testing.T, key string) {
	t.Helper()
	if h, err := f.db.GetCarryHold(context.Background(), f.owner.ID, key); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("hold row of %s = %+v, %v; want none", key, h, err)
	}
}

func (f *holdFix) rechecked() []domain.RunID {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]domain.RunID(nil), f.rechecks...)
}

func TestClaimTimeIsFiveMinutesOrHalfToTheDeadline(t *testing.T) {
	ctx := context.Background()
	for _, c := range []struct {
		name       string
		deadline   time.Duration
		claim, cap time.Duration
	}{
		{"no deadline", 0, 5 * time.Minute, 15 * time.Minute},
		{"a deadline in 20 minutes", 20 * time.Minute, 5 * time.Minute, 10 * time.Minute},
		{"a deadline in 8 minutes", 8 * time.Minute, 4 * time.Minute, 4 * time.Minute},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := newHoldFix(t)
			arose := f.now
			f.now = arose.Add(time.Minute)
			need := f.question("q1", arose, c.deadline)
			until, err := f.holder.Hold(ctx, f.owner.ID, f.run, need)
			if err != nil || !until.Equal(arose.Add(c.claim)) {
				t.Fatalf("Hold = %v, %v; want the claim time %v", until, err, arose.Add(c.claim))
			}
			h := f.row(t, need.Key)
			if h.State != store.CarryHolding || !h.AroseAt.Equal(arose) || !h.ClaimBy.Equal(arose.Add(c.claim)) ||
				!h.CapAt.Equal(arose.Add(c.cap)) || !h.UntilAt.Equal(h.ClaimBy) || h.ItemVersion != 1 || h.TreeRoot != f.run.ID {
				t.Fatalf("hold row = %+v", h)
			}
		})
	}
}

func TestCapIsNeverPastHalfTheRemainingTime(t *testing.T) {
	ctx := context.Background()
	f := newHoldFix(t)
	arose := f.now
	need := f.question("q1", arose, 12*time.Minute)
	if _, err := f.holder.Hold(ctx, f.owner.ID, f.run, need); err != nil {
		t.Fatal(err)
	}
	if err := f.holder.WakePrompted(ctx, f.owner.ID, need.Key); err != nil {
		t.Fatal(err)
	}
	f.now = arose.Add(5*time.Minute + 59*time.Second)
	until, err := f.holder.Hold(ctx, f.owner.ID, f.run, need)
	if err != nil || !until.Equal(arose.Add(6*time.Minute)) {
		t.Fatalf("Hold with a wake running = %v, %v; want half the time to the deadline", until, err)
	}
}

func TestRunningWakeMovesUntilToTheCapOnly(t *testing.T) {
	ctx := context.Background()
	f := newHoldFix(t)
	arose := f.now
	need := f.question("q1", arose, 0)
	if _, err := f.holder.Hold(ctx, f.owner.ID, f.run, need); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err := f.holder.WakePrompted(ctx, f.owner.ID, need.Key); err != nil {
			t.Fatal(err)
		}
	}
	f.now = arose.Add(6 * time.Minute)
	until, err := f.holder.Hold(ctx, f.owner.ID, f.run, need)
	if err != nil || !until.Equal(arose.Add(15*time.Minute)) {
		t.Fatalf("Hold past the claim time with a wake running = %v, %v; want the cap", until, err)
	}
	f.now = arose.Add(15 * time.Minute)
	if until, err = f.holder.Hold(ctx, f.owner.ID, f.run, need); err != nil || !until.IsZero() {
		t.Fatalf("Hold at the cap = %v, %v; want push now", until, err)
	}
	if h := f.row(t, need.Key); h.State != store.CarryHoldReleased || h.ReleasedWhy != string(carry.ReleaseCap) {
		t.Fatalf("hold at the cap = %+v", h)
	}
}

func TestClaimTimeWithNoWakeReleasesTheHold(t *testing.T) {
	ctx := context.Background()
	f := newHoldFix(t)
	need := f.question("q1", f.now, 0)
	if _, err := f.holder.Hold(ctx, f.owner.ID, f.run, need); err != nil {
		t.Fatal(err)
	}
	f.now = f.now.Add(5 * time.Minute)
	until, err := f.holder.Hold(ctx, f.owner.ID, f.run, need)
	if err != nil || !until.IsZero() {
		t.Fatalf("Hold at the claim time = %v, %v; want push now", until, err)
	}
	if h := f.row(t, need.Key); h.State != store.CarryHoldReleased || h.ReleasedWhy != string(carry.ReleaseClaimTimeout) {
		t.Fatalf("hold at the claim time = %+v", h)
	}
	if err = f.holder.WakePrompted(ctx, f.owner.ID, need.Key); err != nil {
		t.Fatal(err)
	}
	if until, _ = f.holder.Hold(ctx, f.owner.ID, f.run, need); !until.IsZero() {
		t.Fatalf("a released hold held again until %v", until)
	}
}

func TestNotHeldForEveryDecisionCode(t *testing.T) {
	ctx := context.Background()
	readErr := errors.New("assistant status: database is locked")
	for _, c := range []struct {
		name  string
		facts carrytest.HoldFacts
		need  func(f *holdFix) carry.HoldNeed
		code  string
		err   error
	}{
		{name: "a carry request", facts: carrytest.HoldFacts{Open: true, Pass: true}, code: carry.CodeCarryRequest,
			need: func(f *holdFix) carry.HoldNeed {
				r := &domain.RunInputRequest{ID: carry.RequestPrefix + "x1", SessionID: domain.CarrySessionID, Kind: "permission"}
				return carry.HoldNeed{Key: domain.InputNeed(f.run.ID, r.ID), Request: r}
			}},
		{name: "a form request", facts: carrytest.HoldFacts{Open: true, Pass: true}, code: carry.CodeNeedKind,
			need: func(f *holdFix) carry.HoldNeed {
				r := &domain.RunInputRequest{ID: "r1", SessionID: "s1", Kind: "form"}
				return carry.HoldNeed{Key: domain.InputNeed(f.run.ID, r.ID), Request: r}
			}},
		{name: "a wake cannot run", facts: carrytest.HoldFacts{WakeHeld: true, Open: true, Pass: true}, code: carry.CodeNoWake},
		{name: "not routed to a wake", facts: carrytest.HoldFacts{Pass: true}, code: carry.CodeNotRouted},
		{name: "the grant does not pass it", facts: carrytest.HoldFacts{Open: true, Code: "step_off"}, code: "step_off"},
		{name: "too late", facts: carrytest.HoldFacts{Open: true, Pass: true}, code: carry.CodeTooLate,
			need: func(f *holdFix) carry.HoldNeed { return f.question("q1", f.now.Add(-5*time.Minute), 0) }},
		{name: "a deadline already passed", facts: carrytest.HoldFacts{Open: true, Pass: true}, code: carry.CodeTooLate,
			need: func(f *holdFix) carry.HoldNeed { return f.question("q1", f.now.Add(-2*time.Minute), time.Minute) }},
		{name: "the wake status cannot be read", facts: carrytest.HoldFacts{WakeErr: readErr, Open: true, Pass: true}, err: readErr},
		{name: "the event cannot be recorded", facts: carrytest.HoldFacts{OpenErr: readErr, Pass: true}, err: readErr},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := newHoldFix(t)
			f.facts.Set(c.facts)
			need := f.question("q1", f.now, 0)
			if c.need != nil {
				need = c.need(f)
			}
			d, err := f.holder.Decide(ctx, f.owner.ID, f.run, need)
			if !errors.Is(err, c.err) || !d.Until.IsZero() || d.Code != c.code {
				t.Fatalf("Decide = %+v, %v; want push now with code %q, error %v", d, err, c.code, c.err)
			}
			f.noRow(t, need.Key)
		})
	}
	t.Run("nothing wired", func(t *testing.T) {
		f := newHoldFix(t)
		f.holder.Wakes, f.holder.Events, f.holder.Passes = nil, nil, nil
		need := f.question("q1", f.now, 0)
		d, err := f.holder.Decide(ctx, f.owner.ID, f.run, need)
		if err != nil || !d.Until.IsZero() || d.Code != carry.CodeUnwired {
			t.Fatalf("Decide with no reads wired = %+v, %v", d, err)
		}
		f.noRow(t, need.Key)
	})
	t.Run("a permission request is held", func(t *testing.T) {
		f := newHoldFix(t)
		r := &domain.RunInputRequest{ID: "r1", SessionID: "s1", Kind: "permission"}
		need := carry.HoldNeed{Key: domain.InputNeed(f.run.ID, r.ID), Request: r}
		d, err := f.holder.Decide(ctx, f.owner.ID, f.run, need)
		if err != nil || !d.Until.Equal(f.now.Add(5*time.Minute)) {
			t.Fatalf("Decide for a permission request = %+v, %v; want held to the claim time from now", d, err)
		}
		if h := f.row(t, need.Key); h.ItemVersion != 0 || !h.AroseAt.Equal(f.now) {
			t.Fatalf("hold row of a request = %+v", h)
		}
	})
}

func TestReplacedQuestionIsReleasedAndNotHeldAgain(t *testing.T) {
	ctx := context.Background()
	f := newHoldFix(t)
	need := f.question("q1", f.now, 0)
	if _, err := f.holder.Hold(ctx, f.owner.ID, f.run, need); err != nil {
		t.Fatal(err)
	}
	f.db.mu.Lock()
	f.db.questions["q1"].Version = 2
	f.db.mu.Unlock()
	d, err := f.holder.Decide(ctx, f.owner.ID, f.run, need)
	if err != nil || !d.Until.IsZero() || d.Code != string(carry.ReleaseReplaced) {
		t.Fatalf("Decide after the question changed = %+v, %v", d, err)
	}
	if h := f.row(t, need.Key); h.State != store.CarryHoldReleased || h.ReleasedWhy != string(carry.ReleaseReplaced) {
		t.Fatalf("replaced hold = %+v", h)
	}
	if until, _ := f.holder.Hold(ctx, f.owner.ID, f.run, need); !until.IsZero() {
		t.Fatalf("the new version was held until %v", until)
	}
}

func TestWakeEndReleasesEveryWaitingNeedOfItsBatch(t *testing.T) {
	ctx := context.Background()
	for _, why := range []carry.Release{carry.ReleaseWakeEnded, carry.ReleaseWakeFailed, carry.ReleaseWakeStopped,
		carry.ReleaseWakeCancelled, carry.ReleaseWakeOverBudget, carry.ReleaseWakeSkipped, carry.ReleaseWakeCode} {
		t.Run(string(why), func(t *testing.T) {
			f := newHoldFix(t)
			needs := []carry.HoldNeed{f.question("q1", f.now, 0), f.question("q2", f.now, 0)}
			for _, need := range needs {
				if _, err := f.holder.Hold(ctx, f.owner.ID, f.run, need); err != nil {
					t.Fatal(err)
				}
			}
			const failure = "wake: agent exited with status 1: model overloaded"
			for _, need := range needs {
				if err := f.holder.ReleaseHeld(ctx, carry.Need{Member: f.owner.ID, Key: need.Key}, why, failure); err != nil {
					t.Fatal(err)
				}
				h := f.row(t, need.Key)
				if h.State != store.CarryHoldReleased || h.ReleasedWhy != string(why) || h.ReleasedError != failure {
					t.Fatalf("released hold = %+v", h)
				}
				if until, _ := f.holder.Hold(ctx, f.owner.ID, f.run, need); !until.IsZero() {
					t.Fatalf("a released need held until %v", until)
				}
			}
			if got := f.rechecked(); len(got) != 2 || got[0] != f.run.ID {
				t.Fatalf("rechecked %v, want the run once per release", got)
			}
		})
	}
}

func TestReleaseByMemberTreeAndRestart(t *testing.T) {
	ctx := context.Background()
	f := newHoldFix(t)
	other := f.fixture.run(t, f.owner.ID)
	q1, q2 := f.question("q1", f.now, 0), f.question("q2", f.now, 0)
	bobs := f.fixture.run(t, f.other.ID)
	for _, c := range []struct {
		member domain.MemberID
		run    *domain.Run
		need   carry.HoldNeed
	}{{f.owner.ID, f.run, q1}, {f.owner.ID, other, q2}, {f.other.ID, bobs, carry.HoldNeed{Key: "question:q3", Question: "q3", Since: f.now}}} {
		if c.need.Question == "q3" {
			f.db.mu.Lock()
			f.db.questions["q3"] = &store.Question{ID: "q3", RunID: bobs.ID, State: protocol.QuestionOpen, Version: 1, CreatedAt: f.now}
			f.db.mu.Unlock()
		}
		if until, err := f.holder.Hold(ctx, c.member, c.run, c.need); err != nil || until.IsZero() {
			t.Fatalf("Hold %s = %v, %v", c.need.Key, until, err)
		}
	}
	if err := f.holder.ReleaseHeldTree(ctx, f.owner.ID, other.ID, carry.ReleaseCarryChanged); err != nil {
		t.Fatal(err)
	}
	if h := f.row(t, q2.Key); h.ReleasedWhy != string(carry.ReleaseCarryChanged) {
		t.Fatalf("tree release = %+v", h)
	}
	if h := f.row(t, q1.Key); h.State != store.CarryHolding {
		t.Fatalf("another tree's hold = %+v", h)
	}
	if err := f.holder.ReleaseHeld(ctx, carry.Need{Member: f.owner.ID}, carry.ReleaseAuthorityChanged, ""); err != nil {
		t.Fatal(err)
	}
	if h := f.row(t, q1.Key); h.ReleasedWhy != string(carry.ReleaseAuthorityChanged) {
		t.Fatalf("member release = %+v", h)
	}
	if err := f.holder.ReleaseHeld(ctx, carry.Need{}, carry.ReleaseRestart, ""); err != nil {
		t.Fatal(err)
	}
	h, err := f.db.GetCarryHold(ctx, f.other.ID, "question:q3")
	if err != nil || h.ReleasedWhy != string(carry.ReleaseRestart) {
		t.Fatalf("restart release = %+v, %v", h, err)
	}
	if got := f.rechecked(); len(got) != 3 || got[0] != other.ID || got[1] != f.run.ID || got[2] != bobs.ID {
		t.Fatalf("rechecked %v", got)
	}
}

func TestSweepReleasesDueHoldsWithTheirCode(t *testing.T) {
	ctx := context.Background()
	f := newHoldFix(t)
	unclaimed, waking := f.question("q1", f.now, 0), f.question("q2", f.now, 0)
	for _, need := range []carry.HoldNeed{unclaimed, waking} {
		if _, err := f.holder.Hold(ctx, f.owner.ID, f.run, need); err != nil {
			t.Fatal(err)
		}
	}
	if err := f.holder.WakePrompted(ctx, f.owner.ID, waking.Key); err != nil {
		t.Fatal(err)
	}
	f.now = f.now.Add(5 * time.Minute)
	if err := f.holder.Sweep(ctx); err != nil {
		t.Fatal(err)
	}
	if h := f.row(t, unclaimed.Key); h.ReleasedWhy != string(carry.ReleaseClaimTimeout) {
		t.Fatalf("unclaimed hold after the sweep = %+v", h)
	}
	if h := f.row(t, waking.Key); h.State != store.CarryHolding {
		t.Fatalf("a hold with a wake running was swept at the claim time: %+v", h)
	}
	f.now = f.now.Add(10 * time.Minute)
	if err := f.holder.Sweep(ctx); err != nil {
		t.Fatal(err)
	}
	if h := f.row(t, waking.Key); h.ReleasedWhy != string(carry.ReleaseCap) {
		t.Fatalf("hold after the cap's sweep = %+v", h)
	}
	if got := f.rechecked(); len(got) != 2 {
		t.Fatalf("rechecked %v, want once per swept hold", got)
	}
}

// The canary is a made-up token shaped like a GitHub one: neither the
// forge path's redaction of the token it used nor a released hold's error
// keeps it.
func TestCanaryAbsentFromForgeAndWakeErrors(t *testing.T) {
	ctx := context.Background()
	canary := "ghp_" + strings.Repeat("Zq7w", 9)
	forge := github.Redact("push to github.com: remote: Invalid username or token "+canary, github.TokenForms(canary)...)
	if strings.Contains(forge, canary) || !strings.Contains(forge, "push to github.com") {
		t.Fatalf("forge error = %q", forge)
	}
	if shown := carry.RedactError("refused: " + canary); strings.Contains(shown, canary) {
		t.Fatalf("redacted error = %q", shown)
	}
	f := newHoldFix(t)
	need := f.question("q1", f.now, 0)
	if _, err := f.holder.Hold(ctx, f.owner.ID, f.run, need); err != nil {
		t.Fatal(err)
	}
	failure := "wake failed: git push: fatal: Authorization: token " + canary + "\nremote: " + canary + " rejected"
	if err := f.holder.ReleaseHeld(ctx, carry.Need{Member: f.owner.ID, Key: need.Key}, carry.ReleaseWakeFailed, failure); err != nil {
		t.Fatal(err)
	}
	h := f.row(t, need.Key)
	if strings.Contains(h.ReleasedError, canary) || !strings.HasPrefix(h.ReleasedError, "wake failed: git push: fatal:") {
		t.Fatalf("kept wake error = %q", h.ReleasedError)
	}
}

// TestNoHoldForAMemberOutsideACarriedTree: a carried session's question is
// pushed at once to a member whose agents do not read the session, and held
// for the tree's owner, whose Assistant may answer it.
func TestNoHoldForAMemberOutsideACarriedTree(t *testing.T) {
	ctx := context.Background()
	f := newHoldFix(t)
	f.holder.Carry = f.svc
	if _, err := f.fixture.db.AdoptCarriedTrees(ctx, f.owner.ID, []domain.RunID{f.run.ID}, "dev-test", f.now); err != nil {
		t.Fatal(err)
	}
	need := f.question("q1", f.now, 0)
	if d, err := f.holder.Decide(ctx, f.other.ID, f.run, need); err != nil || !d.Until.IsZero() || d.Code != carry.CodeOutsideTree {
		t.Fatalf("Decide for a member outside the tree = %+v, %v; want push now with code %q", d, err, carry.CodeOutsideTree)
	}
	if d, err := f.holder.Decide(ctx, f.owner.ID, f.run, need); err != nil || d.Until.IsZero() {
		t.Fatalf("Decide for the tree's owner = %+v, %v; want it held", d, err)
	}
}
