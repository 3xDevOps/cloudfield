package carry

import (
	"context"
	"slices"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/carry/reason"
	"github.com/cloudfield-ai/cloudfield/internal/class"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/store"
)

// Widening is one of the member's active enforced widening rules: it lets
// the Assistant answer alone calls of Capability raised only to Classes.
// Workspace "" is every workspace the member reaches.
type Widening struct {
	ID         string
	Workspace  domain.WorkspaceID
	Capability store.GrantCapability
	Classes    class.Set
	Created    time.Time
}

// unread are the class reasons of a fact that was not read in full; a call
// raised by one is never widened.
var unread = map[reason.Reason]bool{
	reason.FactsUnreadable: true,
	reason.Backfill:        true,
	reason.NoRow:           true,
}

// Lift is the id of the rule that lifts bring_class from a call of
// capability in ws classed v, "" when none does. A rule lifts only when it
// names every class in v's set and every raise of v has a known reason read
// in full; the narrower scope wins, then the newer.
func Lift(rules []Widening, capability store.GrantCapability, ws domain.WorkspaceID, v class.Verdict) string {
	if v.Kind() != class.Bring {
		return ""
	}
	if len(v.Reasons) == 0 {
		return ""
	}
	for _, r := range v.Reasons {
		if _, known := reason.ClassWords(r.Code, r.Detail); unread[r.Code] || !known {
			return ""
		}
	}
	var best *Widening
	for i := range rules {
		r := &rules[i]
		if r.Capability != capability || (r.Workspace != "" && r.Workspace != ws) || !covers(r.Classes, v.Set) {
			continue
		}
		if best == nil || better(r, best) {
			best = r
		}
	}
	if best == nil {
		return ""
	}
	return best.ID
}

func covers(rule, set class.Set) bool {
	for _, c := range set.Classes() {
		if c != class.Plain && !rule.Has(c) {
			return false
		}
	}
	return true
}

func better(a, b *Widening) bool {
	if (a.Workspace != "") != (b.Workspace != "") {
		return a.Workspace != ""
	}
	return a.Created.After(b.Created)
}

// Decision is one stored decision of the member's Assistant: the call's
// facts as stored and the condition that decided it.
type Decision struct {
	Condition string
	Facts     CallFacts
}

// Decisions reads the member's newest stored decisions in ws, newest first,
// at most n.
type Decisions interface {
	Newest(ctx context.Context, member domain.MemberID, ws domain.WorkspaceID, n int) ([]Decision, error)
}

// wouldChangeOf is how many decisions WouldChange counts.
const wouldChangeOf = 20

// WouldChange counts, of the member's last 20 decisions in ws, those that
// adding rule to the member's rules would turn from bring_class into a
// pass: each is decided again by its condition over its stored facts, with
// and without rule. A decision whose facts are of another version than its
// condition's, or whose condition is gone, is not counted in of.
func WouldChange(ctx context.Context, st Decisions, member domain.MemberID, rule Widening, ws domain.WorkspaceID) (changed, of int, err error) {
	ds, err := st.Newest(ctx, member, ws, wouldChangeOf)
	if err != nil {
		return 0, 0, err
	}
	for _, d := range ds {
		cond, ok := ConditionOf(store.GrantCapability(d.Condition))
		if !ok || cond.Name() != d.Condition || d.Facts.Version != cond.Version() {
			continue
		}
		of++
		f := d.Facts
		if cond.Check(f.Call, f).Code != reason.BringClass {
			continue
		}
		f.Common.Widening = append(slices.Clone(f.Common.Widening), rule)
		if cond.Check(f.Call, f).Kind == VerdictPass {
			changed++
		}
	}
	return changed, of, nil
}
