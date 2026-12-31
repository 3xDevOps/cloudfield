package sshd

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/acphost"
	"github.com/cloudfield-ai/cloudfield/internal/collab"
	"github.com/cloudfield-ai/cloudfield/internal/control"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/evidence"
	"github.com/cloudfield-ai/cloudfield/internal/gitengine"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/store"
)

type handlerRoomService struct {
	tookBack          string
	takeBackResult    *store.RoomMessage
	takeBackErr       error
	listPage          *store.RoomMessagePage
	status            collab.Status
	postResult        collab.Result
	postErr           error
	approveResult     collab.Result
	denyResult        *store.RoomMessage
	postInput         collab.MessageInput
	approveID         string
	approveSession    string
	approveGeneration uint64
	deliverID         string
	deliverSession    string
	deliverGeneration uint64
	deliverResult     collab.Result
	denyID            string
	denySession       string
	denyGeneration    uint64
	resolveResult     *store.RoomMessage
	resolveErr        error
	resolveID         string
	resolveBy         domain.MemberID
	resolveOutcome    store.RoomResolution
	protectRun        domain.RunID
}

func (f *handlerRoomService) List(context.Context, domain.WorkspaceID, domain.RunID, string, int) (*store.RoomMessagePage, error) {
	if f.listPage == nil {
		return &store.RoomMessagePage{}, nil
	}
	return f.listPage, nil
}

func (f *handlerRoomService) Status(context.Context, domain.WorkspaceID, domain.RunID) (collab.Status, error) {
	return f.status, nil
}

func (f *handlerRoomService) Post(_ context.Context, in collab.MessageInput) (collab.Result, error) {
	f.postInput = in
	return f.postResult, f.postErr
}

func (f *handlerRoomService) ApproveNow(_ context.Context, id string, _ domain.MemberID, session string, generation uint64) (collab.Result, error) {
	f.approveID = id
	f.approveSession = session
	f.approveGeneration = generation
	return f.approveResult, nil
}
func (f *handlerRoomService) DeliverNow(_ context.Context, id string, _ domain.MemberID, session string, generation uint64) (collab.Result, error) {
	f.deliverID, f.deliverSession, f.deliverGeneration = id, session, generation
	return f.deliverResult, nil
}
func (f *handlerRoomService) Deny(_ context.Context, id string, _ domain.MemberID, session string, generation uint64) (*store.RoomMessage, error) {
	f.denyID = id
	f.denySession = session
	f.denyGeneration = generation
	return f.denyResult, nil
}
func (f *handlerRoomService) Resolve(_ context.Context, id string, by domain.MemberID, outcome store.RoomResolution) (*store.RoomMessage, error) {
	f.resolveID = id
	f.resolveBy = by
	f.resolveOutcome = outcome
	return f.resolveResult, f.resolveErr
}
func (f *handlerRoomService) Protect(_ context.Context, run domain.RunID, _ domain.MemberID) error {
	f.protectRun = run
	return nil
}

func (f *handlerRoomService) TakeBack(_ context.Context, _ domain.WorkspaceID, _ domain.RunID, id string, by domain.MemberID) (*store.RoomMessage, error) {
	f.tookBack = id + ":" + string(by)
	return f.takeBackResult, f.takeBackErr
}

func (f *handlerRoomService) SeeMentions(context.Context, domain.MemberID, []string) error {
	return nil
}

type persistentRoomService struct {
	db   store.Store
	last collab.MessageInput
}

func (f *persistentRoomService) List(ctx context.Context, ws domain.WorkspaceID, run domain.RunID, before string, limit int) (*store.RoomMessagePage, error) {
	return f.db.ListRoomMessages(ctx, ws, run, before, limit)
}

func (f *persistentRoomService) Status(context.Context, domain.WorkspaceID, domain.RunID) (collab.Status, error) {
	return collab.Status{}, nil
}

func (f *persistentRoomService) Post(ctx context.Context, in collab.MessageInput) (collab.Result, error) {
	f.last = in
	m := &store.RoomMessage{
		WorkspaceID: in.WorkspaceID, RunID: in.RunID, ActorID: in.ActorID,
		Kind: in.Kind, Body: in.Body, Attachments: in.Attachments, Anchor: in.Anchor,
		CorrelationID: in.CorrelationID, IdempotencyKey: in.IdempotencyKey, Via: domain.ViaFrom(ctx),
	}
	if err := f.db.CreateRoomMessage(ctx, m); err != nil {
		return collab.Result{}, err
	}
	return collab.Result{Message: m}, nil
}

func (f *persistentRoomService) ApproveNow(ctx context.Context, id string, _ domain.MemberID, _ string, _ uint64) (collab.Result, error) {
	m, err := f.db.GetRoomMessage(ctx, id)
	return collab.Result{Message: m}, err
}

func (f *persistentRoomService) DeliverNow(ctx context.Context, id string, _ domain.MemberID, _ string, _ uint64) (collab.Result, error) {
	m, err := f.db.GetRoomMessage(ctx, id)
	return collab.Result{Message: m}, err
}

func (f *persistentRoomService) Deny(ctx context.Context, id string, _ domain.MemberID, _ string, _ uint64) (*store.RoomMessage, error) {
	return f.db.GetRoomMessage(ctx, id)
}

func (f *persistentRoomService) Resolve(ctx context.Context, id string, by domain.MemberID, outcome store.RoomResolution) (*store.RoomMessage, error) {
	return f.db.ResolveRoomMessage(ctx, id, outcome, by, time.Now().UTC())
}

