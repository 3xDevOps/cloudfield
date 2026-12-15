package carry

import (
	"slices"

	"github.com/3xDevOps/cloudfield/internal/carry/reason"
	"github.com/3xDevOps/cloudfield/internal/class"
	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/store"
)

// State is a session tree's carried state. Code is why it is not carried,
// from the carried sets (not_carried, ask_first, taken_over).
type State struct {
	Carried  bool
	Mode     Mode
	Code     reason.Reason
	Liftable bool
	Lifted   bool
}

// Pause names who paused the member's Assistant, "" for nobody.
const (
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
	State     State
	StepsOn   []int
	// Level is the member's level, "" with no level record; HasGrant is
	// whether that level's grant is written in Workspace.
	Level     string
	HasGrant  bool
	Withheld  []store.GrantCapability
	GrantCaps []store.GrantCapability
	Ceiling   []store.GrantCapability
	Pause     string
	Held      bool
	// LevelVerdict is the context level's verdict: "none" or "card".
	LevelVerdict string
	// ItemKind and Class are the item answered and its verdict now.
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

func (c Common) stepOn(step int) bool { return slices.Contains(c.StepsOn, step) }

func (c Common) carryFacts() class.CarryFacts {
	return class.CarryFacts{Carried: c.State.Carried && c.State.Mode != ModeOff, Confined: c.State.Mode == ModeConfined}
}
