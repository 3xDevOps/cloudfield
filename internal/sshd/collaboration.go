package sshd

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/acphost"
	"github.com/cloudfield-ai/cloudfield/internal/collab"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/evidence"
	"github.com/cloudfield-ai/cloudfield/internal/gitengine"
	"github.com/cloudfield-ai/cloudfield/internal/permissions"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/scheduler"
	"github.com/cloudfield-ai/cloudfield/internal/store"
)

// RoomService is the transport seam for the durable run-room service.
type RoomService interface {
	List(context.Context, domain.WorkspaceID, domain.RunID, string, int) (*store.RoomMessagePage, error)
	Status(context.Context, domain.WorkspaceID, domain.RunID) (collab.Status, error)
	Post(context.Context, collab.MessageInput) (collab.Result, error)
	ApproveNow(context.Context, string, domain.MemberID, string, uint64) (collab.Result, error)
	DeliverNow(context.Context, string, domain.MemberID, string, uint64) (collab.Result, error)
	Deny(context.Context, string, domain.MemberID, string, uint64) (*store.RoomMessage, error)
	Resolve(context.Context, string, domain.MemberID, store.RoomResolution) (*store.RoomMessage, error)
	Protect(context.Context, domain.RunID, domain.MemberID) error
	TakeBack(context.Context, domain.WorkspaceID, domain.RunID, string, domain.MemberID) (*store.RoomMessage, error)
	SeeMentions(context.Context, domain.MemberID, []string) error
}

// EvidenceService is the transport seam for retained evidence metadata and
// bounded supporting objects. It deliberately exposes no artifact paths.
type EvidenceService interface {
	List(context.Context, domain.WorkspaceID, domain.RunID, string, int, func(domain.RunID) bool) (protocol.EvidencePacketListResult, error)
	Get(context.Context, domain.WorkspaceID, string) (protocol.EvidencePacket, error)
	RenderPatch(context.Context, domain.WorkspaceID, string, int) (gitengine.Patch, error)
	ReadTranscript(context.Context, domain.WorkspaceID, string, int) ([]byte, bool, error)
}

// EvidenceCaptureService is the optional handoff/report capture half of the
// evidence seam. Read-only transports do not need to implement it.
type EvidenceCaptureService interface {
	Capture(context.Context, evidence.Request) (protocol.EvidencePacket, error)
}

// EvidenceArtifactService opens a selected retained capture through the same
// binary transport as a transient capture, without requiring a live run.
type EvidenceArtifactService interface {
	OpenArtifact(context.Context, domain.WorkspaceID, string, string) (protocol.DevArtifact, io.ReadCloser, error)
}

func init() {
	registerGuarded(protocol.MethodRunRoomList, permissions.View, roomTarget, (*Server).runRoomList)
	registerGuarded(protocol.MethodRunRoomStatus, permissions.View, roomTarget, (*Server).runRoomStatus)
	registerMethod(protocol.MethodRunRoomPost, (*Server).runRoomPost)
	registerGuarded(protocol.MethodRunRoomDecide, permissions.Steer, roomMessageTarget, (*Server).runRoomDecide)
	// Completing or deleting a comment is not a Steer-shaped permission: its
	// author may always resolve their own note, protection notwithstanding.
	// View only fences out non-members; Service.Resolve checks author/owner/admin.
	registerGuarded(protocol.MethodRunRoomResolve, permissions.View, roomMessageTarget, (*Server).runRoomResolve)
	// As for resolving: the service lets only the author take a message back.
	registerGuarded(protocol.MethodRunRoomTakeBack, permissions.View, roomMessageTarget, (*Server).runRoomTakeBack)

	registerGuarded(protocol.MethodRunEvidenceList, permissions.View, evidenceListTarget, (*Server).runEvidenceList)
	registerGuarded(protocol.MethodRunEvidenceGet, permissions.View, evidencePacketTarget, (*Server).runEvidenceGet)
	registerGuarded(protocol.MethodRunEvidencePatch, permissions.View, evidencePacketTarget, (*Server).runEvidencePatch)
	registerGuarded(protocol.MethodRunEvidenceTranscript, permissions.View, evidencePacketTarget, (*Server).runEvidenceTranscript)
}

