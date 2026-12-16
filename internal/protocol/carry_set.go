package protocol

const (
	// MethodAssistantCarrySet changes whether the caller's Assistant
	// carries a session tree. Params CarrySetParams; result RunCarry. Only
	// the tree's owner may call it, from a signed-in device.
	MethodAssistantCarrySet = "assistant.carry.set"
	// MethodAssistantCarryAdopt carries the caller's live session trees
	// that nothing carries. Params CarryAdoptParams; result []RunCarry.
	MethodAssistantCarryAdopt = "assistant.carry.adopt"
)

// CarryAdoptMax is how many sessions one assistant.carry.adopt carries.
const CarryAdoptMax = 50

// CarrySetParams.State is carried, ask_first or taken_over;
// ExpectedVersion is the version the caller saw, 0 for a tree with no
// mark. RunID is any session of the tree.
type CarrySetParams struct {
	RunID           string `json:"run_id"`
	State           string `json:"state"`
	ExpectedVersion int    `json:"expected_version"`
}

// CarryAdoptParams.RunIDs are root sessions, at most CarryAdoptMax.
type CarryAdoptParams struct {
	RunIDs []string `json:"run_ids"`
}

// RunCarry is a session's tree mark: Mark is carried, ask_first,
// taken_over, or empty with Version 0 for a tree with no mark.
type RunCarry struct {
	RunID     string `json:"run_id"`
	RootRunID string `json:"root_run_id"`
	Mark      string `json:"mark,omitempty"`
	Version   int    `json:"version"`
}
