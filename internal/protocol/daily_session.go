package protocol

import "slices"

// RunInterruptParams is run.interrupt's params. Turn, when set, is the
// turn_started_at of the turn the call stops, as run.get read it: the call
// is refused while another turn, or none, is current.
type RunInterruptParams struct {
	RunID string `json:"run_id"`
	Turn  string `json:"turn,omitempty"`
}

// RunReleaseParams is run.release's params. Sandbox, which the Assistant
// always sends, is the instance of the sandbox its card showed: nothing is
// freed once the session has another.
type RunReleaseParams struct {
	RunID   string `json:"run_id"`
	Sandbox string `json:"sandbox,omitempty"`
}

// RunRepublishParams is run.republish's params. Branches, which the
// Assistant always sends, are the unpublished branches its card showed:
// the try is refused when they read otherwise when it starts.
type RunRepublishParams struct {
	RunID    string            `json:"run_id"`
	Branches []RepublishBranch `json:"branches,omitempty"`
}

// RepublishBranch is one unpublished branch as a republish card shows it.
type RepublishBranch struct {
	Branch      string `json:"branch"`
	Head        string `json:"head"`
	Outcome     string `json:"outcome"`
	Retry       bool   `json:"retry"`
	RetryReason string `json:"retry_reason,omitempty"`
}

// RepublishBranches is rows as a republish card shows them.
func RepublishBranches(rows []PublishRefusal) []RepublishBranch {
	out := make([]RepublishBranch, len(rows))
	for i, r := range rows {
		out[i] = RepublishBranch{Branch: r.Branch, Head: r.Head, Outcome: r.Outcome, Retry: r.Retry, RetryReason: r.RetryReason}
	}
	return out
}

// RepublishCommits reports whether publishing rows again commits first: a
// failed final commit is committed again before anything is published.
func RepublishCommits(rows []PublishRefusal) bool {
	return slices.ContainsFunc(rows, func(r PublishRefusal) bool { return r.Outcome == "commit-failed" })
}
