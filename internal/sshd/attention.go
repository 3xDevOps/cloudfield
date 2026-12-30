package sshd

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/acphost"
	"github.com/cloudfield-ai/cloudfield/internal/carry"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/permissions"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/push"
	"github.com/cloudfield-ai/cloudfield/internal/store"
)

func init() {
	registerGuarded(protocol.MethodAttentionList, permissions.View, nil, (*Server).attentionList)
	registerGuarded(protocol.MethodAttentionRequest, permissions.View, nil, (*Server).attentionRequest)
}

// attentionRun is what the dashboard's Needs you rows read about one run
// (StateContext in web/src/lib/needs-you.ts), gathered on the server.
type attentionRun struct {
	run *domain.Run
	// held is whether the scheduler holds the run's needs back: it is
	// paused, or nobody can answer it until its row is written again.
	held    bool
	stalled domain.Stall
	// warning is the Enhanced session's warning the run shows beside its
	// reason.
	warning string
	// conversationErr is why the run's conversation is not open, while
	// none is for want of a person's choice: an Enhanced agent did not
	// restore it, or a Standard session's agent is not running.
	conversationErr string
	// refused is the refusal of the run's checkout that stops its diff.
	refused *store.CheckoutRefusal
	// machine is the joined machine the open session is on, and nil on
	// this server.
	machine    *protocol.RunMachine
	opened     map[domain.RunInputRequest]time.Time
	controller domain.MemberID
	// carry are the requests the carried session raised to a person.
	carry   []carryRequest
	inputs  []domain.RunInputRequest
	pending []acphost.Request
	// open are the run's open room questions and queued steer requests,
	// oldest first, read only when a room row can hold.
	open []*store.RoomMessage
}

type attentionViewer struct {
	id    domain.MemberID
	admin bool
	name  func(domain.MemberID) string
	// person is a person's own read, neither the Assistant's nor a
	// connector's.
	person bool
}

