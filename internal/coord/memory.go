package coord

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/protocol"
)

// isMemoryMethod is the run socket's team memory allowlist. Pinning,
// unpinning and removal are for members only and never reach a run.
func isMemoryMethod(method string) bool {
	switch method {
	case protocol.MethodMemoryAdd, protocol.MethodMemorySearch, protocol.MethodMemoryShow, protocol.MethodMemoryBrief, protocol.CapabilityContextPack:
		return true
	default:
		return false
	}
}

// isKnowledgeMethod is the run socket's knowledge allowlist: reading, and
// writing a proposal. Activation, withdrawal and restoring are for members
// only. No capability lists them until Release 1 of the knowledge layer is
// on.
func isKnowledgeMethod(method string) bool {
	switch method {
	case protocol.MethodKnowledgeList, protocol.MethodKnowledgeSearch, protocol.MethodKnowledgeShow,
		protocol.MethodKnowledgeWrite, protocol.MethodKnowledgePropose:
		return true
	default:
		return false
	}
}

// refuseKnowledgeOff refuses every knowledge method while the session's
// workspace has the knowledge switch off, before any other refusal.
func (s *Service) refuseKnowledgeOff(ctx context.Context, run domain.RunID, method string) *protocol.Error {
	r, err := s.cfg.Self(ctx, run)
	if err != nil {
		return &protocol.Error{Code: protocol.CodeInternal, Message: fmt.Sprintf("%s: read session %s: %v", method, run, err)}
	}
	ws, err := s.cfg.Store.GetWorkspace(ctx, r.WorkspaceID)
	if err != nil {
		return &protocol.Error{Code: protocol.CodeInternal, Message: fmt.Sprintf("%s: read workspace %s: %v", method, r.WorkspaceID, err)}
	}
	if !ws.Knowledge {
		return &protocol.Error{Code: protocol.CodeInvalidState, Message: method + ": knowledge is not switched on in this workspace"}
	}
	return nil
}

// memoryCapabilities adds the memory methods a live run may call now.
func (s *Service) memoryCapabilities(ctx context.Context, run *domain.Run, capabilities []string) ([]string, *protocol.Error) {
	if run.Status.Terminal() || s.cfg.Memory == nil {
		return capabilities, nil
	}
	available, err := s.cfg.Memory.Capabilities(ctx, run.ID)
	if err != nil {
		return nil, rpcError(protocol.MethodCoordStatus, err)
	}
	for _, capability := range available {
		if isMemoryMethod(capability) {
			capabilities = appendCapability(capabilities, capability)
		}
	}
	return capabilities, nil
}

func (s *Service) handleMemory(ctx context.Context, run domain.RunID, method string, params json.RawMessage) (any, *protocol.Error) {
	if s.cfg.Memory == nil {
		return nil, &protocol.Error{Code: protocol.CodeMethodNotFound, Message: "method not found: " + method}
	}
	if !s.enterRun(run) {
		return nil, runClosing(method)
	}
	defer s.leaveRun(run)
	self, rpcErr := s.resolveRun(ctx, method, run)
	if rpcErr != nil {
		return nil, rpcErr
	}
	if self.Status.Terminal() {
		return nil, &protocol.Error{Code: protocol.CodeUnavailable, Message: method + ": session has finished"}
	}
	if rpcErr := s.ownerReaches(ctx, method, self); rpcErr != nil {
		return nil, rpcErr
	}
	// encoding/json matches field names case-insensitively, so every
	// spelling of an identity field is refused before the service decodes.
	var fields map[string]json.RawMessage
	if len(params) > 0 {
		if err := json.Unmarshal(params, &fields); err != nil || fields == nil {
			return nil, invalidParams(method, "expected an object")
		}
	}
	for field := range fields {
		for _, identity := range []string{"run_id", "workspace_id", "member_id"} {
			if strings.EqualFold(field, identity) {
				return nil, invalidParams(method, identity+" comes from the socket")
			}
		}
	}
	result, err := s.cfg.Memory.HandleAgent(ctx, run, method, params)
	return result, rpcError(method, err)
}
