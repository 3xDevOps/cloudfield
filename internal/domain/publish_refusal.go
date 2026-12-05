package domain

import "time"

// PublishOutcome is what the last try to publish a session's refused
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
)

// PublishRefusal is a branch of an ended session that Cloudfield has not
// published. Key is the repository's checkout key: Run, or RepoKey for an
// extra repository. Tip is where the refused publish was to move Branch
// from, "" when the branch did not exist, and Head the commit it was to move
// it to. Size, Whole and Bound are the refused pack's size, whether that
// size is whole rather than a lower bound, and the bound it was over.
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
	UpdatedAt time.Time
}