func (f *persistentRoomService) Protect(ctx context.Context, run domain.RunID, _ domain.MemberID) error {
	return f.db.SetRunProtected(ctx, run, true)
}

func (f *persistentRoomService) TakeBack(ctx context.Context, _ domain.WorkspaceID, _ domain.RunID, id string, by domain.MemberID) (*store.RoomMessage, error) {
	if err := f.db.TakeBackRoomMessage(ctx, id, by, time.Now().UTC()); err != nil {
		return nil, err
	}
	return f.db.GetRoomMessage(ctx, id)
}

func (f *persistentRoomService) SeeMentions(ctx context.Context, member domain.MemberID, ids []string) error {
	_, err := f.db.SeeMentions(ctx, member, ids, time.Now())
	return err
}

type handlerEvidenceService struct {
	packet      protocol.EvidencePacket
	list        protocol.EvidencePacketListResult
	patch       gitengine.Patch
	transcript  []byte
	capture     protocol.EvidencePacket
	captureErr  error
	captureSeen bool
	onCapture   func()
}

func (f *handlerEvidenceService) List(_ context.Context, _ domain.WorkspaceID, _ domain.RunID, _ string, _ int, shows func(domain.RunID) bool) (protocol.EvidencePacketListResult, error) {
	out := f.list
	out.Packets = slices.DeleteFunc(slices.Clone(out.Packets), func(p protocol.EvidencePacket) bool { return !shows(domain.RunID(p.RunID)) })
	return out, nil
}

func (f *handlerEvidenceService) Get(context.Context, domain.WorkspaceID, string) (protocol.EvidencePacket, error) {
	return f.packet, nil
}

func (f *handlerEvidenceService) RenderPatch(context.Context, domain.WorkspaceID, string, int) (gitengine.Patch, error) {
	return f.patch, nil
}

func (f *handlerEvidenceService) ReadTranscript(context.Context, domain.WorkspaceID, string, int) ([]byte, bool, error) {
	return f.transcript, false, nil
}
func (f *handlerEvidenceService) Capture(context.Context, evidence.Request) (protocol.EvidencePacket, error) {
	f.captureSeen = true
	if f.onCapture != nil {
		f.onCapture()
	}
	return f.capture, f.captureErr
}

func handlerPacket(id string, ws domain.WorkspaceID, run domain.RunID, creator domain.MemberID) *store.EvidencePacket {
	return &store.EvidencePacket{
		ID:             id,
		WorkspaceID:    ws,
		RunID:          run,
		CreatorID:      creator,
		Trigger:        store.EvidenceFinish,
		IdempotencyKey: "packet-" + id,
		EventBoundary:  1,
	}
}

func handlerRoomMessage(id string, ws domain.WorkspaceID, run domain.RunID, actor domain.MemberID) *store.RoomMessage {
	return &store.RoomMessage{
		ID:             id,
		WorkspaceID:    ws,
		RunID:          run,
		ActorID:        actor,
		Kind:           store.RoomMessageSteerRequest,
		Body:           "please continue",
		IdempotencyKey: "message-" + id,
		State:          store.RoomMessageQueued,
		CreatedAt:      time.Now().UTC(),
		UpdatedAt:      time.Now().UTC(),
	}
}

func handlerCallJSON(t *testing.T, e *testEnv, member domain.MemberID, method string, params any, result any) error {
	t.Helper()
	rawParams, err := json.Marshal(params)
	if err != nil {
		return err
	}
	rawResult, perr := e.srv.Local(member).Call(context.Background(), method, rawParams)
	if perr != nil {
		return perr
	}
	if result == nil || len(rawResult) == 0 {
		return nil
	}
	return json.Unmarshal(rawResult, result)
}

