package protocol

const (
	// MethodCarryLift lets a confined carried session's tree merge its own
	// pull requests with its owner's GitHub login; the tree stays carried.
	// Params RunIDParams; only the tree's owner may call it, from a device.
	MethodCarryLift = "carry.lift"
	// MethodCarryLiftUndo takes that back: merges are requests again.
	MethodCarryLiftUndo = "carry.lift.undo"
)