// Each decision stands on its own: ignoring or answering one request must
// not obscure another request or a blocker on the same session.
func (s *Server) attentionList(ctx context.Context, member domain.MemberID, raw json.RawMessage) (any, *protocol.Error) {
	p, perr := decodeParams[protocol.AttentionListParams](raw)
	if perr != nil {
		return nil, perr
	}
	readAt := time.Now()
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
	names, err := s.memberNames(ctx, actor)
	if err != nil {
		return nil, rpcError(err)
	}
	defaultedSince := readAt.Add(-protocol.AttentionDefaultedFor)
	if p.DefaultedSince != "" {
		if defaultedSince, err = time.Parse(time.RFC3339Nano, p.DefaultedSince); err != nil {
			return nil, invalidParams("defaulted_since: " + err.Error())
		}
	}
	conn, _ := ctx.Value(connIdentityKey{}).(connIdentity)
	person := !fromAssistant(ctx) && conn.connector == ""
	items := []protocol.AttentionItem{}
	var defaulted []protocol.AttentionItem
	asked := false
	// built are the runs the items' status reasons were read from.
	built := map[domain.RunID]*domain.Run{}
	for _, ws := range workspaces {
		role, _ := actor.RoleIn(ws.ID)
		viewer := attentionViewer{id: member, admin: role == domain.RoleAdmin, name: names, person: person}
		runs, err := s.cfg.Store.ListCurrentRuns(ctx, store.RunFilter{Workspace: ws.ID}, true, nil)
		if err != nil {
			return nil, rpcError(err)
		}
		asks, err := s.workspaceAsks(ctx, ws, actor, runs, defaultedSince)
		if err != nil {
			return nil, rpcError(err)
		}
		asked = asked || asks != nil
		for _, run := range runs {
			if run.ArchivedAt != nil || !reachesRun(actor, run) {
				continue
			}
			r, err := s.attentionRun(ctx, run)
			if err != nil {
				return nil, rpcError(err)
			}
			if r == nil {
				continue
			}
			built[run.ID] = r.run
			items = r.appendRequests(items, viewer)
			if item, ok := attentionItem(r, viewer); ok && (item.Kind != protocol.AttentionKindNeedsInput || !asks.replacesNeedsInput(r.run)) {
				items = append(items, item)
			}
			items = append(items, carryItems(r, viewer)...)
			open, late := asks.of(run)
			items, defaulted = append(items, open...), append(defaulted, late...)
		}
		if asks != nil {
			for _, run := range asks.ended {
				if run.ArchivedAt == nil && reachesRun(actor, run) {
					open, late := asks.of(run)
					items, defaulted = append(items, open...), append(defaulted, late...)
				}
			}
		}
		ended, listErr := s.cfg.Store.ListEndedUnopened(ctx, store.RunFilter{Workspace: ws.ID, Member: member}, time.Now().Add(-endedShownFor))
		if listErr != nil {
			return nil, rpcError(listErr)
		}
		for _, run := range ended {
			reason, blocked := carriedParentRefusal(run.Reason)
			if !blocked || run.Status != domain.RunFailed || !reachesRun(actor, run) || built[run.ID] != nil {
				continue
			}
			built[run.ID] = run
			items = append(items, protocol.AttentionItem{
				Kind: protocol.AttentionKindBlocked, RunID: string(run.ID), WorkspaceID: string(ws.ID),
				Title: push.RunTitle(run), Harness: run.Harness, Since: since(run.StatusSince()), Reason: reason, StatusSeq: run.StatusSeq,
			})
		}
	}
	items, defaulted, revErr := s.listCurrentRevisions(ctx, member, items, defaulted)
	if revErr != nil {
		return nil, rpcError(revErr)
	}
	if holdErr := s.withHolds(ctx, member, items); holdErr != nil {
		return nil, rpcError(holdErr)
	}
	if recErr := s.markRecommends(ctx, member, items); recErr != nil {
		return nil, rpcError(recErr)
	}
	// Split after recipient and picture checks, before a carried session's
	// default can be redacted. Both lists have the same answer rights.
	var optional []protocol.AttentionItem
	items = slices.DeleteFunc(items, func(it protocol.AttentionItem) bool {
		q := it.Question
		if q == nil || q.Answers && !protocol.OptionalQuestion(q.Source, q.Urgency, q.Default) {
			return false
		}
		optional = append(optional, it)
		return true
	})
	// Only a question in Waiting can stand in for its approval card.
	if p.WorkspaceID == "" {
		cards, err := s.dailyCardItems(ctx, member, items)
		if err != nil {
			return nil, rpcError(err)
		}
		items = append(items, cards...)
	}
	for _, list := range [][]protocol.AttentionItem{items, optional} {
		slices.SortStableFunc(list, func(a, b protocol.AttentionItem) int {
			return cmp.Or(compareSince(a.Since, b.Since), cmp.Compare(a.RunID, b.RunID))
		})
	}
	if readErr := s.attentionReads(ctx, member, built, items, optional, defaulted); readErr != nil {
		return nil, rpcError(readErr)
	}
	items = slices.DeleteFunc(items, func(it protocol.AttentionItem) bool {
		return it.Request != nil && it.Request.CarryKind == "size" && it.Request.Body == ""
	})
	result := protocol.AttentionListResult{Items: items, Optional: optional, Defaulted: defaulted}
	if asked {
		result.ReadAt = readAt.UTC().Format(time.RFC3339Nano)
	}
	if person {
		mentions, mentionErr := s.unseenMentions(ctx, member, domain.WorkspaceID(p.WorkspaceID))
		if mentionErr != nil {
			return nil, rpcError(mentionErr)
		}
		result.Mentions = mentions
	}
	return result, nil
}

