package carry

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/3xDevOps/cloudfield/internal/carry/reason"
	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/store"
)

// The sentences a member reads beside a proposal.
const (
	SentenceAgreement    = `You chose what your Assistant would have chosen on the last %d questions from this session tree. Answer the rest without asking, starting with "%s"?`
	SentenceApprovalRule = `You approved the last %d cards your rule "%s" raised, unchanged. Turn that rule off?`
	SentenceApprovalTree = `You approved the last %d cards in this session tree, unchanged. Let your Assistant carry it?`
)

const (
	streakLength     = 5
	proposalsPerDay  = 2
	proposalQuiet    = 30 * 24 * time.Hour
	inferPage        = 20
	methodPRMerge    = "run.pr.merge"
	agreementSame    = "same"
	agreementDiffers = "different"
)

// streakReasons are the reasons a pick came to the person that carrying
// the tree would change.
var streakReasons = map[reason.Reason]bool{reason.NotCarried: true, reason.AskFirst: true}

// InferNeed is the decision being decided for Member in session tree Tree.
type InferNeed struct {
	Key        string
	Member     domain.MemberID
	Workspace  domain.WorkspaceID
	Tree       domain.RunID
	Capability store.GrantCapability
	Title      string
}

// Pick is a revealed hidden pick on Member's need. Agreement is same or
// different only when it was answered at the version picked with no
// standing choice; ByPerson is false for a default at a deadline, silence
// and a bulk action.
type Pick struct {
	Member      domain.MemberID
	AnsweredBy  domain.MemberID
	ByPerson    bool
	Grouped     bool
	Agreement   string
	CarryReason reason.Reason
	Capability  store.GrantCapability
}

// BringMark is a pick row the person overruled: By is empty until a need
// takes it, then that need's key.
type BringMark struct {
	PickID string
	By     string
}

// PickReader reads a member's picks.
type PickReader interface {
	// RevealedPicks returns member's revealed hidden picks in tree, newest
	// first, from offset, at most limit.
	RevealedPicks(ctx context.Context, member domain.MemberID, tree domain.RunID, offset, limit int) ([]Pick, error)
	// Overrules counts member's overrules in tree at or after since.
	Overrules(ctx context.Context, member domain.MemberID, tree domain.RunID, since time.Time) (int, error)
	// PendingBringNext returns member's overruled pick rows in tree with
	// capability that bring the next item.
	PendingBringNext(ctx context.Context, member domain.MemberID, tree domain.RunID, capability store.GrantCapability) ([]BringMark, error)
	// TakeBringNext sets pick's By to needKey when it is empty and reports
	// whether it did.
	TakeBringNext(ctx context.Context, pick, needKey string) (bool, error)
}

// Card is a member's Assistant card. AskedBy is the id of the narrowing
// rule that raised it; FloorClass and BringClass report a floor or bring
// class in its class set; LevelRaised that the member's context level
// raised it.
type Card struct {
	ID          string
	Member      domain.MemberID
	Workspace   domain.WorkspaceID
	Tree        domain.RunID
	Method      string
	Capability  store.GrantCapability
	AskedBy     string
	RuleWords   string
	FloorClass  bool
	BringClass  bool
	LevelRaised bool
	Approved    bool
}

// CardReader reads a member's decided cards.
type CardReader interface {
	// DecidedCards returns member's decided cards with key, newest first,
	// from offset, at most limit.
	DecidedCards(ctx context.Context, member domain.MemberID, key string, offset, limit int) ([]Card, error)
}

// Settings reads a member's choices.
type Settings interface {
	ProposalsOn(ctx context.Context, member domain.MemberID, ws domain.WorkspaceID) (bool, error)
	AskEverything(ctx context.Context, member domain.MemberID, ws domain.WorkspaceID) (bool, error)
	// BeforeSetup reports whether tree has no mark because it was launched
	// before the member set up their Assistant.
	BeforeSetup(ctx context.Context, member domain.MemberID, tree domain.RunID) (bool, error)
}

// CarriedPasser reports whether need would pass alone were its tree carried.
type CarriedPasser interface {
	CouldPassCarried(ctx context.Context, need InferNeed) (bool, error)
}

