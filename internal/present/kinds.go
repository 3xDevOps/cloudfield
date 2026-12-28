package present

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/cloudfield-ai/cloudfield/internal/assistant/tools"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/store"
)

// checked is a recommend, order or open request that passed its kind's
// checks: the screen it draws and the question a recommend names.
type checked struct {
	screen   protocol.Screen
	question string
}

// limit is the kind limit a body breaks, as a stored refusal names it, or
// none.
func limit(kind string, raw json.RawMessage) (name, refusal string) {
	switch kind {
	case protocol.PresentOrder:
		var b struct {
			Items []json.RawMessage `json:"items"`
		}
		if json.Unmarshal(raw, &b) == nil && len(b.Items) > protocol.PresentMaxOrderItems {
			return protocol.PresentLimitOrderItems, fmt.Sprintf("present: an order lists at most %d questions; this one lists %d",
				protocol.PresentMaxOrderItems, len(b.Items))
		}
	case protocol.PresentOpen:
		var b struct {
			Label string `json:"label"`
		}
		if json.Unmarshal(raw, &b) == nil && len(b.Label) > protocol.PresentMaxLabelBytes {
			return protocol.PresentLimitLabelBytes, fmt.Sprintf("present: a label is at most %d bytes; this one is %d",
				protocol.PresentMaxLabelBytes, len(b.Label))
		}
	}
	return "", ""
}

// check runs a recommend, order or open request's checks through the
// member's own caller. Nothing it refuses is stored.
func check(ctx context.Context, c tools.Caller, p protocol.PresentParams) (checked, *protocol.Error) {
	switch p.Kind {
	case protocol.PresentRecommend:
		return checkRecommend(ctx, c, p)
	case protocol.PresentOrder:
		return checkOrder(ctx, c, p)
	default:
		return checkOpen(ctx, c, p)
	}
}

func body[T any](raw json.RawMessage) (T, *protocol.Error) {
	var b T
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&b); err != nil {
		if field, ok := strings.CutPrefix(err.Error(), "json: unknown field "); ok {
			return b, refuse(protocol.CodeInvalidParams, "invalid params: body: unknown field %s", strings.Trim(field, `"`))
		}
		return b, refuse(protocol.CodeInvalidParams, "invalid params: body: %v", err)
	}
	return b, nil
}

// asks are the questions attention.list lists for the member in one
// workspace: the open ones and those that took their default.
type asks struct {
	open, optional, defaulted []protocol.AttentionItem
}

func listAsks(ctx context.Context, c tools.Caller, workspace string) (asks, *protocol.Error) {
	params, _ := json.Marshal(protocol.AttentionListParams{WorkspaceID: workspace})
	raw, perr := c.Call(ctx, protocol.MethodAttentionList, params)
	if perr != nil {
		return asks{}, perr
	}
	var got protocol.AttentionListResult
	if err := json.Unmarshal(raw, &got); err != nil {
		return asks{}, internal(err)
	}
	return asks{open: got.Items, optional: got.Optional, defaulted: got.Defaulted}, nil
}

func find(items []protocol.AttentionItem, id string) (protocol.AttentionItem, bool) {
	i := slices.IndexFunc(items, func(it protocol.AttentionItem) bool {
		return it.Kind == protocol.AttentionKindAsk && it.Question != nil && it.Question.ID == id
	})
	if i < 0 {
		return protocol.AttentionItem{}, false
	}
	return items[i], true
}

func (a asks) findOpen(id string) (protocol.AttentionItem, bool) {
	if it, ok := find(a.open, id); ok {
		return it, true
	}
	return find(a.optional, id)
}

// openAt is question id as listed for the member, only while it is open,
// the member may answer it and it is at version. A question the member is
// not asked reads as missing.
func (a asks) openAt(id string, version int) (protocol.AttentionItem, *protocol.Error) {
	it, ok := a.findOpen(id)
	if !ok {
		if _, late := find(a.defaulted, id); late {
			return it, refuse(protocol.CodeConflict, "present: question %s is no longer open", id)
		}
		return it, refuse(protocol.CodeNotFound, "present: question %s not found", id)
	}
	if it.Question.State != protocol.QuestionOpen || !it.Question.Answers {
		return it, refuse(protocol.CodeConflict, "present: question %s is no longer open", id)
	}
	if it.Question.Version != version {
		return it, refuse(protocol.CodeConflict, "present: question %s is at version %d now; read it again and send that version", id, it.Question.Version)
	}
	return it, nil
}