// attentionRequest is the request answer_id of session run_id as
// attention.list lists it for the caller.
func (s *Server) attentionRequest(ctx context.Context, member domain.MemberID, raw json.RawMessage) (any, *protocol.Error) {
	p, perr := decodeParams[protocol.AttentionRequestParams](raw)
	if perr != nil {
		return nil, perr
	}
	if p.RunID == "" || p.AnswerID == "" {
		return nil, invalidParams("run_id and answer_id are required")
	}
	listed, perr := s.attentionList(ctx, member, nil)
	if perr != nil {
		return nil, perr
	}
	for _, it := range listed.(protocol.AttentionListResult).Items {
		if it.RunID == p.RunID && it.Request != nil && it.Request.ID == p.AnswerID {
			return protocol.AttentionRequestResult{RunID: it.RunID, AnswerID: it.Request.ID, Kind: it.Kind, Title: it.Request.Title, Options: len(it.Request.Options)}, nil
		}
	}
	return nil, &protocol.Error{Code: protocol.CodeNotFound, Message: "session " + p.RunID + " has no request " + p.AnswerID + " pending for you; it may be answered already"}
}

// A refused start that only the owner can unblock stays until opened,
// without surfacing old history on upgrade.
const endedShownFor = 7 * 24 * time.Hour

// compareSince orders RFC 3339 times oldest first, an unknown one last.
func compareSince(a, b string) int {
	at, aErr := time.Parse(time.RFC3339Nano, a)
	bt, bErr := time.Parse(time.RFC3339Nano, b)
	switch {
	case aErr != nil && bErr != nil:
		return 0
	case aErr != nil:
		return 1
	case bErr != nil:
		return -1
	}
	return at.Compare(bt)
}

func (s *Server) attentionRun(ctx context.Context, run *domain.Run) (*attentionRun, error) {
	r := &attentionRun{}
	for !run.Status.Terminal() {
		inputs, held := s.cfg.Runs.InputState(run.ID)
		// The scheduler writes a run's open requests and its row together
		// under the lock InputState takes, so a row read after them is at
		// least as new; an unchanged status_seq means the first read
		// matched them.
		again, err := s.cfg.Store.GetRun(ctx, run.ID)
		if errors.Is(err, store.ErrNotFound) {
			return nil, nil
		}
		if err != nil {
			return nil, err
		}
		if again.StatusSeq == run.StatusSeq {
			r.inputs, r.held = inputs, held
			break
		}
		run = again
	}
	r.run = run
	if !run.Status.Terminal() {
		r.stalled = s.cfg.Runs.Stalled(run.ID, run.Activity)
		r.warning = s.cfg.Runs.Warning(run.ID, run.Activity)
		r.conversationErr = s.cfg.Runs.Sleep(run.ID).ConversationError
		r.opened = s.cfg.Runs.InputOpened(run.ID)
		for _, in := range r.inputs {
			if in.SessionID == domain.SizeSessionID {
				if s.cfg.Sizes != nil && in.For != "" {
					r.carry = append(r.carry, carryRequest{input: in, since: r.opened[in]})
				}
				continue
			}
			if in.SessionID != domain.CarrySessionID || s.cfg.Carry == nil {
				continue
			}
			req, err := s.cfg.Carry.Get(ctx, in.ID)
			if err != nil {
				return nil, err
			}
			if req.State != carry.RequestWaiting {
				continue
			}
			r.carry = append(r.carry, carryRequest{input: in, req: req, since: carry.ShownSince(run, req.Kind, req.CreatedAt)})
		}
		if run.ACP && len(r.inputs) > 0 {
			r.pending = s.cfg.Runs.ACPPending(run.ID)
		}
		refused, ok, err := s.cfg.Store.CheckoutRefusal(ctx, run.ID)
		if err != nil {
			return nil, err
		}
		if ok {
			r.refused = &refused
		}
		if run.ChosenMachine != "" {
			r.machine = s.runMachine(ctx, run)
		}
	}
	if s.cfg.Control != nil {
		if holder, ok := s.cfg.Control.Status(string(run.ID)); ok {
			r.controller = holder.MemberID
		}
	}
	if run.UnansweredQuestions > 0 || r.controller != "" {
		open, err := s.cfg.Store.ListOpenRoomRequests(ctx, run.ID)
		if err != nil {
			return nil, err
		}
		r.open = open
	}
	return r, nil
}

