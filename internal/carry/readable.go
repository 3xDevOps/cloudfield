package carry

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/3xDevOps/cloudfield/internal/agentstatus"
	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/events"
	"github.com/3xDevOps/cloudfield/internal/protocol"
)

// HiddenLine is what a reader reads in place of text a carried session
// wrote, with the name of its tree's owner.
const HiddenLine = "Only %s and this session's own sessions can read what a carried session reports."

// HiddenTitle is what a reader reads in place of a title a carried session
// set, with the name of its tree's owner.
const HiddenTitle = "%s's carried session"

// TranscriptsGated puts a carried session's transcripts behind the same
// gate as the rest of what it writes: its agent's activity details, its
// ACP and terminal history and its evidence transcripts. It stays false
// until that rule is decided; tests set it to prove both reads.
var TranscriptsGated = false

// hiddenOwner names the owner in HiddenLine and HiddenTitle when the
// owner's name cannot be read.
const hiddenOwner = "its owner"

// waitedSummary starts the scheduler's reason for a wait that went stale
// (its waitedReasonPrefix); after the span, ": " and the agent's summary.
const waitedSummary = "no update for "

// Viewer is who reads what a session wrote: a member, or, with Run set, a
// session, which reads as a session of its own tree whatever member it
// runs for.
type Viewer struct {
	Member domain.MemberID
	Run    domain.RunID
}

// Readable reports whether reader may read what run wrote: always, unless
// run writes as a carried session or once did (store WroteCarried), and
// then only the tree's owner and the sessions of the tree. A failed read
// answers false.
func (s *Service) Readable(ctx context.Context, reader Viewer, run domain.RunID) bool {
	if s == nil {
		return true
	}
	marked, err := s.store.WroteCarried(ctx, run)
	if err != nil {
		return false
	}
	if !marked {
		return true
	}
	root, owner, err := s.store.CarryTreeOwner(ctx, run)
	if err != nil {
		return false
	}
	if reader.Run == "" {
		return reader.Member == owner
	}
	readerRoot, _, err := s.store.CarryTreeOwner(ctx, reader.Run)
	return err == nil && readerRoot == root
}

// SessionReason reports whether a session's status reason is text the
// session wrote: a summary it reported (the only reason a run in an
// activity that shows one gives), a blocked or needs-input report, a
// reporter's own text, an agent's usage-limit message, or a stale wait
// with its summary.
func SessionReason(reason string, activity domain.RunActivity) bool {
	if reason == "" {
		return false
	}
	if activity.ShowsSummary() || agentstatus.IsUsageLimitMessage(reason) {
		return true
	}
	for _, prefix := range []string{domain.BlockedReasonPrefix, domain.NeedsInputReasonPrefix, agentstatus.ReasonReporterPrefix} {
		if strings.HasPrefix(reason, prefix) {
			return true
		}
	}
	return strings.HasPrefix(reason, waitedSummary) && strings.Contains(reason, ": ")
}

// Reads is what one reader reads of what sessions wrote. It reads each
// session's answer once; a long-lived reader takes a new Reads per read.
type Reads struct {
	s      *Service
	reader Viewer
	owners map[domain.RunID]string
}

// Reads returns reader's Reads; a nil Service hides nothing.
func (s *Service) Reads(reader Viewer) *Reads {
	return &Reads{s: s, reader: reader, owners: map[domain.RunID]string{}}
}

// Line is the line reader reads in place of what run wrote, "" when it
// reads the text itself.
func (v *Reads) Line(ctx context.Context, run domain.RunID) string {
	if owner := v.owner(ctx, run); owner != "" {
		return fmt.Sprintf(HiddenLine, owner)
	}
	return ""
}

// owner names the owner of run's tree when reader does not read what run
// wrote, "" when it does.
func (v *Reads) owner(ctx context.Context, run domain.RunID) string {
	if v == nil || v.s == nil || run == "" {
		return ""
	}
	if name, ok := v.owners[run]; ok {
		return name
	}
	name := ""
	if !v.s.Readable(ctx, v.reader, run) {
		name = v.s.ownerName(ctx, run)
	}
	v.owners[run] = name
	return name
}

