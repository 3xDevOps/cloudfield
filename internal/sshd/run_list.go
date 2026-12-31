package sshd

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/store"
)

func (s *Server) runList(ctx context.Context, member domain.MemberID, params json.RawMessage) (any, *protocol.Error) {
	p, perr := decodeParams[protocol.RunListParams](params)
	if perr != nil {
		return nil, perr
	}
	actor, err := resolveActor(ctx, s.cfg.Store, member)
	if err != nil {
		return nil, rpcError(err)
	}
	reach, err := s.reachableIDs(ctx, actor)
	if err != nil {
		return nil, rpcError(err)
	}
	var runs []*domain.Run
	var history []protocol.RunHistory
	var older *store.RunCursor
	switch {
	case len(p.IDs) > protocol.RunListPage || len(p.Parents) > protocol.RunListPage:
		return nil, invalidParams(fmt.Sprintf("ids and parents take at most %d sessions", protocol.RunListPage))
	case len(p.IDs) > 0:
		runs, err = s.cfg.Store.ListRunsByID(ctx, runIDs(p.IDs))
	case len(p.Parents) > 1 && p.Before != "":
		return nil, invalidParams("before continues one parent's finished subsessions: parents takes one session with it")
	case len(p.Parents) > 0:
		var before *store.RunCursor
		if before, err = runCursor(p.Before); err != nil {
			break
		}
		if runs, err = s.cfg.Store.ListRunsByID(ctx, runIDs(p.Parents)); err != nil {
			break
		}
		var page []*domain.Run
		page, older, err = s.cfg.Store.ListSubsessions(ctx, runIDs(p.Parents), reach, before, protocol.RunListPage)
		runs = append(runs, page...)
	case p.Before != "" && p.WorkspaceID == "":
		return nil, invalidParams("before continues one workspace's finished sessions: workspace_id is required")
	case p.Any && (p.WorkspaceID == "" || actor.Reaches(domain.WorkspaceID(p.WorkspaceID))):
		words := strings.Fields(p.Query)
		slices.Sort(words)
		runs, err = s.cfg.Store.SearchRuns(ctx, store.RunFilter{Workspace: domain.WorkspaceID(p.WorkspaceID), Reach: reach, Member: domain.MemberID(p.MemberID), Searcher: carrySearcher(ctx, member)},
			slices.Compact(words), protocol.RunListPage)
	case p.WorkspaceID == "" || actor.Reaches(domain.WorkspaceID(p.WorkspaceID)):
		runs, history, err = s.listRuns(ctx, reach, member, p)
	}
	if err == nil && p.Ancestors {
		var above []*domain.Run
		ids := make([]domain.RunID, len(runs))
		for i, r := range runs {
			ids[i] = r.ID
		}
		above, err = s.cfg.Store.ListAncestors(ctx, ids, reach)
		runs = append(runs, above...)
	}
	if err != nil {
		return nil, rpcError(err)
	}
	out := make([]protocol.Run, 0, len(runs))
	reads := s.cfg.Carry.Reads(carryViewer(ctx, member))
	listed := make([]*domain.Run, 0, len(runs))
	// A finished session that is still current is also on its page.
	seen := make(map[domain.RunID]struct{}, len(runs))
	for _, r := range runs {
		if _, dup := seen[r.ID]; dup || !reachesRun(actor, r) {
			continue
		}
		seen[r.ID] = struct{}{}
		row := s.runSnapshot(ctx, member, r)
		if p.IncludeReports {
			report, err := s.cfg.Store.LatestReportOfAnyOutcome(ctx, r.ID)
			if err != nil && !errors.Is(err, store.ErrNotFound) {
				return nil, rpcError(err)
			}
			summary, redacted := reads.Text(ctx, r.ID, report.Summary)
			row.LatestReport = &protocol.RunReportSummary{Outcome: report.Outcome, Summary: summary, SummaryRedacted: redacted}
		}
		if len(row.Task) > protocol.RunListTaskBytes {
			row.TaskBytes = len(row.Task)
			row.Task = strings.ToValidUTF8(row.Task[:protocol.RunListTaskBytes], "")
		}
		out = append(out, row)
		listed = append(listed, r)
	}
	below, err := s.cfg.Store.CountSubsessions(ctx, slices.Collect(maps.Keys(seen)), reach)
	if err != nil {
		return nil, rpcError(err)
	}
	for i := range out {
		c, has := below[listed[i].ID]
		if !has {
			continue
		}
		out[i].Subsessions = &protocol.RunSubsessions{Finished: c.Finished, Failed: c.Failed}
		if older != nil && slices.Contains(p.Parents, out[i].ID) {
			out[i].Subsessions.NextBefore = cursorText(older)
		}
	}
	if err := s.fillWaitConditions(ctx, member, listed, out); err != nil {
		return nil, rpcError(err)
	}
	return protocol.RunListResult{Runs: out, History: history}, nil
}