func (s *Server) rooms() (RoomService, *protocol.Error) {
	if s.cfg.Services.Rooms == nil {
		return nil, &protocol.Error{Code: protocol.CodeUnavailable, Message: "room service not configured"}
	}
	return s.cfg.Services.Rooms, nil
}

func (s *Server) evidence() (EvidenceService, *protocol.Error) {
	if s.cfg.Services.Evidence == nil {
		return nil, &protocol.Error{Code: protocol.CodeUnavailable, Message: "evidence service not configured"}
	}
	return s.cfg.Services.Evidence, nil
}

func roomTarget(s *Server, ctx context.Context, raw json.RawMessage) (permissions.Target, *protocol.Error) {
	var p struct {
		WorkspaceID string `json:"workspace_id"`
		RunID       string `json:"run_id"`
	}
	if err := json.Unmarshal(raw, &p); err != nil {
		return permissions.Target{}, invalidParams("invalid params: " + err.Error())
	}
	if p.WorkspaceID == "" || p.RunID == "" {
		return permissions.Target{}, invalidParams("workspace_id and run_id are required")
	}
	target, err := resolveRunTarget(ctx, s.cfg.Store, domain.RunID(p.RunID))
	if err != nil {
		return permissions.Target{}, rpcError(err)
	}
	if target.Workspace != domain.WorkspaceID(p.WorkspaceID) {
		return permissions.Target{}, rpcError(store.ErrNotFound)
	}
	return target, nil
}

func evidenceListTarget(s *Server, ctx context.Context, raw json.RawMessage) (permissions.Target, *protocol.Error) {
	var p protocol.RunEvidenceListParams
	if err := json.Unmarshal(raw, &p); err != nil {
		return permissions.Target{}, invalidParams("invalid params: " + err.Error())
	}
	if p.WorkspaceID == "" {
		return permissions.Target{}, invalidParams("workspace_id is required")
	}
	if _, err := s.cfg.Store.GetWorkspace(ctx, domain.WorkspaceID(p.WorkspaceID)); err != nil {
		return permissions.Target{}, rpcError(err)
	}
	if p.RunID == "" {
		return permissions.Target{Workspace: domain.WorkspaceID(p.WorkspaceID)}, nil
	}
	return roomTarget(s, ctx, raw)
}

func evidencePacketTarget(s *Server, ctx context.Context, raw json.RawMessage) (permissions.Target, *protocol.Error) {
	var p struct {
		WorkspaceID string `json:"workspace_id"`
		PacketID    string `json:"packet_id"`
	}
	if err := json.Unmarshal(raw, &p); err != nil {
		return permissions.Target{}, invalidParams("invalid params: " + err.Error())
	}
	if p.WorkspaceID == "" || p.PacketID == "" {
		return permissions.Target{}, invalidParams("workspace_id and packet_id are required")
	}
	packet, err := s.cfg.Store.GetEvidencePacket(ctx, p.PacketID)
	if err != nil {
		return permissions.Target{}, rpcError(err)
	}
	if packet.WorkspaceID != domain.WorkspaceID(p.WorkspaceID) {
		return permissions.Target{}, rpcError(store.ErrNotFound)
	}
	target, err := resolveRunTarget(ctx, s.cfg.Store, packet.RunID)
	if err != nil {
		return permissions.Target{}, rpcError(err)
	}
	return target, nil
}

func roomMessageTarget(s *Server, ctx context.Context, raw json.RawMessage) (permissions.Target, *protocol.Error) {
	var p protocol.RunRoomDecideParams
	if err := json.Unmarshal(raw, &p); err != nil {
		return permissions.Target{}, invalidParams("invalid params: " + err.Error())
	}
	if p.MessageID == "" {
		return permissions.Target{}, invalidParams("message_id is required")
	}
	msg, err := s.cfg.Store.GetRoomMessage(ctx, p.MessageID)
	if err != nil {
		return permissions.Target{}, rpcError(err)
	}
	target, err := resolveRunTarget(ctx, s.cfg.Store, msg.RunID)
	if err != nil {
		return permissions.Target{}, rpcError(err)
	}
	return target, nil
}

