package memberevent

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/store"
)

// Eligibility is whether a member's events may wake their Assistant now;
// Reason, in server words, says why not and is stored as the event's route.
type Eligibility struct {
	Wake   bool
	Reason string
}

// Eligible is whether member's events in ws may wake their Assistant now.
// It depends on the member and the workspace only: what a grant covers
// never decides it.
func (r *Recorder) Eligible(ctx context.Context, member domain.MemberID, ws domain.WorkspaceID) (Eligibility, error) {
	if !r.Wake {
		return Eligibility{Reason: "your Assistant does not start turns on its own on this server"}, nil
	}
	settings, err := r.Store.AssistantSettings(ctx, member)
	if err != nil {
		return Eligibility{}, fmt.Errorf("eligibility of %s: %w", member, err)
	}
	if settings.Off {
		return Eligibility{Reason: "the Assistant is off: Settings → Assistant → Use the Assistant"}, nil
	}
	if r.Held != nil {
		held, herr := r.Held(ctx, member)
		if herr != nil {
			return Eligibility{}, fmt.Errorf("eligibility of %s: %w", member, herr)
		}
		if held {
			return Eligibility{Reason: "held since you turned the Assistant off: review what resumes in Settings → Assistant, then choose Resume these"}, nil
		}
	}
	uses, err := r.Store.UsesAssistant(ctx, member)
	if err != nil {
		return Eligibility{}, fmt.Errorf("eligibility of %s: %w", member, err)
	}
	if !uses {
		return Eligibility{Reason: "the member has not used the Assistant"}, nil
	}
	hold, err := r.Store.WakeHold(ctx, member)
	if err != nil {
		return Eligibility{}, fmt.Errorf("eligibility of %s: %w", member, err)
	}
	if Holds(hold, r.Now()) {
		return Eligibility{Reason: HoldText(hold)}, nil
	}
	pause, err := r.Store.GetPause(ctx, member)
	if err != nil {
		return Eligibility{}, fmt.Errorf("eligibility of %s: %w", member, err)
	}
	if pause != nil {
		return Eligibility{Reason: fmt.Sprintf("paused at %s from %s", pause.PausedAt.UTC().Format("2006-01-02 15:04 UTC"), pause.Via)}, nil
	}
	g, err := r.Store.GetGrant(ctx, member, ws)
	switch {
	case errors.Is(err, store.ErrNotFound):
	case err != nil:
		return Eligibility{}, fmt.Errorf("eligibility of %s: %w", member, err)
	case g.Revoked:
		w, werr := r.Store.GetWorkspace(ctx, ws)
		if werr != nil {
			return Eligibility{}, fmt.Errorf("eligibility of %s: read workspace %s: %w", member, ws, werr)
		}
		return Eligibility{Reason: "the grant in workspace " + w.Name + " is revoked"}, nil
	}
	return Eligibility{Wake: true}, nil
}

// Holds reports whether h holds a member's wakes at now: a usage limit
// holds until its end, the others until they are released, whatever end
// they carry.
func Holds(h *store.WakeHold, now time.Time) bool {
	return h != nil && (h.Reason != store.WakeHoldUsageLimit || h.Until == nil || now.Before(*h.Until))
}

// HoldText is why h holds a member's wakes, in server words.
func HoldText(h *store.WakeHold) string {
	switch h.Reason {
	case store.WakeHoldSignedOut:
		return "your Assistant is signed out of " + h.Agent + ": it prepares nothing until you sign it in again"
	case store.WakeHoldUnsupported:
		return "your Assistant cannot start turns on its own for " + h.Agent + " yet"
	}
	text := "your Assistant's account hit its usage limit"
	if h.Until != nil {
		text += ": it tries again at " + h.Until.UTC().Format("15:04 UTC")
	}
	return text
}
