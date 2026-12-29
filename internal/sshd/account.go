package sshd

import (
	"context"
	"encoding/json"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/fallback"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
)

func init() {
	registerMethod(protocol.MethodAccountList, (*Server).accountList)
}

func (s *Server) launchAccount(ctx context.Context, actor domain.MemberID, requested string) (domain.MemberID, *protocol.Error) {
	account, err := fallback.ResolveLaunchAccount(ctx, s.cfg.Store, actor, requested)
	if err != nil {
		return "", rpcError(err)
	}
	return account, nil
}

func (s *Server) accountList(ctx context.Context, member domain.MemberID, _ json.RawMessage) (any, *protocol.Error) {
	self, err := s.cfg.Store.GetMember(ctx, member)
	if err != nil {
		return nil, rpcError(err)
	}
	return protocol.AccountListResult{Accounts: []protocol.Member{protocol.MemberFromDomain(self)}}, nil
}
