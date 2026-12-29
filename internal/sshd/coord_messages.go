package sshd

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/carry"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/permissions"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/store"
)

func init() {
	registerGuarded(protocol.MethodCoordMessagesList, permissions.View, coordMessagesTarget, (*Server).coordMessagesList)
	registerGuarded(protocol.MethodRunReportGet, permissions.View, runTarget, (*Server).runReportGet)
}

// runReportGet answers a report of another session exactly as one that
// does not exist: the one lookup is by session and id together.
func (s *Server) runReportGet(ctx context.Context, member domain.MemberID, raw json.RawMessage) (any, *protocol.Error) {
	p, perr := decodeParams[protocol.RunReportGetParams](raw)
	if perr != nil {
		return nil, perr
	}
	if p.ReportID == "" {
		return nil, invalidParams("report_id is required")
	}
	report, err := s.cfg.Store.GetRunCoordReport(ctx, domain.RunID(p.RunID), p.ReportID)
	if errors.Is(err, store.ErrNotFound) {
		return nil, &protocol.Error{Code: protocol.CodeNotFound, Message: fmt.Sprintf("session %s has no report with that id", p.RunID)}
	}
	if err != nil {
		return nil, rpcError(err)
	}
	out := protocol.StoredReport{
		ID: report.ID, RunID: string(report.RunID), Outcome: string(report.Outcome), Summary: report.Summary,
		NextAction: report.NextAction, Body: report.Body, CreatedAt: report.CreatedAt.UTC().Format(time.RFC3339Nano),
	}
	s.cfg.Carry.Reads(carryViewer(ctx, member)).WireReport(ctx, &out)
	return protocol.RunReportGetResult{Report: out}, nil
}

func coordMessagesTarget(s *Server, ctx context.Context, raw json.RawMessage) (permissions.Target, *protocol.Error) {
	var p protocol.CoordMessagesListParams
	if err := json.Unmarshal(raw, &p); err != nil {
		return permissions.Target{}, invalidParams("invalid params: " + err.Error())
	}
	if p.WorkspaceID == "" {
		return permissions.Target{}, invalidParams("workspace_id is required")
	}
	if _, err := s.cfg.Store.GetWorkspace(ctx, domain.WorkspaceID(p.WorkspaceID)); err != nil {
		return permissions.Target{}, rpcError(err)
	}
	return permissions.Target{Workspace: domain.WorkspaceID(p.WorkspaceID)}, nil
}

