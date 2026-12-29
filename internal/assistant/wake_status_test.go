package assistant

import (
	"context"
	"errors"
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/wake"
)

// Status carries what the turns the Assistant starts on its own did, and
// turning the Assistant off stops the one that runs.
func TestStatusCarriesTheWakeAndOffStopsIt(t *testing.T) {
	w := newIdleWorld(t)
	var cancelled []error
	w.configure = func(c *Config) {
		c.WakeStatus = func(context.Context, domain.MemberID) (*protocol.AssistantWakeStatus, error) {
			return &protocol.AssistantWakeStatus{}, nil
		}
		c.CancelWake = func(_ context.Context, _ domain.MemberID, cause error) error {
			cancelled = append(cancelled, cause)
			return nil
		}
	}
	w.boot()
	st, err := w.svc.Status(t.Context(), w.member)
	if err != nil || st.Wake == nil {
		t.Fatalf("status = %+v, %v; want its wake status", st, err)
	}
	off := false
	if _, err = w.svc.SetSettings(t.Context(), w.member, protocol.AssistantSettingsParams{UseAssistant: &off}); err != nil {
		t.Fatal(err)
	}
	if len(cancelled) != 1 || !errors.Is(cancelled[0], wake.ErrTurnedOff) {
		t.Fatalf("cancelled with %v, want once for turning it off", cancelled)
	}
}
