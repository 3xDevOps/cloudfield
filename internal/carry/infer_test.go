package carry_test

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/carry"
	"github.com/cloudfield-ai/cloudfield/internal/carry/reason"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/store"
)

const day = 24 * time.Hour

type fakePicks struct {
	picks     map[domain.RunID][]carry.Pick
	overrules map[domain.RunID]int
	bring     []fakeBring
	err       error
}

type fakeBring struct {
	member     domain.MemberID
	tree       domain.RunID
	capability store.GrantCapability
	mark       carry.BringMark
}

func (p *fakePicks) RevealedPicks(_ context.Context, _ domain.MemberID, tree domain.RunID, offset, limit int) ([]carry.Pick, error) {
	if p.err != nil {
		return nil, p.err
	}
	all := p.picks[tree]
	if offset >= len(all) {
		return nil, nil
	}
	return all[offset:min(offset+limit, len(all))], nil
}

func (p *fakePicks) Overrules(_ context.Context, _ domain.MemberID, tree domain.RunID, _ time.Time) (int, error) {
	return p.overrules[tree], p.err
}

func (p *fakePicks) PendingBringNext(_ context.Context, member domain.MemberID, tree domain.RunID, c store.GrantCapability) ([]carry.BringMark, error) {
	var out []carry.BringMark
	for _, b := range p.bring {
		if b.member == member && b.tree == tree && b.capability == c {
			out = append(out, b.mark)
		}
	}
	return out, p.err
}

func (p *fakePicks) TakeBringNext(_ context.Context, pick, needKey string) (bool, error) {
	for i := range p.bring {
		if p.bring[i].mark.PickID == pick && p.bring[i].mark.By == "" {
			p.bring[i].mark.By = needKey
			return true, nil
		}
	}
	return false, nil
}

type fakeCards struct{ cards []carry.Card }

func (c *fakeCards) DecidedCards(_ context.Context, _ domain.MemberID, _ string, offset, limit int) ([]carry.Card, error) {
	if offset >= len(c.cards) {
		return nil, nil
	}
	return c.cards[offset:min(offset+limit, len(c.cards))], nil
}

type fakeSettings struct {
	off, askEverything bool
	beforeSetup        map[domain.RunID]bool
}

func (s *fakeSettings) ProposalsOn(context.Context, domain.MemberID, domain.WorkspaceID) (bool, error) {
	return !s.off, nil
}

func (s *fakeSettings) AskEverything(context.Context, domain.MemberID, domain.WorkspaceID) (bool, error) {
	return s.askEverything, nil
}

func (s *fakeSettings) BeforeSetup(_ context.Context, _ domain.MemberID, tree domain.RunID) (bool, error) {
	return s.beforeSetup[tree], nil
}

type fakePasser struct {
	no  bool
	err error
	// barrier, when set, holds each call until every call it counts came.
	barrier *sync.WaitGroup
}

func (p *fakePasser) CouldPassCarried(context.Context, carry.InferNeed) (bool, error) {
	if p.barrier != nil {
		p.barrier.Done()
		p.barrier.Wait()
	}
	return !p.no, p.err
}

type inferFixture struct {
	*fixture
	in       *carry.Inference
	picks    *fakePicks
	cards    *fakeCards
	settings *fakeSettings
	passer   *fakePasser
}

func newInferFixture(t *testing.T) *inferFixture {
	t.Helper()
	f := &inferFixture{
		fixture:  newFixture(t),
		picks:    &fakePicks{picks: map[domain.RunID][]carry.Pick{}, overrules: map[domain.RunID]int{}},
		cards:    &fakeCards{},
		settings: &fakeSettings{beforeSetup: map[domain.RunID]bool{}},
		passer:   &fakePasser{},
	}
	f.in = carry.NewInference(f.db, f.picks, f.cards, f.settings, f.passer)
	f.in.SetNow(func() time.Time { return f.now })
	return f
}

// tree is a root session of member's launched before setup, with no mark.
func (f *inferFixture) tree(t *testing.T, member domain.MemberID) domain.RunID {
	t.Helper()
	r := f.run(t, member)
	f.settings.beforeSetup[r.ID] = true
	return r.ID
}