func (s *Server) runRoomList(ctx context.Context, member domain.MemberID, raw json.RawMessage) (any, *protocol.Error) {
	rooms, perr := s.rooms()
	if perr != nil {
		return nil, perr
	}
	p, perr := decodeParams[protocol.RunRoomListParams](raw)
	if perr != nil {
		return nil, perr
	}
	if p.WorkspaceID == "" || p.RunID == "" {
		return nil, invalidParams("workspace_id and run_id are required")
	}
	if err := validateCollaborationPage(p.Before, p.Limit); err != nil {
		return nil, err
	}
	if p.IdempotencyKey != "" {
		// The key is looked up under the caller, so it finds no one else's
		// message and cannot tell a key another member used from one nobody
		// did.
		lookup, ok := s.cfg.Store.(interface {
			GetRoomMessageByIdempotency(context.Context, domain.MemberID, domain.RunID, string) (*store.RoomMessage, error)
		})
		if !ok {
			return nil, &protocol.Error{Code: protocol.CodeUnavailable, Message: "run.room.list: this server's store cannot look a message up by idempotency_key"}
		}
		if len(p.IdempotencyKey) > protocol.CollaborationMaxIdempotencyKeyBytes {
			return nil, invalidParams("idempotency_key is too long")
		}
		msg, err := lookup.GetRoomMessageByIdempotency(ctx, member, domain.RunID(p.RunID), p.IdempotencyKey)
		if errors.Is(err, store.ErrNotFound) {
			return protocol.RoomMessageListResult{Messages: []protocol.RoomMessage{}, ByKey: true}, nil
		}
		if err != nil {
			return nil, rpcError(err)
		}
		if msg.Resolution == store.RoomResolutionDeleted {
			// A deleted comment is left out of the room; its key answers
			// with what remains of it.
			msg.Body, msg.Mentions, msg.Attachments = "", nil, nil
		}
		messages := []protocol.RoomMessage{protocol.RoomMessageFromStore(msg)}
		s.markBehindTurn(ctx, messages, time.Now())
		return protocol.RoomMessageListResult{Messages: messages, ByKey: true}, nil
	}
	page, err := rooms.List(ctx, domain.WorkspaceID(p.WorkspaceID), domain.RunID(p.RunID), p.Before, p.Limit)
	if err != nil {
		return nil, collaborationRPCError(err)
	}
	result := protocol.RoomMessagePageFromStore(page)
	s.markBehindTurn(ctx, result.Messages, time.Now())
	return result, nil
}

// markBehindTurn marks each steer its agent's session holds queued behind a
// running turn: behind_turn_steerable when the agent can take it into that
// turn now, and behind_turn_since once it has waited there for
// collab.QueuedBehindTurnAfter at now, by the session's clock as the notice
// goes. It reads each run's queue once. One queued in an Enhanced session
// with no conversation open is behind no turn: it is marked
// awaits_conversation. A Standard session's, held while its agent is not
// running, is not: the run's mode and conversation_error say that.
func (s *Server) markBehindTurn(ctx context.Context, messages []protocol.RoomMessage, now time.Time) {
	queues := map[string]map[string]acphost.Behind{}
	for i := range messages {
		m := &messages[i]
		if m.State != protocol.RoomMessageSent || m.AgentDelivery != string(store.AgentQueued) {
			continue
		}
		queue, read := queues[m.RunID]
		if !read {
			queue = map[string]acphost.Behind{}
			for _, b := range s.cfg.Runs.QueuedBehindTurn(domain.RunID(m.RunID)) {
				queue[b.Tag] = b
			}
			queues[m.RunID] = queue
		}
		behind, ok := queue[m.ID]
		if !ok {
			if id := domain.RunID(m.RunID); s.cfg.Runs.Sleep(id).ConversationError != "" {
				run, err := s.cfg.Store.GetRun(ctx, id)
				m.AwaitsConversation = err == nil && run.Mode != domain.LaunchTUI
			}
			continue
		}
		m.BehindTurnSteerable = behind.Steerable
		if now.Sub(behind.QueuedAt) >= collab.QueuedBehindTurnAfter {
			m.BehindTurnSince = collaborationTime(behind.TurnStartedAt)
		}
	}
}

