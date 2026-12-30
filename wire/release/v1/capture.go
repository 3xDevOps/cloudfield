// Package releasev1 describes the recovery material a controller needs
// confirmed before asking a worker to remove a stopped session.
package releasev1

import "context"

// Capture identifies one attempted delivery. OperationDigest covers the
// original admission, inventory and state and park receipts. The manifests
// of the committed tree and carry and the last completed pause are required
// for a timed release and zero for an ordinary end.
type Capture struct {
	Operator, Cell, Team, Controller   string
	Run, Worker, CreateID, OperationID string
	Epoch, Generation                  int64
	Wake                               uint64
	PauseID                            string
	PauseSeq                           int64
	OperationDigest                    [32]byte
	State, Park, Tree, Carry           [32]byte
	// Native pins the stopped profile and its sealed history when selected.
	Native    [32]byte `json:",omitzero"`
	Challenge [32]byte
}

// Confirm returns the exact capture only after independently verifying
// that every required copy holds the operation and its complete recovery
// state under current authority. Challenge is fresh on every attempt, even
// after a lost reply. A matching value alone does not authenticate its source.
type Confirm func(context.Context, Capture) (Capture, error)