// memberNames is memberName in web/src/lib/member-name.ts: a merged-away
// id names the member it became, marked merged; an unknown id, and one
// actor does not see, names itself.
func (s *Server) memberNames(ctx context.Context, actor permissions.Actor) (func(domain.MemberID) string, error) {
	sees, err := s.visibleMembers(ctx, actor)
	if err != nil {
		return nil, err
	}
	members, err := s.cfg.Store.ListMembers(ctx)
	if err != nil {
		return nil, err
	}
	display := make(map[domain.MemberID]string, len(members))
	for _, m := range members {
		if sees(m.ID) {
			display[m.ID] = m.DisplayName
		}
	}
	mergedInto := map[domain.MemberID]domain.MemberID{}
	if ms, ok := s.cfg.Store.(store.MergeStore); ok {
		merges, err := ms.ListMerges(ctx, "")
		if err != nil {
			return nil, err
		}
		for _, m := range merges {
			mergedInto[m.AbsorbedID] = m.SurvivorID
		}
	}
	return func(id domain.MemberID) string {
		current := id
		for hops := 0; mergedInto[current] != "" && hops < 16; hops++ {
			current = mergedInto[current]
		}
		name, ok := display[current]
		switch {
		case !ok:
			return string(id)
		case current != id:
			return name + " (merged)"
		}
		return name
	}, nil
}

// attentionRow is one entry of needsYouConditions.
type attentionRow struct {
	kind       string
	holds      func(r *attentionRun, viewer attentionViewer) bool
	background bool
	fill       func(r *attentionRun, viewer attentionViewer, item *protocol.AttentionItem)
}

const (
	usageLimitPrefix = "Usage limit reached on "
	needsInputPrefix = "needs input: "
)

var questionKinds = []string{"question", "form", "extension_ui"}

func (r *attentionRun) live() bool {
	return r.run.Status.Live()
}

// startAsked reports whether r is a session refused a start it can only
// make carried while a request to start it waits on viewer: that request
// is its one item.
func (r *attentionRun) startAsked(viewer attentionViewer) bool {
	return domain.CarriedRefusal(r.run.Reason) && slices.ContainsFunc(r.carry, func(c carryRequest) bool {
		return c.req.Kind == carry.RequestStart && c.input.For == viewer.id
	})
}

type carryRequest struct {
	input domain.RunInputRequest
	req   carry.Request
	since time.Time
}

// carryItems are the items of r's carry requests the viewer may allow, one
// per request, beside whatever row the run holds: a person can answer any
// of them in any order.
func carryItems(r *attentionRun, viewer attentionViewer) []protocol.AttentionItem {
	var out []protocol.AttentionItem
	for _, c := range r.carry {
		if c.input.For != viewer.id {
			continue
		}
		request := &protocol.AttentionRequest{ID: c.input.ID, Kind: c.input.Kind, Title: c.input.Title, Options: carryOptions(c.req.Kind), Carry: true, CarryKind: string(c.req.Kind)}
		if c.input.SessionID == domain.SizeSessionID {
			if !viewer.person || c.input.Title == "" || c.input.Body == "" {
				continue
			}
			request.Body, request.CarryKind = c.input.Body, "size"
			request.Options = []protocol.AttentionOption{
				{ID: domain.SudoAllow, Label: "Restart", Kind: "restart_once"},
				{ID: domain.SudoDeny, Label: "Not now", Kind: "reject_once"},
			}
		}
		if viewer.person && c.req.Kind == carry.RequestStart {
			request.CarryQuestion, request.CarryReason, request.CarryFailed = carry.StartParts(c.req, r.run)
		}
		out = append(out, protocol.AttentionItem{
			Kind: protocol.AttentionKindPermission, RunID: string(r.run.ID), WorkspaceID: string(r.run.WorkspaceID),
			Title: push.RunTitle(r.run), Harness: r.run.Harness, Reason: "Permission requested", Since: since(&c.since), Request: request,
		})
	}
	return out
}

