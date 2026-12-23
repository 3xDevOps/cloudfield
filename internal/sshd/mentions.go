package sshd

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"slices"

	"github.com/3xDevOps/cloudfield/internal/collab"
	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/permissions"
	"github.com/3xDevOps/cloudfield/internal/protocol"
	"github.com/3xDevOps/cloudfield/internal/push"
)

func init() {
	registerGuarded(protocol.MethodRunRoomMentionable, permissions.View, roomTarget, (*Server).runRoomMentionable)
	registerGuarded(protocol.MethodRunRoomMentionSeen, permissions.View, nil, (*Server).runRoomMentionSeen)
}

// refuseAgentMentions refuses mentions the Assistant or a connector sends:
// only a person brings a teammate to a message.
func refuseAgentMentions(ctx context.Context, member domain.MemberID, method string, mentions []protocol.RoomMention) *protocol.Error {
	if len(mentions) == 0 || carryCaller(ctx, member).Person {
		return nil
	}
	return denied(method + ": mentions are accepted only from a person's own client; send the message without them")
}

// runRoomMentionable names no member the caller does not see
// (visibleMembers): whoever opens the session is a super admin or owns or
// was granted a workspace the caller reaches.
func (s *Server) runRoomMentionable(ctx context.Context, member domain.MemberID, raw json.RawMessage) (any, *protocol.Error) {
	p, perr := decodeParams[protocol.RunRoomMentionableParams](raw)
	if perr != nil {
		return nil, perr
	}
	run, err := s.cfg.Store.GetRun(ctx, domain.RunID(p.RunID))
	if err != nil {
		return nil, rpcError(err)
	}
	members, err := s.cfg.Store.ListMembers(ctx)
	if err != nil {
		return nil, rpcError(err)
	}
	ids := []string{}
	for _, m := range members {
		if m.ID == member {
			continue
		}
		if m.Access, err = s.cfg.Store.MemberWorkspaces(ctx, m.ID); err != nil {
			return nil, rpcError(err)
		}
		if collab.CanOpen(m, run) {
			ids = append(ids, string(m.ID))
		}
	}
	return protocol.RunRoomMentionableResult{MemberIDs: ids}, nil
}

func (s *Server) runRoomMentionSeen(ctx context.Context, member domain.MemberID, raw json.RawMessage) (any, *protocol.Error) {
	if !carryCaller(ctx, member).Person {
		return nil, denied(protocol.MethodRunRoomMentionSeen + ": only you mark your mentions as read, in the dashboard")
	}
	rooms, perr := s.rooms()
	if perr != nil {
		return nil, perr
	}
	p, perr := decodeParams[protocol.RunRoomMentionSeenParams](raw)
	if perr != nil {
		return nil, perr
	}
	if len(p.MessageIDs) == 0 || len(p.MessageIDs) > protocol.MentionSeenMaxMessages {
		return nil, invalidParams(fmt.Sprintf("message_ids must name between 1 and %d messages", protocol.MentionSeenMaxMessages))
	}
	if err := rooms.SeeMentions(ctx, member, p.MessageIDs); err != nil {
		return nil, collaborationRPCError(err)
	}
	return struct{}{}, nil
}

// unseenMentions are actor's newest unseen mentions in the sessions they
// still reach, in workspace alone when it is set, oldest first.
func (s *Server) unseenMentions(ctx context.Context, actor permissions.Actor, workspace domain.WorkspaceID) ([]protocol.AttentionMention, error) {
	ids, err := s.cfg.Store.UnseenMentionRuns(ctx, actor.ID)
	if err != nil || len(ids) == 0 {
		return nil, err
	}
	listed, err := s.cfg.Store.ListRunsByID(ctx, ids)
	if err != nil {
		return nil, err
	}
	runs := map[domain.RunID]*domain.Run{}
	for _, run := range listed {
		if run.ArchivedAt == nil && reachesRun(actor, run) && (workspace == "" || run.WorkspaceID == workspace) {
			runs[run.ID] = run
		}
	}
	messages, err := s.cfg.Store.ListUnseenMentions(ctx, actor.ID, slices.Collect(maps.Keys(runs)), protocol.AttentionMaxMentions)
	if err != nil {
		return nil, err
	}
	var out []protocol.AttentionMention
	for _, m := range messages {
		run := runs[m.RunID]
		out = append(out, protocol.AttentionMention{
			MessageID: m.ID, Kind: protocol.RoomMessageKind(m.Kind), RunID: string(run.ID), WorkspaceID: string(run.WorkspaceID),
			Title: push.RunTitle(run), Harness: run.Harness, From: string(m.ActorID), Body: m.Body, Mentions: m.Mentions,
			Since: since(&m.CreatedAt), Ended: run.Status.Terminal(),
		})
	}
	return out, nil
}