func TestRoomHandlersPermissionsBoundsAndMutations(t *testing.T) {
	e := newTestEnv(t, nil)
	rooms := &handlerRoomService{
		listPage:   &store.RoomMessagePage{Items: []*store.RoomMessage{handlerRoomMessage("room-1", e.ws.ID, e.run.ID, e.member.ID)}},
		postResult: collab.Result{Message: handlerRoomMessage("room-2", e.ws.ID, e.run.ID, e.member.ID), Receipt: collab.ReceiptSent},
	}
	e.srv.cfg.Services.Rooms = rooms
	_, viewer := addMember(t, e, "Vera", domain.RoleViewer, false)

	var list protocol.RoomMessageListResult
	if err := handlerCallJSON(t, e, viewer.ID, protocol.MethodRunRoomList, protocol.RunRoomListParams{
		WorkspaceID: string(e.ws.ID), RunID: string(e.run.ID), Limit: 1,
	}, &list); err != nil {
		t.Fatalf("room list: %v", err)
	}
	if len(list.Messages) != 1 || list.Messages[0].ID != "room-1" {
		t.Fatalf("room list = %+v", list)
	}
	if err := handlerCallJSON(t, e, viewer.ID, protocol.MethodRunRoomPost, protocol.RunRoomPostParams{
		WorkspaceID: string(e.ws.ID), RunID: string(e.run.ID), Kind: protocol.RoomMessageKind(store.RoomMessageComment), Body: "no", IdempotencyKey: "viewer-post",
	}, nil); err == nil {
		t.Fatal("viewer room post succeeded")
	}
	if err := handlerCallJSON(t, e, e.member.ID, protocol.MethodRunRoomList, protocol.RunRoomListParams{
		WorkspaceID: string(e.ws.ID), RunID: string(e.run.ID), Limit: protocol.CollaborationMaxPageSize + 1,
	}, nil); err == nil {
		t.Fatal("oversized room list succeeded")
	}

	var posted protocol.RunRoomPostResult
	if err := handlerCallJSON(t, e, e.member.ID, protocol.MethodRunRoomPost, protocol.RunRoomPostParams{
		WorkspaceID: string(e.ws.ID), RunID: string(e.run.ID), Kind: protocol.RoomMessageKind(store.RoomMessageComment), Body: "approved", IdempotencyKey: "admin-post",
	}, &posted); err != nil {
		t.Fatalf("admin room post: %v", err)
	}
	if rooms.postInput.ActorID != e.member.ID || rooms.postInput.Kind != store.RoomMessageComment || posted.Receipt != string(collab.ReceiptSent) {
		t.Fatalf("room post input/result = %+v / %+v", rooms.postInput, posted)
	}

	queued := handlerRoomMessage("room-queued", e.ws.ID, e.run.ID, e.member.ID)
	if err := e.store.CreateRoomMessage(context.Background(), queued); err != nil {
		t.Fatalf("create queued message: %v", err)
	}
	rooms.approveResult = collab.Result{Message: queued, Receipt: collab.ReceiptSent}
	var decided protocol.RunRoomDecideResult
	if err := handlerCallJSON(t, e, e.member.ID, protocol.MethodRunRoomDecide, protocol.RunRoomDecideParams{
		MessageID: queued.ID, Decision: "approve", ControlSessionID: "controller-tab", ControlGeneration: 7,
	}, &decided); err != nil {
		t.Fatalf("approve room message: %v", err)
	}
	if rooms.approveID != queued.ID || rooms.approveSession != "controller-tab" || rooms.approveGeneration != 7 || decided.Message.ID != queued.ID {
		t.Fatalf("approve = %+v, service decision=%q/%q/%d", decided, rooms.approveID, rooms.approveSession, rooms.approveGeneration)
	}
	rooms.denyResult = queued
	if err := handlerCallJSON(t, e, e.member.ID, protocol.MethodRunRoomDecide, protocol.RunRoomDecideParams{
		MessageID: queued.ID, Decision: "deny", ControlSessionID: "controller-tab", ControlGeneration: 7,
	}, &decided); err != nil {
		t.Fatalf("deny room message: %v", err)
	}
	if rooms.denyID != queued.ID || rooms.denySession != "controller-tab" || rooms.denyGeneration != 7 {
		t.Fatalf("deny service decision=%q/%q/%d", rooms.denyID, rooms.denySession, rooms.denyGeneration)
	}
	rooms.deliverResult = collab.Result{Message: queued, NotDelivered: "the session is paused"}
	if err := handlerCallJSON(t, e, e.member.ID, protocol.MethodRunRoomDecide, protocol.RunRoomDecideParams{
		MessageID: queued.ID, Decision: "deliver", ControlSessionID: "controller-tab", ControlGeneration: 7,
	}, &decided); err != nil {
		t.Fatalf("deliver room message: %v", err)
	}
	if rooms.deliverID != queued.ID || rooms.deliverSession != "controller-tab" || rooms.deliverGeneration != 7 || decided.NotDelivered != "the session is paused" {
		t.Fatalf("deliver = %+v, service decision=%q/%q/%d", decided, rooms.deliverID, rooms.deliverSession, rooms.deliverGeneration)
	}
}

func TestRoomResolveHandlerRoutesValidatesAndGuardsMembership(t *testing.T) {
	e := newTestEnv(t, nil)
	msg := handlerRoomMessage("room-note", e.ws.ID, e.run.ID, e.member.ID)
	msg.Kind = store.RoomMessageComment
	if err := e.store.CreateRoomMessage(context.Background(), msg); err != nil {
		t.Fatalf("create comment: %v", err)
	}
	rooms := &handlerRoomService{resolveResult: handlerRoomMessage("room-note", e.ws.ID, e.run.ID, e.member.ID)}
	rooms.resolveResult.Resolution = store.RoomResolutionDone
	e.srv.cfg.Services.Rooms = rooms

	var resolved protocol.RunRoomResolveResult
	if err := handlerCallJSON(t, e, e.member.ID, protocol.MethodRunRoomResolve, protocol.RunRoomResolveParams{
		MessageID: msg.ID, Outcome: protocol.RoomResolutionDone,
	}, &resolved); err != nil {
		t.Fatalf("resolve room message: %v", err)
	}
	if rooms.resolveID != msg.ID || rooms.resolveBy != e.member.ID || rooms.resolveOutcome != store.RoomResolutionDone ||
		resolved.Message.Resolution != protocol.RoomResolutionDone {
		t.Fatalf("resolve = %+v, service call id=%q by=%q outcome=%q", resolved, rooms.resolveID, rooms.resolveBy, rooms.resolveOutcome)
	}

	if err := handlerCallJSON(t, e, e.member.ID, protocol.MethodRunRoomResolve, protocol.RunRoomResolveParams{
		MessageID: msg.ID, Outcome: "archived",
	}, nil); err == nil {
		t.Fatal("invalid outcome succeeded")
	}
	if err := handlerCallJSON(t, e, e.member.ID, protocol.MethodRunRoomResolve, protocol.RunRoomResolveParams{
		Outcome: protocol.RoomResolutionDone,
	}, nil); err == nil {
		t.Fatal("missing message_id succeeded")
	}

	// The View guard fences out a pending member before the service runs.
	_, pending := addMember(t, e, "Pending", domain.RoleCollaborator, true)
	if err := handlerCallJSON(t, e, pending.ID, protocol.MethodRunRoomResolve, protocol.RunRoomResolveParams{
		MessageID: msg.ID, Outcome: protocol.RoomResolutionDone,
	}, nil); err == nil {
		t.Fatal("pending member resolve succeeded")
	}
}

