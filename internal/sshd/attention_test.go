package sshd

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/acphost"
	"github.com/cloudfield-ai/cloudfield/internal/control"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/store"
)

func attentionItems(t *testing.T, e *testEnv, member domain.MemberID, params protocol.AttentionListParams) map[domain.RunID]protocol.AttentionItem {
	t.Helper()
	raw, perr := callJSON(t, e, member, protocol.MethodAttentionList, params)
	if perr != nil {
		t.Fatalf("attention.list: %v", perr)
	}
	var result protocol.AttentionListResult
	if err := json.Unmarshal(raw, &result); err != nil {
		t.Fatal(err)
	}
	items := map[domain.RunID]protocol.AttentionItem{}
	for _, item := range result.Items {
		if _, dup := items[domain.RunID(item.RunID)]; dup {
			t.Fatalf("session %s listed twice: %+v", item.RunID, result.Items)
		}
		items[domain.RunID(item.RunID)] = item
	}
	return items
}

func TestAttentionListWordsTheNeedsYouRows(t *testing.T) {
	e := newTestEnv(t, func(cfg *Config) { cfg.Control = control.New(control.Config{}) })
	ctx := t.Context()
	_, bob := addMember(t, e, "Bob", domain.RoleCollaborator, false)
	newRun := func(owner domain.MemberID, mode domain.LaunchMode, status domain.RunStatus, reason string, activity domain.RunActivity) *domain.Run {
		t.Helper()
		run := &domain.Run{WorkspaceID: e.ws.ID, MemberID: owner, Task: "fix the build\nthen ship", Harness: "codex", Mode: mode, ACP: mode == domain.LaunchACP, Status: domain.RunRunning}
		if err := e.store.CreateRun(ctx, run); err != nil {
			t.Fatal(err)
		}
		if _, err := e.store.UpdateRunStatus(ctx, run.ID, status, reason, activity, nil, nil); err != nil {
			t.Fatal(err)
		}
		return run
	}

	finished := newRun(e.member.ID, domain.LaunchACP, domain.RunNeedsAttention, "agent reported success", domain.ActivityFinished)
	if _, _, err := e.store.SetRunReview(ctx, finished.ID, domain.ReviewReady, ""); err != nil {
		t.Fatal(err)
	}
	permission := newRun(e.member.ID, domain.LaunchACP, domain.RunNeedsAttention, "", domain.ActivityNeedsYou)
	e.runs.mu.Lock()
	e.runs.acpPending = map[domain.RunID][]acphost.Request{permission.ID: {{
		ID: "req-1", Kind: acphost.RequestPermission, Title: "Run npm test",
		Options: []acphost.Option{{ID: "a1", Name: "Allow", Kind: "allow_once"}, {ID: "a2", Name: "Always allow", Kind: "allow_always"}},
	}}}
	e.runs.mu.Unlock()

	asks := newRun(e.member.ID, domain.LaunchTUI, domain.RunNeedsAttention, "needs input: which database?", domain.ActivityNeedsYou)
	interrupted := newRun(e.member.ID, domain.LaunchACP, domain.RunNeedsAttention, "turn interrupted", domain.ActivityNeedsYou)
	warned := newRun(e.member.ID, domain.LaunchACP, domain.RunNeedsAttention, "turn ended: max_tokens", domain.ActivityNeedsYou)
	// A reason stored with the warning inside it, before the warning had its
	// own field, is read as text and never as the reason it starts with.
	// An older server parked a session at its disk limit with this reason.
	overDisk := newRun(e.member.ID, domain.LaunchACP, domain.RunNeedsAttention, "disk limit: 32.1 GB of 32.0 GB", domain.ActivityNeedsYou)
	notStarted := newRun(e.member.ID, domain.LaunchTUI, domain.RunNeedsAttention, "sandbox did not start: fake runtime: no room to start", domain.ActivityNeedsYou)
	timer := newRun(e.member.ID, domain.LaunchACP, domain.RunNeedsAttention, domain.TimerLoopReason, domain.ActivityNeedsYou)
	refused := newRun(e.member.ID, domain.LaunchACP, domain.RunNeedsAttention, "The model provider refused 3 turns in a row", domain.ActivityNeedsYou)
	inBand := newRun(e.member.ID, domain.LaunchACP, domain.RunNeedsAttention, "turn interrupted; Codex dismissed questions that could not be recorded for you to see: no space left on device", domain.ActivityNeedsYou)
	stranded := newRun(e.member.ID, domain.LaunchACP, domain.RunNeedsAttention, "wait broken: pr:o/r#12:checks resolved, but the agent was not woken", domain.ActivityNeedsYou)
	late := newRun(e.member.ID, domain.LaunchACP, domain.RunNeedsAttention, "wait broken: mail from another session arrived at 2026-11-29 03:12 UTC and started no turn", domain.ActivityNeedsYou)
	e.runs.mu.Lock()
	unqueued := newRun(e.member.ID, domain.LaunchACP, domain.RunNeedsAttention, "wait broken: a pull request this session waits on can merge and is not queued: merge or queue it", domain.ActivityNeedsYou)
	behind := newRun(e.member.ID, domain.LaunchACP, domain.RunNeedsAttention, "Stalled: a message has waited since 2026-11-29 03:12 UTC behind a turn that shows no progress. Interrupt the turn, or wait for it.", domain.ActivityNeedsYou)
	e.runs.stalls = map[domain.RunID]domain.Stall{late.ID: domain.StallOwedWake, unqueued.ID: domain.StallReadyNotQueued, behind.ID: domain.StallMessageBehindTurn}
	e.runs.warnings = map[domain.RunID]string{warned.ID: "Codex dismissed questions that could not be recorded for you to see: no space left on device"}
	e.runs.mu.Unlock()
	disconnected := newRun(e.member.ID, domain.LaunchACP, domain.RunNeedsAttention, "enhanced session ended: eof", domain.ActivityDisconnected)
	lost := newRun(e.member.ID, domain.LaunchACP, domain.RunNeedsAttention, "enhanced session failed: open the agent conversation: restore conversation sess-1: Session not found", domain.ActivityDisconnected)
	e.runs.mu.Lock()
	e.runs.conversationErrs = map[domain.RunID]string{lost.ID: "open the agent conversation: restore conversation sess-1: Session not found"}
	e.runs.mu.Unlock()
	exited := newRun(e.member.ID, domain.LaunchTUI, domain.RunNeedsAttention, "agent not running: the agent exited with code 0", domain.ActivityWaiting)
	e.runs.mu.Lock()
	e.runs.conversationErrs[exited.ID] = "the agent exited with code 0"
	e.runs.mu.Unlock()
	blocked := newRun(e.member.ID, domain.LaunchTUI, domain.RunNeedsAttention, "blocked: no credentials", domain.ActivityNeedsYou)
	carriedOnly := domain.CarriedOnlyReasonPrefix + " It cannot right now: a repository uses Git LFS. Fix that, or start a new session."
	cannotCarry := newRun(e.member.ID, domain.LaunchACP, domain.RunNeedsAttention, domain.SandboxNotStartedReasonPrefix+carriedOnly, domain.ActivityNeedsYou)
	carriedChild := domain.CarriedParentReasonPrefix + " and it cannot right now: a repository uses Git LFS. Fix that, or start a new session."
	childCannotCarry := newRun(e.member.ID, domain.LaunchACP, domain.RunNeedsAttention, domain.SandboxNotStartedReasonPrefix+carriedChild, domain.ActivityNeedsYou)
	paused := newRun(e.member.ID, domain.LaunchTUI, domain.RunNeedsAttention, "needs input: still there?", domain.ActivityNeedsYou)
	e.runs.setPaused(paused.ID, true)
	working := newRun(e.member.ID, domain.LaunchTUI, domain.RunRunning, "", domain.ActivityWorking)
	subsessions := newRun(e.member.ID, domain.LaunchACP, domain.RunNeedsAttention, "waiting on 2 subsessions", domain.ActivityWaitingAgents)
	ci := newRun(e.member.ID, domain.LaunchACP, domain.RunNeedsAttention, "CI on PR 12", domain.ActivityWaitingCI)
	process := newRun(e.member.ID, domain.LaunchACP, domain.RunNeedsAttention, "release build", domain.ActivityWaitingTools)
	failed := newRun(e.member.ID, domain.LaunchTUI, domain.RunRunning, "", domain.ActivityWorking)
	if _, err := e.store.FinishRunReported(ctx, failed.ID, domain.RunNeedsAttention, "agent reported failure", domain.ActivityFailed, nil, nil); err != nil {
		t.Fatal(err)
	}
	lead := newRun(e.member.ID, domain.LaunchACP, domain.RunNeedsAttention, "waiting for 2 subsessions", domain.ActivityWaitingAgents)
	child := func(reason string, activity domain.RunActivity) *domain.Run {
		t.Helper()
		reserved, _, err := e.db.ReserveChild(ctx, &domain.ChildReservation{
			ParentRunID: lead.ID, RootRunID: lead.ID, TreeKey: string(lead.ID), WorkspaceID: e.ws.ID,
			OwnerID: e.member.ID, AccountID: e.member.ID, Harness: "codex", Mode: domain.LaunchACP, Task: "subtask",
			IdempotencyKey: reason, RequestHash: reason,
		})
		if err != nil {
			t.Fatal(err)
		}
		run := &domain.Run{ID: reserved.RunID, WorkspaceID: e.ws.ID, MemberID: e.member.ID, Task: "subtask", Harness: "codex", Mode: domain.LaunchACP, ACP: true, Status: domain.RunRunning}
		if err := e.db.CreateRunWithID(ctx, run); err != nil {
			t.Fatal(err)
		}
		if _, err := e.store.FinishRunReported(ctx, run.ID, domain.RunNeedsAttention, reason, activity, nil, nil); err != nil {
			t.Fatal(err)
		}
		return run
	}
	heldSuccess := child("agent reported success", domain.ActivityFinished)
	if _, _, err := e.store.SetRunReview(ctx, heldSuccess.ID, domain.ReviewReady, ""); err != nil {
		t.Fatal(err)
	}
	heldFailure := child("agent reported failure", domain.ActivityFailed)
	childBlocked := child("blocked: no credentials", domain.ActivityNeedsYou)
	bobs := newRun(bob.ID, domain.LaunchTUI, domain.RunRunning, "", domain.ActivityWorking)
	question := &store.RoomMessage{WorkspaceID: e.ws.ID, RunID: bobs.ID, ActorID: e.member.ID, ActorDisplayName: "Ada", Kind: store.RoomMessageQuestion, Body: "Is the migration safe?", IdempotencyKey: "q1"}
	if err := e.store.CreateRoomMessage(ctx, question); err != nil {
		t.Fatal(err)
	}

	got := attentionItems(t, e, e.member.ID, protocol.AttentionListParams{})
	want := map[domain.RunID][2]string{
		permission.ID:       {protocol.AttentionKindPermission, "Permission requested"},
		refused.ID:          {protocol.AttentionKindNeedsInput, "The model provider refused 3 turns in a row"},
		asks.ID:             {protocol.AttentionKindNeedsInput, "Agent asks: which database?"},
		warned.ID:           {protocol.AttentionKindNeedsInput, "Stopped: the reply reached its token limit — Codex dismissed questions that could not be recorded for you to see: no space left on device · reply to continue"},
		overDisk.ID:         {protocol.AttentionKindNeedsInput, "disk limit: 32.1 GB of 32.0 GB"},
		notStarted.ID:       {protocol.AttentionKindNeedsInput, "Sandbox did not start: fake runtime: no room to start"},
		timer.ID:            {protocol.AttentionKindNeedsInput, "This session has only re-set a timer 3 times"},
		inBand.ID:           {protocol.AttentionKindNeedsInput, "Open the session to see its request"},
		stranded.ID:         {protocol.AttentionKindNeedsInput, "Wait broken: pr:o/r#12:checks resolved, but the agent was not woken · reply to continue"},
		late.ID:             {protocol.AttentionKindNeedsInput, "Stalled: mail from another session arrived at 2026-11-29 03:12 UTC and started no turn · reply to continue"},
		unqueued.ID:         {protocol.AttentionKindNeedsInput, "Stalled: a pull request this session waits on can merge and is not queued: merge or queue it"},
		behind.ID:           {protocol.AttentionKindNeedsInput, "Stalled: a message has waited since 2026-11-29 03:12 UTC behind a turn that shows no progress. Interrupt the turn, or wait for it."},
		disconnected.ID:     {protocol.AttentionKindDisconnected, "Agent disconnected: eof"},
		lost.ID:             {protocol.AttentionKindConversation, "Conversation not restored: open the agent conversation: restore conversation sess-1: Session not found"},
		exited.ID:           {protocol.AttentionKindConversation, "Agent not running: the agent exited with code 0"},
		blocked.ID:          {protocol.AttentionKindBlocked, "Blocked: no credentials"},
		cannotCarry.ID:      {protocol.AttentionKindNeedsInput, "Sandbox did not start: " + carriedOnly},
		childCannotCarry.ID: {protocol.AttentionKindNeedsInput, "Sandbox did not start: " + carriedChild},
		failed.ID:           {protocol.AttentionKindFailed, "Agent reported failure; review the result. Session remains open for follow-up."},
		childBlocked.ID:     {protocol.AttentionKindBlocked, "Blocked: no credentials"},
	}
	for id, w := range want {
		item, ok := got[id]
		if !ok || item.Kind != w[0] || item.Reason != w[1] {
			t.Errorf("session %s = %+v, want kind %q reason %q", id, item, w[0], w[1])
		}
	}
	for _, id := range []domain.RunID{interrupted.ID, finished.ID, paused.ID, working.ID, subsessions.ID, ci.ID, process.ID, lead.ID, heldSuccess.ID, heldFailure.ID, bobs.ID, e.run.ID} {
		if item, ok := got[id]; ok {
			t.Errorf("session %s listed for Ada: %+v", id, item)
		}
	}
	if r := got[permission.ID].Request; r == nil || r.Carry {
		t.Errorf("an agent's permission request = %+v, want it unmarked as carry", r)
	}
	if got[unqueued.ID].Stalled != string(domain.StallReadyNotQueued) {
		t.Errorf("stalled = %q on the session whose pull request nobody queued", got[unqueued.ID].Stalled)
	}
	if got[late.ID].Stalled != string(domain.StallOwedWake) || got[stranded.ID].Stalled != "" || got[asks.ID].Stalled != "" {
		t.Errorf("stalled = %q on the stalled session, %q on a broken wait and %q on a question, want it on the first only",
			got[late.ID].Stalled, got[stranded.ID].Stalled, got[asks.ID].Stalled)
	}
	raw, perr := callJSON(t, e, e.member.ID, protocol.MethodRunGet, protocol.RunIDParams{RunID: string(warned.ID)})
	if perr != nil {
		t.Fatal(perr)
	}
	var record protocol.RunResult
	if err := json.Unmarshal(raw, &record); err != nil {
		t.Fatal(err)
	}
	if record.Run.Reason != "turn ended: max_tokens" || record.Run.Warning != e.runs.warnings[warned.ID] {
		t.Errorf("the session's record shows %q beside %q, want the warning beside its reason", record.Run.Warning, record.Run.Reason)
	}
	p := got[permission.ID]
	if p.Title != "fix the build" || p.Harness != "codex" || p.WorkspaceID != string(e.ws.ID) || p.Request == nil ||
		p.Request.ID != "req-1" || p.Request.Title != "Run npm test" ||
		!slices.Equal(p.Request.Options, []protocol.AttentionOption{{ID: "a1", Label: "Allow", Kind: "allow_once"}, {ID: "a2", Label: "Always allow", Kind: "allow_always"}}) {
		t.Errorf("permission item = %+v request %+v", p, p.Request)
	}

	forBob := attentionItems(t, e, bob.ID, protocol.AttentionListParams{WorkspaceID: string(e.ws.ID)})
	if len(forBob) != 1 {
		t.Fatalf("Bob's items = %+v, want only his room question", forBob)
	}
	q := forBob[bobs.ID]
	if q.Kind != protocol.AttentionKindRoomQuestion || q.Reason != "Ada asked you: Is the migration safe?" ||
		q.Message == nil || q.Message.ID != question.ID || q.Message.From != string(e.member.ID) {
		t.Errorf("room question = %+v message %+v", q, q.Message)
	}

	if _, perr := callJSON(t, e, e.member.ID, protocol.MethodAttentionList, protocol.AttentionListParams{WorkspaceID: "ws_missing"}); perr == nil || perr.Code != protocol.CodeNotFound {
		t.Errorf("unknown workspace = %v, want CodeNotFound", perr)
	}
}

