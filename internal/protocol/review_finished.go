package protocol

import "strconv"

// MethodRunReviewFinished marks the caller's own sessions in Finished:
// review complete, each as run.review complete does. Without Close it only
// checks: every session in the group, the caller's with the warnings that
// leave it out. With Close it closes those sessions, each checked again
// first.
const MethodRunReviewFinished = "run.review_finished"

// MaxReviewFinishedRuns bounds the sessions one call closes.
const MaxReviewFinishedRuns = 200

// CloseWarningUnpublished is a branch Cloudfield has not published, or a
// checkout it kept for one. run.close_check warns of a subsession's,
// run.review_finished of the session's own too.
const CloseWarningUnpublished = "unpublished"

// RunReviewFinishedParams.WorkspaceID narrows the check to one workspace;
// empty checks every workspace the caller reaches. ReadyOnly leaves out
// the sessions put off for later or awaiting a decision. Close names the
// sessions to close, each as the caller was shown it.
type RunReviewFinishedParams struct {
	WorkspaceID string                `json:"workspace_id,omitempty"`
	ReadyOnly   bool                  `json:"ready_only,omitempty"`
	Close       []ReviewFinishedClose `json:"close,omitempty"`
}

// ReviewFinishedClose is one session to close: StatusSeq is the status_seq
// its check returned, and Acknowledge the acknowledge of the row it showed,
// whose warnings the caller closes it despite. It is not closed when its
// status moved past StatusSeq or it has a warning not acknowledged.
type ReviewFinishedClose struct {
	RunID       string   `json:"run_id"`
	StatusSeq   int64    `json:"status_seq"`
	Acknowledge []string `json:"acknowledge,omitempty"`
}

// RunReviewFinished is one of the caller's sessions. A session with
// warnings or an error is left out unless acknowledged, with Acknowledge,
// one Acknowledgement of each warning; Closed reports a close that took
// effect, Ending one whose end still runs, and Error one that did not take
// effect.
type RunReviewFinished struct {
	RunID       string         `json:"run_id"`
	WorkspaceID string         `json:"workspace_id,omitempty"`
	Title       string         `json:"title,omitempty"`
	StatusSeq   int64          `json:"status_seq"`
	Warnings    []CloseWarning `json:"warnings"`
	Acknowledge []string       `json:"acknowledge,omitempty"`
	Error       *Error         `json:"error,omitempty"`
	Closed      bool           `json:"closed,omitempty"`
	Ending      bool           `json:"ending,omitempty"`
}

// RunReviewFinishedResult.Others counts the sessions of other members in
// the checked group, which are never included.
type RunReviewFinishedResult struct {
	Runs   []RunReviewFinished `json:"runs"`
	Others int                 `json:"others"`
}

// Shown is the close of row as its check returned it, despite its
// warnings when acknowledge is set.
func (row RunReviewFinished) Shown(acknowledge bool) ReviewFinishedClose {
	c := ReviewFinishedClose{RunID: row.RunID, StatusSeq: row.StatusSeq}
	if acknowledge {
		c.Acknowledge = row.Acknowledge
	}
	return c
}

// Acknowledgement is what acknowledging w covers: its kind, for the
// subsession and pull request it is about, whether the check could confirm it, and the count
// shown, so a warning that appears, grows or changes what it says of the
// work after the check is not covered.
func (w CloseWarning) Acknowledgement() string {
	key := w.Kind
	if w.Subsession != "" {
		key += "/" + w.Subsession
	}
	if w.Kind == CloseWarningPullRequest {
		key += "/" + w.URL
	}
	if w.Unconfirmed {
		key += ":unconfirmed"
	}
	if w.Count > 0 {
		key += "#" + strconv.Itoa(w.Count)
	}
	return key
}
