package control

import (
	"errors"
	"time"
)

// PrincipalAssistant is a member's Assistant, running a card the member
// approved: MemberID names whose Assistant it is and RunID is empty.
const PrincipalAssistant PrincipalKind = "assistant"

// ErrAssistantTakeover refuses a forced takeover by the Assistant, which
// takes only a free surface.
var ErrAssistantTakeover = errors.New("control: the Assistant cannot take over a surface")

// AssistantLeaseMax bounds an Assistant lease from when it is taken,
// connected or not.
const AssistantLeaseMax = 2 * time.Minute

// Now reads the clock by which leases end.
func (s *Service) Now() time.Time { return s.now() }
