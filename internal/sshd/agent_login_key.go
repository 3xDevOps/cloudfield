package sshd

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/harness"
	"github.com/3xDevOps/cloudfield/internal/memberhome"
	"github.com/3xDevOps/cloudfield/internal/protocol"
	"github.com/3xDevOps/cloudfield/internal/signinfile"
)

func (s *Server) agentLoginAPIKey(ctx context.Context, member domain.MemberID, raw json.RawMessage) (any, *protocol.Error) {
	const method = protocol.MethodAgentLoginAPIKey
	if !signInsInPerson(ctx) {
		return nil, &protocol.Error{Code: protocol.CodeDenied, Message: method + ": only you can save an API key from the Cloudfield dashboard or CLI"}
	}
	p, perr := decodeLaunchParams[protocol.AgentLoginAPIKeyParams](raw)
	if perr != nil || p.Agent != "codex" {
		return nil, invalidParams("agent.login.api_key requires agent codex and api_key for your own default login")
	}
	if err := protocol.ValidateCodexAPIKey(p.APIKey); err != nil {
		return nil, invalidParams(err.Error())
	}
	if s.cfg.Homes == nil || s.cfg.LoginSignIns == nil || !s.cfg.LoginSignIns.SupportsCodexAPIKey() {
		return nil, &protocol.Error{Code: protocol.CodeUnavailable, Message: "this server does not support API key sign-in for the shipped Codex agent"}
	}
	ctx, cancel := context.WithTimeout(ctx, 45*time.Second)
	defer cancel()
	s.authorizationMu.Lock()
	perr = s.checkCodexKey(ctx, member)
	s.authorizationMu.Unlock()
	if perr != nil {
		return nil, perr
	}
	profile, _ := harness.Lookup("codex")
	installed, _, err := s.agentInstalled(member, member, "codex", profile)
	if err != nil {
		return nil, rpcError(err)
	}
	if !installed {
		return nil, &protocol.Error{Code: protocol.CodeInvalidState, Message: "install Codex first with cloudfield agent add codex"}
	}
	previous, err := s.cfg.Homes.ReadExistingCredential(member, signinfile.CodexFile, signInFileLimit)
	if err != nil {
		return nil, rpcError(err)
	}
	if len(previous) != 0 && !p.Replace {
		return nil, &protocol.Error{Code: protocol.CodeConflict, Message: "a Codex login is already saved. Saving an API key replaces it across all workspaces. To continue, confirm replacement or run cloudfield agent login codex --with-api-key --replace"}
	}
	data, err := s.cfg.LoginSignIns.StageCodexAPIKey(ctx, member, p.APIKey)
	if err != nil {
		return nil, rpcError(err)
	}

	// A launch, grant or another sign-in may have won while Codex ran.
	s.authorizationMu.Lock()
	defer s.authorizationMu.Unlock()
	defer s.cfg.LoginSignIns.LockLogins(member)()
	if perr := s.checkCodexKey(ctx, member); perr != nil {
		return nil, perr
	}
	if err := s.cfg.Homes.SaveCodexLogin(member, previous, data); err != nil {
		if errors.Is(err, memberhome.ErrConfigConflict) {
			return nil, &protocol.Error{Code: protocol.CodeConflict, Message: "your Codex login changed during sign-in. Check it before trying again"}
		}
		return nil, rpcError(err)
	}
	noteChange(ctx)
	return struct{}{}, nil
}

func (s *Server) checkCodexKey(ctx context.Context, member domain.MemberID) *protocol.Error {
	if err := s.checkMember(ctx, member); err != nil {
		return rpcError(err)
	}
	if perr := s.mayLaunch(ctx, member, protocol.MethodAgentLoginAPIKey); perr != nil {
		return perr
	}
	grantees, err := s.cfg.Store.ListAccountGrantees(ctx, member)
	if err != nil {
		return rpcError(err)
	}
	for _, grantee := range grantees {
		if !grantee.Pending {
			return &protocol.Error{Code: protocol.CodeConflict, Message: "your account is shared. Teammates could read and use a saved Codex API key at your expense. Review access with cloudfield account list"}
		}
	}
	return s.defaultLoginInUse(ctx, member, "codex")
}