func TestRoomStatusAndLegacyInjectAndProtect(t *testing.T) {
	e := newTestEnv(t, nil)
	rooms := &handlerRoomService{
		status:     collab.Status{WorkspaceID: e.ws.ID, RunID: e.run.ID, Protected: true, HasController: true, Controller: controlSnapshot(e.member.ID), QueuedSteers: 3},
		postResult: collab.Result{Message: handlerRoomMessage("room-steer", e.ws.ID, e.run.ID, e.member.ID)},
	}
	e.srv.cfg.Services.Rooms = rooms

	var status protocol.RunRoomStatusResult
	if err := handlerCallJSON(t, e, e.member.ID, protocol.MethodRunRoomStatus, protocol.RunRoomStatusParams{
		WorkspaceID: string(e.ws.ID), RunID: string(e.run.ID),
	}, &status); err != nil {
		t.Fatalf("room status: %v", err)
	}
	if !status.Protected || status.Controller == nil || status.Controller.MemberID != string(e.member.ID) ||
		status.Controller.ControlSessionID != "private" || status.QueuedSteers != 3 {
		t.Fatalf("room status = %+v", status)
	}

	var injected protocol.RunRoomPostResult
	if err := handlerCallJSON(t, e, e.member.ID, protocol.MethodRunInject, protocol.RunInjectParams{
		RunID: string(e.run.ID), Message: "queued steer", IdempotencyKey: "legacy-inject-test",
	}, &injected); err != nil {
		t.Fatalf("legacy run.inject: %v", err)
	}
	if rooms.postInput.Kind != store.RoomMessageSteerRequest || rooms.postInput.Body != "queued steer" ||
		rooms.postInput.IdempotencyKey != "legacy-inject-test" || rooms.postInput.ControllerSessionID != "" {
		t.Fatalf("legacy inject bypassed room queue: %+v", rooms.postInput)
	}
	if err := handlerCallJSON(t, e, e.member.ID, protocol.MethodRunProtect, protocol.RunProtectParams{
		RunID: string(e.run.ID), Protected: true,
	}, nil); err != nil {
		t.Fatalf("run.protect: %v", err)
	}
	if rooms.protectRun != e.run.ID {
		t.Fatalf("protect run = %q, want %q", rooms.protectRun, e.run.ID)
	}
}

// A message wakes a sleeping session for its agent to take it. A Standard
// session whose agent is not running holds the message, so nothing wakes.
func TestAMessageWakesNoSessionWhoseAgentIsNotRunning(t *testing.T) {
	for name, tc := range map[string]struct {
		mode  domain.LaunchMode
		why   string
		wakes bool
	}{
		"the agent runs":                 {domain.LaunchTUI, "", true},
		"a terminal that runs a shell":   {domain.LaunchTUI, "the agent exited with code 0", false},
		"an Enhanced conversation waits": {domain.LaunchACP, "restore conversation sess-1: Session not found", true},
	} {
		t.Run(name, func(t *testing.T) {
			e := newTestEnv(t, nil)
			run := &domain.Run{WorkspaceID: e.ws.ID, MemberID: e.member.ID, Harness: "claude", Mode: tc.mode, ACP: tc.mode == domain.LaunchACP, Status: domain.RunRunning}
			if err := e.store.CreateRun(t.Context(), run); err != nil {
				t.Fatal(err)
			}
			e.runs.mu.Lock()
			e.runs.conversationErrs = map[domain.RunID]string{run.ID: tc.why}
			e.runs.mu.Unlock()
			e.srv.cfg.Services.Rooms = &handlerRoomService{postResult: collab.Result{Message: handlerRoomMessage("room-steer", e.ws.ID, run.ID, e.member.ID)}}
			if err := handlerCallJSON(t, e, e.member.ID, protocol.MethodRunInject, protocol.RunInjectParams{
				RunID: string(run.ID), Message: "carry on", IdempotencyKey: "wake-test",
			}, nil); err != nil {
				t.Fatalf("run.inject: %v", err)
			}
			e.runs.mu.Lock()
			woke := slices.Contains(e.runs.woken, run.ID)
			e.runs.mu.Unlock()
			if woke != tc.wakes {
				t.Fatalf("the message woke the session: %v, want %v", woke, tc.wakes)
			}
		})
	}
}

func controlSnapshot(member domain.MemberID) control.Snapshot {
	return control.Snapshot{MemberID: member, AcquiredAt: time.Now().UTC(), ExpiresAt: time.Now().UTC().Add(time.Minute), SessionID: "private", Generation: 99}
}

