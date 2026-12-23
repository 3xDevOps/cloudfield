package domain

import (
	"errors"
	"strings"
)

// ErrPromptNotSent marks a delivery failure before the prompt reached the
// agent transport. It must not wrap failures after delivery was attempted.
var ErrPromptNotSent = errors.New("agent prompt was not sent")

// ErrPromptRefused marks a prompt that started a turn which failed before
// the agent accepted the prompt.
var ErrPromptRefused = errors.New("the agent refused the prompt")

// MaxImageBytes bounds decoded image uploads and previews on every transport.
const MaxImageBytes = 8 << 20

// AgentPrompt preserves validated attachment references and the persisted room
// message identity until the delivery driver selects its wire representation.
type AgentPrompt struct {
	Text        string
	Attachments []string
	MessageID   string
	// Via is the room message's, which the steer's timeline entry carries.
	Via string
	// Note is a line the server adds for the agent. No transcript or room
	// shows it as the sender's.
	Note string
}

// TextWithAttachments renders references for terminal delivery. ACP delivery
// uses native image and resource link blocks instead of this text-only
// representation. The note comes last.
func (p AgentPrompt) TextWithAttachments() string {
	if p.Note != "" {
		note := p.Note
		p.Note = ""
		return p.TextWithAttachments() + "\n\n" + note
	}
	if len(p.Attachments) == 0 {
		return p.Text
	}
	const prefix = "\n\n--- CLOUDFIELD ATTACHMENTS ---\n"
	const suffix = "--- END CLOUDFIELD ATTACHMENTS ---"
	size := len(p.Text) + len(prefix) + len(suffix)
	for _, ref := range p.Attachments {
		size += len(ref) + 3
	}
	var b strings.Builder
	b.Grow(size)
	b.WriteString(p.Text)
	b.WriteString(prefix)
	for _, ref := range p.Attachments {
		b.WriteString("- ")
		b.WriteString(ref)
		b.WriteByte('\n')
	}
	b.WriteString(suffix)
	return b.String()
}