func (f *inferFixture) mark(t *testing.T, member domain.MemberID, tree domain.RunID, states ...string) {
	t.Helper()
	for i, s := range states {
		if _, err := f.db.SetCarriedTree(context.Background(), store.CarryWrite{Member: member, Run: tree, To: s,
			Source: store.CarrySourcePerson, Device: "dev-laptop", Version: i, At: f.now}); err != nil {
			t.Fatal(err)
		}
	}
}

// counted is a pick that counts toward member's streak.
func counted(member domain.MemberID, agreement string) carry.Pick {
	return carry.Pick{Member: member, AnsweredBy: member, ByPerson: true, Agreement: agreement,
		CarryReason: reason.Reason("not_carried"), Capability: store.CapAnswerQuestions}
}

// answers sets tree's picks, newest first, from agreements.
func (f *inferFixture) answers(tree domain.RunID, member domain.MemberID, agreements ...string) {
	f.picks.picks[tree] = nil
	for _, a := range agreements {
		f.picks.picks[tree] = append(f.picks.picks[tree], counted(member, a))
	}
}

func (f *inferFixture) need(member domain.MemberID, tree domain.RunID, key string) carry.InferNeed {
	return carry.InferNeed{Key: key, Member: member, Workspace: f.ws.ID, Tree: tree, Capability: store.CapAnswerQuestions,
		Title: "Which test runner?"}
}

func (f *inferFixture) agreement(t *testing.T, n carry.InferNeed) *carry.Proposal {
	t.Helper()
	p, err := f.in.Agreement(context.Background(), n)
	if err != nil {
		t.Fatalf("agreement %s: %v", n.Key, err)
	}
	return p
}

func five() []string { return []string{"same", "same", "same", "same", "same"} }

func TestProposalAfterFiveInARowBesideTheNextMatchingDecision(t *testing.T) {
	f := newInferFixture(t)
	tree := f.tree(t, f.owner.ID)
	f.answers(tree, f.owner.ID, "same", "same", "same", "same")
	if p := f.agreement(t, f.need(f.owner.ID, tree, "question:q5")); p != nil {
		t.Fatalf("proposal after four: %+v", p.Row)
	}
	f.answers(tree, f.owner.ID, "same", "same", "same", "same", "same", "same", "same", "different")
	p := f.agreement(t, f.need(f.owner.ID, tree, "question:q8"))
	if p == nil {
		t.Fatal("no proposal after seven in a row")
	}
	r := p.Row
	if r.MemberID != f.owner.ID || r.Key != "agreement:"+string(tree) || r.Effect != store.CarryEffectCarryTree ||
		r.EffectRef != string(tree) || r.BesideKey != "question:q8" || r.Streak != 7 || r.State != store.ProposalShown {
		t.Fatalf("proposal %+v", r)
	}
	want := `You chose what your Assistant would have chosen on the last 7 questions from this session tree. Answer the rest without asking, starting with "Which test runner?"?`
	if p.Sentence != want {
		t.Fatalf("sentence %q", p.Sentence)
	}
	if again := f.agreement(t, f.need(f.owner.ID, tree, "question:q9")); again != nil {
		t.Fatalf("second open proposal for the tree: %+v", again.Row)
	}

	askFirst := f.run(t, f.owner.ID).ID
	f.mark(t, f.owner.ID, askFirst, store.CarriedCarried, store.CarriedAskFirst)
	f.answers(askFirst, f.owner.ID, five()...)
	if p := f.agreement(t, f.need(f.owner.ID, askFirst, "question:a1")); p == nil || p.Row.Streak != 5 {
		t.Fatalf("ask-first tree: %+v", p)
	}
}

