package carrytest

import (
	"context"
	"sync"

	"github.com/cloudfield-ai/cloudfield/internal/carry"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
)

// HoldFacts is what Holds answers: whether a wake is held for the member,
// whether the need's event is routed open, and grant.CouldPass's answer.
type HoldFacts struct {
	WakeHeld bool
	WakeErr  error
	Open     bool
	OpenErr  error
	Pass     bool
	Code     string
}

// Holds is an in-memory carry.WakeStatus, carry.EventRoutes and
// carry.Passer, answering every member alike.
type Holds struct {
	mu    sync.Mutex
	facts HoldFacts
}

var (
	_ carry.WakeStatus  = (*Holds)(nil)
	_ carry.EventRoutes = (*Holds)(nil)
	_ carry.Passer      = (*Holds)(nil)
)

// NewHolds returns Holds answering f.
func NewHolds(f HoldFacts) *Holds { return &Holds{facts: f} }

// Set replaces what h answers.
func (h *Holds) Set(f HoldFacts) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.facts = f
}

func (h *Holds) read() HoldFacts {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.facts
}

func (h *Holds) WakeHeld(context.Context, domain.MemberID) (bool, error) {
	f := h.read()
	return f.WakeHeld, f.WakeErr
}

func (h *Holds) RoutedOpen(context.Context, domain.MemberID, carry.HoldItem) (bool, error) {
	f := h.read()
	return f.Open, f.OpenErr
}

func (h *Holds) CouldPass(context.Context, domain.MemberID, carry.HoldItem) (bool, string) {
	f := h.read()
	return f.Pass, f.Code
}