func TestEvidenceHandlersScopeAndBoundedReads(t *testing.T) {
	e := newTestEnv(t, nil)
	stored := handlerPacket("packet-1", e.ws.ID, e.run.ID, e.member.ID)
	if err := e.store.CreateEvidencePacket(context.Background(), stored); err != nil {
		t.Fatalf("create packet: %v", err)
	}
	packet := protocol.EvidencePacketFromStore(stored)
	evidenceFake := &handlerEvidenceService{
		packet:     packet,
		list:       protocol.EvidencePacketListResult{Packets: []protocol.EvidencePacket{packet}},
		patch:      gitengine.Patch{Text: "diff --git a/a b/a", Truncated: true},
		transcript: []byte("shell output"),
	}
	e.srv.cfg.Services.Evidence = evidenceFake

	var got protocol.RunEvidenceGetResult
	if err := handlerCallJSON(t, e, e.member.ID, protocol.MethodRunEvidenceGet, protocol.RunEvidenceGetParams{
		WorkspaceID: string(e.ws.ID), PacketID: stored.ID,
	}, &got); err != nil {
		t.Fatalf("evidence get: %v", err)
	}
	if got.Packet.ID != stored.ID {
		t.Fatalf("evidence packet = %+v", got.Packet)
	}
	var patch protocol.RunEvidencePatchResult
	if err := handlerCallJSON(t, e, e.member.ID, protocol.MethodRunEvidencePatch, protocol.RunEvidencePatchParams{
		WorkspaceID: string(e.ws.ID), PacketID: stored.ID, MaxBytes: 128,
	}, &patch); err != nil {
		t.Fatalf("evidence patch: %v", err)
	}
	if patch.Patch != evidenceFake.patch.Text || !patch.Truncated {
		t.Fatalf("evidence patch = %+v", patch)
	}
	var transcript protocol.RunEvidenceTranscriptResult
	if err := handlerCallJSON(t, e, e.member.ID, protocol.MethodRunEvidenceTranscript, protocol.RunEvidenceTranscriptParams{
		WorkspaceID: string(e.ws.ID), PacketID: stored.ID, MaxBytes: 128,
	}, &transcript); err != nil {
		t.Fatalf("evidence transcript: %v", err)
	}
	decoded, err := base64.StdEncoding.DecodeString(transcript.DataBase64)
	if err != nil || string(decoded) != string(evidenceFake.transcript) {
		t.Fatalf("transcript = %q, decode error=%v", transcript.DataBase64, err)
	}
	if err := handlerCallJSON(t, e, e.member.ID, protocol.MethodRunEvidenceTranscript, protocol.RunEvidenceTranscriptParams{
		WorkspaceID: string(e.ws.ID), PacketID: stored.ID, MaxBytes: evidence.MaxTranscriptBytes + 1,
	}, nil); err == nil {
		t.Fatal("oversized transcript read succeeded")
	}
	if err := handlerCallJSON(t, e, e.member.ID, protocol.MethodRunEvidenceGet, protocol.RunEvidenceGetParams{
		WorkspaceID: "workspace-not-mine", PacketID: stored.ID,
	}, nil); err == nil {
		t.Fatal("cross-workspace evidence read succeeded")
	}
	var list protocol.EvidencePacketListResult
	if err := handlerCallJSON(t, e, e.member.ID, protocol.MethodRunEvidenceList, protocol.RunEvidenceListParams{
		WorkspaceID: string(e.ws.ID), RunID: string(e.run.ID), Limit: 1,
	}, &list); err != nil || len(list.Packets) != 1 {
		t.Fatalf("evidence list = %+v, err=%v", list, err)
	}
}

func TestHandoffPostsImmediateEvidenceContext(t *testing.T) {
	e := newTestEnv(t, nil)
	_, recipient := addMember(t, e, "Grace", domain.RoleCollaborator, false)
	rooms := &handlerRoomService{postResult: collab.Result{Message: handlerRoomMessage("handoff-context", e.ws.ID, e.run.ID, e.member.ID)}}
	capture := &handlerEvidenceService{capture: protocol.EvidencePacket{ID: "handoff-packet"}}
	capture.onCapture = func() {
		if !e.srv.authorizationMu.TryLock() {
			t.Error("handoff holds the authorization lock during evidence capture")
			return
		}
		e.srv.authorizationMu.Unlock()
	}
	e.srv.cfg.Services.Rooms = rooms
	e.srv.cfg.Services.Evidence = capture
	if err := handlerCallJSON(t, e, e.member.ID, protocol.MethodRunHandoff, protocol.RunHandoffParams{
		RunID: string(e.run.ID), ToMemberID: string(recipient.ID),
	}, nil); err != nil {
		t.Fatalf("run.handoff: %v", err)
	}
	if !capture.captureSeen || rooms.postInput.Kind != store.RoomMessageSystem || !strings.Contains(rooms.postInput.Body, "handoff-packet") {
		t.Fatalf("handoff context = capture=%v input=%+v", capture.captureSeen, rooms.postInput)
	}
}

