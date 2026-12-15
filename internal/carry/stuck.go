package carry

import (
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/3xDevOps/cloudfield/internal/domain"
)

// StuckKind names a stuck rule.
type StuckKind string

const (
	StuckRepeat   StuckKind = "stuck_repeat"
	StuckFailure  StuckKind = "stuck_failure"
	StuckQuiet    StuckKind = "stuck_quiet"
	StuckRefusals StuckKind = "stuck_refusals"
)

// StuckKey is the need key of a stuck item: a later entry into the same
// stall, at a newer status, is a new item.
func StuckKey(run domain.RunID, kind StuckKind, statusSeq int64) string {
	return fmt.Sprintf("stuck:%s:%s:%d", run, kind, statusSeq)
}

// Asked is a question a session asked: its tree, words and option ids.
type Asked struct {
	Tree    domain.RunID
	Text    string
	Options []string
	At      time.Time
}

const repeatWindow = 24 * time.Hour

// Repeat reports whether q asks again a question of its tree that the
// Assistant answered alone in the 24 hours before q: the same words, up to
// case and spacing, and the same option ids.
func Repeat(q Asked, answeredAlone []Asked) bool {
	for _, a := range answeredAlone {
		if a.Tree == q.Tree && !a.At.After(q.At) && q.At.Sub(a.At) <= repeatWindow &&
			normal(a.Text) == normal(q.Text) && slices.Equal(sorted(a.Options), sorted(q.Options)) {
			return true
		}
	}
	return false
}

func normal(s string) string { return strings.Join(strings.Fields(strings.ToLower(s)), " ") }

func sorted(s []string) []string { return slices.Sorted(slices.Values(s)) }

// Step is one entry of a session's history the failure rule reads: a
// failed turn with its reason, or an action of the member's Assistant.
type Step struct {
	Failed    bool
	Reason    string
	Assistant bool
}

// SameFailureTwice reports whether the session's last failure has the
// reason of the one before it, with an Assistant action between them.
func SameFailureTwice(steps []Step) bool {
	last := -1
	for i := len(steps) - 1; i >= 0; i-- {
		if !steps[i].Failed {
			continue
		}
		if last < 0 {
			last = i
			continue
		}
		return steps[i].Reason == steps[last].Reason && slices.ContainsFunc(steps[i+1:last], func(s Step) bool { return s.Assistant })
	}
	return false
}

// ActivityKind is a kind of session activity.
type ActivityKind string

const (
	ActivityStatus  ActivityKind = "status"
	ActivityItem    ActivityKind = "acp_item"
	ActivityCommit  ActivityKind = "commit"
	ActivityMessage ActivityKind = "message"
)

// Activity is one change in a live session. A message has its actor, or
// is from the session itself.
type Activity struct {
	At          time.Time
	Kind        ActivityKind
	Actor       string
	FromSession bool
}

const actorPerson = "person"

func (a Activity) progress() bool {
	return a.Kind != ActivityMessage || a.Actor == actorPerson || a.FromSession
}

// QuietFor is how long a live session shows no progress before it is stuck.
const QuietFor = 90 * time.Minute

// Quiet reports whether a live session that started at since has shown no
// progress for QuietFor at now, while it declared no wait.
func Quiet(now, since time.Time, acts []Activity, waiting bool) bool {
	if waiting {
		return false
	}
	last := since
	for _, a := range acts {
		if a.progress() && a.At.After(last) {
			last = a.At
		}
	}
	return now.Sub(last) >= QuietFor
}

// TreeEvent is a refused push or an accepted one, of a run in Root's tree.
type TreeEvent struct {
	Root     domain.RunID
	At       time.Time
	Accepted bool
	Line     string
}

const refusalsStuck = 3

// Refusals is the lines of the last three refused pushes of root's tree
// when no push of the tree was accepted after the first of them, nil
// otherwise.
func Refusals(root domain.RunID, events []TreeEvent) []string {
	var lines []string
	for _, e := range slices.SortedStableFunc(slices.Values(events), func(a, b TreeEvent) int { return a.At.Compare(b.At) }) {
		switch {
		case e.Root != root:
		case e.Accepted:
			lines = lines[:0]
		default:
			lines = append(lines, e.Line)
		}
	}
	if len(lines) < refusalsStuck {
		return nil
	}
	return lines[len(lines)-refusalsStuck:]
}

// StuckLine is the item's line for kind in session; detail is the failure
// reason as is, or the refused lines.
func StuckLine(kind StuckKind, session string, detail ...string) string {
	switch kind {
	case StuckRepeat:
		return fmt.Sprintf("“%s” asked the same question again after I answered it.", session)
	case StuckFailure:
		return fmt.Sprintf("“%s” failed the same way twice: %s.", session, strings.Join(detail, ""))
	case StuckQuiet:
		return fmt.Sprintf("“%s” has shown no progress for 90 minutes and isn't waiting on anything.", session)
	}
	return fmt.Sprintf("“%s” tried to push %d times and Cloudfield refused each: %s.", session, len(detail), strings.Join(detail, "; "))
}