// carryOptions are the answers to a carried session's request of kind.
func carryOptions(kind carry.RequestKind) []protocol.AttentionOption {
	allow, deny := carry.Answers(kind)
	return []protocol.AttentionOption{
		{ID: domain.SudoAllow, Label: allow, Kind: "allow_once"},
		{ID: domain.SudoDeny, Label: deny, Kind: "reject_once"},
	}
}

func (r *attentionRun) appendRequests(items []protocol.AttentionItem, viewer attentionViewer) []protocol.AttentionItem {
	run := r.run
	if !r.live() || r.held {
		return items
	}
	item := func(kind, reason string) protocol.AttentionItem {
		return protocol.AttentionItem{Kind: kind, RunID: string(run.ID), WorkspaceID: string(run.WorkspaceID), Title: push.RunTitle(run), Harness: run.Harness, Reason: reason}
	}
	for i := range r.inputs {
		in := &r.inputs[i]
		var it protocol.AttentionItem
		switch {
		case in.SessionID == domain.CarrySessionID || in.SessionID == domain.SizeSessionID:
			continue
		case in.SessionID == domain.SudoSessionID:
			if run.MemberID != viewer.id && !viewer.admin {
				continue
			}
			it = item(protocol.AttentionKindPermission, "Permission requested")
		case run.MemberID != viewer.id && r.controller != viewer.id:
			continue
		case in.Kind == "permission":
			it = item(protocol.AttentionKindPermission, "Permission requested")
			if !run.ACP {
				it.Reason = "Permission: answer in the terminal"
			}
		case run.Mode != domain.LaunchHeadless && slices.Contains(questionKinds, in.Kind):
			it = item(protocol.AttentionKindQuestion, "Question from the agent")
			if !run.ACP {
				it.Reason = "Question: answer in the terminal"
			}
		default:
			continue
		}
		it.Request = r.request(in)
		if at, ok := r.opened[*in]; ok {
			it.Since = since(&at)
		}
		items = append(items, it)
	}
	if run.Mode == domain.LaunchHeadless {
		return items
	}
	unloaded := run.MemberID == viewer.id && run.UnansweredQuestions > 0
	for _, m := range r.open {
		var it protocol.AttentionItem
		switch {
		case m.Kind == store.RoomMessageQuestion && run.MemberID == viewer.id && run.UnansweredQuestions > 0:
			unloaded = false
			it = item(protocol.AttentionKindRoomQuestion, " asked you: "+m.Body)
		case m.Kind == store.RoomMessageSteerRequest && r.controller == viewer.id && (m.ActorID != r.controller || m.Via == domain.ViaAgentMail):
			it = item(protocol.AttentionKindQueuedMessage, " sent a message, approve to deliver")
		default:
			continue
		}
		if m.Via == domain.ViaAgentMail && it.Kind == protocol.AttentionKindQueuedMessage {
			it.Reason = domain.AgentMailReason
		} else {
			sender := m.ActorDisplayName
			if sender == "" {
				sender = viewer.name(m.ActorID)
			}
			it.Reason = domain.Sender(sender, m.Via) + it.Reason
		}
		it.Since = since(&m.CreatedAt)
		it.Message = &protocol.AttentionMessage{ID: m.ID, Body: m.Body, From: string(m.ActorID), Via: m.Via}
		items = append(items, it)
	}
	if unloaded {
		it := item(protocol.AttentionKindRoomQuestion, "A teammate asked a question")
		it.Since = since(run.StatusSince())
		items = append(items, it)
	}
	return items
}