func TestHandoffTransientEvidenceRetriesAndPublishesOneRoomRecord(t *testing.T) {
	e := newTestEnv(t, nil)
	_, recipient := addMember(t, e, "Grace", domain.RoleCollaborator, false)
	rooms := e.srv.cfg.Services.Rooms
	capture := &handlerEvidenceService{
		capture:    protocol.EvidencePacket{ID: "handoff-packet"},
		captureErr: errors.New("temporary capture failure"),
	}
	e.srv.cfg.Services.Evidence = capture
	if err := handlerCallJSON(t, e, e.member.ID, protocol.MethodRunHandoff, protocol.RunHandoffParams{
		RunID: string(e.run.ID), ToMemberID: string(recipient.ID),
	}, nil); err != nil {
		t.Fatalf("run.handoff: %v", err)
	}
	outbox := e.store.(store.HandoffOutboxStore)
	pending, err := outbox.ListPendingHandoffOutbox(t.Context(), 10)
	if err != nil || len(pending) != 1 {
		t.Fatalf("pending handoff after transient capture = %v, err=%v", pending, err)
	}
	if pending[0].EvidenceState != store.HandoffEvidencePending ||
		pending[0].PublicationState != store.HandoffPublicationPending {
		t.Fatalf("transient capture settled permanently = %+v", pending[0])
	}

	capture.captureErr = nil
	e.srv.processHandoffOutbox(t.Context(), pending[0], outbox, rooms, capture)
	e.srv.processHandoffOutbox(t.Context(), pending[0], outbox, rooms, capture)
	remaining, err := outbox.ListPendingHandoffOutbox(t.Context(), 10)
	if err != nil || len(remaining) != 0 {
		t.Fatalf("pending handoff after replay = %v, err=%v", remaining, err)
	}
	page, err := e.store.ListRoomMessages(t.Context(), e.ws.ID, e.run.ID, "", 10)
	if err != nil || len(page.Items) != 1 {
		t.Fatalf("handoff room records = %v, err=%v; duplicate replay", page, err)
	}
	if !strings.Contains(page.Items[0].Body, "handoff-packet") {
		t.Fatalf("handoff room record = %q, want packet attribution", page.Items[0].Body)
	}
}

// The member who asked for a held mail wake reads the refusal on its card.
func TestAMailWakeRefusedOverADraftTellsTheMemberWhatToDo(t *testing.T) {
	refused := fmt.Errorf("%w: scheduler: %w", collab.ErrWakeNotTyped, domain.ErrWakeDraft)
	want := "collab: the line was not typed and stays queued: scheduler: typed wake held: the terminal may have text that was not sent; send it with Enter and the line is typed after that"
	if got := collaborationRPCError(refused); got.Code != protocol.CodeUnavailable || got.Message != want {
		t.Fatalf("refusal = %+v, want %q", got, want)
	}
	held := fmt.Errorf("%w: scheduler: %w: the terminal printed 120ms ago", collab.ErrWakeNotTyped, domain.ErrWakeHeld)
	if got := collaborationRPCError(held); got.Code != protocol.CodeUnavailable || got.Message != held.Error() {
		t.Fatalf("another refusal = %+v, want the server's error %q", got, held)
	}
}

// run.room.list with an idempotency key answers what became of the caller's
// own message under that key. Another member's key, a key of another
// session and a key nobody used all answer alike, with no message, and a
// member who may not view the session is refused.
func TestRoomListByIdempotencyKeyFindsOnlyTheCallersMessage(t *testing.T) {
	e := newTestEnv(t, nil)
	e.srv.cfg.Services.Rooms = &handlerRoomService{}
	_, vera := addMember(t, e, "Vera", domain.RoleViewer, false)
	mine := handlerRoomMessage("room-mine", e.ws.ID, e.run.ID, e.member.ID)
	mine.IdempotencyKey = "key-1"
	if err := e.store.CreateRoomMessage(t.Context(), mine); err != nil {
		t.Fatal(err)
	}
	lookup := func(member domain.MemberID, run domain.RunID, key string) (protocol.RoomMessageListResult, error) {
		var res protocol.RoomMessageListResult
		err := handlerCallJSON(t, e, member, protocol.MethodRunRoomList, protocol.RunRoomListParams{
			WorkspaceID: string(e.ws.ID), RunID: string(run), IdempotencyKey: key}, &res)
		return res, err
	}
	got, err := lookup(e.member.ID, e.run.ID, "key-1")
	if err != nil || !got.ByKey || len(got.Messages) != 1 || got.Messages[0].ID != mine.ID || got.Messages[0].ActorID != string(e.member.ID) || got.Messages[0].State != protocol.RoomMessageQueued {
		t.Fatalf("the sender's lookup = %+v, %v, want their message", got, err)
	}
	theirs, err := lookup(vera.ID, e.run.ID, "key-1")
	unused, unusedErr := lookup(vera.ID, e.run.ID, "never-used")
	if err != nil || unusedErr != nil || theirs.Messages == nil || len(theirs.Messages) != 0 || len(unused.Messages) != 0 {
		t.Fatalf("another member's lookup of the key = %+v, %v; of an unused key = %+v, %v; want both empty", theirs, err, unused, unusedErr)
	}
	a, _ := json.Marshal(theirs)
	b, _ := json.Marshal(unused)
	if string(a) != string(b) {
		t.Fatalf("another member's key answers %s, an unused key %s: they must not differ", a, b)
	}
	if _, err := lookup(e.member.ID, e.run.ID, strings.Repeat("k", protocol.CollaborationMaxIdempotencyKeyBytes+1)); err == nil {
		t.Fatal("an over-long key was looked up")
	}
	if _, err := lookup(e.member.ID, "run-nope", "key-1"); err == nil {
		t.Fatal("a lookup in a session that does not exist succeeded")
	}
	// The same key in another session of the caller's is another message.
	other := createRunWithStatus(t, e, domain.RunRunning)
	if got, err := lookup(e.member.ID, other.ID, "key-1"); err != nil || len(got.Messages) != 0 {
		t.Fatalf("the key in another session = %+v, %v, want none", got, err)
	}
}

