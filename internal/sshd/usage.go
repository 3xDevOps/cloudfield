package sshd

import (
	"context"
	"encoding/json"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/fallback"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/quota"
)

func init() {
	registerMethod(protocol.MethodAccountUsage, (*Server).accountUsage)
}

func (s *Server) accountUsage(ctx context.Context, member domain.MemberID, raw json.RawMessage) (any, *protocol.Error) {
	params, perr := decodeParams[protocol.AccountUsageParams](raw)
	if perr != nil {
		return nil, perr
	}
	if err := s.checkMember(ctx, member); err != nil {
		return nil, rpcError(err)
	}
	account, perr := s.launchAccount(ctx, member, params.AccountMemberID)
	if perr != nil {
		return nil, perr
	}
	if s.cfg.Operator.Current().Settings.UsageReads == "off" {
		return nil, &protocol.Error{Code: protocol.CodeDenied, Message: "usage reads set by your operator"}
	}
	reader := s.cfg.Services.Usage
	if reader == nil {
		return nil, &protocol.Error{Code: protocol.CodeUnavailable, Message: "account.usage: usage service not configured"}
	}
	login, perr := s.usageLogin(ctx, member, params.Login)
	if perr != nil {
		return nil, perr
	}

	var (
		providers []quota.Provider
		err       error
	)
	if login.Added() {
		providers, err = reader.(fallback.LoginReader).ReadLogin(ctx, domain.Account{Member: account, Login: login}, params.Refresh)
	} else {
		providers, err = reader.Read(ctx, account, params.Refresh)
	}
	if err != nil {
		// Provider implementations return safe per-provider diagnostics in
		// their rows. A top-level error may wrap an HTTP body or credential
		// path, so never echo it over the RPC boundary.
		return nil, &protocol.Error{Code: protocol.CodeUnavailable, Message: "account.usage: usage providers unavailable"}
	}
	fallback.NoteUsage(domain.Account{Member: account, Login: login}, providers)

	// Membership or the login may have changed during the provider read.
	if err := s.checkMember(ctx, member); err != nil {
		return nil, rpcError(err)
	}
	if _, perr := s.usageLogin(ctx, member, params.Login); perr != nil {
		return nil, perr
	}

	out := protocol.AccountUsageResult{
		AccountMemberID: string(account),
		Login:           params.Login,
		Providers:       make([]protocol.UsageProvider, 0, len(providers)),
	}
	for _, provider := range providers {
		row := protocol.UsageProvider{
			Provider:  provider.Provider,
			Status:    provider.Status,
			Windows:   make([]protocol.UsageWindow, 0, len(provider.Windows)),
			Plan:      provider.Plan,
			CheckedAt: provider.CheckedAt.UTC().Format(time.RFC3339),
			Error:     provider.Error,
		}
		if provider.Status == "ok" {
			row.CreditNotes = provider.CreditNotes
		}
		if provider.UpdatedAt != nil {
			updated := provider.UpdatedAt.UTC().Format(time.RFC3339)
			row.UpdatedAt = &updated
		}
		if provider.RetryAt != nil {
			retry := provider.RetryAt.UTC().Format(time.RFC3339)
			row.RetryAt = &retry
		}
		for _, window := range provider.Windows {
			wireWindow := protocol.UsageWindow{
				ID:          window.ID,
				Label:       window.Label,
				Model:       window.Model,
				UsedPercent: window.UsedPercent,
			}
			if window.ResetsAt != nil {
				resets := window.ResetsAt.UTC().Format(time.RFC3339)
				wireWindow.ResetsAt = &resets
			}
			row.Windows = append(row.Windows, wireWindow)
		}
		out.Providers = append(out.Providers, row)
	}
	return out, nil
}

func (s *Server) usageLogin(ctx context.Context, member domain.MemberID, login string) (domain.LoginID, *protocol.Error) {
	id := domain.LoginID(login)
	if !id.Added() {
		return "", nil
	}
	if _, ok := s.cfg.Services.Usage.(fallback.LoginReader); !ok {
		return "", errNoAddedLogins
	}
	logins, err := s.cfg.Store.ListAgentLogins(ctx, member, "codex")
	if err != nil {
		return "", rpcError(err)
	}
	_, codexErr := addedLogin(logins, login)
	logins, err = s.cfg.Store.ListAgentLogins(ctx, member, "claude")
	if err != nil {
		return "", rpcError(err)
	}
	_, claudeErr := addedLogin(logins, login)
	if codexErr == nil && claudeErr == nil {
		return "", invalidParams("ambiguous login id")
	}
	if codexErr != nil && claudeErr != nil {
		return "", claudeErr
	}
	return id, nil
}
