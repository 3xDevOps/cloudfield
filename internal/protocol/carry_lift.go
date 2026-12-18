package protocol

const (
	// MethodCarryLift lets a confined carried session's tree merge its own
	// pull requests with its owner's GitHub login; the tree stays carried.
	// Params CarryLiftParams; only the tree's owner may call it, from a
	// device.
	MethodCarryLift = "carry.lift"
	// MethodCarryLiftUndo takes that back: merges are requests again.
	// Params CarryLiftParams.
	MethodCarryLiftUndo = "carry.lift.undo"
)

// CarryLiftParams names any session of the tree. ExpectedVersion, when
// set, is the version of the tree's mark the caller saw (RunCarryState),
// 0 for none; another version refuses the call as a conflict carrying the
// mark as it is, as assistant.carry.set does. The dashboard always sends
// it; the CLI, which names the session itself, sends none.
type CarryLiftParams struct {
	RunID           string `json:"run_id"`
	ExpectedVersion *int   `json:"expected_version,omitempty"`
}