// ProposalStore holds proposals and the trees members carry.
type ProposalStore interface {
	CarriedTreeOf(ctx context.Context, member domain.MemberID, run domain.RunID) (*store.CarriedTree, error)
	InsertCarryProposal(ctx context.Context, p *store.CarryProposal, b store.CarryProposalBounds) (bool, error)
}

// Inference raises proposals from a member's own typed records.
type Inference struct {
	st       ProposalStore
	picks    PickReader
	cards    CardReader
	settings Settings
	passer   CarriedPasser
	now      func() time.Time
}

// NewInference reads through picks, cards, settings and passer and writes
// to st.
func NewInference(st ProposalStore, picks PickReader, cards CardReader, settings Settings, passer CarriedPasser) *Inference {
	return &Inference{st: st, picks: picks, cards: cards, settings: settings, passer: passer, now: time.Now}
}

// Proposal is a written proposal and the sentence the member reads.
type Proposal struct {
	Row      *store.CarryProposal
	Sentence string
}

// Agreement writes a proposal to carry need's tree, beside need, when the
// member's last 5 counted picks there agreed with their Assistant and
// every condition holds; otherwise none. An error writes none.
func (in *Inference) Agreement(ctx context.Context, need InferNeed) (*Proposal, error) {
	if need.Capability == store.CapMergeWhen {
		return nil, nil
	}
	if ok, err := in.settings.ProposalsOn(ctx, need.Member, need.Workspace); err != nil || !ok {
		return nil, err
	}
	if ask, err := in.settings.AskEverything(ctx, need.Member, need.Workspace); err != nil || ask {
		return nil, err
	}
	if ok, err := in.askFirstOrBeforeSetup(ctx, need.Member, need.Tree); err != nil || !ok {
		return nil, err
	}
	n, err := streak(func(offset int) ([]Pick, error) {
		return in.picks.RevealedPicks(ctx, need.Member, need.Tree, offset, inferPage)
	}, func(p Pick) (bool, bool) {
		counts := p.Member == need.Member && p.AnsweredBy == need.Member && p.ByPerson && !p.Grouped &&
			(p.Agreement == agreementSame || p.Agreement == agreementDiffers) && streakReasons[p.CarryReason] &&
			p.Capability != store.CapMergeWhen
		return counts, p.Agreement == agreementSame
	})
	if err != nil || n < streakLength {
		return nil, err
	}
	now := in.now()
	overrules, err := in.picks.Overrules(ctx, need.Member, need.Tree, now.Add(-proposalQuiet))
	if err != nil || overrules > 0 {
		return nil, err
	}
	if pass, err := in.passer.CouldPassCarried(ctx, need); err != nil || !pass {
		return nil, err
	}
	row := &store.CarryProposal{MemberID: need.Member, Key: "agreement:" + string(need.Tree), Effect: store.CarryEffectCarryTree,
		EffectRef: string(need.Tree), BesideKey: need.Key, Streak: n, CreatedAt: now}
	return in.write(ctx, row, bounds(now, false), fmt.Sprintf(SentenceAgreement, n, need.Title))
}

// Approvals writes a proposal beside next, the member's new card, when
// their last 5 decided cards with its key were approved unchanged, at
// most once in 30 days a key, never at Ask me everything, and to carry a
// tree only when next would pass were it carried; otherwise none. An
// error writes none.
func (in *Inference) Approvals(ctx context.Context, next Card) (*Proposal, error) {
	if !approvalCounts(next) {
		return nil, nil
	}
	if ok, err := in.settings.ProposalsOn(ctx, next.Member, next.Workspace); err != nil || !ok {
		return nil, err
	}
	if ask, err := in.settings.AskEverything(ctx, next.Member, next.Workspace); err != nil || ask {
		return nil, err
	}
	key, effect, ref := "rule:"+next.AskedBy, store.CarryEffectRuleOff, next.AskedBy
	if next.AskedBy == "" {
		t, err := in.st.CarriedTreeOf(ctx, next.Member, next.Tree)
		switch {
		case errors.Is(err, store.ErrNotFound):
		case err != nil:
			return nil, err
		case t.State != store.CarriedAskFirst:
			return nil, nil
		}
		key, effect, ref = "tree:"+string(next.Tree), store.CarryEffectCarryTree, string(next.Tree)
	}
	n, err := streak(func(offset int) ([]Card, error) {
		return in.cards.DecidedCards(ctx, next.Member, key, offset, inferPage)
	}, func(c Card) (bool, bool) {
		return c.Member == next.Member && approvalCounts(c) && cardKey(c) == key, c.Approved
	})
	if err != nil || n < streakLength {
		return nil, err
	}
	if effect == store.CarryEffectCarryTree {
		need := InferNeed{Key: next.ID, Member: next.Member, Workspace: next.Workspace, Tree: next.Tree, Capability: next.Capability}
		if pass, err := in.passer.CouldPassCarried(ctx, need); err != nil || !pass {
			return nil, err
		}
	}
	sentence := fmt.Sprintf(SentenceApprovalTree, n)
	if effect == store.CarryEffectRuleOff {
		sentence = fmt.Sprintf(SentenceApprovalRule, n, next.RuleWords)
	}
	now := in.now()
	row := &store.CarryProposal{MemberID: next.Member, Key: key, Effect: effect, EffectRef: ref, BesideKey: next.ID,
		Streak: n, CreatedAt: now}
	return in.write(ctx, row, bounds(now, true), sentence)
}

