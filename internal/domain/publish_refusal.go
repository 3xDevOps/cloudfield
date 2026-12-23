package domain

import "time"

// PublishOutcome is what the last try to commit or publish a session's
// branch found.
type PublishOutcome string

const (
	// PublishRefused: the workspace's bound refused the commits.
	PublishRefused PublishOutcome = "refused"
	// PublishBranchMoved: a member moved the branch to a commit that does
	// not hold the session's HEAD.
	PublishBranchMoved PublishOutcome = "branch-moved"
	// PublishBranchDeleted: a member deleted the branch, and no ref of the
	// workspace holds the session's HEAD.
	PublishBranchDeleted PublishOutcome = "branch-deleted"
	// PublishCommitFailed: the session's final commit failed with Error.
	PublishCommitFailed PublishOutcome = "commit-failed"
	// PublishFailed: the publish of Head, the commit the session's final
	// commit made, failed with Error.
	PublishFailed PublishOutcome = "publish-failed"
	// PublishCheckoutKept: the server keeps the session's checkout, as it
	// holds work its branch lacks, for the reason in Error.
	PublishCheckoutKept PublishOutcome = "checkout-kept"
)

// PublishErrorLimit is the most bytes of git's error a row keeps.
const PublishErrorLimit = 2048

// Failed reports an outcome the server recorded for a final commit or
// publish that failed, rather than one a bound or a member decided.
func (o PublishOutcome) Failed() bool {
	return o == PublishCommitFailed || o == PublishFailed
}

// PublishRefusal is a branch of an ended session that Cloudfield has not
// published. Key is the repository's checkout key: Run, or RepoKey for an
// extra repository. Tip is where the refused publish was to move Branch
// from, "" when the branch did not exist, and Head the commit it was to move
// it to. Size, Whole and Bound are the refused pack's size, whether that
// size is whole rather than a lower bound, and the bound it was over; a
// failed commit or publish has no bound. Failure is git's error for a
// failed one, at most PublishErrorLimit bytes. Told is whether a push told
// the session's owner of a kept checkout, which only the store sets.
type PublishRefusal struct {
	Run       RunID
	Key       RunID
	Workspace WorkspaceID
	Branch    string
	Tip       string
	Head      string
	Size      int64
	Whole     bool
	Bound     int64
	Outcome   PublishOutcome
	Failure   string
	UpdatedAt time.Time
	Told      bool
}

// CheckoutBytes is what r's kept checkout takes of the server's disk, nil
// when it was not measured or r keeps none.
func (r PublishRefusal) CheckoutBytes() *int64 {
	if r.Outcome != PublishCheckoutKept || !r.Whole {
		return nil
	}
	return &r.Size
}
