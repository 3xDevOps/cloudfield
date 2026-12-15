package protocol

import "encoding/json"

const (
	// MethodDailyCheckoutChange edits, renames or removes files in a
	// session's checkout, commits chosen files or pushes its branch, as the
	// card of the same params showed it.
	MethodDailyCheckoutChange = "daily.checkout.change"
	// MethodDailyCheckoutCard reads the card of a daily.checkout.change and
	// the params pinned to what it shows. It changes nothing.
	MethodDailyCheckoutCard = "daily.checkout.card"
)

// Actions of DailyCheckoutParams.
const (
	DailyCheckoutWrite  = "write"
	DailyCheckoutRename = "rename"
	DailyCheckoutRemove = "remove"
	DailyCheckoutCommit = "commit"
	DailyCheckoutPush   = "push"
)

// Limits of a daily.checkout.change: what its card shows whole.
const (
	DailyEditMaxDiffBytes       = 32 << 10
	DailyEditMaxDiffLines       = 600
	DailyEditMaxFileBytes       = 1 << 20
	DailyRemoveMaxFiles         = 200
	DailyCommitMaxPaths         = 50
	DailyCommitMaxMessageBytes  = 4 << 10
	DailyPushMaxCommits         = 50
	DailyCheckoutMaxParamsBytes = 64 << 10
)

// DailyCheckoutParams is one change to a session's checkout. Write takes
// Edits for an existing file, each Old found exactly once, or Content for
// a new one; rename takes Path and To; remove and commit take Paths;
// commit takes Message; push takes Target. Pin is the server's, written
// on the card; a call runs only while it still holds.
type DailyCheckoutParams struct {
	Action  string            `json:"action"`
	RunID   string            `json:"run_id"`
	Repo    string            `json:"repo,omitempty"`
	Path    string            `json:"path,omitempty"`
	To      string            `json:"to,omitempty"`
	Content *string           `json:"content,omitempty"`
	Edits   []DailyEdit       `json:"edits,omitempty"`
	Paths   []string          `json:"paths,omitempty"`
	Message string            `json:"message,omitempty"`
	Target  *RunGitPushTarget `json:"target,omitempty"`
	Pin     *DailyCheckoutPin `json:"pin,omitempty"`
}

type DailyEdit struct {
	Old string `json:"old"`
	New string `json:"new"`
}

// DailyCheckoutPin is what a checkout card was made on: the SHA-256 of
// every file it lists (empty for a file that must not exist), the SHA-256
// of a written file after the edit, the branch and head of a commit or
// push, and the commits a push adds.
type DailyCheckoutPin struct {
	Files    []DailyPinnedFile `json:"files,omitempty"`
	After    string            `json:"after_sha256,omitempty"`
	Expected *RunGitExpected   `json:"expected,omitempty"`
	Commits  []string          `json:"commits,omitempty"`
}

type DailyPinnedFile struct {
	Path   string `json:"path"`
	SHA256 string `json:"sha256"`
}

// DailyCheckoutResult is what a daily.checkout.change did: a written
// file's new SHA-256, or the commit or push result.
type DailyCheckoutResult struct {
	Revision string              `json:"revision,omitempty"`
	Commit   *RunGitCommitResult `json:"commit,omitempty"`
	Push     *RunGitPushResult   `json:"push,omitempty"`
}

// DailyCheckoutCardResult is the card of a daily.checkout.change and its
// params with the pin the card shows.
type DailyCheckoutCardResult struct {
	Params json.RawMessage `json:"params"`
	Card   DailyCard       `json:"card"`
}