func (s *Service) ownerName(ctx context.Context, run domain.RunID) string {
	_, owner, err := s.store.CarryTreeOwner(ctx, run)
	if err != nil || owner == "" || s.sessions == nil {
		return hiddenOwner
	}
	if name, nerr := s.sessions.Name(ctx, owner); nerr == nil && name != "" {
		return name
	}
	return hiddenOwner
}

// Text is text run's session wrote as reader reads it, and whether it is
// the line in its place.
func (v *Reads) Text(ctx context.Context, run domain.RunID, text string) (string, bool) {
	if text == "" {
		return text, false
	}
	if line := v.Line(ctx, run); line != "" {
		return line, true
	}
	return text, false
}

// Transcript is the line reader reads in place of run's transcript, "" when
// it reads the transcript (TranscriptsGated).
func (v *Reads) Transcript(ctx context.Context, run domain.RunID) string {
	if !TranscriptsGated {
		return ""
	}
	return v.Line(ctx, run)
}

// Reason is run's status reason as reader reads it: a reason the session
// wrote (SessionReason) is its text.
func (v *Reads) Reason(ctx context.Context, run domain.RunID, reason string, activity domain.RunActivity) (string, bool) {
	if !SessionReason(reason, activity) {
		return reason, false
	}
	return v.Text(ctx, run, reason)
}

// Task is a session's task or purpose as reader reads it: a subsession's
// are the text its parent session gave child.start; a root's, a person's.
func (v *Reads) Task(ctx context.Context, parent domain.RunID, task string) (string, bool) {
	if parent == "" {
		return task, false
	}
	return v.Text(ctx, parent, task)
}

// Title is run's title as reader reads it: a title its agent set reads as
// HiddenTitle, one a person typed (store PersonTitle) as itself.
func (v *Reads) Title(ctx context.Context, run domain.RunID, title string) (string, bool) {
	if title == "" {
		return title, false
	}
	name := v.Name(ctx, run)
	if name == "" {
		return title, false
	}
	if typed, err := v.s.store.PersonTitle(ctx, run, title); err == nil && typed {
		return title, false
	}
	return name, true
}

// Name is what reader reads in place of a name run's session gave itself
// (HiddenTitle), "" when it reads the name.
func (v *Reads) Name(ctx context.Context, run domain.RunID) string {
	if owner := v.owner(ctx, run); owner != "" {
		return fmt.Sprintf(HiddenTitle, owner)
	}
	return ""
}

// WireRun puts in r, in place of each field its session or its parent
// session wrote that reader does not read, the line, and marks the field.
func (v *Reads) WireRun(ctx context.Context, r *protocol.Run) {
	id, parent := domain.RunID(r.ID), domain.RunID(r.ParentRunID)
	r.Reason, r.ReasonRedacted = v.Reason(ctx, id, r.Reason, domain.RunActivity(r.Activity))
	var purpose bool
	r.Task, r.TaskRedacted = v.Task(ctx, parent, r.Task)
	r.ChildPurpose, purpose = v.Task(ctx, parent, r.ChildPurpose)
	r.TaskRedacted = r.TaskRedacted || purpose
	r.Title, r.TitleRedacted = v.Title(ctx, id, r.Title)
}

// WireChild is WireRun on subsession c, whose run is nil while it has
// none: its purpose is its parent's text, its report its own, and its
// error the run's status reason when it is one.
func (v *Reads) WireChild(ctx context.Context, c *protocol.Child, run *domain.Run) {
	id := domain.RunID(c.RunID)
	c.Purpose, c.PurposeRedacted = v.Task(ctx, domain.RunID(c.ParentRunID), c.Purpose)
	if run != nil && c.Error != "" && c.Error == run.Reason {
		c.Error, c.ErrorRedacted = v.Reason(ctx, id, c.Error, run.Activity)
	}
	if c.Report != nil {
		c.Report.Summary, c.Report.SummaryRedacted = v.Text(ctx, id, c.Report.Summary)
	}
}

// WireReport is WireRun on a stored report.
func (v *Reads) WireReport(ctx context.Context, r *protocol.StoredReport) {
	if r.Summary, r.SummaryRedacted = v.Text(ctx, domain.RunID(r.RunID), r.Summary); r.SummaryRedacted {
		r.NextAction, r.Body = "", ""
	}
}

