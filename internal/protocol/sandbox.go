package protocol

import "fmt"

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

// FeatureRelease marks a server whose run.release frees an open session's
// sandbox and keeps the session open. An older server refuses an open
// session as not finished.
const FeatureRelease = "release"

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
	// SandboxReleasing: the same steps as ending, for an open session that
	// stays open, after it went unused or a person freed its sandbox. It
	// always leaves for none.
	SandboxReleasing = "releasing"
)

// The steps a sandbox start goes through, worded for a person. A launch
// goes through SandboxStepCheckout, SandboxStepStart, SandboxStepSetup and
// SandboxStepAgent, and a new sandbox for a session made before through
// SandboxStepStart, SandboxStepCheckout, SandboxStepSetup and
// SandboxStepConversation; a step the start does not have, or its runtime
// cannot tell apart, is passed over. SandboxStepSaveEarlier is first when
// the sandbox an ended session kept from an older server has not been saved
// and deleted yet.
const (
	SandboxStepSaveEarlier  = "Saving earlier work"
	SandboxStepStart        = "Starting sandbox"
	SandboxStepCheckout     = "Checking out the branch"
	SandboxStepSetup        = "Running setup"
	SandboxStepConversation = "Reopening the conversation"
	SandboxStepAgent        = "Starting the agent"
)

// The steps an end or a release goes through, worded for a person.
// SandboxStepWaitToSave is a sandbox waiting its turn to be saved and
// deleted, such as one an older server kept for an ended session;
// SandboxStepWaitForMemory is one whose boot to save the work waits for
// host memory.
const (
	SandboxStepSave          = "Saving work"
	SandboxStepRemove        = "Removing the sandbox"
	SandboxStepWaitToSave    = "Waiting to save earlier work"
	SandboxStepWaitForMemory = "Waiting for memory to save work"
)

// RunSandbox is a session's sandbox. Step is the step a start, an end or a
// release is at, while State is starting, ending or releasing; State is
// starting while a launch provisions too. Error is why the last start failed
// or was refused; no start begins without a person while it is set. While
// State is ending or releasing, Error is instead why the last boot or
// sandbox removal failed, set only while it waits to try again from RetryAt
// (RFC 3339). ReleasedAt is when the sandbox went, while State is none.
// EndedBefore is the status the session had before run.resume reopened it,
// kept until a start succeeds: run.close then writes that status back
// instead of a new end. Disk is the sandbox's size at the server's last
// measure, absent while it has none.
type RunSandbox struct {
	State       string   `json:"state"`
	Step        string   `json:"step,omitempty"`
	Error       string   `json:"error,omitempty"`
	RetryAt     string   `json:"retry_at,omitempty"`
	ReleasedAt  *string  `json:"released_at,omitempty"`
	EndedBefore string   `json:"ended_before,omitempty"`
	Disk        *RunDisk `json:"disk,omitempty"`
	// Instance names this one sandbox, in 32 hex digits: any sandbox that
	// replaces it has another. Empty while none is created.
	Instance string `json:"instance,omitempty"`
}

// DiskSize is n bytes as Cloudfield words a sandbox's size, its disk limit
// and their parts: in units of 2^30 bytes, as the dashboard counts them,
// with one decimal.
func DiskSize(n int64) string { return fmt.Sprintf("%.1f GB", float64(n)/(1<<30)) }

// ByteSize is n bytes in KiB, MiB or GiB, to one decimal, as the dashboard
// words the size of a kept checkout.
func ByteSize(n int64) string {
	switch {
	case n >= 1<<30:
		return fmt.Sprintf("%.1f GiB", float64(n)/(1<<30))
	case n >= 1<<20:
		return fmt.Sprintf("%.1f MiB", float64(n)/(1<<20))
	}
	return fmt.Sprintf("%.1f KiB", float64(n)/(1<<10))
}

// RunDisk is what a sandbox takes of the server's disk, in bytes, as of
// MeasuredAt (RFC 3339). LimitBytes is the server's disk limit per
// sandbox, absent on a server with no limit. The other two are set only
// while the sandbox's guest holds a budget, which fails its writes:
// AllowanceBytes for a sandbox that was over the limit when it started,
// such as one that reattached a large kept checkout, which may keep that
// size, and BoundBytes, the size at which its writes fail, the limit or a
// little past the allowance.
type RunDisk struct {
	Bytes          int64        `json:"bytes"`
	LimitBytes     int64        `json:"limit_bytes,omitempty"`
	AllowanceBytes int64        `json:"allowance_bytes,omitempty"`
	BoundBytes     int64        `json:"bound_bytes,omitempty"`
	Parts          RunDiskParts `json:"parts"`
	MeasuredAt     string       `json:"measured_at"`
}

// RunDiskParts splits Bytes. Root, Data, Cache, State and Checkouts are a
// VM's disks of those names; in a container Root is its writable layer,
// Data its /tmp and Checkouts its checkout directories. Memory is a sleeping
// VM's saved memory and Base the checkout base no other sandbox uses;
// neither is in Bytes, as neither is the session's own writes.
type RunDiskParts struct {
	Root      int64 `json:"root,omitempty"`
	Data      int64 `json:"data,omitempty"`
	Cache     int64 `json:"cache,omitempty"`
	State     int64 `json:"state,omitempty"`
	Checkouts int64 `json:"checkouts,omitempty"`
	Memory    int64 `json:"memory,omitempty"`
	Base      int64 `json:"base,omitempty"`
}

// LiveSessionLimit is the Data of a refusal at the live session limit: the
// member's sessions that hold a sandbox, least recently used first. Freeing
// the sandbox of one with run.release makes room.
type LiveSessionLimit struct {
	Holding []LiveSession `json:"holding"`
}

// LiveSession is a session that counts toward the live session limit. Title
// is its title, or its task while it has none.
type LiveSession struct {
	RunID string `json:"run_id"`
	Title string `json:"title"`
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

// RunPauseParams are run.pause's. StopWaiting only ends the wait of a Resume
// of the session that waits for an awake session: it pauses nothing, and
// answers {} when none waits.
type RunPauseParams struct {
	RunID       string `json:"run_id"`
	StopWaiting bool   `json:"stop_waiting,omitempty"`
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