func checkRecommend(ctx context.Context, c tools.Caller, p protocol.PresentParams) (checked, *protocol.Error) {
	if p.Reason == "" {
		return checked{}, refuse(protocol.CodeInvalidParams, "present: a recommend needs a reason")
	}
	b, perr := body[protocol.PresentRecommendBody](p.Body)
	if perr != nil {
		return checked{}, perr
	}
	a, perr := listAsks(ctx, c, p.Subject.Workspace)
	if perr != nil {
		return checked{}, perr
	}
	it, perr := a.openAt(b.Question, b.Version)
	if perr != nil {
		return checked{}, perr
	}
	if it.RunID == "" {
		return checked{}, refuse(protocol.CodeInvalidParams, "present: question %s is a proposal; recommend only a session's question", b.Question)
	}
	ids := []string{}
	for _, o := range it.Question.Options {
		ids = append(ids, o.ID)
	}
	if b.Option != protocol.PresentNone && !slices.Contains(ids, b.Option) {
		return checked{}, refuse(protocol.CodeInvalidParams, "present: option must be one of %s or none; got %q", strings.Join(ids, ", "), b.Option)
	}
	return checked{question: b.Question, screen: protocol.Screen{Kind: protocol.PresentRecommend,
		QuestionIDs: []string{b.Question}, Option: b.Option, Version: b.Version}}, nil
}

func checkOrder(ctx context.Context, c tools.Caller, p protocol.PresentParams) (checked, *protocol.Error) {
	b, perr := body[protocol.PresentOrderBody](p.Body)
	if perr != nil {
		return checked{}, perr
	}
	if len(b.Items) == 0 {
		return checked{}, refuse(protocol.CodeInvalidParams, "present: an order lists at least one question")
	}
	a, perr := listAsks(ctx, c, p.Subject.Workspace)
	if perr != nil {
		return checked{}, perr
	}
	sc := protocol.Screen{Kind: protocol.PresentOrder}
	for _, item := range b.Items {
		if slices.Contains(sc.QuestionIDs, item.Question) {
			return checked{}, refuse(protocol.CodeInvalidParams, "present: question %s is listed twice", item.Question)
		}
		if strings.TrimSpace(item.Line) == "" {
			return checked{}, refuse(protocol.CodeInvalidParams, "present: question %s needs a line", item.Question)
		}
		if !utf8.ValidString(item.Line) {
			return checked{}, refuse(protocol.CodeInvalidParams, "present: line must be valid UTF-8")
		}
		if _, perr := a.openAt(item.Question, item.Version); perr != nil {
			return checked{}, perr
		}
		sc.QuestionIDs, sc.Lines = append(sc.QuestionIDs, item.Question), append(sc.Lines, item.Line)
	}
	return checked{screen: sc}, nil
}