// WireMessage is WireRun on a message: what its sending session wrote, a
// report it forwards or any other mail, notice or provisional report.
func (v *Reads) WireMessage(ctx context.Context, m *protocol.RunMessage) {
	from := domain.RunID(m.FromRunID)
	if m.Kind != protocol.CoordMessageKindReport {
		m.Body, m.SummaryRedacted = v.Text(ctx, from, m.Body)
		return
	}
	if m.Summary, m.SummaryRedacted = v.Text(ctx, from, m.Summary); m.SummaryRedacted {
		m.Body, m.NextAction, m.ReportBody = m.Summary, "", ""
	}
}

// WirePacket is WireRun on an evidence packet of a session whose parent is
// parent: its objective is the session's task, and its next action, facts
// and notes what the session wrote.
func (v *Reads) WirePacket(ctx context.Context, p *protocol.EvidencePacket, parent domain.RunID) {
	p.Objective, _ = v.Task(ctx, parent, p.Objective)
	line := v.Line(ctx, domain.RunID(p.RunID))
	if line == "" {
		return
	}
	if p.NextAction != "" {
		p.NextAction = line
	}
	if p.VerificationNotes != "" {
		p.VerificationNotes = line
	}
	if len(p.UnresolvedFacts) > 0 {
		p.UnresolvedFacts = []string{line}
	}
}

// Inputs is run's pending inputs as reader reads them: a carried session's
// request, whose title names the session, reads as Name.
func (v *Reads) Inputs(ctx context.Context, run domain.RunID, inputs []domain.RunInputRequest) []domain.RunInputRequest {
	name := ""
	for i, in := range inputs {
		if in.SessionID != domain.CarrySessionID || in.Title == "" {
			continue
		}
		if name == "" {
			if name = v.Name(ctx, run); name == "" {
				return inputs
			}
			inputs = slices.Clone(inputs)
		}
		inputs[i].Title = name
	}
	return inputs
}

// DomainRun is WireRun on a run as the server holds it.
func (v *Reads) DomainRun(ctx context.Context, r *domain.Run) {
	r.Reason, _ = v.Reason(ctx, r.ID, r.Reason, r.Activity)
	r.Task, _ = v.Task(ctx, r.ParentRunID, r.Task)
	r.ChildPurpose, _ = v.Task(ctx, r.ParentRunID, r.ChildPurpose)
	r.Title, _ = v.Title(ctx, r.ID, r.Title)
}

// Event is ev as reader reads it: a report or a status reason a carried
// session wrote becomes the line, marked as such, and an activity detail
// its agent wrote the line (Transcript).
func (v *Reads) Event(ctx context.Context, ev events.Event) events.Event {
	switch p := ev.Payload.(type) {
	case events.TimelinePayload:
		if p.Kind != events.TimelineReport {
			return ev
		}
		if line := v.Line(ctx, ev.RunID); line != "" {
			p.Summary, p.NextAction, p.EvidenceRefs, p.SummaryRedacted = line, "", nil, true
			ev.Payload = p
		}
	case events.RunStatusPayload:
		if reason, hidden := v.Reason(ctx, ev.RunID, p.Reason, p.Activity); hidden {
			p.Reason, p.ReasonRedacted = reason, true
			ev.Payload = p
		}
	case events.RunTitlePayload:
		if title, hidden := v.Title(ctx, ev.RunID, p.Title); hidden {
			p.Title, p.TitleRedacted = title, true
			ev.Payload = p
		}
	case events.RunInputPayload:
		p.PendingInputs = v.Inputs(ctx, ev.RunID, p.PendingInputs)
		ev.Payload = p
	case events.AgentEventPayload:
		if p.Detail == "" {
			return ev
		}
		if line := v.Transcript(ctx, ev.RunID); line != "" {
			p.Detail = line
			ev.Payload = p
		}
	}
	return ev
}

// ReadRun is run as member reads it (DomainRun on a copy).
func (s *Service) ReadRun(ctx context.Context, member domain.MemberID, run *domain.Run) domain.Run {
	read := *run
	s.Reads(Viewer{Member: member}).DomainRun(ctx, &read)
	return read
}

// LineFor is the line member reads in place of what run wrote (Line).
func (s *Service) LineFor(ctx context.Context, member domain.MemberID, run domain.RunID) string {
	return s.Reads(Viewer{Member: member}).Line(ctx, run)
}
