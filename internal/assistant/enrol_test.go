package assistant

import (
	"testing"

	"github.com/3xDevOps/cloudfield/internal/protocol"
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
