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

// RunCarryState is Run.Carry: a session's carried state as its owner reads
// it. Mode is confined, fallback or off; Reason says why a carried
// session's mode is fallback; LiftedAt is when its tree was let merge, while
// that holds; Liftable says it may be. Mark and Version are as on RunCarry.
// PreSetup marks a live root session of the owner's that no mark carries
// and that started before they set up their Assistant, and Ordinary one
// that started after it where the launch rule carries their launches in
// its workspace now; either has Mark empty and Version 0. Subsessions counts the sessions of the
// session's tree below its root, which its mark covers too; Paused is set
// while the owner has paused their Assistant. Locked says why the caller
// cannot change the mark now, from this connection or while another member
// controls the session; it is empty when they can. NoDevice is set when
// the call came with no signed-in device, so carry.lift refuses it too.
// StillCarried marks, while the server carries no session, one whose
// newest sandbox started confined, so it still runs as a carried session;
// Mark is empty and Version 0.
type RunCarryState struct {
	Mode        string `json:"mode"`
	Reason      string `json:"reason,omitempty"`
	LiftedAt    string `json:"lifted_at,omitempty"`
	Liftable    bool   `json:"liftable,omitempty"`
	Mark        string `json:"mark,omitempty"`
	Version     int    `json:"version"`
	PreSetup    bool   `json:"pre_setup,omitempty"`
	Ordinary    bool   `json:"ordinary,omitempty"`
	Subsessions int    `json:"subsessions,omitempty"`
	Paused      bool   `json:"paused,omitempty"`
	// PausedBy names each Pause that holds, in this order: "own",
	// "workspace", "server". PausedWorkspace is the name of the workspace
	// whose Pause holds; PausedElsewhere, that it is not the session's own.
	PausedBy        []string `json:"paused_by,omitempty"`
	PausedWorkspace string   `json:"paused_workspace,omitempty"`
	PausedElsewhere bool     `json:"paused_elsewhere,omitempty"`
	// Unconfined is a tree whose session's newest sandbox started
	// unconfined: it runs with its owner's GitHub login.
	Unconfined   bool   `json:"unconfined,omitempty"`
	Locked       string `json:"locked,omitempty"`
	NoDevice     bool   `json:"no_device,omitempty"`
	StillCarried bool   `json:"still_carried,omitempty"`
}

// RunCarry is a session's tree mark: Mark is carried, ask_first,
// taken_over, or empty with Version 0 for a tree with no mark.
type RunCarry struct {
	RunID     string `json:"run_id"`
	RootRunID string `json:"root_run_id"`
	Mark      string `json:"mark,omitempty"`
	Version   int    `json:"version"`
}