func (s *Server) runRoomStatus(ctx context.Context, member domain.MemberID, raw json.RawMessage) (any, *protocol.Error) {
	rooms, perr := s.rooms()
	if perr != nil {
		return nil, perr
	}
	p, perr := decodeParams[protocol.RunRoomStatusParams](raw)
	if perr != nil {
		return nil, perr
	}
	if p.WorkspaceID == "" || p.RunID == "" {
		return nil, invalidParams("workspace_id and run_id are required")
	}
	status, err := rooms.Status(ctx, domain.WorkspaceID(p.WorkspaceID), domain.RunID(p.RunID))
	if err != nil {
		return nil, collaborationRPCError(err)
	}
	result := protocol.RunRoomStatusResult{
		WorkspaceID: string(status.WorkspaceID), RunID: string(status.RunID),
		Protected: status.Protected, Watchers: []string{}, QueuedSteers: status.QueuedSteers,
	}
	if status.HasController {
		controller := &protocol.RoomController{
			MemberID: string(status.Controller.MemberID), ControlSessionID: status.Controller.SessionID, Connected: status.Controller.Connected,
			AcquiredAt: collaborationTime(status.Controller.AcquiredAt),
		}
		if !status.Controller.ExpiresAt.IsZero() {
			controller.ExpiresAt = collaborationTime(status.Controller.ExpiresAt)
		}
		result.Controller = controller
	}
	if approvals := s.cfg.Services.Approvals; approvals != nil {
		for _, present := range approvals.Roster(domain.WorkspaceID(p.WorkspaceID), domain.RunID(p.RunID)) {
			if present.Member != "" {
				result.Watchers = append(result.Watchers, string(present.Member))
			}
		}
	}
	_ = member
	return result, nil
}

func collaborationTime(t time.Time) string { return t.UTC().Format(time.RFC3339) }

// messageVia marks a message the member's assistant sends with
// domain.ViaAssistant.
func messageVia(ctx context.Context) context.Context {
	if fromAssistant(ctx) {
		return domain.WithVia(ctx, domain.ViaAssistant)
	}
	return ctx
}