func TestDifferentAnswerResetsTheStreak(t *testing.T) {
	f := newInferFixture(t)
	tree := f.tree(t, f.owner.ID)
	f.answers(tree, f.owner.ID, "same", "same", "same", "same", "different", "same", "same", "same", "same", "same")
	if p := f.agreement(t, f.need(f.owner.ID, tree, "question:q1")); p != nil {
		t.Fatalf("proposal across a different answer: %+v", p.Row)
	}
	f.answers(tree, f.owner.ID, "same", "same", "same", "same", "same", "different")
	f.picks.overrules[tree] = 1
	if p := f.agreement(t, f.need(f.owner.ID, tree, "question:q2")); p != nil {
		t.Fatalf("proposal after an overrule within 30 days: %+v", p.Row)
	}
	f.picks.overrules[tree] = 0
	if p := f.agreement(t, f.need(f.owner.ID, tree, "question:q2")); p == nil || p.Row.Streak != 5 {
		t.Fatalf("five after a different answer: %+v", p)
	}
}

func TestNoProposalWhereYesWouldNotPass(t *testing.T) {
	f := newInferFixture(t)
	tree := f.tree(t, f.owner.ID)
	f.answers(tree, f.owner.ID, five()...)
	f.passer.no = true
	if p := f.agreement(t, f.need(f.owner.ID, tree, "question:q1")); p != nil {
		t.Fatalf("proposal where Yes would not pass: %+v", p.Row)
	}
	f.passer.no, f.passer.err = false, errors.New("grant read failed")
	if p, err := f.in.Agreement(context.Background(), f.need(f.owner.ID, tree, "question:q1")); err == nil || p != nil {
		t.Fatalf("pass read error: %+v err %v", p, err)
	}
	f.passer.err, f.picks.err = nil, errors.New("pick read failed")
	if p, err := f.in.Agreement(context.Background(), f.need(f.owner.ID, tree, "question:q1")); err == nil || p != nil {
		t.Fatalf("pick read error: %+v err %v", p, err)
	}
	if open, err := f.db.OpenCarryProposal(context.Background(), f.owner.ID, "agreement:"+string(tree)); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("proposal written: %+v err %v", open, err)
	}
}

func TestNoProposalForATakenOverTreeOrAskMeEverything(t *testing.T) {
	f := newInferFixture(t)
	taken := f.run(t, f.owner.ID).ID
	f.mark(t, f.owner.ID, taken, store.CarriedCarried, store.CarriedTakenOver)
	carried := f.run(t, f.owner.ID).ID
	f.mark(t, f.owner.ID, carried, store.CarriedCarried)
	unmarked := f.run(t, f.owner.ID).ID
	for _, tree := range []domain.RunID{taken, carried, unmarked} {
		f.answers(tree, f.owner.ID, five()...)
		if p := f.agreement(t, f.need(f.owner.ID, tree, "question:"+string(tree))); p != nil {
			t.Fatalf("proposal for %s: %+v", tree, p.Row)
		}
	}
	tree := f.tree(t, f.owner.ID)
	f.answers(tree, f.owner.ID, five()...)
	f.settings.askEverything = true
	if p := f.agreement(t, f.need(f.owner.ID, tree, "question:q1")); p != nil {
		t.Fatalf("proposal at Ask me everything: %+v", p.Row)
	}
	f.settings.askEverything, f.settings.off = false, true
	if p := f.agreement(t, f.need(f.owner.ID, tree, "question:q1")); p != nil {
		t.Fatalf("proposal with the option off: %+v", p.Row)
	}
	f.settings.off = false
	if p := f.agreement(t, f.need(f.owner.ID, tree, "question:q1")); p == nil {
		t.Fatal("no proposal for a tree launched before setup")
	}
}

func TestAtMostTwoProposalsADay(t *testing.T) {
	f := newInferFixture(t)
	var trees []domain.RunID
	for range 3 {
		tree := f.tree(t, f.owner.ID)
		f.answers(tree, f.owner.ID, five()...)
		trees = append(trees, tree)
	}
	for i, tree := range trees[:2] {
		p := f.agreement(t, f.need(f.owner.ID, tree, "question:q1"))
		if p == nil {
			t.Fatalf("proposal %d not written", i)
		}
		if _, err := f.db.AnswerCarryProposal(context.Background(), store.CarryProposalAnswer{Member: f.owner.ID, ID: p.Row.ID,
			To: store.ProposalWithdrawn, Version: 1, At: f.now}); err != nil {
			t.Fatal(err)
		}
		f.now = f.now.Add(time.Hour)
	}
	if p := f.agreement(t, f.need(f.owner.ID, trees[2], "question:q1")); p != nil {
		t.Fatalf("third proposal in a day: %+v", p.Row)
	}
	f.now = f.now.Add(day - time.Hour)
	if p := f.agreement(t, f.need(f.owner.ID, trees[2], "question:q1")); p == nil {
		t.Fatal("no proposal on the next day")
	}
}

