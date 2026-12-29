package scheduler

import (
	"slices"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
)

const (
	// sizeInputAttaches is how long a person's input in a shell tab keeps
	// them attached.
	sizeInputAttaches = 10 * time.Minute
	// sizeAskDefers is how long an ask stands unanswered before it is
	// deferred, and how long a deferred ask rests.
	sizeAskDefers = 30 * time.Minute
)

// sizeAttachment is what ties one person to a session. Watching the agent's
// terminal is none of it, and the person's role changes nothing.
type sizeAttachment struct {
	member       domain.MemberID
	shellProcess bool
	lastInput    time.Time
	ssh          bool
	forward      bool
	control      bool
}

func (a sizeAttachment) attached(now time.Time) bool {
	return a.shellProcess || a.ssh || a.forward || a.control ||
		!a.lastInput.IsZero() && now.Sub(a.lastInput) < sizeInputAttaches
}

// sizeAsked lists the people whose Allow a restart of a session's sandbox
// needs, in a stable order: every attached person, and with them the owner
// of the session whose sandbox it is, attached or not. A restart that stops
// helpers needs the owner even when nobody is attached. asker is the member
// who asked, whose ask is their Allow; it is empty for the agent's ask.
func sizeAsked(now time.Time, owner, asker domain.MemberID, helpers int, attachments []sizeAttachment) []domain.MemberID {
	var asked []domain.MemberID
	for _, a := range attachments {
		if a.attached(now) && a.member != asker && !slices.Contains(asked, a.member) {
			asked = append(asked, a.member)
		}
	}
	if (len(asked) > 0 || helpers > 0) && owner != asker && !slices.Contains(asked, owner) {
		asked = append(asked, owner)
	}
	slices.Sort(asked)
	return asked
}

type sizeConsentState int

const (
	// sizeConsentReady: the restart may happen.
	sizeConsentReady sizeConsentState = iota
	// sizeConsentWaiting: someone asked has not answered yet.
	sizeConsentWaiting
	// sizeConsentDeferred: the ask rests until the time returned.
	sizeConsentDeferred
)

// sizeConsent judges an ask raised at askedAt of the people asked now, the
// list sizeAsked gives at this moment, against their answers. The owner
// must Allow. Anyone else who detached is no longer in asked, and someone
// who attached since is. A "not now", or sizeAskDefers with an answer
// missing, defers the ask by sizeAskDefers; answers from before askedAt
// belong to an earlier ask. waiting lists who has not allowed.
func sizeConsent(now, askedAt time.Time, asked []domain.MemberID, answers map[domain.MemberID]sizeAnswer) (state sizeConsentState, until time.Time, waiting []domain.MemberID) {
	for _, member := range asked {
		answer, ok := answers[member]
		switch {
		case !ok || answer.At.Before(askedAt):
			waiting = append(waiting, member)
		case !answer.Allow:
			waiting = append(waiting, member)
			if rest := answer.At.Add(sizeAskDefers); rest.After(until) {
				until = rest
			}
		}
	}
	switch {
	case len(waiting) == 0:
		return sizeConsentReady, time.Time{}, nil
	case !until.IsZero():
		return sizeConsentDeferred, until, waiting
	case !now.Before(askedAt.Add(sizeAskDefers)):
		return sizeConsentDeferred, askedAt.Add(2 * sizeAskDefers), waiting
	}
	return sizeConsentWaiting, time.Time{}, waiting
}

type sizeAnswer struct {
	Allow bool
	At    time.Time
}