func (s *Server) runRoomPost(ctx context.Context, member domain.MemberID, raw json.RawMessage) (any, *protocol.Error) {
	rooms, perr := s.rooms()
	if perr != nil {
		return nil, perr
	}
	p, perr := decodeParams[protocol.RunRoomPostParams](raw)
	if perr != nil {
		return nil, perr
	}
	if perr = assistantLease(ctx, protocol.MethodRunRoomPost, protocol.ACPLease{ControlSessionID: p.ControlSessionID, ControlGeneration: p.ControlGeneration}); perr != nil {
		return nil, perr
	}
	if perr = refuseAgentMentions(ctx, member, protocol.MethodRunRoomPost, p.Mentions); perr != nil {
		return nil, perr
	}
	if p.WorkspaceID == "" || p.RunID == "" || p.Body == "" || p.IdempotencyKey == "" {
		return nil, invalidParams("workspace_id, run_id, body, and idempotency_key are required")
	}
	if len(p.Body) > protocol.CollaborationMaxBodyBytes {
		return nil, invalidParams(fmt.Sprintf("body exceeds %d bytes", protocol.CollaborationMaxBodyBytes))
	}
	if len(p.IdempotencyKey) > protocol.CollaborationMaxIdempotencyKeyBytes {
		return nil, invalidParams("idempotency_key is too long")
	}
	// Members may post only member kinds. "system" is reserved for server-authored
	// rows (handoff records, usage-fallback notes); the dashboard renders it as an
	// authorless event row, so accepting it from a member lets a collaborator forge
	// unattributed server notices.
	switch p.Kind {
	case protocol.RoomMessageComment, protocol.RoomMessageSteerRequest, protocol.RoomMessageQuestion, protocol.RoomMessageReply:
	default:
		return nil, invalidParams("unsupported message kind")
	}
	if err := validateCollaborationAttachments(p.Attachments); err != nil {
		return nil, err
	}
	actor, err := resolveActor(ctx, s.cfg.Store, member)
	if err != nil {
		return nil, rpcError(err)
	}
	target, perr := roomTarget(s, ctx, raw)
	if perr != nil {
		return nil, perr
	}
	role, reached := actor.RoleIn(target.Workspace)
	switch {
	case !reached || permissions.Check(permissions.View, actor, target) != nil:
		return nil, rpcError(permissions.ErrNoAccess)
	case p.Kind == protocol.RoomMessageSteerRequest:
		if checkErr := permissions.Check(permissions.Steer, actor, target); checkErr != nil {
			return nil, checkError(protocol.MethodRunRoomPost, checkErr)
		}
	case role != domain.RoleAdmin && role != domain.RoleCollaborator:
		return nil, &protocol.Error{Code: protocol.CodeDenied, Message: protocol.MethodRunRoomPost + ": posting requires the collaborator role"}
	}
	input := collab.MessageInput{
		WorkspaceID: domain.WorkspaceID(p.WorkspaceID), RunID: domain.RunID(p.RunID), ActorID: member,
		Kind: store.RoomMessageKind(p.Kind), Body: p.Body, Mentions: p.Mentions, Attachments: append([]string(nil), p.Attachments...),
		CorrelationID: p.CorrelationID, IdempotencyKey: p.IdempotencyKey,
		ControllerSessionID: p.ControlSessionID, ControllerGeneration: p.ControlGeneration,
	}
	if p.Anchor != nil {
		input.Anchor = &store.RoomAnchor{Kind: p.Anchor.Kind, Path: p.Anchor.Path, StartLine: p.Anchor.StartLine, EndLine: p.Anchor.EndLine, TranscriptOffset: p.Anchor.TranscriptOffset}
	}
	result, err := rooms.Post(messageVia(ctx), input)
	if err != nil {
		return nil, collaborationRPCError(err)
	}
	return roomMutationResult(result), nil
}

func (s *Server) runRoomDecide(ctx context.Context, member domain.MemberID, raw json.RawMessage) (any, *protocol.Error) {
	rooms, perr := s.rooms()
	if perr != nil {
		return nil, perr
	}
	p, perr := decodeParams[protocol.RunRoomDecideParams](raw)
	if perr != nil {
		return nil, perr
	}
	if p.MessageID == "" {
		return nil, invalidParams("message_id is required")
	}
	var (
		result collab.Result
		err    error
	)
	switch strings.ToLower(p.Decision) {
	case "approve":
		result, err = rooms.ApproveNow(ctx, p.MessageID, member, p.ControlSessionID, p.ControlGeneration)
	case "deliver":
		result, err = rooms.DeliverNow(ctx, p.MessageID, member, p.ControlSessionID, p.ControlGeneration)
	case "deny":
		result.Message, err = rooms.Deny(ctx, p.MessageID, member, p.ControlSessionID, p.ControlGeneration)
	default:
		return nil, invalidParams(`decision must be "approve", "deny" or "deliver"`)
	}
	if err != nil {
		return nil, collaborationRPCError(err)
	}
	if result.Message == nil {
		return nil, &protocol.Error{Code: protocol.CodeInternal, Message: "room service returned no message"}
	}
	messages := []protocol.RoomMessage{protocol.RoomMessageFromStore(result.Message)}
	s.markBehindTurn(ctx, messages, time.Now())
	return protocol.RunRoomDecideResult{Message: messages[0], Receipt: string(result.Receipt), Outcome: result.Outcome, NotDelivered: result.NotDelivered}, nil
}