// Two decisions on two trees at once write no more proposals than a day
// allows.
func TestConcurrentProposalsKeepTheDayLimit(t *testing.T) {
	f := newInferFixture(t)
	var trees []domain.RunID
	for range 3 {
		tree := f.tree(t, f.owner.ID)
		f.answers(tree, f.owner.ID, five()...)
		trees = append(trees, tree)
	}
	if p := f.agreement(t, f.need(f.owner.ID, trees[0], "question:q1")); p == nil {
		t.Fatal("first proposal not written")
	}
	var barrier sync.WaitGroup
	barrier.Add(2)
	f.passer.barrier = &barrier
	written := make(chan *carry.Proposal, 2)
	var wg sync.WaitGroup
	for _, tree := range trees[1:] {
		wg.Go(func() {
			p, err := f.in.Agreement(context.Background(), f.need(f.owner.ID, tree, "question:q2"))
			if err != nil {
				t.Errorf("agreement on %s: %v", tree, err)
			}
			written <- p
		})
	}
	wg.Wait()
	close(written)
	n := 0
	for p := range written {
		if p != nil {
			n++
		}
	}
	if n != 1 {
		t.Fatalf("%d proposals written beside the day's first, want 1", n)
	}
}

func TestKeepAskingSilencesThirtyDays(t *testing.T) {
	f := newInferFixture(t)
	tree := f.tree(t, f.owner.ID)
	f.answers(tree, f.owner.ID, five()...)
	p := f.agreement(t, f.need(f.owner.ID, tree, "question:q1"))
	if p == nil {
		t.Fatal("no proposal")
	}
	if _, err := f.db.AnswerCarryProposal(context.Background(), store.CarryProposalAnswer{Member: f.owner.ID, ID: p.Row.ID,
		To: store.ProposalKeptAsking, Device: "dev-laptop", Version: 1, At: f.now}); err != nil {
		t.Fatal(err)
	}
	answered := f.now
	f.now = answered.Add(29 * day)
	if p := f.agreement(t, f.need(f.owner.ID, tree, "question:q2")); p != nil {
		t.Fatalf("proposal within 30 days of Keep asking: %+v", p.Row)
	}
	f.now = answered.Add(30*day + time.Minute)
	if p := f.agreement(t, f.need(f.owner.ID, tree, "question:q3")); p == nil {
		t.Fatal("no proposal after 30 days")
	}
}

func TestDefaultsSilenceGroupsAndBulkNeverCount(t *testing.T) {
	f := newInferFixture(t)
	tree := f.tree(t, f.owner.ID)
	notCounted := func(agreement string) []carry.Pick {
		byDefault := counted(f.owner.ID, agreement)
		byDefault.ByPerson = false
		grouped := counted(f.owner.ID, agreement)
		grouped.Grouped = true
		unknown := counted(f.owner.ID, "")
		otherReason := counted(f.owner.ID, agreement)
		otherReason.CarryReason = reason.Reason("level")
		return []carry.Pick{byDefault, grouped, unknown, otherReason}
	}
	var picks []carry.Pick
	for range 5 {
		picks = append(picks, notCounted("different")...)
		picks = append(picks, counted(f.owner.ID, "same"))
	}
	f.picks.picks[tree] = picks
	if p := f.agreement(t, f.need(f.owner.ID, tree, "question:q1")); p == nil || p.Row.Streak != 5 {
		t.Fatalf("defaults, silence, groups and bulk answers broke the streak: %+v", p)
	}

	other := f.tree(t, f.owner.ID)
	picks = notCounted("same")
	for range 4 {
		picks = append(picks, counted(f.owner.ID, "same"))
	}
	f.picks.picks[other] = picks
	if p := f.agreement(t, f.need(f.owner.ID, other, "question:q1")); p != nil {
		t.Fatalf("defaults, silence, groups and bulk answers counted: %+v", p.Row)
	}
}

