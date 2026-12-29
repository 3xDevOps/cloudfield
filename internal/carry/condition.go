package carry

import (
	"context"
	"encoding/json"
	"fmt"
	"sync"

	"github.com/cloudfield-ai/cloudfield/internal/carry/reason"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/store"
)

// Call is one call of a member's Assistant that would answer for them.
type Call struct {
	Member domain.MemberID
	Run    domain.RunID
	Method string
	// Item is the question id or permission request id answered.
	Item string
	// Option is the option id chosen; Text and Values are an answer in
	// words or with form values, which never pass alone.
	Option string
	Text   string
	Values bool
	// Seen is the versions the decision that asked for the facts read,
	// nil when no decision did: facts are then read only at them.
	Seen *Seen
}

// Seen is the versions of the question, the grant and the ceiling a
// decision read.
type Seen struct{ Question, Grant, Ceiling int }

// CallFacts are what a condition decides on for Call: the facts every condition
// shares, and its own, typed by the condition and versioned with it.
type CallFacts struct {
	Call    Call
	Common  Common
	Own     json.RawMessage
	Version int
}

// VerdictKind is how a decision ends.
type VerdictKind string

const (
	VerdictPass    VerdictKind = "pass"
	VerdictCard    VerdictKind = "card"
	VerdictPark    VerdictKind = "park"
	VerdictBrought VerdictKind = "brought"
	VerdictRefuse  VerdictKind = "refuse"
	VerdictUnknown VerdictKind = "unknown"
)

// Verdict is one decision. Code is "" on a pass; Reason is its detail as
// read; Next is the model's next step; RuleID names the widening rule that
// lifted a code.
type Verdict struct {
	Kind   VerdictKind
	Code   reason.Reason
	Reason string
	Next   string
	RuleID string
}

// Condition decides one capability alone. Check is pure: the live path and
// the dry run over stored facts both call it.
type Condition interface {
	Capability() store.GrantCapability
	Name() string
	Version() int
	// Levels are the level ranks the dry run writes a verdict for.
	Levels() []int
	Methods() []string
	// Step is the step option that releases the capability.
	Step() int
	Facts(ctx context.Context, c Call) (CallFacts, error)
	Check(c Call, f CallFacts) Verdict
	// Recheck gets the facts read again when a parked card is approved and
	// returns the keys that changed against the facts the card showed.
	Recheck(ctx context.Context, facts, shown CallFacts) ([]string, error)
}

var conditions = struct {
	sync.RWMutex
	by map[store.GrantCapability]Condition
}{by: map[store.GrantCapability]Condition{}}

// Register adds c, keyed by its capability; a second condition of one
// capability panics.
func Register(c Condition) {
	conditions.Lock()
	defer conditions.Unlock()
	if _, dup := conditions.by[c.Capability()]; dup {
		panic(fmt.Sprintf("carry: a second condition for %s", c.Capability()))
	}
	conditions.by[c.Capability()] = c
}

// ConditionOf is the condition registered for capability.
func ConditionOf(capability store.GrantCapability) (Condition, bool) {
	conditions.RLock()
	defer conditions.RUnlock()
	c, ok := conditions.by[capability]
	return c, ok
}
