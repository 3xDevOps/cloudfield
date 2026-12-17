package sshd

import (
	"context"
	"fmt"
	"slices"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/protocol"
	"github.com/3xDevOps/cloudfield/internal/push"
)

// sessionReasonKinds are the items whose reason carries the session's
// status reason.
var sessionReasonKinds = map[string]bool{
	protocol.AttentionKindDisconnected: true,
	protocol.AttentionKindBlocked:      true,
	protocol.AttentionKindNeedsInput:   true,
	protocol.AttentionKindFailed:       true,
	protocol.AttentionKindEnded:        true,
}

// attentionReads puts in each item, in place of what a carried session
// wrote that member's agent does not read, what it reads: its title as Reads
// reads the run, and the line for a status reason the session wrote, the
// question it asks (hideQuestion) and the label of a default it
// took, and its agent's request: its id and its options' ids as
// Reads.RequestID and Reads.OptionID give them, its title and its
// options' labels, with no form or link. A request the
// server raised for it reads as the server wrote it, a carried session's
// to its person as Name.
func (s *Server) attentionReads(ctx context.Context, member domain.MemberID, lists ...[]protocol.AttentionItem) error {
	reads := s.cfg.Carry.Reads(carryViewer(ctx, member))
	if reads.HidesNothing() {
		return nil
	}
	runs := map[domain.RunID]*domain.Run{}
	for _, items := range lists {
		for i := range items {
			it := &items[i]
			id := domain.RunID(it.RunID)
			run, ok := runs[id]
			if !ok {
				var err error
				if run, err = s.cfg.Store.GetRun(ctx, id); err != nil {
					return fmt.Errorf("read session %s of a Needs you item: %w", id, err)
				}
				runs[id] = run
			}
			read := *run
			reads.DomainRun(ctx, &read)
			it.Title = push.RunTitle(&read)
			line := reads.Line(ctx, id)
			if line == "" {
				continue
			}
			if read.Reason != run.Reason && sessionReasonKinds[it.Kind] {
				it.Reason = line
			}
			if q := it.Question; q != nil {
				hideQuestion(q, line)
				if q.State == protocol.QuestionDefaulted {
					it.Reason = wentAhead + line
				}
			}
			switch r := it.Request; {
			case r == nil:
			case r.Carry:
				r.Title = reads.Name(ctx, id)
			case s.sudoRequest(id, r.ID):
				r.Title = line
			default:
				r.ID = reads.RequestID(id, r.ID)
				r.Title, r.Schema, r.URL = line, nil, ""
				for o := range r.Options {
					r.Options[o].ID, r.Options[o].Label = reads.OptionID(id, r.Options[o].ID), line
				}
			}
		}
	}
	return nil
}

// sudoRequest reports whether request is run's pending sudo request, which
// the server raised.
func (s *Server) sudoRequest(run domain.RunID, request string) bool {
	return slices.ContainsFunc(s.cfg.Runs.PendingInputs(run), func(in domain.RunInputRequest) bool {
		return in.ID == request && in.SessionID == domain.SudoSessionID
	})
}

// hideQuestion puts line in place of q's text and drops what q's session
// chose: its options, its pick and the reason for it, its default and its
// group.
func hideQuestion(q *protocol.AttentionQuestion, line string) {
	q.Text = line
	q.Options, q.Pick, q.Reason, q.Default, q.Group, q.Recommends = nil, "", "", "", nil, ""
}
