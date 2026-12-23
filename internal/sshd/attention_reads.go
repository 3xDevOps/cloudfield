package sshd

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	acp "github.com/coder/acp-go-sdk"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/protocol"
	"github.com/3xDevOps/cloudfield/internal/push"
	"github.com/3xDevOps/cloudfield/internal/store"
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

// toolKinds and optionKinds are the kinds ACP defines of a tool call and of
// a permission option.
var (
	toolKinds = []acp.ToolKind{acp.ToolKindRead, acp.ToolKindEdit, acp.ToolKindDelete, acp.ToolKindMove, acp.ToolKindSearch,
		acp.ToolKindExecute, acp.ToolKindThink, acp.ToolKindFetch, acp.ToolKindSwitchMode, acp.ToolKindOther}
	optionKinds = []acp.PermissionOptionKind{acp.PermissionOptionKindAllowOnce, acp.PermissionOptionKindAllowAlways,
		acp.PermissionOptionKindRejectOnce, acp.PermissionOptionKindRejectAlways}
)

// knownKind is kind when known holds it, else "".
func knownKind[K ~string](kind string, known []K) string {
	if slices.Contains(known, K(kind)) {
		return kind
	}
	return ""
}

// attentionReads puts in each item, in place of what a carried session
// wrote that member's agent does not read, what it reads: its title as Reads
// reads the run, and the line for a status reason the session wrote, the
// reason of its refused checkout or of its own kept one (keptForBranch), the
// words of an ended item with no branch where Reads gives none, why a
// conversation item's is not open as Reads.ConversationError gives it, the
// question it asks (hideQuestion) and the label of a default it
// took, and its agent's request: its id and its options' ids as
// Reads.RequestID and Reads.OptionID give them, its title and its
// options' labels, with no form or link, and its tool kind and its options'
// kinds where ACP defines them (knownKind). A request the
// server raised for it reads as the server wrote it, a carried session's
// to its person as Name. An entry of Kept reads by its own session: its
// title as an item's, its branch as Reads.Head and its reason as Reads.Text
// read them; one whose session is deleted since the item was built is left
// out. built holds, by id, the runs the items were built from: an item's
// reason reads by that run, or by the stored one where built holds none,
// and its title by the stored one.
func (s *Server) attentionReads(ctx context.Context, member domain.MemberID, built map[domain.RunID]*domain.Run, lists ...[]protocol.AttentionItem) error {
	reads := s.cfg.Carry.Reads(carryViewer(ctx, member))
	if reads.HidesNothing() {
		return nil
	}
	runs := map[domain.RunID]*domain.Run{}
	get := func(id domain.RunID) (*domain.Run, error) {
		if run, ok := runs[id]; ok {
			return run, nil
		}
		run, err := s.cfg.Store.GetRun(ctx, id)
		if err != nil {
			return nil, fmt.Errorf("read session %s of a Needs you item: %w", id, err)
		}
		runs[id] = run
		return run, nil
	}
	for _, items := range lists {
		for i := range items {
			it := &items[i]
			id := domain.RunID(it.RunID)
			// Check, after the line is read, that the session still exists
			// before using its saved status.
			line := reads.Line(ctx, id)
			stored, err := get(id)
			if err != nil {
				return err
			}
			titled := *stored
			reads.DomainRun(ctx, &titled)
			it.Title = push.RunTitle(&titled)
			kept := it.Kept[:0]
			for _, k := range it.Kept {
				// Asked before the run is read, as for the item.
				reads.Line(ctx, domain.RunID(k.RunID))
				of, getErr := get(domain.RunID(k.RunID))
				if errors.Is(getErr, store.ErrNotFound) {
					continue
				}
				if getErr != nil {
					return getErr
				}
				readOf := *of
				reads.DomainRun(ctx, &readOf)
				k.Title, k.Branch = push.RunTitle(&readOf), reads.Head(ctx, of, k.Branch)
				k.Reason, _ = reads.Text(ctx, of.ID, k.Reason)
				kept = append(kept, k)
			}
			it.Kept = kept
			if line == "" {
				continue
			}
			run := cmp.Or(built[id], stored)
			read := *run
			reads.DomainRun(ctx, &read)
			if read.Reason != run.Reason && sessionReasonKinds[it.Kind] {
				it.Reason = line
			}
			if it.Kind == protocol.AttentionKindEnded && read.Branch == "" && strings.HasSuffix(it.Reason, continueBranch) {
				it.Reason = endedLead(&read) + unmergedWork + continueBranch
			}
			if it.Kind == protocol.AttentionKindCheckoutRefused || it.Kind == protocol.AttentionKindCheckoutKept && strings.HasPrefix(it.Reason, keptForBranch) {
				it.Reason = line
			}
			if it.Kind == protocol.AttentionKindConversation {
				lead, why, _ := strings.Cut(it.Reason, ": ")
				it.Reason = lead + ": " + reads.ConversationError(ctx, id, why)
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
				r.ToolKind = knownKind(r.ToolKind, toolKinds)
				for i := range r.Options {
					o := &r.Options[i]
					o.ID, o.Label, o.Kind = reads.OptionID(id, o.ID), line, knownKind(o.Kind, optionKinds)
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
