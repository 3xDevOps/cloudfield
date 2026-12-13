package protocol

// FeatureSandbox marks a server that reports each session's sandbox on
// run.get, run.list and the run.sleep event, reopens any ended session with
// run.resume, takes RunResumeParams there and on run.relaunch, keeps a
// message that waits for a sandbox or an agent with its cause, and serves
// run.room.take_back. An older server reopens only an ended session that
// kept its sandbox, through run.relaunch.
const FeatureSandbox = "sandbox"

// FeatureResumeBackground marks a server whose run.resume reopens an ended
// Background session as a Standard one. An older server refuses it.
const FeatureResumeBackground = "resume-background"

// FeatureDiscard marks a server that serves run.discard and sets kept on a
// publish refusal whose checkout it keeps. An older server refuses
// run.discard as an unknown method.
const FeatureDiscard = "discard"

// The states of a session's sandbox.
const (
	SandboxAwake  = "awake"
	SandboxAsleep = "asleep"
	// SandboxNone: nothing of the sandbox is left; a use of an open
	// session, or run.resume of an ended one, starts a new one.
	SandboxNone     = "none"
	SandboxStarting = "starting"
	// SandboxEnding: the session's end is saving its work, then deleting
	// the sandbox. It always leaves for none.
	SandboxEnding = "ending"
)

// The steps a sandbox start goes through, worded for a person.
// SandboxStepSaveEarlier is first when the sandbox an ended session kept
// from an older server has not been saved and deleted yet.
const (
	SandboxStepSaveEarlier  = "Saving earlier work"
	SandboxStepStart        = "Starting sandbox"
	SandboxStepCheckout     = "Checking out the branch"
	SandboxStepSetup        = "Running setup"
	SandboxStepConversation = "Reopening the conversation"
)

// The steps an end goes through, worded for a person. SandboxStepWaitToSave
// is a sandbox waiting its turn to be saved and deleted, such as one an
// older server kept for an ended session; SandboxStepWaitForMemory is an
// end whose boot to save the work waits for host memory.
const (
	SandboxStepSave          = "Saving work"
	SandboxStepRemove        = "Removing the sandbox"
	SandboxStepWaitToSave    = "Waiting to save earlier work"
	SandboxStepWaitForMemory = "Waiting for memory to save work"
)

// RunSandbox is a session's sandbox. Step is the step a start or an end is
// at, while State is starting or ending. Error is why the last start failed
// or was refused; no start begins without a person while it is set. While
// State is ending, Error is instead why the end's last boot or sandbox
// removal failed, set only while the end waits to try again from RetryAt
// (RFC 3339). ReleasedAt is when the sandbox went, while State is none.
// EndedBefore is the status the session had before run.resume reopened it,
// kept until a start succeeds: run.close then writes that status back
// instead of a new end.
type RunSandbox struct {
	State       string  `json:"state"`
	Step        string  `json:"step,omitempty"`
	Error       string  `json:"error,omitempty"`
	RetryAt     string  `json:"retry_at,omitempty"`
	ReleasedAt  *string `json:"released_at,omitempty"`
	EndedBefore string  `json:"ended_before,omitempty"`
}

// RunResumeParams are run.resume's and run.relaunch's. AccountMemberID and
// Login choose the login a session with no sandbox starts on, as on
// run.launch; empty keeps the one the session records. Detach resumes, on
// its own, a subsession whose parent has ended: it then reports to no
// parent. Without it such a subsession is refused.
type RunResumeParams struct {
	RunID           string `json:"run_id"`
	AccountMemberID string `json:"account_member_id,omitempty"`
	Login           string `json:"login,omitempty"`
	Detach          bool   `json:"detach,omitempty"`
}

// MethodRunRoomTakeBack withdraws the caller's own message while it waits
// for the agent (agent_delivery queued), so it can be changed and sent
// again.
const MethodRunRoomTakeBack = "run.room.take_back"

type RunRoomTakeBackParams struct {
	MessageID string `json:"message_id"`
}

type RunRoomTakeBackResult struct {
	Message RoomMessage `json:"message"`
}
