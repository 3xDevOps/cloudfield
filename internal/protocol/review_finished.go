package protocol

// MethodRunReviewFinished marks the caller's own sessions in Finished:
// review complete, each as run.review complete does. Without Close it only
// checks: every session in the group, the caller's with the warnings that
// leave it out. With Close it closes those sessions, each checked again
// first.
const MethodRunReviewFinished = "run.review_finished"

// MaxReviewFinishedRuns bounds the sessions one call closes.
const MaxReviewFinishedRuns = 200

// CloseWarningUnpublished is a branch Cloudfield has not published, or a
// checkout it kept for one; only run.review_finished warns of it.
const CloseWarningUnpublished = "unpublished"

// RunReviewFinishedParams.WorkspaceID narrows the check to one workspace;
// empty checks every workspace the caller reaches. Close names the
// sessions to close; Acknowledge those among them closed despite their
// warnings.
type RunReviewFinishedParams struct {
	WorkspaceID string   `json:"workspace_id,omitempty"`
	Close       []string `json:"close,omitempty"`
	Acknowledge []string `json:"acknowledge,omitempty"`
}

// RunReviewFinished is one of the caller's sessions. A session with
// warnings or an error is left out unless acknowledged; Closed reports a
// close that took effect, Error one that did not.
type RunReviewFinished struct {
	RunID       string         `json:"run_id"`
	WorkspaceID string         `json:"workspace_id,omitempty"`
	Title       string         `json:"title,omitempty"`
	Warnings    []CloseWarning `json:"warnings"`
	Error       *Error         `json:"error,omitempty"`
	Closed      bool           `json:"closed,omitempty"`
}

// RunReviewFinishedResult.Others counts the sessions of other members in
// the checked group, which are never included.
type RunReviewFinishedResult struct {
	Runs   []RunReviewFinished `json:"runs"`
	Others int                 `json:"others"`
}
