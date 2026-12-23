package domain

import (
	"errors"
	"time"
)

// ErrReturnLater answers a return of a subsession that cannot be judged
// yet: its turn still runs, a member controls it, a request waits, or
// another operation holds its sandbox. It also answers a resume while the end
// that returned it still runs. Nothing of it changed.
var ErrReturnLater = errors.New("the subsession is busy; try again")

// KeptUnchecked starts the reason of one whose check failed.
const KeptUnchecked = "its work could not be checked: "

// KeptIgnored starts the reason of a checkout the server keeps, after its
// session ended, only for files git ignores; their quoted names follow.
const KeptIgnored = "it holds files git ignores, which are on no branch: "

// KeptOpenError is why a subsession that reported success stays open. Check
// is set when its work is the reason, found or not, so another check can
// answer otherwise.
type KeptOpenError struct {
	Reason string
	Check  bool
}

func (k *KeptOpenError) Error() string { return k.Reason }

// ChildReturnState is where an attached subsession that reported success
// stands on its way back to its parent.
type ChildReturnState string

const (
	// ChildReturnPending is one whose work is yet to be checked.
	ChildReturnPending ChildReturnState = "pending"
	// ChildReturnKept is one that stays open, with the reason.
	ChildReturnKept ChildReturnState = "kept"
	// ChildReturnReturned is one that ended with its work on a branch.
	ChildReturnReturned ChildReturnState = "returned"
	// ChildReturnResuming is one its parent's message is bringing back.
	ChildReturnResuming ChildReturnState = "resuming"
	// ChildReturnOpening is one opened again whose sandbox is yet to start.
	ChildReturnOpening ChildReturnState = "opening"
	// ChildReturnUnopened is one opened again whose sandbox did not start,
	// with the reason. It keeps its messages, and starts again only for its
	// parent's next one or a person's Resume.
	ChildReturnUnopened ChildReturnState = "unopened"
)

// SavedCheckout is a checkout of a session whose work a branch of its
// workspace's repository held when it was proven: Commit is its HEAD, and
// Ignored the paths in it that git ignores, which no branch holds.
type SavedCheckout struct {
	Key       RunID       `json:"key"`
	Workspace WorkspaceID `json:"workspace"`
	Commit    string      `json:"commit"`
	Ignored   []string    `json:"ignored,omitempty"`
}

// ChildReturn is the return of subsession Run for its success Report. Saved
// is set once it returned, and Message names the parent's message that
// resumes it.
type ChildReturn struct {
	Run       RunID
	Report    string
	State     ChildReturnState
	Reason    string
	Saved     []SavedCheckout
	Message   string
	UpdatedAt time.Time
}