func TestAttentionListCarriesTheLinkOfALinkRequest(t *testing.T) {
	e := newTestEnv(t, func(cfg *Config) { cfg.Control = control.New(control.Config{}) })
	run := &domain.Run{WorkspaceID: e.ws.ID, MemberID: e.member.ID, Task: "sign in", Harness: "codex", Mode: domain.LaunchACP, ACP: true, Status: domain.RunRunning}
	if err := e.store.CreateRun(t.Context(), run); err != nil {
		t.Fatal(err)
	}
	if _, err := e.store.UpdateRunStatus(t.Context(), run.ID, domain.RunNeedsAttention, "", domain.ActivityNeedsYou, nil, nil); err != nil {
		t.Fatal(err)
	}
	e.runs.mu.Lock()
	e.runs.acpPending = map[domain.RunID][]acphost.Request{run.ID: {{
		ID: "req-1", Kind: acphost.RequestLink, Title: "Sign in to GitHub", URL: "https://github.com/login/device",
		Options: []acphost.Option{{ID: "accept", Name: "Accept"}, {ID: "decline", Name: "Decline"}},
	}}}
	e.runs.mu.Unlock()

	item := attentionItems(t, e, e.member.ID, protocol.AttentionListParams{})[run.ID]
	if item.Kind != protocol.AttentionKindQuestion || item.Request == nil ||
		item.Request.Kind != "question" || item.Request.URL != "https://github.com/login/device" || len(item.Request.Options) != 2 {
		t.Errorf("link request item = %+v request %+v", item, item.Request)
	}
}

