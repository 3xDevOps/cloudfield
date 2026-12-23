package sshd

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/3xDevOps/cloudfield/internal/acphost"
	"github.com/3xDevOps/cloudfield/internal/carry"
	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/permissions"
	"github.com/3xDevOps/cloudfield/internal/protocol"
	"github.com/3xDevOps/cloudfield/internal/push"
	"github.com/3xDevOps/cloudfield/internal/store"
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
	machine *protocol.RunMachine
	// opened is when each of inputs opened, and asked the one the item
	// being built carries.
	opened     map[domain.RunInputRequest]time.Time
	asked      *domain.RunInputRequest
	controller domain.MemberID
	// carry are the requests the carried session raised to a person.
	carry   []carryRequest
	inputs  []domain.RunInputRequest
	pending []acphost.Request
	// ending is whether the live run's end is under way.
	ending bool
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

// attentionList is the server port of the dashboard's Needs you rows
// (needsYouConditions in web/src/lib/needs-you.ts): each run listed once,
// under the first row that holds for the caller, worded as that row is,
// and beside it each question it asked the caller (workspaceAsks) and each
// carry request the caller may allow (carryItems).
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
	kept, err := s.keptRuns(ctx)
	if err != nil {
		return nil, rpcError(err)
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
		// Only an open session, or a success its owner has still to
		// review, can hold a row; a question also one that ended.
		runs, err := s.cfg.Store.ListCurrentRuns(ctx, store.RunFilter{Workspace: ws.ID}, false, nil)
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
			if item, ok := attentionItem(r, viewer); ok && (item.Kind != protocol.AttentionKindNeedsInput || !asks.replacesNeedsInput(run)) {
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
			// One a first read listed as live, and ended since, has its row.
			if !reachesRun(actor, run) || slices.ContainsFunc(items, func(it protocol.AttentionItem) bool {
				return it.RunID == string(run.ID) && it.Kind != protocol.AttentionKindAsk
			}) {
				continue
			}
			item, err := s.endedItem(ctx, run)
			if err != nil {
				return nil, rpcError(err)
			}
			built[run.ID] = run
			items = append(items, item)
		}
		items = s.keptItems(ctx, ws.ID, actor, member, kept, items)
	}
	if p.WorkspaceID == "" {
		cards, err := s.dailyCardItems(ctx, member, slices.Concat(items, defaulted))
		if err != nil {
			return nil, rpcError(err)
		}
		items = append(items, cards...)
	}
	// A finished run asks nothing of anyone, so it follows every row that does.
	slices.SortStableFunc(items, func(a, b protocol.AttentionItem) int {
		finished := func(it protocol.AttentionItem) int {
			if it.Kind == protocol.AttentionKindReady {
				return 1
			}
			return 0
		}
		return cmp.Or(cmp.Compare(finished(a), finished(b)), compareSince(a.Since, b.Since), cmp.Compare(a.RunID, b.RunID))
	})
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
	if readErr := s.attentionReads(ctx, member, built, items, defaulted); readErr != nil {
		return nil, rpcError(readErr)
	}
	result := protocol.AttentionListResult{Items: items, Defaulted: defaulted}
	if asked {
		result.ReadAt = readAt.UTC().Format(time.RFC3339Nano)
	}
	if person {
		mentions, mentionErr := s.unseenMentions(ctx, actor, domain.WorkspaceID(p.WorkspaceID))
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

// endedShownFor bounds how long a session the server ended stays listed
// unopened, so a server's older history is not listed on an upgrade.
const endedShownFor = 7 * 24 * time.Hour

// unmergedWork and continueBranch are around " on <branch>" in the reason
// of an ended item whose session has unmerged work, after its endedLead.
const (
	unmergedWork   = " with unmerged work"
	continueBranch = " · open it to continue from the branch"
)

func endedLead(run *domain.Run) string {
	if run.Status == domain.RunFailed {
		return "Ended: " + cmp.Or(plainReason(run.Reason), "failed")
	}
	return "Ended by a server restart"
}

// endedItem is the row of a session of the viewer's that the server ended
// and no member has opened since: it failed with no report from its agent,
// or a server restart interrupted it. Its owner believes it is working.
func (s *Server) endedItem(ctx context.Context, run *domain.Run) (protocol.AttentionItem, error) {
	lead := endedLead(run)
	// Its words claim only what the server knows: a commit on the branch
	// that workMerged finds merged nowhere. An open pull request of another
	// repository says nothing of this branch.
	reason := lead + " before it finished · open it to see where it stopped"
	if held, ok := carriedParentRefusal(run.Reason); ok {
		reason = held
	}
	item := func() (protocol.AttentionItem, error) {
		return protocol.AttentionItem{
			Kind: protocol.AttentionKindEnded, RunID: string(run.ID), WorkspaceID: string(run.WorkspaceID),
			Title: push.RunTitle(run), Harness: run.Harness, Since: since(run.StatusSince()), Reason: reason,
		}, nil
	}
	if _, held := carriedParentRefusal(run.Reason); held || run.LastCommit == "" || run.LastCommit == run.BaseCommit {
		return item()
	}
	prs, err := s.cfg.Store.RunPullRequests(ctx, run.ID)
	if err != nil {
		return protocol.AttentionItem{}, err
	}
	if merged, _ := s.workMerged(ctx, run, prs, false); !merged {
		reason = lead + unmergedWork + " on " + run.Branch + continueBranch
	}
	return item()
}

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
		r.ending = s.cfg.Runs.Sandbox(run.ID).State == protocol.SandboxEnding
		r.opened = s.cfg.Runs.InputOpened(run.ID)
		for _, in := range r.inputs {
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
	kind  string
	holds func(r *attentionRun, viewer attentionViewer) bool
	// resolvers are the members the row waits on.
	resolvers  func(r *attentionRun) []domain.MemberID
	admins     bool
	background bool
	completed  bool
	// heldToo lists a paused run as well: nothing it does clears the row.
	heldToo bool
	fill    func(r *attentionRun, viewer attentionViewer, item *protocol.AttentionItem)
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

// firstInput is the agent's own first request of one of kinds, in the order
// push.needOf announces them: the Slack sink finds the request it announced
// in this list by id.
func (r *attentionRun) firstInput(kinds ...string) *domain.RunInputRequest {
	for i := range r.inputs {
		if r.inputs[i].SessionID != domain.SudoSessionID && r.inputs[i].SessionID != domain.CarrySessionID &&
			slices.Contains(kinds, r.inputs[i].Kind) {
			return &r.inputs[i]
		}
	}
	return nil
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

func (r *attentionRun) sudoInput() *domain.RunInputRequest {
	for i := range r.inputs {
		if r.inputs[i].SessionID == domain.SudoSessionID {
			return &r.inputs[i]
		}
	}
	return nil
}

func (r *attentionRun) openRoomQuestions() []*store.RoomMessage {
	var open []*store.RoomMessage
	for _, m := range r.open {
		if m.Kind == store.RoomMessageQuestion {
			open = append(open, m)
		}
	}
	return open
}

func (r *attentionRun) queuedMessages() []*store.RoomMessage {
	var queued []*store.RoomMessage
	for _, m := range r.open {
		if m.Kind == store.RoomMessageSteerRequest && (m.ActorID != r.controller || m.Via == domain.ViaAgentMail) {
			queued = append(queued, m)
		}
	}
	return queued
}

func owner(r *attentionRun) []domain.MemberID { return []domain.MemberID{r.run.MemberID} }

func ownerOrController(r *attentionRun) []domain.MemberID {
	return []domain.MemberID{r.run.MemberID, r.controller}
}

func since(t *time.Time) string {
	if t == nil {
		return ""
	}
	return t.UTC().Format(time.RFC3339Nano)
}

func (r *attentionRun) request(input *domain.RunInputRequest) *protocol.AttentionRequest {
	r.asked = input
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
		heldToo:    true,
		holds: func(r *attentionRun, _ attentionViewer) bool {
			return r.machine != nil && r.machine.State == protocol.RunMachineLost
		},
		resolvers: owner,
		fill: func(r *attentionRun, _ attentionViewer, item *protocol.AttentionItem) {
			item.Reason, item.Since = r.machine.Name+" is gone. Start again to go on from the last save.", since(r.machine.Since)
		},
	},
	{
		kind:       protocol.AttentionKindPermission,
		background: true,
		admins:     true,
		holds:      func(r *attentionRun, _ attentionViewer) bool { return r.sudoInput() != nil },
		resolvers:  owner,
		fill: func(r *attentionRun, _ attentionViewer, item *protocol.AttentionItem) {
			item.Reason = "Permission requested"
			item.Request = r.request(r.sudoInput())
		},
	},
	{
		kind:       protocol.AttentionKindPermission,
		background: true,
		holds:      func(r *attentionRun, _ attentionViewer) bool { return r.firstInput("permission") != nil },
		resolvers:  ownerOrController,
		fill: func(r *attentionRun, _ attentionViewer, item *protocol.AttentionItem) {
			item.Reason = "Permission: answer in the terminal"
			if r.run.ACP {
				item.Reason = "Permission requested"
			}
			item.Request = r.request(r.firstInput("permission"))
		},
	},
	{
		kind:      protocol.AttentionKindQuestion,
		holds:     func(r *attentionRun, _ attentionViewer) bool { return r.firstInput(questionKinds...) != nil },
		resolvers: ownerOrController,
		fill: func(r *attentionRun, _ attentionViewer, item *protocol.AttentionItem) {
			item.Reason = "Question: answer in the terminal"
			if r.run.ACP {
				item.Reason = "Question from the agent"
			}
			item.Request = r.request(r.firstInput(questionKinds...))
		},
	},
	{
		kind: protocol.AttentionKindQueuedMessage,
		holds: func(r *attentionRun, _ attentionViewer) bool {
			return r.controller != "" && len(r.queuedMessages()) > 0
		},
		resolvers: func(r *attentionRun) []domain.MemberID { return []domain.MemberID{r.controller} },
		fill: func(r *attentionRun, viewer attentionViewer, item *protocol.AttentionItem) {
			m := r.queuedMessages()[0]
			sender := m.ActorDisplayName
			if sender == "" {
				sender = viewer.name(m.ActorID)
			}
			item.Reason, item.Since = domain.Sender(sender, m.Via)+" sent a message, approve to deliver", since(&m.CreatedAt)
			if m.Via == domain.ViaAgentMail {
				item.Reason = domain.AgentMailReason
			}
			item.Message = &protocol.AttentionMessage{ID: m.ID, Body: m.Body, From: string(m.ActorID), Via: m.Via}
		},
	},
	{
		kind:      protocol.AttentionKindRoomQuestion,
		holds:     func(r *attentionRun, _ attentionViewer) bool { return r.run.UnansweredQuestions > 0 },
		resolvers: owner,
		fill: func(r *attentionRun, viewer attentionViewer, item *protocol.AttentionItem) {
			open := r.openRoomQuestions()
			if len(open) == 0 {
				item.Reason = "A teammate asked a question"
				return
			}
			q := open[0]
			asker := q.ActorDisplayName
			if asker == "" {
				asker = viewer.name(q.ActorID)
			}
			item.Reason, item.Since = domain.Sender(asker, q.Via)+" asked you: "+q.Body, since(&q.CreatedAt)
			item.Message = &protocol.AttentionMessage{ID: q.ID, Body: q.Body, From: string(q.ActorID), Via: q.Via}
		},
	},
	{
		kind:      protocol.AttentionKindConversation,
		holds:     func(r *attentionRun, _ attentionViewer) bool { return r.conversationErr != "" },
		resolvers: owner,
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
		resolvers:  owner,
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
		resolvers: owner,
		fill: func(r *attentionRun, _ attentionViewer, item *protocol.AttentionItem) {
			item.Reason = "Blocked: " + strings.TrimPrefix(r.run.Reason, domain.BlockedReasonPrefix)
		},
	},
	{
		kind:       protocol.AttentionKindNeedsInput,
		background: true,
		holds: func(r *attentionRun, viewer attentionViewer) bool {
			return r.run.Activity == domain.ActivityNeedsYou && !r.startAsked(viewer)
		},
		resolvers: owner,
		fill: func(r *attentionRun, _ attentionViewer, item *protocol.AttentionItem) {
			reason, warning := r.run.Reason, warned(r.warning)
			switch {
			case turnCutShort(reason):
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
				strings.HasPrefix(reason, domain.SandboxNotStartedReasonPrefix), strings.HasPrefix(reason, domain.DiskLimitReasonPrefix):
				item.Reason = plainReason(reason) + warning
			default:
				item.Reason = "Open the session to see its request"
			}
		},
	},
	{
		kind:       protocol.AttentionKindReady,
		background: true,
		completed:  true,
		holds: func(r *attentionRun, _ attentionViewer) bool {
			return r.run.Review == domain.ReviewReady && r.run.AwaitsReview(false) && (!r.live() || !r.ending)
		},
		resolvers: owner,
		fill: func(r *attentionRun, _ attentionViewer, item *protocol.AttentionItem) {
			item.Reason = "Finished: review the result"
			if at := since(r.run.ReviewSince()); at != "" {
				item.Since = at
			}
		},
	},
	{
		kind:       protocol.AttentionKindFailed,
		background: true,
		holds: func(r *attentionRun, _ attentionViewer) bool {
			return !r.run.OutcomeHeld() && r.run.Activity == domain.ActivityFailed && r.run.OutcomeUnseen
		},
		resolvers: owner,
		fill: func(r *attentionRun, _ attentionViewer, item *protocol.AttentionItem) {
			item.Reason = "Agent reported failure; review the result. Session remains open for follow-up."
			if r.run.Reason != "" && r.run.Reason != "agent reported failure" {
				item.Reason = plainReason(r.run.Reason) + warned(r.warning)
			}
		},
	},
	// After the outcome rows: an outcome awaiting its owner comes first, as
	// in push.
	{
		kind:       protocol.AttentionKindCheckoutRefused,
		background: true,
		holds:      func(r *attentionRun, _ attentionViewer) bool { return r.refused != nil },
		resolvers:  owner,
		fill: func(r *attentionRun, _ attentionViewer, item *protocol.AttentionItem) {
			item.Reason, item.Since = push.RefusedReason(r.refused.Error, r.refused.Reported), since(&r.refused.Since)
		},
	},
}

func (row attentionRow) applies(r *attentionRun, viewer attentionViewer) bool {
	run := r.run
	standing := r.live() && (row.heldToo || !r.held) || row.completed && run.Status == domain.RunCompleted
	if !standing || !row.background && run.Mode == domain.LaunchHeadless || !row.holds(r, viewer) {
		return false
	}
	return row.admins && viewer.admin || slices.Contains(row.resolvers(r), viewer.id)
}

func (row attentionRow) item(r *attentionRun, viewer attentionViewer) protocol.AttentionItem {
	run := r.run
	item := protocol.AttentionItem{
		Kind: row.kind, RunID: string(run.ID), WorkspaceID: string(run.WorkspaceID),
		Title: push.RunTitle(run), Harness: run.Harness, Since: since(run.StatusSince()),
	}
	r.asked = nil
	row.fill(r, viewer, &item)
	// A request's age is its own: one that opens during a running turn
	// moves no status.
	// One whose time is not known says so, not the turn's start.
	if item.Request != nil && r.asked != nil {
		item.Since = ""
		if at, ok := r.opened[*r.asked]; ok {
			item.Since = since(&at)
		}
	}
	return item
}

func attentionItem(r *attentionRun, viewer attentionViewer) (protocol.AttentionItem, bool) {
	for _, row := range attentionRows {
		if row.applies(r, viewer) {
			return row.item(r, viewer), true
		}
	}
	return protocol.AttentionItem{}, false
}