func checkOpen(ctx context.Context, c tools.Caller, p protocol.PresentParams) (checked, *protocol.Error) {
	b, perr := body[protocol.PresentOpenBody](p.Body)
	if perr != nil {
		return checked{}, perr
	}
	if !utf8.ValidString(b.Label) || strings.ContainsAny(b.Label, "\r\n") {
		return checked{}, refuse(protocol.CodeInvalidParams, "present: label must be valid UTF-8 on one line")
	}
	t := b.Target
	sc := protocol.Screen{Kind: protocol.PresentOpen, Label: b.Label}
	switch t.Kind {
	case protocol.TargetSession:
		if t.View != "" && !slices.Contains(protocol.PresentViews, t.View) {
			return checked{}, refuse(protocol.CodeInvalidParams, "present: view must be one of %s", strings.Join(protocol.PresentViews, ", "))
		}
		if perr := reachRun(ctx, c, t.Run); perr != nil {
			return checked{}, perr
		}
		sc.Target = &protocol.PresentTarget{Kind: t.Kind, Run: t.Run, View: t.View}
	case protocol.TargetPR:
		if perr := reachRun(ctx, c, t.Run); perr != nil {
			return checked{}, perr
		}
		params, _ := json.Marshal(protocol.RunPRStatusParams{RunID: t.Run})
		raw, perr := c.Call(ctx, protocol.MethodRunPRStatus, params)
		if perr != nil {
			return checked{}, notFound(perr, "target.run", t.Run)
		}
		var got protocol.RunPRStatusResult
		if err := json.Unmarshal(raw, &got); err != nil {
			return checked{}, internal(err)
		}
		if got.PullRequest == nil || got.PullRequest.URL == "" {
			return checked{}, refuse(protocol.CodeNotFound, "present: session %s has no pull request", t.Run)
		}
		sc.Target, sc.URL = &protocol.PresentTarget{Kind: t.Kind, Run: t.Run}, got.PullRequest.URL
	case protocol.TargetPage:
		if !slices.Contains(protocol.PresentPages, t.Page) {
			return checked{}, refuse(protocol.CodeInvalidParams, "present: page must be one of %s", strings.Join(protocol.PresentPages, ", "))
		}
		target := &protocol.PresentTarget{Kind: t.Kind, Page: t.Page}
		if t.Page == "workspace" {
			ws, _ := json.Marshal(protocol.WorkspaceGetParams{WorkspaceID: t.Workspace})
			if t.Workspace == "" {
				return checked{}, refuse(protocol.CodeInvalidParams, "present: the workspace page needs target.workspace")
			}
			if _, perr := c.Call(ctx, protocol.MethodWorkspaceGet, ws); perr != nil {
				return checked{}, notFound(perr, "target.workspace", t.Workspace)
			}
			target.Workspace = t.Workspace
		}
		sc.Target = target
	case protocol.TargetQuestion:
		a, perr := listAsks(ctx, c, p.Subject.Workspace)
		if perr != nil {
			return checked{}, perr
		}
		if _, open := a.findOpen(t.Question); !open {
			if _, late := find(a.defaulted, t.Question); !late {
				return checked{}, refuse(protocol.CodeNotFound, "present: question %s not found", t.Question)
			}
		}
		sc.Target = &protocol.PresentTarget{Kind: t.Kind, Question: t.Question}
	default:
		return checked{}, refuse(protocol.CodeInvalidParams, "present: open targets are session, pr, page or question; got %q", t.Kind)
	}
	return checked{screen: sc}, nil
}

func reachRun(ctx context.Context, c tools.Caller, run string) *protocol.Error {
	if run == "" {
		return refuse(protocol.CodeInvalidParams, "present: target.run is required")
	}
	params, _ := json.Marshal(protocol.RunIDParams{RunID: run})
	if _, perr := c.Call(ctx, protocol.MethodRunGet, params); perr != nil {
		return notFound(perr, "target.run", run)
	}
	return nil
}

// shown stores a checked request as shown, with its reason and body, and
// draws its screen.
func (s *Service) shown(ctx context.Context, c Call, r store.PresentRequest, reason string, raw json.RawMessage, ck checked) (protocol.PresentResult, *protocol.Error) {
	r.State, r.Reason, r.Body, r.QuestionID = protocol.PresentShown, reason, string(raw), ck.question
	res, fresh, perr := s.add(ctx, &r)
	if perr != nil || !fresh {
		return res, perr
	}
	sc := ck.screen
	sc.RequestID, sc.State, sc.WorkspaceID, sc.Reason = r.ID, r.State, r.WorkspaceID, reason
	seq, err := s.Record(ctx, c.Member, sc)
	if err != nil {
		return res, &protocol.Error{Code: protocol.CodeInternal, Message: fmt.Sprintf("%s: request %s was stored as %s; its screen was not shown: %v", method, r.ID, r.State, err)}
	}
	if err := s.Store.SetPresentRequestItem(ctx, c.Member, r.ID, seq); err != nil {
		return res, internal(err)
	}
	return res, nil
}