func (s *Server) runRoomResolve(ctx context.Context, member domain.MemberID, raw json.RawMessage) (any, *protocol.Error) {
	rooms, perr := s.rooms()
	if perr != nil {
		return nil, perr
	}
	p, perr := decodeParams[protocol.RunRoomResolveParams](raw)
	if perr != nil {
		return nil, perr
	}
	if p.MessageID == "" {
		return nil, invalidParams("message_id is required")
	}
	outcome := store.RoomResolution(p.Outcome)
	if !outcome.Valid() {
		return nil, invalidParams(`outcome must be "done" or "deleted"`)
	}
	msg, err := rooms.Resolve(ctx, p.MessageID, member, outcome)
	if err != nil {
		return nil, collaborationRPCError(err)
	}
	return protocol.RunRoomResolveResult{Message: protocol.RoomMessageFromStore(msg)}, nil
}

func (s *Server) runRoomTakeBack(ctx context.Context, member domain.MemberID, raw json.RawMessage) (any, *protocol.Error) {
	rooms, perr := s.rooms()
	if perr != nil {
		return nil, perr
	}
	p, perr := decodeParams[protocol.RunRoomTakeBackParams](raw)
	if perr != nil {
		return nil, perr
	}
	held, err := s.cfg.Store.GetRoomMessage(ctx, p.MessageID)
	if err != nil {
		return nil, rpcError(err)
	}
	msg, err := rooms.TakeBack(ctx, held.WorkspaceID, held.RunID, p.MessageID, member)
	if errors.Is(err, store.ErrConflict) {
		return nil, &protocol.Error{Code: protocol.CodeConflict, Message: protocol.MethodRunRoomTakeBack + ": " + err.Error()}
	}
	if err != nil {
		return nil, collaborationRPCError(err)
	}
	return protocol.RunRoomTakeBackResult{Message: protocol.RoomMessageFromStore(msg)}, nil
}

func roomMutationResult(result collab.Result) protocol.RunRoomPostResult {
	out := protocol.RunRoomPostResult{Receipt: string(result.Receipt), Outcome: result.Outcome, NotDelivered: result.NotDelivered}
	if result.Message != nil {
		out.Message = protocol.RoomMessageFromStore(result.Message)
	}
	return out
}

func (s *Server) runEvidenceList(ctx context.Context, member domain.MemberID, raw json.RawMessage) (any, *protocol.Error) {
	ev, perr := s.evidence()
	if perr != nil {
		return nil, perr
	}
	p, perr := decodeParams[protocol.RunEvidenceListParams](raw)
	if perr != nil {
		return nil, perr
	}
	if p.WorkspaceID == "" {
		return nil, invalidParams("workspace_id is required")
	}
	if err := validateCollaborationPage(p.Before, p.Limit); err != nil {
		return nil, err
	}
	actor, err := resolveActor(ctx, s.cfg.Store, member)
	if err != nil {
		return nil, rpcError(err)
	}
	runs := newRunScopes(s.cfg.Store)
	result, err := ev.List(ctx, domain.WorkspaceID(p.WorkspaceID), domain.RunID(p.RunID), p.Before, p.Limit, func(run domain.RunID) bool {
		return runs.reaches(ctx, actor, run)
	})
	if err != nil {
		return nil, collaborationRPCError(err)
	}
	for i := range result.Packets {
		result.Packets[i] = assistantPacket(ctx, result.Packets[i])
	}
	if err = s.wirePackets(ctx, member, result.Packets); err != nil {
		return nil, rpcError(err)
	}
	return result, nil
}

// wirePackets puts in each packet, in place of what a carried session wrote
// that member's agent does not read, the line (carry.Reads.WirePacket).
func (s *Server) wirePackets(ctx context.Context, member domain.MemberID, packets []protocol.EvidencePacket) error {
	reads := s.cfg.Carry.Reads(carryViewer(ctx, member))
	if reads == nil {
		return nil
	}
	parents := map[domain.RunID]domain.RunID{}
	for i := range packets {
		id := domain.RunID(packets[i].RunID)
		parent, ok := parents[id]
		if !ok {
			run, err := s.cfg.Store.GetRun(ctx, id)
			if err != nil {
				return fmt.Errorf("read the session of evidence packet %s: %w", packets[i].ID, err)
			}
			parent, parents[id] = run.ParentRunID, run.ParentRunID
		}
		reads.WirePacket(ctx, &packets[i], parent)
	}
	return nil
}