// A member who lost access to the workspace can no longer read what became
// of a message they sent a session in it: the lookup is refused like one in
// a session that does not exist.
func TestRoomListByIdempotencyKeyNeedsViewOfTheSession(t *testing.T) {
	e := newAccessEnv(t, nil)
	e.srv.cfg.Services.Rooms = &handlerRoomService{}
	ctx := context.Background()
	if err := e.db.GrantWorkspace(ctx, e.wsA.ID, e.u.ID, e.member.ID); err != nil {
		t.Fatal(err)
	}
	run := &domain.Run{WorkspaceID: e.wsA.ID, MemberID: e.u.ID, Task: "t", Harness: "claude", Mode: domain.LaunchTUI, Status: domain.RunRunning, Branch: "cloudfield/run-t"}
	if err := e.db.CreateRun(ctx, run); err != nil {
		t.Fatal(err)
	}
	mine := handlerRoomMessage("room-u", e.wsA.ID, run.ID, e.u.ID)
	mine.IdempotencyKey = "key-u"
	if err := e.db.CreateRoomMessage(ctx, mine); err != nil {
		t.Fatal(err)
	}
	params := protocol.RunRoomListParams{WorkspaceID: string(e.wsA.ID), RunID: string(run.ID), IdempotencyKey: "key-u"}
	var res protocol.RoomMessageListResult
	if err := handlerCallJSON(t, e.testEnv, e.u.ID, protocol.MethodRunRoomList, params, &res); err != nil || len(res.Messages) != 1 {
		t.Fatalf("the sender's lookup while they have access = %+v, %v", res, err)
	}
	if err := handlerCallJSON(t, e.testEnv, e.v.ID, protocol.MethodRunRoomList, params, nil); err == nil {
		t.Fatal("a member never granted the workspace looked a key up in its session")
	}
	if err := e.db.RevokeWorkspaceGrant(ctx, e.wsA.ID, e.u.ID, e.member.ID); err != nil {
		t.Fatal(err)
	}
	err := handlerCallJSON(t, e.testEnv, e.u.ID, protocol.MethodRunRoomList, params, nil)
	missing := handlerCallJSON(t, e.testEnv, e.u.ID, protocol.MethodRunRoomList, protocol.RunRoomListParams{WorkspaceID: string(e.wsA.ID), RunID: "run-nope", IdempotencyKey: "key-u"}, nil)
	if err == nil || missing == nil || err.Error() != strings.ReplaceAll(missing.Error(), "run-nope", string(run.ID)) {
		t.Fatalf("after access was revoked the lookup answered %v; of a session that does not exist %v; want the same refusal", err, missing)
	}
}

// A steer queued behind a running turn is marked steerable when its agent
// can take it into that turn, and with the turn's start once it has waited
// there for the ten minutes by the session's clock, whatever its row says.
// The run's queue is read once for the page.
func TestRoomListMarksASteerQueuedBehindARunningTurn(t *testing.T) {
	now := time.Date(2026, 11, 30, 12, 0, 0, 0, time.UTC)
	turn := now.Add(-time.Hour)
	behind := func(ago time.Duration, steerable bool) acphost.Behind {
		return acphost.Behind{QueuedAt: now.Add(-ago), TurnStartedAt: turn, Steerable: steerable}
	}
	runs := &fakeRuns{behind: map[string]acphost.Behind{
		"long": behind(collab.QueuedBehindTurnAfter, true), "recent": behind(collab.QueuedBehindTurnAfter-time.Second, true),
		"taken": behind(time.Hour, true), "unsteerable": behind(time.Hour, false),
	}}
	srv := &Server{cfg: Config{Runs: runs}}
	old := collaborationTime(now.Add(-time.Hour))
	queued := func(id string) protocol.RoomMessage {
		return protocol.RoomMessage{ID: id, RunID: "run", State: protocol.RoomMessageSent, AgentDelivery: "queued", UpdatedAt: old}
	}
	taken := queued("taken")
	taken.AgentDelivery = "delivered"
	messages := []protocol.RoomMessage{queued("long"), queued("recent"), queued("unsteerable"), taken, queued("no-turn")}
	srv.markBehindTurn(t.Context(), messages, now)
	want := map[string]protocol.RoomMessage{
		"long":        {BehindTurnSince: collaborationTime(turn), BehindTurnSteerable: true},
		"recent":      {BehindTurnSteerable: true},
		"unsteerable": {BehindTurnSince: collaborationTime(turn)},
	}
	for _, m := range messages {
		if w := want[m.ID]; m.BehindTurnSince != w.BehindTurnSince || m.BehindTurnSteerable != w.BehindTurnSteerable {
			t.Errorf("%s: behind_turn_since %q steerable %v, want %q %v", m.ID, m.BehindTurnSince, m.BehindTurnSteerable, w.BehindTurnSince, w.BehindTurnSteerable)
		}
	}
	if runs.behindReads != 1 {
		t.Errorf("the run's queue was read %d times for one page, want once", runs.behindReads)
	}
}

