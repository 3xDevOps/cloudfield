package protocol

// MethodRunCloseCheck lists what closing each run would affect. Closing
// stays allowed; the caller shows the warnings before it closes.
const MethodRunCloseCheck = "run.close_check"

const MaxCloseCheckRuns = 50

const (
	CloseWarningProtected    = "protected"
	CloseWarningPullRequest  = "pull_request"
	CloseWarningUnmergedWork = "unmerged_work"
	CloseWarningMessages     = "messages"
	CloseWarningAwaited      = "awaited"
	CloseWarningSubsessions  = "subsessions"
	// CloseWarningKeptSubsessions names the subsessions that stay open after
	// the close.
	CloseWarningKeptSubsessions = "kept_subsessions"
	// CloseWarningBesideSubsessions names the finished subsessions that end
	// with the closed session because they run in its VM: their files are
	// committed, and the ones git ignores are deleted.
	CloseWarningBesideSubsessions = "beside_subsessions"
)

// RunCloseCheckParams.Outcome is the close the caller means: "merged",
// "abandoned", "completed", or empty when not yet chosen. A merged close
// asserts the work is merged, so it skips unmerged_work.
type RunCloseCheckParams struct {
	RunIDs  []string `json:"run_ids"`
	Outcome string   `json:"outcome,omitempty"`
}

// RunCloseCheck.MergedPullRequest reports that the run's work is merged, so
// a close can record it as merged: on the server its base branch, one a
// merged pull request of its merged into, or the base branch of a session
// above it holds its last commit's changes, or a merged pull request recorded
// for its own repository merged after that commit. IdleSince is when a
// person last used it, or, on a row from before that was recorded, when its
// status, reason or activity last changed.
type RunCloseCheck struct {
	RunID             string         `json:"run_id"`
	Warnings          []CloseWarning `json:"warnings"`
	MergedPullRequest bool           `json:"merged_pull_request"`
	IdleSince         string         `json:"idle_since,omitempty"`
	Error             *Error         `json:"error,omitempty"`
}

// CloseWarning.Subsession names the subsession a warning is about, when
// it is one that closes with the checked run; Detail does not repeat it.
// EndedRunIDs are those of a subsessions warning's RunIDs that have ended;
// its Count is the open ones.
// OtherSessions counts the sessions of the warning the caller does not reach,
// which RunIDs leaves out. Unconfirmed marks an unmerged_work warning whose
// check of the repository failed or did not end in time.
// A pull_request warning also carries the pull request's Number and when
// Aether last observed it.
type CloseWarning struct {
	Kind        string   `json:"kind"`
	Detail      string   `json:"detail"`
	URL         string   `json:"url,omitempty"`
	Count       int      `json:"count,omitempty"`
	RunIDs      []string `json:"run_ids,omitempty"`
	EndedRunIDs []string `json:"ended_run_ids,omitempty"`
	Subsession  string   `json:"subsession,omitempty"`
	Number      int      `json:"number,omitempty"`
	ObservedAt  string   `json:"observed_at,omitempty"`

	OtherSessions int  `json:"other_sessions,omitempty"`
	Unconfirmed   bool `json:"unconfirmed,omitempty"`
}

type RunCloseCheckResult struct {
	Runs []RunCloseCheck `json:"runs"`
}