// assistantPacket is packet as the caller may read it: the Assistant reads
// only the server browser, so no capture taken in a desktop preview, and
// for a packet left with no capture, no word that it retained any.
func assistantPacket(ctx context.Context, packet protocol.EvidencePacket) protocol.EvidencePacket {
	if !fromAssistant(ctx) || !slices.ContainsFunc(packet.Captures, scheduler.PreviewCapture) {
		return packet
	}
	packet.Captures = slices.DeleteFunc(slices.Clone(packet.Captures), scheduler.PreviewCapture)
	if len(packet.Captures) == 0 {
		packet.Sources = slices.DeleteFunc(slices.Clone(packet.Sources), func(f protocol.EvidenceSourceFact) bool { return f.Name == "development_captures" })
		if packet.Provenance == "development-capture-selection" {
			packet.Provenance = ""
		}
	}
	return packet
}

func (s *Server) runEvidenceGet(ctx context.Context, member domain.MemberID, raw json.RawMessage) (any, *protocol.Error) {
	ev, perr := s.evidence()
	if perr != nil {
		return nil, perr
	}
	p, perr := decodeParams[protocol.RunEvidenceGetParams](raw)
	if perr != nil {
		return nil, perr
	}
	if p.WorkspaceID == "" || p.PacketID == "" {
		return nil, invalidParams("workspace_id and packet_id are required")
	}
	packet, err := ev.Get(ctx, domain.WorkspaceID(p.WorkspaceID), p.PacketID)
	if err != nil {
		return nil, collaborationRPCError(err)
	}
	packets := []protocol.EvidencePacket{assistantPacket(ctx, packet)}
	if err = s.wirePackets(ctx, member, packets); err != nil {
		return nil, rpcError(err)
	}
	return protocol.RunEvidenceGetResult{Packet: packets[0]}, nil
}

func (s *Server) runEvidencePatch(ctx context.Context, member domain.MemberID, raw json.RawMessage) (any, *protocol.Error) {
	ev, perr := s.evidence()
	if perr != nil {
		return nil, perr
	}
	p, perr := decodeParams[protocol.RunEvidencePatchParams](raw)
	if perr != nil {
		return nil, perr
	}
	if p.WorkspaceID == "" || p.PacketID == "" {
		return nil, invalidParams("workspace_id and packet_id are required")
	}
	if p.MaxBytes < 0 || p.MaxBytes > evidence.DefaultPatchBytes {
		return nil, invalidParams(fmt.Sprintf("max_bytes must be between 0 and %d", evidence.DefaultPatchBytes))
	}
	packet, err := ev.Get(ctx, domain.WorkspaceID(p.WorkspaceID), p.PacketID)
	if err != nil {
		return nil, collaborationRPCError(err)
	}
	if refusal := s.transcriptRefusal(ctx, member, domain.RunID(packet.RunID)); refusal != nil {
		return nil, refusal
	}
	patch, err := ev.RenderPatch(ctx, domain.WorkspaceID(p.WorkspaceID), p.PacketID, p.MaxBytes)
	if err != nil {
		return nil, collaborationRPCError(err)
	}
	packets := []protocol.EvidencePacket{assistantPacket(ctx, packet)}
	if err = s.wirePackets(ctx, member, packets); err != nil {
		return nil, rpcError(err)
	}
	return protocol.RunEvidencePatchResult{Packet: packets[0], Patch: patch.Text, Truncated: patch.Truncated}, nil
}