// A message queued for the agent of an Enhanced session with no conversation
// open is behind no turn: it is marked as waiting for the conversation. One
// a Standard session holds while its agent is not running is not.
func TestRoomListMarksAMessageThatWaitsForAConversation(t *testing.T) {
	e := newTestEnv(t, nil)
	shell := &domain.Run{WorkspaceID: e.ws.ID, MemberID: e.member.ID, Harness: "claude", Mode: domain.LaunchTUI, Status: domain.RunRunning}
	waits := &domain.Run{WorkspaceID: e.ws.ID, MemberID: e.member.ID, Harness: "claude", Mode: domain.LaunchACP, ACP: true, Status: domain.RunRunning}
	for _, run := range []*domain.Run{shell, waits} {
		if err := e.store.CreateRun(t.Context(), run); err != nil {
			t.Fatal(err)
		}
	}
	e.runs.mu.Lock()
	e.runs.conversationErrs = map[domain.RunID]string{
		waits.ID: "restore conversation c1: Session not found",
		shell.ID: "the agent exited with code 0",
	}
	e.runs.mu.Unlock()
	queued := func(id string, run domain.RunID) protocol.RoomMessage {
		return protocol.RoomMessage{ID: id, RunID: string(run), State: protocol.RoomMessageSent, AgentDelivery: "queued"}
	}
	taken := queued("taken", waits.ID)
	taken.AgentDelivery = "delivered"
	messages := []protocol.RoomMessage{queued("held", waits.ID), taken, queued("behind", e.run.ID), queued("shell", shell.ID)}
	e.srv.markBehindTurn(t.Context(), messages, time.Now())
	for _, m := range messages {
		if m.AwaitsConversation != (m.ID == "held") {
			t.Errorf("%s: awaits_conversation %v", m.ID, m.AwaitsConversation)
		}
	}
}

// A message the member's assistant sends into a session or posts to its room
// is stored under the member with the assistant's via, which the call cannot
// name; the dashboard's carries none. A connector named exactly as the mark
// is refused, and one named like it posts under its own name.
func TestAssistantMessagesCarryTheAssistantsVia(t *testing.T) {
	e := newTestEnv(t, nil)
	ctx := context.Background()
	ws, run := string(e.ws.ID), string(e.run.ID)
	call := func(l *Local, method, params string) *protocol.Error {
		_, perr := l.Call(ctx, method, json.RawMessage(params))
		return perr
	}
	inject := func(key string) string {
		return `{"run_id":"` + run + `","message":"hello","idempotency_key":"` + key + `","via":"ChatGPT"}`
	}
	post := func(key string) string {
		return `{"workspace_id":"` + ws + `","run_id":"` + run + `","kind":"comment","body":"note","idempotency_key":"` + key + `","via":"ChatGPT"}`
	}
	assistant, dashboard := e.srv.AssistantLocal(e.member.ID), e.srv.Local(e.member.ID)
	for _, c := range []struct {
		l      *Local
		method string
		params string
	}{
		{assistant, protocol.MethodRunInject, inject("assistant-inject")},
		{assistant, protocol.MethodRunRoomPost, post("assistant-post")},
		{dashboard, protocol.MethodRunInject, inject("dashboard-inject")},
		{dashboard, protocol.MethodRunRoomPost, post("dashboard-post")},
	} {
		if perr := call(c.l, c.method, c.params); perr != nil {
			t.Fatalf("%s %s: %v", c.method, c.params, perr)
		}
	}
	page, err := e.db.ListRoomMessages(ctx, e.ws.ID, e.run.ID, "", 10)
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]string{"assistant-inject": domain.ViaAssistant, "assistant-post": domain.ViaAssistant, "dashboard-inject": "", "dashboard-post": ""}
	for _, m := range page.Items {
		if v, ok := want[m.IdempotencyKey]; !ok || m.Via != v || m.ActorID != e.member.ID {
			t.Errorf("%s: via %q actor %s, want via %q actor %s", m.IdempotencyKey, m.Via, m.ActorID, v, e.member.ID)
		}
		delete(want, m.IdempotencyKey)
	}
	if len(want) != 0 {
		t.Fatalf("not stored: %v", want)
	}

	for _, name := range []string{"The Assistant", " the assistant"} {
		named := e.srv.ConnectorLocal(ConnectorGrant{Member: e.member.ID}, "con-test", name, []string{ConnectorScopeRead, ConnectorScopeWrite})
		for method, params := range map[string]string{protocol.MethodRunInject: inject("named-inject"), protocol.MethodRunRoomPost: post("named-post")} {
			if perr := call(named, method, params); perr == nil || !strings.Contains(perr.Message, "is reserved") {
				t.Errorf("%s from a connector named %q = %v, want it refused", method, name, perr)
			}
		}
	}
	lookAlike := "the " + string(rune(0x410)) + "ssistant"
	alike := e.srv.ConnectorLocal(ConnectorGrant{Member: e.member.ID}, "con-alike", lookAlike, []string{ConnectorScopeRead, ConnectorScopeWrite})
	if perr := call(alike, protocol.MethodRunRoomPost, post("alike-post")); perr != nil {
		t.Fatalf("post from a connector named %q: %v", lookAlike, perr)
	}
	page, err = e.db.ListRoomMessages(ctx, e.ws.ID, e.run.ID, "", 10)
	if err != nil {
		t.Fatal(err)
	}
	vias := map[string]string{}
	for _, m := range page.Items {
		vias[m.IdempotencyKey] = m.Via
	}
	if via, ok := vias["alike-post"]; !ok || via != lookAlike {
		t.Errorf("post from a connector named %q has via %q (stored %v), want its own name", lookAlike, via, ok)
	}
	for _, key := range []string{"named-inject", "named-post"} {
		if _, ok := vias[key]; ok {
			t.Errorf("a refused connector stored %s", key)
		}
	}
}
