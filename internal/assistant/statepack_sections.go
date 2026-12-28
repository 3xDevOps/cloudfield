package assistant

import (
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/grant"
	"github.com/cloudfield-ai/cloudfield/internal/ops"
	"github.com/cloudfield-ai/cloudfield/internal/store"
)

// packWriter is the pack being written and what earlier sections found
// for later ones: the questions and sessions the events name, in order.
type packWriter struct {
	pack      StatePack
	questions []string
	runs      []domain.RunID
}

func (w *packWriter) fact(format string, args ...any) {
	w.pack.Facts = append(w.pack.Facts, fmt.Sprintf(format, args...))
}

func (w *packWriter) untrusted(label, text string) {
	if text != "" {
		w.pack.Untrusted = append(w.pack.Untrusted, UntrustedText{Label: label, Text: ops.ClipText(text)})
	}
}

// sections write the pack in this order; events must come before questions
// and sessions, which read what it collects.
var sections = []func(w *packWriter, s *store.WakeState, now time.Time){
	writeBatch,
	writeEvents,
	writeQuestions,
	writeSessions,
	writeGrants,
	writeBudget,
}

func writeBatch(w *packWriter, s *store.WakeState, now time.Time) {
	b := s.Batch
	w.fact("Wake batch %s of member %s: opened %s, closed %s, built %s, blocking=%s, deadline=%s, events=%d",
		word(b.ID), word(string(b.MemberID)), stamp(&b.OpenedAt), stamp(b.ClosedAt), stamp(&now), yes(b.Blocking), stamp(b.Deadline), len(s.Events))
}

func writeEvents(w *packWriter, s *store.WakeState, _ time.Time) {
	w.fact("Events (oldest first):")
	for _, e := range s.Events {
		w.fact("- event %s", eventLine(e))
		if e.RunID != "" {
			if request, ok := strings.CutPrefix(e.NeedKey, domain.InputNeed(e.RunID, "")); ok {
				w.untrusted("event "+e.ID+" request id", request)
			}
		}
		if qid, ok := strings.CutPrefix(e.NeedKey, domain.QuestionNeed("")); ok && !slices.Contains(w.questions, qid) {
			w.questions = append(w.questions, qid)
		}
		if e.RunID != "" && !slices.Contains(w.runs, e.RunID) {
			w.runs = append(w.runs, e.RunID)
		}
	}
}

func writeQuestions(w *packWriter, s *store.WakeState, _ time.Time) {
	w.fact("Questions:")
	for _, id := range w.questions {
		q := s.Questions[id]
		if q == nil {
			w.fact("- question %s: not found", word(id))
			continue
		}
		person := ""
		if q.InPerson {
			person = " (in person: a person answers it, never a delegate)"
		}
		w.fact("- question %s session=%s workspace=%s owner=%s state=%s source=%s urgency=%s in_person=%s deadline=%s options=%d created=%s%s",
			word(q.ID), word(string(q.RunID)), word(string(q.WorkspaceID)), word(string(q.OwnerMemberID)), word(q.State), word(q.Source),
			word(q.Urgency), yes(q.InPerson), stamp(q.Deadline), len(q.Options), stamp(&q.CreatedAt), person)
		label := "question " + q.ID
		w.untrusted(label+" text", q.Text)
		for i, o := range q.Options {
			n := strconv.Itoa(i + 1)
			w.untrusted(label+" option "+n+" id", o.ID)
			w.untrusted(label+" option "+n+" label", o.Label)
		}
		w.untrusted(label+" asker's pick", q.Pick)
		w.untrusted(label+" asker's reason", q.Reason)
		w.untrusted(label+" default", q.Default)
	}
}

func writeSessions(w *packWriter, s *store.WakeState, _ time.Time) {
	w.fact("Sessions:")
	for _, id := range w.runs {
		r := s.Runs[id]
		if r == nil {
			w.fact("- session %s: not found", word(string(id)))
			continue
		}
		w.fact("- session %s workspace=%s owner=%s own=%s status=%s", word(string(r.ID)), word(string(r.WorkspaceID)),
			word(string(r.MemberID)), yes(r.MemberID == s.Batch.MemberID && !r.AdoptionNeeded), word(string(r.Status)))
		w.untrusted("session "+string(r.ID)+" title", r.Title)
		w.untrusted("session "+string(r.ID)+" reason", r.Reason)
	}
}

func writeGrants(w *packWriter, s *store.WakeState, now time.Time) {
	w.fact("Grants:")
	workspaces := make([]domain.WorkspaceID, 0, len(s.Authority))
	for ws := range s.Authority {
		workspaces = append(workspaces, ws)
	}
	slices.Sort(workspaces)
	for _, ws := range workspaces {
		a := s.Authority[ws]
		g := a.Grant
		if g == nil {
			w.fact("- workspace %s: no grant", word(string(ws)))
			continue
		}
		paused := "no"
		if a.Pause != nil {
			paused = fmt.Sprintf("since %s by %s via %s", stamp(&a.Pause.PausedAt), word(string(a.Pause.PausedBy)), word(a.Pause.Via))
		}
		w.fact("- grant %s workspace=%s version=%d capabilities=%s expires=%s revoked=%s ceiling_version=%d ceiling=%s paused=%s",
			word(g.ID), word(string(ws)), g.Version, caps(g.Capabilities), stamp(g.ExpiresAt), yes(g.Revoked),
			a.Ceiling.Version, caps(a.Ceiling.Capabilities), paused)
		for _, c := range grant.Grantable() {
			d := grant.Holds(a, ws, c, now)
			switch {
			case c == store.CapObserve && grant.Observes(a, now), c != store.CapObserve && d.Kind == grant.Pass:
				w.fact("  - %s: holds", c)
			case c == store.CapObserve:
				w.fact("  - %s: does not hold", c)
			default:
				w.fact("  - %s: does not hold, %s", c, word(d.Reason))
			}
		}
	}
}

func writeBudget(w *packWriter, _ *store.WakeState, _ time.Time) {
	w.fact("%s", budgetNotCounted)
}