func (s *Server) runEvidenceTranscript(ctx context.Context, member domain.MemberID, raw json.RawMessage) (any, *protocol.Error) {
	ev, perr := s.evidence()
	if perr != nil {
		return nil, perr
	}
	p, perr := decodeParams[protocol.RunEvidenceTranscriptParams](raw)
	if perr != nil {
		return nil, perr
	}
	if p.WorkspaceID == "" || p.PacketID == "" {
		return nil, invalidParams("workspace_id and packet_id are required")
	}
	if p.MaxBytes < 0 || p.MaxBytes > evidence.MaxTranscriptBytes {
		return nil, invalidParams(fmt.Sprintf("max_bytes must be between 0 and %d", evidence.MaxTranscriptBytes))
	}
	packet, err := ev.Get(ctx, domain.WorkspaceID(p.WorkspaceID), p.PacketID)
	if err != nil {
		return nil, collaborationRPCError(err)
	}
	packets := []protocol.EvidencePacket{assistantPacket(ctx, packet)}
	if err = s.wirePackets(ctx, member, packets); err != nil {
		return nil, rpcError(err)
	}
	if line := s.cfg.Carry.Reads(carryViewer(ctx, member)).Line(ctx, domain.RunID(packet.RunID)); line != "" {
		return protocol.RunEvidenceTranscriptResult{Packet: packets[0], DataBase64: base64.StdEncoding.EncodeToString([]byte(line))}, nil
	}
	data, truncated, err := ev.ReadTranscript(ctx, domain.WorkspaceID(p.WorkspaceID), p.PacketID, p.MaxBytes)
	if err != nil {
		return nil, collaborationRPCError(err)
	}
	return protocol.RunEvidenceTranscriptResult{Packet: packets[0], DataBase64: base64.StdEncoding.EncodeToString(data), Truncated: truncated}, nil
}

func validateCollaborationPage(before string, limit int) *protocol.Error {
	if len(before) > protocol.CollaborationMaxCursorBytes {
		return invalidParams("before is too long")
	}
	if limit < 0 || limit > protocol.CollaborationMaxPageSize {
		return invalidParams(fmt.Sprintf("limit must be between 0 and %d", protocol.CollaborationMaxPageSize))
	}
	return nil
}

func validateCollaborationAttachments(refs []string) *protocol.Error {
	if len(refs) > protocol.CollaborationMaxAttachments {
		return invalidParams(fmt.Sprintf("attachments may contain at most %d references", protocol.CollaborationMaxAttachments))
	}
	for _, ref := range refs {
		if ref == "" || len(ref) > protocol.CollaborationMaxAttachmentBytes || strings.ContainsAny(ref, "\x00\r\n") {
			return invalidParams("attachment reference is invalid")
		}
	}
	return nil
}

func collaborationRPCError(err error) *protocol.Error {
	if err == nil {
		return nil
	}
	switch {
	case errors.Is(err, store.ErrNotFound):
		return &protocol.Error{Code: protocol.CodeNotFound, Message: "collaboration object not found"}
	case errors.Is(err, permissions.ErrDenied), errors.Is(err, collab.ErrUnauthorizedDecision):
		return &protocol.Error{Code: protocol.CodeDenied, Message: "collaboration operation denied"}
	case errors.Is(err, collab.ErrInvalidRequest), errors.Is(err, collab.ErrInvalidAttachment), errors.Is(err, collab.ErrInvalidAnchor):
		return &protocol.Error{Code: protocol.CodeInvalidParams, Message: "invalid collaboration request"}
	case errors.Is(err, collab.ErrInvalidMention):
		return &protocol.Error{Code: protocol.CodeInvalidParams, Message: err.Error()}
	case errors.Is(err, collab.ErrWakeNotTyped):
		return &protocol.Error{Code: protocol.CodeUnavailable, Message: err.Error()}
	case errors.Is(err, store.ErrRoomMessageResolveConflict):
		return &protocol.Error{Code: protocol.CodeConflict, Message: "room message already resolved with a different outcome"}
	case errors.Is(err, evidence.ErrExpired):
		return &protocol.Error{Code: protocol.CodeInvalidState, Message: "evidence packet expired"}
	case errors.Is(err, evidence.ErrCaptureChanged):
		return &protocol.Error{Code: protocol.CodeInternal, Message: err.Error()}
	case errors.Is(err, evidence.ErrTranscriptUnavailable):
		return &protocol.Error{Code: protocol.CodeUnavailable, Message: "evidence transcript unavailable"}
	default:
		return &protocol.Error{Code: protocol.CodeInternal, Message: "collaboration service error"}
	}
}
