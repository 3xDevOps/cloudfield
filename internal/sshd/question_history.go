package sshd

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/permissions"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/store"
)

func init() {
	registerGuarded(protocol.MethodQuestionHistory, permissions.View, nil, (*Server).questionHistory)
}

// questionHistory is question.history: the closed questions of the
// caller's sessions, live, ended or archived, in the workspaces the caller
// reaches that have the questions setting on, as attention.list lists the
// open ones, of the sessions the caller reaches in every workspace. Next
// follows the last question read, listed or not, so no page repeats or
// skips one. A caller's agent reads a carried session's title and what it
// asked, in every version, as attentionReads reads them.
func (s *Server) questionHistory(ctx context.Context, member domain.MemberID, raw json.RawMessage) (any, *protocol.Error) {
	p, perr := decodeParams[protocol.QuestionHistoryParams](raw)
	if perr != nil {
		return nil, perr
	}
	limit := cmp.Or(p.Limit, protocol.QuestionHistoryPage)
	if limit < 0 || limit > protocol.QuestionHistoryMaxPage {
		return nil, invalidParams(fmt.Sprintf("limit must be between 0 and %d", protocol.QuestionHistoryMaxPage))
	}
	var before *store.QuestionCursor
	if p.Before != "" {
		at, id, _ := strings.Cut(p.Before, ".")
		closed, err := strconv.ParseInt(at, 10, 64)
		if err != nil || id == "" {
			return nil, invalidParams(fmt.Sprintf("before %q is not a next this server answered", p.Before))
		}
		before = &store.QuestionCursor{ClosedAt: time.Unix(0, closed), ID: id}
	}
	questions, ok := s.cfg.Store.(store.QuestionStore)
	if !ok {
		return nil, &protocol.Error{Code: protocol.CodeUnavailable, Message: protocol.MethodQuestionHistory + ": this server keeps no questions"}
	}
	actor, err := resolveActor(ctx, s.cfg.Store, member)
	if err != nil {
		return nil, rpcError(err)
	}
	var workspaces []*domain.Workspace
	if p.WorkspaceID != "" {
		if !actor.Reaches(domain.WorkspaceID(p.WorkspaceID)) {
			return nil, rpcError(permissions.ErrNoAccess)
		}
		ws, getErr := s.cfg.Store.GetWorkspace(ctx, domain.WorkspaceID(p.WorkspaceID))
		if getErr != nil {
			return nil, rpcError(getErr)
		}
		workspaces = []*domain.Workspace{ws}
	} else if workspaces, err = s.reachableWorkspaces(ctx, actor); err != nil {
		return nil, rpcError(err)
	}
	var on []domain.WorkspaceID
	for _, ws := range workspaces {
		if ws.Questions {
			on = append(on, ws.ID)
		}
	}
	page, err := questions.ClosedQuestionsOwnedBy(ctx, member, on, before, limit+1)
	if err != nil {
		return nil, rpcError(err)
	}
	result := protocol.QuestionHistoryResult{Items: []protocol.QuestionHistoryItem{}}
	if len(page) > limit {
		page = page[:limit]
		last := page[limit-1]
		result.Next = strconv.FormatInt(last.ClosedAt.UnixNano(), 10) + "." + last.ID
	}
	ids := make([]domain.RunID, len(page))
	for i, q := range page {
		ids[i] = q.RunID
	}
	runs, err := s.cfg.Store.ListRunsByID(ctx, ids)
	if err != nil {
		return nil, rpcError(err)
	}
	byID := make(map[domain.RunID]*domain.Run, len(runs))
	for _, run := range runs {
		byID[run.ID] = run
	}
	var replaced []string
	for _, q := range page {
		if q.Version > 1 {
			replaced = append(replaced, q.ID)
		}
	}
	versions, err := questions.QuestionVersions(ctx, replaced)
	if err != nil {
		return nil, rpcError(err)
	}
	expired := map[string]bool{}
	reads := s.cfg.Carry.Reads(carryViewer(ctx, member))
	for _, q := range page {
		run := byID[q.RunID]
		if run == nil || !reachesRun(actor, run) {
			continue
		}
		if err = s.markExpiredPictures(ctx, q, q.Options, expired); err != nil {
			return nil, rpcError(err)
		}
		if err = s.assistantPictures(ctx, q, q.Options); err != nil {
			return nil, rpcError(err)
		}
		for _, v := range versions[q.ID] {
			if err = s.markExpiredPictures(ctx, q, v.Options, expired); err != nil {
				return nil, rpcError(err)
			}
			if err = s.assistantPictures(ctx, q, v.Options); err != nil {
				return nil, rpcError(err)
			}
		}
		read := *run
		reads.DomainRun(ctx, &read)
		ask := askItem(&read, q, false, false)
		line := reads.Line(ctx, run.ID)
		if line != "" {
			hideQuestion(ask.Question, line)
		}
		item := protocol.QuestionHistoryItem{
			RunID: ask.RunID, WorkspaceID: ask.WorkspaceID, Title: ask.Title, Harness: ask.Harness,
			AskedAt: since(&q.CreatedAt), ClosedAt: since(q.ClosedAt), Question: *ask.Question,
			AnsweredBy: string(q.AnsweredBy), AnsweredThrough: q.AnsweredThrough,
			AnswerKind: q.AnswerKind, AnswerVersion: q.AnswerVersion,
			AnswerCheckout: q.AnswerCheckout, AnswerCheckoutDirty: q.AnswerCheckoutDirty, PicturesOutOfDate: q.AnswerOutOfDate,
			AnswerCheckoutObservedAt: since(q.AnswerCheckoutObservedAt),
		}
		switch {
		case q.AnswerKind == protocol.AnswerKindWords:
			item.AnswerText = q.AnswerWords
		case q.AnswerKind != "":
			item.AnswerOption = q.AnswerOption
		case q.Label(q.Answer) != "":
			item.AnswerOption = q.Answer
		default:
			item.AnswerText = q.Answer
		}
		if line != "" {
			item.AnswerOption = ""
		}
		for _, v := range versions[q.ID] {
			if v.Version >= q.Version {
				continue
			}
			earlier := protocol.QuestionVersion{Version: v.Version, AskedAt: since(&v.CreatedAt),
				Options: attentionOptions(v.Options), Pick: v.Pick, Reason: v.Reason}
			if line != "" {
				earlier.Options, earlier.Pick, earlier.Reason = nil, "", ""
			}
			item.Earlier = append(item.Earlier, earlier)
		}
		result.Items = append(result.Items, item)
	}
	return result, nil
}
