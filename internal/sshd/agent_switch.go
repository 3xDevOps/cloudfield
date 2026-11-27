package sshd

import (
	"context"
	"encoding/json"
	"strings"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/permissions"
	"github.com/3xDevOps/cloudfield/internal/protocol"
)

func init() {
	registerGuarded(protocol.MethodRunAgentSwitch, permissions.Steer, runTarget, (*Server).runAgentSwitch)
}

func (s *Server) runAgentSwitch(ctx context.Context, member domain.MemberID, raw json.RawMessage) (any, *protocol.Error) {
	p, perr := decodeParams[protocol.RunAgentSwitchParams](raw)
	if perr != nil {
		return nil, perr
	}
	if p.Account == "" || p.Agent == "" {
		return nil, invalidParams("account_member_id and agent are required")
	}
	if len(p.Handoff) > 8192 {
		return nil, invalidParams("handoff must be at most 8192 bytes")
	}
	run := domain.RunID(p.RunID)
	err := s.cfg.Runs.SwitchAgent(ctx, run, member, domain.MemberID(p.Account), p.Agent, strings.TrimSpace(p.Handoff), func(begin func() error) error {
		return s.admitControl(ctx, member, run, p.ACPLease, begin)
	})
	if err != nil {
		return nil, modeSwitchError(err)
	}
	fresh, err := s.cfg.Store.GetRun(ctx, run)
	if err != nil {
		return nil, rpcError(err)
	}
	return protocol.RunResult{Run: s.runSnapshot(fresh)}, nil
}