func TestPlainReasonMatchesTheDashboard(t *testing.T) {
	for reason, want := range map[string]string{
		"killed":                         "Stopped",
		"agent exited 2: boom":           "Agent exited with code 2: boom",
		"turn ended: max_tokens":         "Stopped: the reply reached its token limit",
		"turn ended: refusal":            "Stopped: the model provider refused the turn",
		"turn ended: end_turn":           "The agent finished its turn",
		"turn ended: other":              "The agent's turn ended (other)",
		"working in background: 2 tasks": "Working in background: 2 tasks",
		"working in background":          "Working in background",
		"no update for 30m":              "No update for 30m",
		"no update for 30m: CI on PR 12": "No update for 30m: CI on PR 12",
		"waiting for 2 workers":          "Waiting for 2 subsessions",
		"something new":                  "something new",
		"enhanced session failed: open the agent conversation: restore conversation c1: Session not found": "Conversation not restored: restore conversation c1: Session not found",
		"enhanced session failed: open the agent conversation: session/new: Authentication required":       "Enhanced could not start: open the agent conversation: session/new: Authentication required",
	} {
		if got := plainReason(reason); got != want {
			t.Errorf("plainReason(%q) = %q, want %q", reason, got, want)
		}
	}
}

func TestAttentionListFindsRoomRequestsBeyondTheNewestPage(t *testing.T) {
	e := newTestEnv(t, func(cfg *Config) { cfg.Control = control.New(control.Config{}) })
	ctx := t.Context()
	_, bob := addMember(t, e, "Bob", domain.RoleCollaborator, false)
	bobs := &domain.Run{WorkspaceID: e.ws.ID, MemberID: bob.ID, Task: "bob's task", Harness: "claude", Mode: domain.LaunchTUI, Status: domain.RunRunning}
	if err := e.store.CreateRun(ctx, bobs); err != nil {
		t.Fatal(err)
	}
	via := map[string]string{"q": domain.ViaAssistant, "s": "the \u0410ssistant"}
	post := func(run domain.RunID, kind store.RoomMessageKind, state store.RoomMessageState, body, key string) *store.RoomMessage {
		t.Helper()
		m := &store.RoomMessage{WorkspaceID: e.ws.ID, RunID: run, ActorID: e.member.ID, Kind: kind, State: state, Body: body, IdempotencyKey: key, Via: via[key]}
		if err := e.store.CreateRoomMessage(ctx, m); err != nil {
			t.Fatal(err)
		}
		return m
	}
	question := post(bobs.ID, store.RoomMessageQuestion, "", "Is the migration safe?", "q")
	steer := post(e.run.ID, store.RoomMessageSteerRequest, store.RoomMessageQueued, "stop and rebase", "s")
	for i := range store.MaxCollaborationPageSize + 20 {
		post(bobs.ID, store.RoomMessageComment, "", "noise", fmt.Sprintf("b%d", i))
		post(e.run.ID, store.RoomMessageComment, "", "noise", fmt.Sprintf("a%d", i))
	}
	if _, _, err := e.srv.cfg.Control.Acquire(string(e.run.ID), string(bob.ID), "bob-tab", false); err != nil {
		t.Fatal(err)
	}

	got := attentionItems(t, e, bob.ID, protocol.AttentionListParams{})
	if q := got[bobs.ID]; q.Kind != protocol.AttentionKindRoomQuestion || q.Message == nil || q.Message.ID != question.ID ||
		q.Reason != "Ada's Assistant asked you: Is the migration safe?" || q.Message.Via != domain.ViaAssistant {
		t.Errorf("room question = %+v, want %s", q, question.ID)
	}
	if q := got[e.run.ID]; q.Kind != protocol.AttentionKindQueuedMessage || q.Reason != "Ada (the \u0410ssistant connector) sent a message, approve to deliver" || q.Message == nil || q.Message.ID != steer.ID {
		t.Errorf("queued message = %+v, want %s", q, steer.ID)
	}

	wake := &store.RoomMessage{WorkspaceID: e.ws.ID, RunID: bobs.ID, ActorID: bob.ID, Kind: store.RoomMessageSteerRequest, Body: "1 unread message from another agent.", IdempotencyKey: "wake", Via: domain.ViaAgentMail}
	if err := e.store.CreateRoomMessage(ctx, wake); err != nil {
		t.Fatal(err)
	}
	if _, _, err := e.srv.cfg.Control.Acquire(string(bobs.ID), string(bob.ID), "bob-tab", false); err != nil {
		t.Fatal(err)
	}
	second := post(bobs.ID, store.RoomMessageQuestion, "", "And the backup?", "q2")
	other := post(e.run.ID, store.RoomMessageSteerRequest, store.RoomMessageQueued, "use main", "s2")
	messages := map[string]protocol.AttentionItem{}
	for _, it := range attentionResult(t, e, bob.ID).Items {
		if it.Message != nil {
			messages[it.Message.ID] = it
		}
	}
	for _, m := range []*store.RoomMessage{question, second, steer, other, wake} {
		if messages[m.ID].RunID != string(m.RunID) {
			t.Fatalf("request %s hidden by another request: %+v", m.ID, messages)
		}
	}
	if q := messages[wake.ID]; q.Kind != protocol.AttentionKindQueuedMessage || q.Message.Via != domain.ViaAgentMail || q.Reason != domain.AgentMailReason {
		t.Errorf("a held mail wake on the controller's own session = %+v, want it listed as agent mail", q)
	}

	e.srv.cfg.Store = noOpenRoomRequests{e.store}
	if q := attentionItems(t, e, bob.ID, protocol.AttentionListParams{})[bobs.ID]; q.Kind != protocol.AttentionKindRoomQuestion || q.Reason != "A teammate asked a question" || q.Message != nil {
		t.Errorf("room question without its text = %+v", q)
	}
}

