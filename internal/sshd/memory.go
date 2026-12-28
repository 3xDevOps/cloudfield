package sshd

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/cloudfield-ai/cloudfield/internal/carry"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/permissions"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/store"
)

// MemoryService is team memory as members reach it; *memory.Service
// satisfies it. Writes re-check the member's push permission themselves.
type MemoryService interface {
	Add(ctx context.Context, member domain.MemberID, p protocol.MemoryAddParams) (protocol.MemoryAddResult, error)
	Search(ctx context.Context, member domain.MemberID, p protocol.MemorySearchParams) (protocol.MemorySearchResult, error)
	Show(ctx context.Context, member domain.MemberID, p protocol.MemoryShowParams) (protocol.MemoryShowResult, error)
	DescribeBrief(ctx context.Context, workspace domain.WorkspaceID, member domain.MemberID, reader carry.Viewer) (protocol.MemoryBriefResult, error)
	Pin(ctx context.Context, member domain.MemberID, p protocol.MemoryPinParams) (protocol.MemoryPinResult, error)
	Unpin(ctx context.Context, member domain.MemberID, p protocol.MemoryUnpinParams) (protocol.MemoryUnpinResult, error)
	Remove(ctx context.Context, member domain.MemberID, p protocol.MemoryRmParams) (protocol.MemoryRmResult, error)
	MayRemove(ctx context.Context, member domain.MemberID, workspace domain.WorkspaceID, id string) error
	Typed(ctx context.Context, member domain.MemberID) ([]*store.KnowledgeItem, error)
	Match(ctx context.Context, member domain.MemberID, workspace domain.WorkspaceID, text string) (*store.KnowledgeMatch, error)
	Check(ctx context.Context, member domain.MemberID, p protocol.MemoryAddParams) (string, error)
	KnowledgeList(ctx context.Context, member domain.MemberID, p protocol.KnowledgeListParams) (protocol.KnowledgeListResult, error)
	KnowledgeSearch(ctx context.Context, member domain.MemberID, p protocol.KnowledgeSearchParams) (protocol.KnowledgeListResult, error)
	KnowledgeShow(ctx context.Context, member domain.MemberID, p protocol.KnowledgeShowParams) (protocol.KnowledgeShowResult, error)
	KnowledgeWrite(ctx context.Context, member domain.MemberID, p protocol.KnowledgeWriteParams) (protocol.KnowledgeItemResult, error)
	KnowledgePropose(ctx context.Context, member domain.MemberID, p protocol.KnowledgeWriteParams) (protocol.KnowledgeItemResult, error)
	KnowledgeActivate(ctx context.Context, member domain.MemberID, p protocol.KnowledgeActivateParams) (protocol.KnowledgeItemResult, error)
	KnowledgeSupersede(ctx context.Context, member domain.MemberID, p protocol.KnowledgeSupersedeParams) (protocol.KnowledgeSupersedeResult, error)
	KnowledgeInvalidate(ctx context.Context, member domain.MemberID, p protocol.KnowledgeInvalidateParams) (protocol.KnowledgeItemResult, error)
	KnowledgeRestore(ctx context.Context, member domain.MemberID, p protocol.KnowledgeRestoreParams) (protocol.KnowledgeItemResult, error)
	KnowledgeContext(ctx context.Context, member domain.MemberID, p protocol.KnowledgeContextParams) (protocol.KnowledgeContextResult, error)
	KnowledgeDelivery(ctx context.Context, member domain.MemberID, p protocol.KnowledgeDeliveryParams) (protocol.KnowledgeDeliveryResult, error)
}

func init() {
	registerMemory(protocol.MethodMemorySearch, permissions.View, MemoryService.Search)
	registerMemory(protocol.MethodMemoryShow, permissions.View, MemoryService.Show)
	registerMemory(protocol.MethodMemoryAdd, permissions.Push, MemoryService.Add)
	registerMemory(protocol.MethodMemoryPin, permissions.Push, MemoryService.Pin)
	registerMemory(protocol.MethodMemoryUnpin, permissions.Push, MemoryService.Unpin)
	registerMemory(protocol.MethodMemoryRm, permissions.Push, MemoryService.Remove)
	registerGuarded(protocol.MethodMemoryBrief, permissions.View, workspaceTarget, (*Server).memoryBrief)
	// No connector reaches these: connectorMethodScopes leaves them out.
	registerMemory(protocol.MethodKnowledgeList, permissions.View, MemoryService.KnowledgeList)
	registerMemory(protocol.MethodKnowledgeSearch, permissions.View, MemoryService.KnowledgeSearch)
	registerMemory(protocol.MethodKnowledgeShow, permissions.View, MemoryService.KnowledgeShow)
	registerMemory(protocol.MethodKnowledgeWrite, permissions.Push, MemoryService.KnowledgeWrite)
	registerMemory(protocol.MethodKnowledgePropose, permissions.Push, MemoryService.KnowledgePropose)
	registerMemory(protocol.MethodKnowledgeActivate, permissions.Push, MemoryService.KnowledgeActivate)
	registerMemory(protocol.MethodKnowledgeSupersede, permissions.Push, MemoryService.KnowledgeSupersede)
	registerMemory(protocol.MethodKnowledgeInvalidate, permissions.Push, MemoryService.KnowledgeInvalidate)
	registerMemory(protocol.MethodKnowledgeRestore, permissions.Push, MemoryService.KnowledgeRestore)
	// Members only: the session socket does not serve it, so no session
	// reads a pack before Release 1 of the knowledge layer is on.
	registerMemoryOn(protocol.MethodKnowledgeContext, permissions.View, runTarget, MemoryService.KnowledgeContext)
	registerGuarded(protocol.MethodKnowledgeDelivery, permissions.View, runTarget, (*Server).knowledgeDelivery)
}