func (s *Server) coordMessagesList(ctx context.Context, member domain.MemberID, raw json.RawMessage) (any, *protocol.Error) {
	p, perr := decodeParams[protocol.CoordMessagesListParams](raw)
	if perr != nil {
		return nil, perr
	}
	if perr := validateCollaborationPage(p.Before, p.Limit); perr != nil {
		return nil, perr
	}
	actor, err := resolveActor(ctx, s.cfg.Store, member)
	if err != nil {
		return nil, rpcError(err)
	}
	runs := newRunScopes(s.cfg.Store)
	var (
		visible func(protocol.WaitCondition, domain.MemberID) bool
		hideErr error
	)
	page, err := s.cfg.Store.ListRunMessages(ctx, store.RunMessageFilter{
		WorkspaceID:   domain.WorkspaceID(p.WorkspaceID),
		RunID:         domain.RunID(p.RunID),
		CorrelationID: p.CorrelationID,
		ReportBodies:  p.ReportBodies,
		Before:        p.Before,
		Limit:         p.Limit,
		Shows: func(m *store.ListedRunMessage) bool {
			if hideErr != nil || !runs.reaches(ctx, actor, m.FromRun) || !runs.reaches(ctx, actor, m.ToRun) {
				return false
			}
			if !waitWake(m) {
				return true
			}
			var (
				wait   protocol.WaitCondition
				waiter domain.MemberID
				ok     bool
			)
			wait, _, waiter, ok, hideErr = s.storedWait(ctx, m.CorrelationID)
			if watches, has := s.cfg.Store.(store.WatchStore); hideErr == nil && !ok && has {
				// A relay's wake is correlated with its watch, not a wait.
				var w *store.Watch
				switch w, hideErr = watches.GetWatch(ctx, m.CorrelationID); {
				case errors.Is(hideErr, store.ErrNotFound):
					hideErr = nil
				case hideErr == nil:
					wait, waiter, ok = protocol.WaitCondition{ID: w.ID, Repo: w.Repo, RunID: string(w.RunID)}, w.MemberID, true
				}
			}
			if hideErr != nil {
				return false
			}
			if !ok {
				// With its wait or watch gone, what the wake was about
				// is unknown: only its session's owner reads it.
				if actor.Role == domain.RoleSuperAdmin {
					return true
				}
				run, runErr := s.cfg.Store.GetRun(ctx, m.ToRun)
				if runErr != nil && !errors.Is(runErr, store.ErrNotFound) {
					hideErr = runErr
				}
				return runErr == nil && run.MemberID == actor.ID
			}
			if wait.RunID != "" && !runs.reaches(ctx, actor, domain.RunID(wait.RunID)) {
				return false
			}
			if visible == nil {
				if visible, hideErr = s.waitVisibility(ctx, actor, true); hideErr != nil {
					return false
				}
			}
			return visible(wait, waiter)
		},
	})
	if err == nil {
		err = hideErr
	}
	if err != nil {
		return nil, rpcError(err)
	}
	reads := s.cfg.Carry.Reads(carryViewer(ctx, member))
	if err := s.redactWaitWakes(ctx, member, reads, page.Items); err != nil {
		return nil, rpcError(err)
	}
	out := protocol.CoordMessagesPageFromStore(page)
	for i := range out.Messages {
		reads.WireMessage(ctx, &out.Messages[i])
	}
	return out, nil
}

// waitWake reports whether m is a wait's wake: a session's message to
// itself, correlated with the wait.
func waitWake(m *store.ListedRunMessage) bool {
	return m.FromRun == m.ToRun && strings.HasPrefix(m.CorrelationID, "wat-")
}

// redactWaitWakes cuts a wait's wake, a session's message to itself, to
// its first line for members who do not read that session's wait details:
// the rest holds what the owner's GitHub login or another agent returned.
// An admin who does read them gets it without the session's other
// conditions, as the message was judged visible by its own alone, and so
// does an agent that does not read the session's text, and an owner the
// session was handed to since.
func (s *Server) redactWaitWakes(ctx context.Context, member domain.MemberID, reads *carry.Reads, items []*store.ListedRunMessage) error {
	type access struct{ full, owner, held bool }
	sees := map[domain.RunID]access{}
	actor, err := resolveActor(ctx, s.cfg.Store, member)
	if err != nil {
		return err
	}
	for _, m := range items {
		if !waitWake(m) {
			continue
		}
		may, ok := sees[m.ToRun]
		if !ok {
			run, runErr := s.cfg.Store.GetRun(ctx, m.ToRun)
			if runErr != nil {
				return runErr
			}
			may = access{full: s.seesWaitDetails(ctx, member, run), owner: run.MemberID == member,
				held: (run.MemberID == member || actor.Role == domain.RoleSuperAdmin) && reads.Line(ctx, m.ToRun) == ""}
			sees[m.ToRun] = may
		}
		if !may.full {
			m.Body, _, _ = strings.Cut(m.Body, "\n")
		}
		held := may.held
		if held && may.owner && actor.Role != domain.RoleSuperAdmin {
			handed, handedErr := s.cfg.Store.RunHandedOffSince(ctx, m.ToRun, m.CreatedAt)
			if handedErr != nil {
				return handedErr
			}
			held = !handed
		}
		if !held {
			m.Body, _, _ = strings.Cut(m.Body, "\n"+domain.WaitNoticeHeld)
		}
	}
	return nil
}