func TestAttentionKeepsIndependentRequestsBesideABlocker(t *testing.T) {
	e := newTestEnv(t, nil)
	stamp, err := e.store.UpdateRunStatus(t.Context(), e.run.ID, domain.RunNeedsAttention, "blocked: missing access", domain.ActivityNeedsYou, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	e.runs.mu.Lock()
	e.runs.acpPending = map[domain.RunID][]acphost.Request{e.run.ID: {
		{ID: "first", Kind: acphost.RequestPermission}, {ID: "second", Kind: acphost.RequestPermission},
	}}
	e.runs.mu.Unlock()
	list := attentionResult(t, e, e.member.ID)
	if len(list.Items) != 3 || list.Items[0].Kind != protocol.AttentionKindBlocked || list.Items[0].StatusSeq != stamp.StatusSeq ||
		list.Items[1].Request.ID != "first" || list.Items[2].Request.ID != "second" {
		t.Fatalf("want both permissions and the blocker: %+v", list.Items)
	}
}

type noOpenRoomRequests struct{ store.Store }

func (noOpenRoomRequests) ListOpenRoomRequests(context.Context, domain.RunID) ([]*store.RoomMessage, error) {
	return nil, nil
}

func TestCompareSinceOrdersByTimeUnknownLast(t *testing.T) {
	got := []string{"", "2026-10-22T10:00:00Z", "2026-10-22T10:00:00.5Z", "2026-10-22T09:00:00-02:00"}
	slices.SortStableFunc(got, compareSince)
	want := []string{"2026-10-22T10:00:00Z", "2026-10-22T10:00:00.5Z", "2026-10-22T09:00:00-02:00", ""}
	if !slices.Equal(got, want) {
		t.Errorf("sorted = %q, want %q", got, want)
	}
}
