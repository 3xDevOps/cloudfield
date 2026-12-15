package sshd

import (
	"context"
	"fmt"
	"strings"

	"github.com/3xDevOps/cloudfield/internal/carry"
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
// wrote that member does not read, what they read: its title as Reads
// reads the run, and the line for a status reason the session wrote, the
// question it asks with its options' labels and the label of a default it
// took, and its agent's request: its title and its options' labels, with
// no form or link. A request the server raised for it reads as the server
// wrote it, a carried session's to its person as Name.
func (s *Server) attentionReads(ctx context.Context, member domain.MemberID, lists ...[]protocol.AttentionItem) error {
	if s.cfg.Carry == nil {
		return nil
	}
	reads := s.cfg.Carry.Reads(carry.Viewer{Member: member})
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
				q.Text, q.Reason = line, ""
				for o := range q.Options {
					q.Options[o].Label = line
				}
				if q.State == protocol.QuestionDefaulted {
					it.Reason = wentAhead + line
				}
			}
			switch r := it.Request; {
			case r == nil:
			case r.Carry:
				r.Title = reads.Name(ctx, id)
			case !strings.HasPrefix(r.ID, domain.SudoRequestPrefix):
				r.Title, r.Schema, r.URL = line, nil, ""
				for o := range r.Options {
					r.Options[o].Label = line
				}
			}
		}
	}
	return nil
}
