// Package memberevent records each member's events, one per need, and
// routes them with the policy step, without a model
// (docs/plans/2026-12-04-assistant-liaison.md, Durable events and the
// policy step).
package memberevent

import (
	"strings"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/protocol"
	"github.com/3xDevOps/cloudfield/internal/store"
)

// The kinds of need an event records.
const (
	KindInput    = "input"
	KindQuestion = "question"
	KindReport   = "report"
	KindStall    = "stall"
	KindCard     = "card"
)

// Facts is what the policy step routes on: typed fields only, never text.
// Own is false for another member's session or one they received and have
// not adopted; Inside is whether a grant covers the capability the need
// takes (Capability); UsageLimit is Event.UsageLimit. Eligibility is set
// with wakes on, and then routes in place of Inside.
type Facts struct {
	Kind        string
	Own         bool
	Inside      bool
	UsageLimit  bool
	Payload     store.MemberEventPayload
	Eligibility *Eligibility
}

// Route is where the policy step puts an event: its state, and why.
type Route struct {
	State  string
	Reason string
}

// Decide routes f to exactly one of handled by code, digest, inbox, wake
// (store.MemberEventOpen) and drop.
func Decide(f Facts) Route {
	p := f.Payload
	switch {
	case p.Settled == protocol.QuestionDefaulted:
		return Route{store.MemberEventHandled, "the deadline default answered it"}
	case p.Settled != "":
		return Route{store.MemberEventHandled, "resolved before it was routed: " + p.Settled}
	case !f.Own:
		return Route{store.MemberEventDropped, "not the member's own session, or received and not adopted"}
	case p.Finished, f.Kind == KindCard, p.Urgency == protocol.QuestionUrgencyFYI:
		return Route{store.MemberEventDigest, "finished or for information"}
	case f.Eligibility != nil:
		return wakeRoute(f)
	case p.InPerson:
		return Route{store.MemberEventInbox, "for a person"}
	case f.Inside:
		return Route{store.MemberEventOpen, "inside a grant and needs judgement"}
	}
	return Route{store.MemberEventInbox, "outside any grant"}
}

// wakeRoute routes an own, unsettled need with wakes on: what a grant
// covers is not asked, and a question for a person waits for a pick too.
func wakeRoute(f Facts) Route {
	if !f.Eligibility.Wake {
		return Route{store.MemberEventInbox, f.Eligibility.Reason}
	}
	if _, ok := Capability(f); !ok {
		return Route{store.MemberEventInbox, "only a person lifts a usage limit"}
	}
	return Route{store.MemberEventOpen, "waits for a turn your Assistant starts on its own to prepare a pick"}
}

// Capability is the capability a delegate needs to act on the need f
// records, false for a need no grant covers: a finish, a card, or a usage
// limit, which only a person lifts. The usage-limit reason prefix is for runs
// stopped on a usage limit before the scheduler recorded the value, and only
// takes a capability away; an older reason that merely starts with it costs
// that run its delegates. Remove it once no run that is not finished has a
// reason with this prefix and a sidecar without agent_usage_limit set. A
// reporter's text carries the agent: marker, so it cannot produce the prefix.
func Capability(f Facts) (store.GrantCapability, bool) {
	switch f.Kind {
	case KindQuestion:
		return store.CapAnswerQuestions, true
	case KindInput:
		return store.CapAnswerPermissions, true
	case KindStall:
		return store.CapActMessage, true
	case KindReport:
		if f.Payload.Finished || f.UsageLimit || f.Payload.ReasonPrefix == domain.UsageLimitReasonPrefix {
			return "", false
		}
		return store.CapActMessage, true
	}
	return "", false
}

// Priority orders events for a wake batch: store.BlockingPriority for what
// blocks a session, 1 for what it wants soon, 0 for what it reports.
func Priority(f Facts) int {
	switch {
	case f.Payload.Finished, f.Kind == KindCard, f.Payload.Urgency == protocol.QuestionUrgencyFYI:
		return 0
	case f.Kind == KindQuestion && f.Payload.Urgency != protocol.QuestionUrgencyBlocking:
		return 1
	}
	return store.BlockingPriority
}

// reasonPrefixes are the reason prefixes of a session that needs a person.
var reasonPrefixes = []string{
	domain.NeedsInputReasonPrefix, domain.BlockedReasonPrefix, domain.UsageLimitReasonPrefix,
	domain.StoppedShortReasonPrefix, domain.WaitBrokenReasonPrefix, domain.BehindTurnReasonPrefix, domain.InterruptedReason,
	domain.ProviderRefusedReasonPrefix,
}

// ReasonPrefix is the prefix of reasonPrefixes reason starts with, "" for
// none, so the policy step never reads the rest.
func ReasonPrefix(reason string) string {
	for _, p := range reasonPrefixes {
		if strings.HasPrefix(reason, p) {
			return p
		}
	}
	return ""
}
