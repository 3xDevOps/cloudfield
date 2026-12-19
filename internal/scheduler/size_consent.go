package scheduler

import (
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/store"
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
func sizeConsent(now, askedAt time.Time, asked []domain.MemberID, answers map[domain.MemberID]store.SizeConsent) (state sizeConsentState, until time.Time, waiting []domain.MemberID) {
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

// sizeStops is what a restart of a session's sandbox stops, as the card
// lists it.
type sizeStops struct {
	// terminals are terminal names, each with how its command stands.
	terminals []string
	// helpers are the titles of the helper sessions in the sandbox.
	helpers []string
	// connections name each SSH connection and forward by its member.
	connections []string
	browser     bool
	containers  bool
	// cards, prompts and wakeup count the open cards, the queued prompts
	// and whether the agent set a wakeup.
	cards   int
	prompts int
	wakeup  bool
}

// sizeCard is the text of the card that asks a person to allow op. asker is
// the display name of the member who asked, empty for the session's agent;
// from and to describe the two sizes. The reason is the asker's own words,
// quoted on a line that says so.
func sizeCard(op *store.SizeOp, asker, from, to string, stops sizeStops) string {
	var b strings.Builder
	who := "This session's agent"
	if !op.ByAgent {
		who = quoteLine(asker)
	}
	b.WriteString(who + " asks to restart this session's sandbox at another size.\n")
	b.WriteString("From " + op.FromSize + " (" + from + ") to " + op.ToSize + " (" + to + ").\n")
	if op.Reason != "" {
		b.WriteString("Their reason, in their words: " + quoteLine(op.Reason) + "\n")
	}
	b.WriteString("These stop:\n")
	for _, t := range stops.terminals {
		b.WriteString("- Terminal " + t + "\n")
	}
	for _, h := range stops.helpers {
		b.WriteString("- Helper session " + quoteLine(h) + "\n")
	}
	for _, c := range stops.connections {
		b.WriteString("- " + c + "\n")
	}
	if stops.browser {
		b.WriteString("- The session's browser\n")
	}
	if stops.containers {
		b.WriteString("- Nested containers (their data stays)\n")
	}
	if stops.cards > 0 {
		b.WriteString("- Open cards: " + plural(stops.cards, "card") + "\n")
	}
	if stops.prompts > 0 {
		b.WriteString("- Queued prompts: " + plural(stops.prompts, "prompt") + "\n")
	}
	if stops.wakeup {
		b.WriteString("- A wakeup the agent set\n")
	}
	b.WriteString("- Every other process in the sandbox, and files in memory file systems\n")
	b.WriteString("Kept: every file on disk, the checkout and the conversation.")
	return b.String()
}

func quoteLine(text string) string {
	return `"` + strings.Join(strings.Fields(text), " ") + `"`
}

func plural(n int, noun string) string {
	if n == 1 {
		return "1 " + noun
	}
	return strconv.Itoa(n) + " " + noun + "s"
}
