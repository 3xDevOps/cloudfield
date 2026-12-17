package domain

import (
	"encoding/json"
	"time"
)

// LaunchIntentState is where a launch that waits for room stands. Waiting
// and starting are open; the rest are final.
type LaunchIntentState string

const (
	// IntentWaiting waits for its next attempt.
	IntentWaiting LaunchIntentState = "waiting"
	// IntentStarting is claimed by one attempt. It is not an outcome: a
	// server restart returns it to waiting unless its session exists.
	IntentStarting LaunchIntentState = "starting"
	// IntentStarted has its session, under the intent's ID.
	IntentStarted   LaunchIntentState = "started"
	IntentCancelled LaunchIntentState = "cancelled"
	// IntentExpired waited LaunchIntentLifetime without room.
	IntentExpired LaunchIntentState = "expired"
	// IntentRefused failed a check a fresh launch makes, at an attempt.
	IntentRefused LaunchIntentState = "refused"
)

// Open reports whether the intent may still become a session.
func (s LaunchIntentState) Open() bool { return s == IntentWaiting || s == IntentStarting }

// LaunchIntent is a launch the server had no room for, kept until there is.
// It is not a session: its ID becomes its session's only once it is started.
type LaunchIntent struct {
	// ID is the session ID reserved for it.
	ID          RunID
	MemberID    MemberID
	WorkspaceID WorkspaceID
	// IdempotencyKey is the request's, empty when it had none.
	IdempotencyKey string
	// Method and Params are the launch request as its member sent it,
	// without its key, replayed as that member at every attempt. Params is
	// dropped once the intent is final; Harness and Task, the task's first
	// 200 bytes, stay to say what it was.
	Method  string
	Params  json.RawMessage
	Harness string
	Task    string
	// Base is the workspace base captured when the launch began to wait;
	// the session starts from it.
	Base LaunchBase
	// Limits is what the launch's own limits were held to when it began
	// to wait; the session starts with them. Nil on an intent stored
	// before they were recorded.
	Limits *RunLimits
	// Via is the client the request came through, and Connector the
	// connector it came through, if one: a try runs as that connector, and
	// one removed since ends the launch refused.
	Via       string
	Connector string
	// Device is the edge device the request's connection signed in with,
	// if one: a launch whose device no longer admits it ends refused.
	Device DeviceID
	// InPerson is whether the member asked for the launch in person
	// (WithInPerson); its try starts as such a launch would.
	InPerson bool
	State    LaunchIntentState
	// Refusal is the last refusal, as the caller got it; for a final state
	// that is not started, why it ended.
	Refusal string
	// Attempts counts the tries after the first refusal, Failures those
	// in a row that failed on something other than room or a refusal, and
	// Passed the launches admitted while it waited.
	Attempts    int
	Failures    int
	Passed      int
	CreatedAt   time.Time
	AttemptedAt time.Time
	EndedAt     *time.Time
}

// LaunchBase pins the starting commit, including while waiting for room.
// On a continued branch, Branch is the review target, not the checkout.
type LaunchBase struct {
	Commit        string
	Branch        string
	Source        string
	CheckedAt     time.Time
	WorkingBranch string
	StartPR       *BranchPR
}

type BranchPR struct {
	Number         int    `json:"number"`
	Title          string `json:"title"`
	Repository     string `json:"repository"`
	HeadRepository string `json:"head_repository"`
	BaseBranch     string `json:"base_branch"`
	HeadBranch     string `json:"head_branch"`
}
