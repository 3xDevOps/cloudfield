package scheduler

import (
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/store"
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

// A request never counts as approval, even when the owner made it.
func sizeAsked(now time.Time, owner domain.MemberID, attachments []sizeAttachment) []domain.MemberID {
	asked := []domain.MemberID{owner}
	for _, a := range attachments {
		if a.member != "" && a.attached(now) && !slices.Contains(asked, a.member) {
			asked = append(asked, a.member)
		}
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
	for _, answer := range answers {
		if !answer.Allow && !answer.At.Before(askedAt) {
			if rest := answer.At.Add(sizeAskDefers); rest.After(until) {
				until = rest
			}
		}
	}
	for _, member := range asked {
		answer, ok := answers[member]
		if !ok || !answer.Allow || answer.At.Before(askedAt) {
			waiting = append(waiting, member)
		}
	}
	switch {
	case !until.IsZero():
		return sizeConsentDeferred, until, waiting
	case !now.Before(askedAt.Add(sizeAskDefers)):
		return sizeConsentDeferred, askedAt.Add(2 * sizeAskDefers), waiting
	case len(asked) > 0 && len(waiting) == 0:
		return sizeConsentReady, time.Time{}, nil
	}
	return sizeConsentWaiting, time.Time{}, waiting
}

// sizeStops is what a restart of a session's sandbox stops, as the card
// lists it.
type sizeStops struct {
	// terminals are terminal names, each with how its command stands.
	terminals []string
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
	b.WriteString("Restart this session to change its size?\n")
	b.WriteString("Running commands will stop. Your files and conversation will stay.\n")
	b.WriteString("From " + op.FromSize + " (" + from + ") to " + op.ToSize + " (" + to + ").\n")
	b.WriteString("Reason: " + quoteLine(op.Reason) + "\n")
	who := "This session's agent"
	if !op.ByAgent {
		who = quoteLine(asker)
	}
	b.WriteString("Requested by: " + who + "\n")
	b.WriteString("What will stop:")
	for _, line := range sizeStopLines(stops) {
		b.WriteString("\n- " + line)
	}
	return b.String()
}

func sizeStopLines(stops sizeStops) []string {
	var lines []string
	for _, t := range stops.terminals {
		lines = append(lines, "Terminal "+t)
	}
	lines = append(lines, stops.connections...)
	if stops.browser {
		lines = append(lines, "The session's browser")
	}
	if stops.containers {
		lines = append(lines, "Nested containers (their data stays)")
	}
	if stops.cards > 0 {
		lines = append(lines, "Open cards: "+plural(stops.cards, "card"))
	}
	if stops.prompts > 0 {
		lines = append(lines, "Queued prompts: "+plural(stops.prompts, "prompt"))
	}
	if stops.wakeup {
		lines = append(lines, "A wakeup the agent set")
	}
	return append(lines, "Every other process in the sandbox, and files in memory file systems")
}

func quoteLine(text string) string {
	return strconv.Quote(strings.Join(strings.Fields(text), " "))
}

func plural(n int, noun string) string {
	if n == 1 {
		return "1 " + noun
	}
	return strconv.Itoa(n) + " " + noun + "s"
}
