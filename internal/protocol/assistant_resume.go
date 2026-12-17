package protocol

// MethodAssistantResume lifts the hold turning the Assistant off wrote:
// the member's approval rules, grants and auto-approval pass calls again.
const MethodAssistantResume = "assistant.resume"

// AssistantResumePaused is the reason a resume item gives while the
// member's Pause stops it; a client names its own command in place of
// "cfd".
const AssistantResumePaused = "paused until cfd grant resume"

// The kinds of what a hold keeps from passing.
const (
	AssistantResumeRule        = "rule"
	AssistantResumeGrant       = "grant"
	AssistantResumeAutoApprove = "auto_approve"
)

// AssistantResumeItem is one thing that passes nothing until the member
// resumes: an approval rule, a grant or auto-approval. Wording is written
// by the server; Inactive is why a rule passes nothing even once resumed.
type AssistantResumeItem struct {
	Kind      string `json:"kind"`
	ID        string `json:"id"`
	Version   int    `json:"version,omitempty"`
	Workspace string `json:"workspace_id,omitempty"`
	Wording   string `json:"wording"`
	Paused    bool   `json:"paused,omitempty"`
	Inactive  string `json:"inactive,omitempty"`
}

// AssistantResume is the list a hold keeps and the digest a resume sends
// back: the sha256 of the hold's generation, then each item's kind, id and
// version, a grant's with its workspace ceiling's version, and the
// member's Pause, sorted.
type AssistantResume struct {
	HeldSince string                `json:"held_since"`
	Items     []AssistantResumeItem `json:"items"`
	Digest    string                `json:"digest"`
}

type AssistantResumeParams struct {
	Digest string `json:"digest"`
}

type AssistantResumeResult struct {
	Resumed bool `json:"resumed"`
}