func TestNeverForMerging(t *testing.T) {
	f := newInferFixture(t)
	tree := f.tree(t, f.owner.ID)
	f.answers(tree, f.owner.ID, five()...)
	n := f.need(f.owner.ID, tree, "input:run-1:merge")
	n.Capability = store.CapMergeWhen
	if p := f.agreement(t, n); p != nil {
		t.Fatalf("proposal beside a merge: %+v", p.Row)
	}

	merge := counted(f.owner.ID, "different")
	merge.Capability = store.CapMergeWhen
	f.picks.picks[tree] = append([]carry.Pick{merge}, f.picks.picks[tree]...)
	if p := f.agreement(t, f.need(f.owner.ID, tree, "question:q1")); p == nil {
		t.Fatal("a merge answer counted toward the streak")
	}

	cards := f.run(t, f.owner.ID).ID
	for i := range 5 {
		f.cards.cards = append(f.cards.cards, carry.Card{ID: "card-" + string(rune('a'+i)), Member: f.owner.ID, Tree: cards,
			Method: "run.pr.merge", Capability: store.CapMergeWhen, Approved: true})
	}
	next := carry.Card{ID: "card-next", Member: f.owner.ID, Workspace: f.ws.ID, Tree: cards, Method: "run.pr.merge",
		Capability: store.CapMergeWhen}
	if p, err := f.in.Approvals(context.Background(), next); err != nil || p != nil {
		t.Fatalf("proposal beside a merge card: %+v err %v", p, err)
	}
	next.Method, next.Capability = "run.message", store.CapActMessage
	if p, err := f.in.Approvals(context.Background(), next); err != nil || p != nil {
		t.Fatalf("merge cards counted: %+v err %v", p, err)
	}
}

// Approvals proposes no tree a Yes would not let pass, and nothing at Ask
// me everything.
func TestNoApprovalsProposalWhereYesWouldNotPass(t *testing.T) {
	f := newInferFixture(t)
	tree := f.run(t, f.owner.ID).ID
	for i := range 5 {
		f.cards.cards = append(f.cards.cards, approved(f.owner.ID, tree, "card-"+string(rune('a'+i)), ""))
	}
	next := approved(f.owner.ID, tree, "card-next", "")
	next.Approved, next.Workspace = false, f.ws.ID
	f.passer.no = true
	if p := f.approvals(t, next); p != nil {
		t.Fatalf("proposal where Yes would not pass: %+v", p.Row)
	}
	f.passer.no, f.settings.askEverything = false, true
	if p := f.approvals(t, next); p != nil {
		t.Fatalf("proposal at Ask me everything: %+v", p.Row)
	}
	f.settings.askEverything = false
	if p := f.approvals(t, next); p == nil {
		t.Fatal("no proposal once a Yes would pass")
	}
}

// TestApprovalsRaiseNoRuleOffProposal holds that a card a narrowing rule
// raised gets no proposal, however many cards of that rule were approved
// unchanged.
func TestApprovalsRaiseNoRuleOffProposal(t *testing.T) {
	f := newInferFixture(t)
	tree := f.run(t, f.owner.ID).ID
	for i := range 6 {
		f.cards.cards = append(f.cards.cards, approved(f.owner.ID, tree, "rule-card-"+string(rune('a'+i)), "rul-1"))
	}
	ruled := approved(f.owner.ID, tree, "rule-card-next", "rul-1")
	ruled.Approved, ruled.Workspace = false, f.ws.ID
	if p := f.approvals(t, ruled); p != nil {
		t.Fatalf("proposal beside a card a rule raised: %+v", p.Row)
	}
	if open, err := f.db.OpenCarryProposal(context.Background(), f.owner.ID, "rule:rul-1"); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("rule proposal %+v, err %v; want none", open, err)
	}
}

