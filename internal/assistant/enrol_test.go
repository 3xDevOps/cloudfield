package assistant

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/store"
)

// A prompt the member sent their Assistant enrols them: their sessions'
// needs may then start turns the Assistant takes on its own.
func TestASentPromptEnrolsItsMember(t *testing.T) {
	w := newIdleWorld(t)
	w.configure = func(c *Config) { c.WakeReads = w.db }
	w.start()
	if uses, err := w.db.UsesAssistant(t.Context(), w.member); err != nil || uses {
		t.Fatalf("enrolled before a prompt = %v, %v", uses, err)
	}
	w.until(w.prompt("hello", "k1").ID, protocol.AssistantQueueDone)
	if uses, err := w.db.UsesAssistant(t.Context(), w.member); err != nil || !uses {
		t.Fatalf("enrolled after a prompt = %v, %v; want enrolled", uses, err)
	}
}

// unenrollable is a store that cannot record a member's first prompt.
type unenrollable struct{ *store.DB }

func (unenrollable) MarkAssistantFirstPrompt(context.Context, domain.MemberID, time.Time) error {
	return errors.New("disk I/O error")
}

// With assistant-sandbox and assistant-wake off, a prompt sent is done
// whether or not its member's enrolment is recorded.
func TestAPromptIsDoneWithTheOptionsOffWhenItsEnrolmentIsNotRecorded(t *testing.T) {
	w := newIdleWorld(t)
	w.configure = func(c *Config) { c.WakeReads = unenrollable{w.db} }
	w.start()
	w.until(w.prompt("hello", "k1").ID, protocol.AssistantQueueDone)
}
