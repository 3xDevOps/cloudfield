package sshd

import (
	"context"
	"fmt"
	"slices"
	"strings"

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
// took, and its agent's request: its title and its options' labels, with
// no form or link. A request the server raised for it reads as the server
// wrote it, a carried session's to its person as Name.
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
			case strings.HasPrefix(r.ID, domain.SudoRequestPrefix):
				r.Title = line
			default:
				r.Title, r.Schema, r.URL = line, nil, ""
				for o := range r.Options {
					r.Options[o].Label = line
				}
			}
		}
	}
	return nil
}

// hideQuestion puts line in place of what q's session wrote: its text, its
// group's name and its options' labels, captions and alt text. The reason
// for its pick goes.
func hideQuestion(q *protocol.AttentionQuestion, line string) {
	q.Text, q.Reason = line, ""
	if q.Group != nil && q.Group.Name != "" {
		q.Group = &protocol.QuestionGroup{ID: q.Group.ID, Name: line}
	}
	q.Options = hideOptions(q.Options, line)
}

// hideOptions is options with line in place of each label, caption and alt
// text.
func hideOptions(options []protocol.CoordQuestionOption, line string) []protocol.CoordQuestionOption {
	options = slices.Clone(options)
	for o := range options {
		options[o].Label = line
		pictures := slices.Clone(options[o].Pictures)
		for p := range pictures {
			pictures[p].Caption, pictures[p].Alt = line, line
		}
		options[o].Pictures = pictures
	}
	return options
}