func runIDs(ids []string) []domain.RunID {
	out := make([]domain.RunID, len(ids))
	for i, id := range ids {
		out[i] = domain.RunID(id)
	}
	return out
}

// failedCursor starts the next_before of a page that ended among the
// sessions a list shows first because they failed.
const failedCursor = "failed."

func cursorText(c *store.RunCursor) string {
	text := strconv.FormatInt(c.At.UnixNano(), 10) + "." + string(c.ID)
	if c.Failed {
		return failedCursor + text
	}
	return text
}

// runCursor reads a next_before this server answered; empty is no cursor.
func runCursor(text string) (*store.RunCursor, error) {
	if text == "" {
		return nil, nil
	}
	rest, failed := strings.CutPrefix(text, failedCursor)
	at, id, _ := strings.Cut(rest, ".")
	ended, err := strconv.ParseInt(at, 10, 64)
	if err != nil || id == "" {
		return nil, fmt.Errorf("%w: before %q is not a next_before this server answered", store.ErrInvalidCursor, text)
	}
	return &store.RunCursor{Failed: failed, At: time.Unix(0, ended), ID: domain.RunID(id)}, nil
}

// listRuns reads what run.list answers for a listing: the current sessions
// the params keep, then one page of the finished ones with what is left
// behind it in each workspace. The first is bounded by what is open,
// awaits a review or keeps a container, the second by RunListPage, so
// neither grows with the sessions ever run or the workspaces they ran in.
func (s *Server) listRuns(ctx context.Context, reach []domain.WorkspaceID, member domain.MemberID, p protocol.RunListParams) ([]*domain.Run, []protocol.RunHistory, error) {
	filter := store.RunFilter{Workspace: domain.WorkspaceID(p.WorkspaceID), Reach: reach, Member: domain.MemberID(p.MemberID), Query: p.Query, TopLevel: p.TopLevel, Searcher: carrySearcher(ctx, member)}
	var runs []*domain.Run
	if !p.Archived && p.Before == "" {
		var kept []domain.RunID
		var err error
		if !p.ActiveOnly {
			if kept, err = s.cfg.Runs.Owned(); err != nil {
				return nil, nil, err
			}
		}
		if runs, err = s.cfg.Store.ListCurrentRuns(ctx, filter, p.ActiveOnly, kept); err != nil {
			return nil, nil, err
		}
	}
	if p.ActiveOnly {
		return runs, nil, nil
	}
	before, err := runCursor(p.Before)
	if err != nil {
		return nil, nil, err
	}
	finished, err := s.cfg.Store.ListFinishedRuns(ctx, filter, p.Archived, before, protocol.RunListPage)
	if err != nil {
		return nil, nil, err
	}
	// A workspace asked for by name answers its history even when nothing
	// is left in it, so a client paging through it learns that it ended.
	workspaces := []domain.WorkspaceID{filter.Workspace}
	if filter.Workspace == "" {
		workspaces = slices.Sorted(maps.Keys(finished.Counts))
	}
	history := make([]protocol.RunHistory, 0, len(workspaces))
	for _, id := range workspaces {
		c := finished.Counts[id]
		mine := c.Owners[member]
		h := protocol.RunHistory{
			WorkspaceID: string(id), Finished: c.Finished, FinishedMine: mine.Finished, Archived: c.Archived, ArchivedMine: mine.Archived,
			Failed: c.Failed, FailedMine: mine.Failed, ArchivedFailed: c.ArchivedFailed, ArchivedFailedMine: mine.ArchivedFailed,
			Owners: make([]protocol.RunOwnerCounts, 0, len(c.Owners)),
		}
		for _, owner := range slices.Sorted(maps.Keys(c.Owners)) {
			o := c.Owners[owner]
			h.Owners = append(h.Owners, protocol.RunOwnerCounts{MemberID: string(owner), Finished: o.Finished, Archived: o.Archived, Failed: o.Failed, ArchivedFailed: o.ArchivedFailed})
		}
		// Every session of the workspace past the page follows the page's
		// last one, so one cursor continues each of them.
		if c.Older {
			h.NextBefore = cursorText(finished.Next)
		}
		history = append(history, h)
	}
	return append(runs, finished.Page...), history, nil
}
