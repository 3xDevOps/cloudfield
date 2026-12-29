package store

import (
	"encoding/json"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
)

// The stages of a transfer, in order. Every step of one can be made again.
const (
	// TransferLeaving is a session that is this server's by its rows, while
	// what this server kept for it on the machine is taken down.
	TransferLeaving = "leaving"
	// TransferPublishing is one that has left, whose saved files are to be put
	// on its branch.
	TransferPublishing = "publishing"
	// TransferRestoring is one whose state disk is to be put in place before
	// its next sandbox is built.
	TransferRestoring = "restoring"
	TransferDone      = "done"
)

// RunTransfer is the move of a session to this server from a joined machine
// that was removed: the generation of the sandbox it had there, and Work,
// the scheduler's record of the saved work the move is of.
type RunTransfer struct {
	Run        domain.RunID
	Machine    domain.HostID
	Generation int64
	Work       json.RawMessage
	Actor      domain.MemberID
	Stage      string
}