func since(t *time.Time) string {
	if t == nil {
		return ""
	}
	return t.UTC().Format(time.RFC3339Nano)
}

func (r *attentionRun) request(input *domain.RunInputRequest) *protocol.AttentionRequest {
	out := &protocol.AttentionRequest{ID: input.ID, Kind: input.Kind}
	if input.SessionID == domain.SudoSessionID {
		out.Title = input.Title
		out.Options = []protocol.AttentionOption{
			{ID: domain.SudoAllow, Label: "Allow once", Kind: "allow_once"},
			{ID: domain.SudoDeny, Label: "Deny", Kind: "reject_once"},
		}
		return out
	}
	for _, pending := range r.pending {
		if pending.ID != input.ID {
			continue
		}
		out.Title, out.Schema, out.URL, out.ToolKind = pending.Title, pending.Schema, pending.URL, pending.ToolKind
		for _, o := range pending.Options {
			out.Options = append(out.Options, protocol.AttentionOption{ID: o.ID, Label: o.Name, Kind: o.Kind})
		}
	}
	return out
}

var attentionRows = []attentionRow{
	// First: nothing else the session asked for can be answered any more.
	{
		kind:       protocol.AttentionKindMachineGone,
		background: true,
		holds: func(r *attentionRun, _ attentionViewer) bool {
			return r.machine != nil && r.machine.State == protocol.RunMachineLost
		},
		fill: func(r *attentionRun, _ attentionViewer, item *protocol.AttentionItem) {
			item.Reason, item.Since = r.machine.Name+" is gone. Start again to go on from the last save.", since(r.machine.Since)
		},
	},
	{
		kind:  protocol.AttentionKindConversation,
		holds: func(r *attentionRun, _ attentionViewer) bool { return r.conversationErr != "" },
		fill: func(r *attentionRun, _ attentionViewer, item *protocol.AttentionItem) {
			item.Reason = "Conversation not restored: " + r.conversationErr
			if r.run.Mode == domain.LaunchTUI {
				item.Reason = "Agent not running: " + r.conversationErr
			}
		},
	},
	{
		kind:       protocol.AttentionKindDisconnected,
		background: true,
		holds:      func(r *attentionRun, _ attentionViewer) bool { return r.run.Activity == domain.ActivityDisconnected },
		fill: func(r *attentionRun, _ attentionViewer, item *protocol.AttentionItem) {
			item.Reason = "Agent disconnected"
			if r.run.Reason != "" {
				item.Reason = plainReason(r.run.Reason) + warned(r.warning)
			}
		},
	},
	{
		kind:       protocol.AttentionKindBlocked,
		background: true,
		holds: func(r *attentionRun, _ attentionViewer) bool {
			return r.run.Activity == domain.ActivityNeedsYou && strings.HasPrefix(r.run.Reason, domain.BlockedReasonPrefix)
		},
		fill: func(r *attentionRun, _ attentionViewer, item *protocol.AttentionItem) {
			item.Reason = "Blocked: " + strings.TrimPrefix(r.run.Reason, domain.BlockedReasonPrefix)
		},
	},
	{
		kind:       protocol.AttentionKindNeedsInput,
		background: true,
		holds: func(r *attentionRun, viewer attentionViewer) bool {
			return r.run.Activity == domain.ActivityNeedsYou && r.run.NeedsAttention(false) && !r.startAsked(viewer)
		},
		fill: func(r *attentionRun, _ attentionViewer, item *protocol.AttentionItem) {
			reason, warning := r.run.Reason, warned(r.warning)
			switch {
			case strings.HasPrefix(reason, domain.StoppedShortReasonPrefix):
				item.Reason = plainReason(reason) + warning + " · reply to continue"
			// The reason says what to do, and it is not a reply: one would
			// wait behind the same turn, and merging is not the agent's. A
			// stall from an earlier release keeps the wait broken prefix.
			case r.stalled == domain.StallMessageBehindTurn && strings.HasPrefix(reason, domain.BehindTurnReasonPrefix):
				item.Stalled = string(r.stalled)
				item.Reason = reason + warning
			case (r.stalled == domain.StallMessageBehindTurn || r.stalled == domain.StallReadyNotQueued) && strings.HasPrefix(reason, waitBrokenPrefix):
				item.Stalled = string(r.stalled)
				item.Reason = "Stalled: " + strings.TrimPrefix(reason, waitBrokenPrefix) + warning
			case r.stalled != "" && strings.HasPrefix(reason, waitBrokenPrefix):
				item.Stalled = string(r.stalled)
				item.Reason = "Stalled: " + strings.TrimPrefix(reason, waitBrokenPrefix) + warning + " · reply to continue"
			case strings.HasPrefix(reason, waitBrokenPrefix):
				item.Reason = "Wait broken: " + strings.TrimPrefix(reason, waitBrokenPrefix) + warning + " · reply to continue"
			case strings.HasPrefix(reason, needsInputPrefix), strings.HasPrefix(reason, usageLimitPrefix), strings.HasPrefix(reason, domain.GuestStoppedReasonPrefix),
				strings.HasPrefix(reason, domain.SandboxNotStartedReasonPrefix), strings.HasPrefix(reason, domain.DiskLimitReasonPrefix), reason == domain.TimerLoopReason,
				strings.HasPrefix(reason, domain.ProviderRefusedReasonPrefix):
				item.Reason = plainReason(reason) + warning
			case len(r.inputs) == 0:
				item.Reason = "Open the session to see its request"
			}
		},
	},
	{
		kind:       protocol.AttentionKindFailed,
		background: true,
		holds: func(r *attentionRun, _ attentionViewer) bool {
			return !r.run.OutcomeHeld() && r.run.Activity == domain.ActivityFailed && r.run.OutcomeUnseen
		},
		fill: func(r *attentionRun, _ attentionViewer, item *protocol.AttentionItem) {
			item.Reason = "Agent reported failure; review the result. Session remains open for follow-up."
			if r.run.Reason != "" && r.run.Reason != "agent reported failure" {
				item.Reason = plainReason(r.run.Reason) + warned(r.warning)
			}
		},
	},
	{
		kind:       protocol.AttentionKindCheckoutRefused,
		background: true,
		holds:      func(r *attentionRun, _ attentionViewer) bool { return r.refused != nil },
		fill: func(r *attentionRun, _ attentionViewer, item *protocol.AttentionItem) {
			item.Reason, item.Since = push.RefusedReason(r.refused.Error, r.refused.Reported), since(&r.refused.Since)
		},
	},
}

func (row attentionRow) item(r *attentionRun, viewer attentionViewer) protocol.AttentionItem {
	run := r.run
	item := protocol.AttentionItem{
		Kind: row.kind, RunID: string(run.ID), WorkspaceID: string(run.WorkspaceID),
		Title: push.RunTitle(run), Harness: run.Harness, Since: since(run.StatusSince()),
	}
	item.StatusSeq = run.StatusSeq
	if row.kind == protocol.AttentionKindNeedsInput && run.HeldSince() != nil {
		item.StatusChangedAt = since(run.StatusChangedAt)
	}
	row.fill(r, viewer, &item)
	return item
}

func attentionItem(r *attentionRun, viewer attentionViewer) (protocol.AttentionItem, bool) {
	if r.live() && r.run.MemberID == viewer.id {
		for _, row := range attentionRows {
			if r.held && row.kind != protocol.AttentionKindMachineGone {
				continue
			}
			if (row.background || r.run.Mode != domain.LaunchHeadless) && row.holds(r, viewer) {
				item := row.item(r, viewer)
				// A native request already explains a generic needs-you state.
				if item.Reason != "" {
					return item, true
				}
			}
		}
	}
	return protocol.AttentionItem{}, false
}
