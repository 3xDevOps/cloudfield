package carry

import (
	"slices"

	"github.com/cloudfield-ai/cloudfield/internal/carry/reason"
	"github.com/cloudfield-ai/cloudfield/internal/class"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/store"
)

// State is a session tree's carried state. Code is why it is not carried,
// from the carried sets (not_carried, ask_first, taken_over). Sandbox is
// the mode the session's sandbox would have if it were carried: confined,
// fallback, or "" when that is not known.
type State struct {
	Carried  bool
	Mode     Mode
	Sandbox  Mode
	Code     reason.Reason
	Liftable bool
	Lifted   bool
}

// Pause names who paused the member's Assistant.
const (
	PauseNone      = "none"
	PauseMember    = "member"
	PauseWorkspace = "workspace"
	PauseServer    = "server"
)

// Common are the facts every condition decides on, read from the store and
// typed reads, never from text the model wrote. They are stored with each
// call so a dry run decides on the same facts.
type Common struct {
	Member    domain.MemberID
	Workspace domain.WorkspaceID
	Run, Tree domain.RunID
	// Need is the key of the need the call answers.
	Need    string
	State   State
	StepsOn []int
	// Level is the member's level, "" with no level record; HasGrant is
	// whether that level's grant is written in Workspace.
	Level        string
	HasGrant     bool
	GrantVersion int
	Withheld     []store.GrantCapability
	GrantCaps    []store.GrantCapability
	// Ceiling is what the workspace's ceiling lets the grant hold: what
	// the level that holds under it holds of the grant.
	Ceiling []store.GrantCapability
	Pause   string
	Held    bool
	// LevelVerdict is the context level's verdict, LevelNone or LevelCard.
	LevelVerdict string
	// ItemKind is the item answered; Class is its stored verdict raised by
	// the facts read now and the Assistant's reading. Check raises it again
	// by the condition's own typed facts for the option chosen.
	ItemKind string
	Class    class.Verdict
	// BringNext is the code that brings the next need to the person after
	// an overrule, "" for none.
	BringNext reason.Reason
	// Stuck is the stuck rule that holds for the need, "" for none.
	Stuck       reason.Reason
	BudgetUsed  int
	BudgetLimit int
	// Widening are the member's active enforced widening rules.
	Widening []Widening
}

// levels are the member's levels; "" is no level record.
var levels = []string{"", "ask_everything", "answer_routine", "keep_moving", "carry"}

// The context level's verdicts.
const (
	LevelNone = "none"
	LevelCard = "card"
)

func (c Common) stepOn(step int) bool { return slices.Contains(c.StepsOn, step) }

func (c Common) carryFacts() class.CarryFacts {
	return class.CarryFacts{Carried: c.State.Carried && c.State.Mode != ModeOff, Confined: c.State.Mode == ModeConfined}
}