// knowledgeDelivery is the newest context pack a session was given as the
// caller reads it: each session the pack names by its task's first line,
// which its parent session wrote (carry.Reads Task), and the pack's text,
// which holds the tasks of the sessions of its tree, as what that session
// wrote.
func (s *Server) knowledgeDelivery(ctx context.Context, member domain.MemberID, raw json.RawMessage) (any, *protocol.Error) {
	svc, perr := s.memory(protocol.MethodKnowledgeDelivery)
	if perr != nil {
		return nil, perr
	}
	p, perr := decodeParams[protocol.KnowledgeDeliveryParams](raw)
	if perr != nil {
		return nil, perr
	}
	out, err := svc.KnowledgeDelivery(ctx, member, p)
	if err != nil {
		return nil, rpcError(err)
	}
	reads := s.cfg.Carry.Reads(carryViewer(ctx, member))
	if reads == nil || out.Delivery == nil {
		return out, nil
	}
	for i, l := range out.Delivery.Lines {
		if !l.Session || l.Title == "" {
			continue
		}
		run, err := s.cfg.Store.GetRun(ctx, domain.RunID(l.ID))
		if err != nil {
			return nil, rpcError(fmt.Errorf("%s: read session %s the pack names: %w", protocol.MethodKnowledgeDelivery, l.ID, err))
		}
		out.Delivery.Lines[i].Title, _ = reads.Task(ctx, run.ParentRunID, l.Title)
	}
	out.Delivery.Text, _ = reads.Text(ctx, domain.RunID(p.RunID), out.Delivery.Text)
	return out, nil
}

// registerMemory serves one team memory method on a workspace behind cap.
func registerMemory[P, R any](method string, cap permissions.Capability, call func(MemoryService, context.Context, domain.MemberID, P) (R, error)) {
	registerMemoryOn(method, cap, workspaceTarget, call)
}

// registerMemoryOn serves one team memory method behind cap on the target
// resolve reads from its params.
func registerMemoryOn[P, R any](method string, cap permissions.Capability, resolve targetResolver, call func(MemoryService, context.Context, domain.MemberID, P) (R, error)) {
	registerGuarded(method, cap, resolve, func(s *Server, ctx context.Context, member domain.MemberID, raw json.RawMessage) (any, *protocol.Error) {
		svc, perr := s.memory(method)
		if perr != nil {
			return nil, perr
		}
		p, perr := decodeParams[P](raw)
		if perr != nil {
			return nil, perr
		}
		out, err := call(svc, ctx, member, p)
		if err != nil {
			return nil, rpcError(err)
		}
		return out, nil
	})
}

func (s *Server) memory(method string) (MemoryService, *protocol.Error) {
	if s.cfg.Services.Memory == nil {
		return nil, &protocol.Error{Code: protocol.CodeUnavailable, Message: method + ": team memory is not available"}
	}
	return s.cfg.Services.Memory, nil
}

// memoryBrief builds the brief a new run of the member would get: the
// caller's, or for the workspace's admin member_id's, since it holds that
// member's own pins. member_id must reach the workspace.
func (s *Server) memoryBrief(ctx context.Context, caller domain.MemberID, raw json.RawMessage) (any, *protocol.Error) {
	svc, perr := s.memory(protocol.MethodMemoryBrief)
	if perr != nil {
		return nil, perr
	}
	p, perr := decodeParams[protocol.MemoryBriefParams](raw)
	if perr != nil {
		return nil, perr
	}
	member := caller
	if p.MemberID != "" && domain.MemberID(p.MemberID) != caller {
		actor, err := resolveActor(ctx, s.cfg.Store, caller)
		if err != nil {
			return nil, rpcError(err)
		}
		if cerr := permissions.Check(permissions.WorkspaceAdmin, actor, permissions.Target{Workspace: domain.WorkspaceID(p.WorkspaceID)}); cerr != nil {
			return nil, checkError(protocol.MethodMemoryBrief+": another member's brief", cerr)
		}
		m, err := s.visibleMember(ctx, caller, domain.MemberID(p.MemberID))
		if err != nil {
			return nil, rpcError(err)
		}
		if !permissions.ActorOf(m).Reaches(domain.WorkspaceID(p.WorkspaceID)) {
			return nil, rpcError(permissions.ErrNoAccess)
		}
		member = m.ID
	}
	brief, err := svc.DescribeBrief(ctx, domain.WorkspaceID(p.WorkspaceID), member, carryViewer(ctx, caller))
	if err != nil {
		return nil, rpcError(err)
	}
	return brief, nil
}