func approved(member domain.MemberID, tree domain.RunID, id, rule string) carry.Card {
	return carry.Card{ID: id, Member: member, Tree: tree, Method: "run.message", Capability: store.CapActMessage,
		AskedBy: rule, Approved: true}
}

func (f *inferFixture) approvals(t *testing.T, c carry.Card) *carry.Proposal {
	t.Helper()
	p, err := f.in.Approvals(context.Background(), c)
	if err != nil {
		t.Fatalf("approvals %s: %v", c.ID, err)
	}
	return p
}

func TestUnchangedApprovalsProposeOnceInThirtyDays(t *testing.T) {
	f := newInferFixture(t)
	tree := f.run(t, f.owner.ID).ID
	f.cards.cards = nil
	for i := range 5 {
		f.cards.cards = append(f.cards.cards, approved(f.owner.ID, tree, "card-"+string(rune('a'+i)), ""))
	}
	f.cards.cards[2].Approved = false
	next := approved(f.owner.ID, tree, "card-next", "")
	next.Approved, next.Workspace = false, f.ws.ID
	if p := f.approvals(t, next); p != nil {
		t.Fatalf("proposal across a declined card: %+v", p.Row)
	}
	f.cards.cards[2].Approved = true
	p := f.approvals(t, next)
	if p == nil {
		t.Fatal("no proposal after five approvals")
	}
	if r := p.Row; r.Key != "tree:"+string(tree) || r.Effect != store.CarryEffectCarryTree || r.EffectRef != string(tree) ||
		r.BesideKey != "card-next" || r.Streak != 5 {
		t.Fatalf("tree proposal %+v", r)
	}
	if want := "You approved the last 5 cards in this session tree, unchanged. Let your Assistant carry it?"; p.Sentence != want {
		t.Fatalf("sentence %q", p.Sentence)
	}
	if _, err := f.db.AnswerCarryProposal(context.Background(), store.CarryProposalAnswer{Member: f.owner.ID, ID: p.Row.ID,
		To: store.ProposalWithdrawn, Version: 1, At: f.now}); err != nil {
		t.Fatal(err)
	}
	raised := f.now
	f.now = raised.Add(29 * day)
	if again := f.approvals(t, next); again != nil {
		t.Fatalf("second proposal within 30 days: %+v", again.Row)
	}
	f.now = raised.Add(30*day + time.Minute)
	if again := f.approvals(t, next); again == nil {
		t.Fatal("no proposal after 30 days")
	}

	taken := f.run(t, f.owner.ID).ID
	f.mark(t, f.owner.ID, taken, store.CarriedCarried, store.CarriedTakenOver)
	f.cards.cards = nil
	for i := range 5 {
		f.cards.cards = append(f.cards.cards, approved(f.owner.ID, taken, "taken-card-"+string(rune('a'+i)), ""))
	}
	if p := f.approvals(t, carry.Card{ID: "taken-next", Member: f.owner.ID, Workspace: f.ws.ID, Tree: taken,
		Method: "run.message", Capability: store.CapActMessage}); p != nil {
		t.Fatalf("tree proposal for a taken-over tree: %+v", p.Row)
	}
}