// BringNext reports whether the need needKey is the one item an overrule
// in member's tree with capability brings to the person: the first need
// read takes the overruled pick row, and only that need is brought.
func (in *Inference) BringNext(ctx context.Context, member domain.MemberID, tree domain.RunID, capability store.GrantCapability, needKey string) (bool, error) {
	marks, err := in.picks.PendingBringNext(ctx, member, tree, capability)
	if err != nil {
		return false, err
	}
	for _, m := range marks {
		if m.By == needKey {
			return true, nil
		}
	}
	for _, m := range marks {
		if m.By != "" {
			continue
		}
		took, err := in.picks.TakeBringNext(ctx, m.PickID, needKey)
		if err != nil || took {
			return took, err
		}
	}
	return false, nil
}

func approvalCounts(c Card) bool {
	return c.Method != methodPRMerge && c.Capability != store.CapMergeWhen && !c.FloorClass && !c.BringClass && !c.LevelRaised
}

func cardKey(c Card) string {
	if c.AskedBy != "" {
		return "rule:" + c.AskedBy
	}
	return "tree:" + string(c.Tree)
}

// streak counts the items read through page, newest first, that count and
// agree, up to the first counted item that does not agree.
func streak[T any](page func(offset int) ([]T, error), judge func(T) (counts, agrees bool)) (int, error) {
	n := 0
	for offset := 0; ; offset += inferPage {
		items, err := page(offset)
		if err != nil {
			return 0, err
		}
		for _, it := range items {
			counts, agrees := judge(it)
			if !counts {
				continue
			}
			if !agrees {
				return n, nil
			}
			n++
		}
		if len(items) < inferPage {
			return n, nil
		}
	}
}

// askFirstOrBeforeSetup reports whether member's tree asks first, or has
// no mark because it was launched before setup.
func (in *Inference) askFirstOrBeforeSetup(ctx context.Context, member domain.MemberID, tree domain.RunID) (bool, error) {
	t, err := in.st.CarriedTreeOf(ctx, member, tree)
	if errors.Is(err, store.ErrNotFound) {
		return in.settings.BeforeSetup(ctx, member, tree)
	}
	if err != nil {
		return false, err
	}
	return t.State == store.CarriedAskFirst, nil
}

// bounds are the limits a proposal raised at now is written within: the
// day's proposals, Keep asking on its key and, with oncePerQuiet, any
// proposal on its key within proposalQuiet.
func bounds(now time.Time, oncePerQuiet bool) store.CarryProposalBounds {
	return store.CarryProposalBounds{DaySince: now.Add(-24 * time.Hour), PerDay: proposalsPerDay,
		QuietSince: now.Add(-proposalQuiet), OncePerQuiet: oncePerQuiet}
}

// write inserts row within b; a shown proposal for its key already open
// writes none.
func (in *Inference) write(ctx context.Context, row *store.CarryProposal, b store.CarryProposalBounds, sentence string) (*Proposal, error) {
	wrote, err := in.st.InsertCarryProposal(ctx, row, b)
	if errors.Is(err, store.ErrConflict) || err == nil && !wrote {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &Proposal{Row: row, Sentence: sentence}, nil
}
