package events

import "github.com/cloudfield-ai/cloudfield/internal/domain"

const TypeAssistantNotice Type = "assistant.notice"

const (
	AssistantNoticeFinished       = "finished"
	AssistantNoticeNeedsInput     = "needs_input"
	AssistantNoticeNeedsAttention = "needs_attention"
)

type AssistantNoticePayload struct {
	MemberID domain.MemberID `json:"member_id"`
	// RunID is empty for a notice about no session.
	RunID domain.RunID `json:"run_id,omitempty"`
	// SourceRunID is the session whose text the notice holds, by which a
	// reader reads it; empty for RunID's own.
	SourceRunID domain.RunID `json:"source_run_id,omitempty"`
	// WatchID is the watch that recorded the notice.
	WatchID string `json:"watch_id,omitempty"`
	Kind    string `json:"kind"`
	Title   string `json:"title"`
	Body    string `json:"body"`
}

func (AssistantNoticePayload) EventType() Type { return TypeAssistantNotice }

// Recipient is the one member a notice may be streamed to.
func (p AssistantNoticePayload) Recipient() domain.MemberID { return p.MemberID }

func init() { registerPayload[AssistantNoticePayload](TypeAssistantNotice) }