func TestFloorBringAndContextLevelCardsAreNotCounted(t *testing.T) {
	f := newInferFixture(t)
	tree := f.run(t, f.owner.ID).ID
	floor := approved(f.owner.ID, tree, "floor", "")
	floor.FloorClass = true
	bring := approved(f.owner.ID, tree, "bring", "")
	bring.BringClass = true
	level := approved(f.owner.ID, tree, "level", "")
	level.LevelRaised = true
	excluded := []carry.Card{floor, bring, level}

	f.cards.cards = append([]carry.Card{}, excluded...)
	for i := range 4 {
		f.cards.cards = append(f.cards.cards, approved(f.owner.ID, tree, "card-"+string(rune('a'+i)), ""))
	}
	next := carry.Card{ID: "card-next", Member: f.owner.ID, Workspace: f.ws.ID, Tree: tree, Method: "run.message",
		Capability: store.CapActMessage}
	if p := f.approvals(t, next); p != nil {
		t.Fatalf("floor, bring or level cards counted: %+v", p.Row)
	}

	f.cards.cards = nil
	for i, c := range excluded {
		c.Approved = false
		f.cards.cards = append(f.cards.cards, c, approved(f.owner.ID, tree, "card-"+string(rune('a'+i)), ""))
	}
	f.cards.cards = append(f.cards.cards, approved(f.owner.ID, tree, "card-x", ""), approved(f.owner.ID, tree, "card-y", ""))
	for _, c := range excluded {
		c.ID, c.Approved, c.Workspace = "next-"+c.ID, false, f.ws.ID
		if p := f.approvals(t, c); p != nil {
			t.Fatalf("proposal beside %s: %+v", c.ID, p.Row)
		}
	}
	if p := f.approvals(t, next); p == nil || p.Row.Streak != 5 {
		t.Fatalf("declined floor, bring or level cards broke the streak: %+v", p)
	}
}

func TestOverruleOnceBringsExactlyTheNextSimilarItem(t *testing.T) {
	f := newInferFixture(t)
	tree := f.run(t, f.owner.ID).ID
	f.picks.bring = []fakeBring{{member: f.owner.ID, tree: tree, capability: store.CapAnswerQuestions,
		mark: carry.BringMark{PickID: "pick-1"}}}
	ctx := context.Background()
	bring := func(member domain.MemberID, tr domain.RunID, c store.GrantCapability, need string) bool {
		t.Helper()
		ok, err := f.in.BringNext(ctx, member, tr, c, need)
		if err != nil {
			t.Fatal(err)
		}
		return ok
	}
	if bring(f.owner.ID, tree, store.CapAnswerPermissions, "input:run-1:r1") {
		t.Fatal("brought an item of another capability")
	}
	if bring(f.other.ID, tree, store.CapAnswerQuestions, "question:q0") {
		t.Fatal("brought another member's item")
	}
	if !bring(f.owner.ID, tree, store.CapAnswerQuestions, "question:q1") {
		t.Fatal("next similar item not brought")
	}
	if bring(f.owner.ID, tree, store.CapAnswerQuestions, "question:q2") {
		t.Fatal("a second item brought")
	}
	if !bring(f.owner.ID, tree, store.CapAnswerQuestions, "question:q1") {
		t.Fatal("the brought item read again is not brought")
	}
}

func TestNothingInferredAboutOtherMembers(t *testing.T) {
	f := newInferFixture(t)
	tree := f.tree(t, f.owner.ID)
	var picks []carry.Pick
	for range 5 {
		byOther := counted(f.owner.ID, "same")
		byOther.AnsweredBy = f.other.ID
		picks = append(picks, byOther, counted(f.other.ID, "same"))
	}
	f.picks.picks[tree] = picks
	if p := f.agreement(t, f.need(f.owner.ID, tree, "question:q1")); p != nil {
		t.Fatalf("proposal from another member's answers: %+v", p.Row)
	}

	cards := f.run(t, f.owner.ID).ID
	for i := range 5 {
		f.cards.cards = append(f.cards.cards, approved(f.other.ID, cards, "card-"+string(rune('a'+i)), ""))
	}
	if p := f.approvals(t, carry.Card{ID: "card-next", Member: f.owner.ID, Workspace: f.ws.ID, Tree: cards,
		Method: "run.message", Capability: store.CapActMessage}); p != nil {
		t.Fatalf("proposal from another member's cards: %+v", p.Row)
	}
	for _, m := range []domain.MemberID{f.owner.ID, f.other.ID} {
		for _, key := range []string{"agreement:" + string(tree), "tree:" + string(cards)} {
			if open, err := f.db.OpenCarryProposal(context.Background(), m, key); !errors.Is(err, store.ErrNotFound) {
				t.Fatalf("proposal %s of %s: %+v err %v", key, m, open, err)
			}
		}
	}
}
