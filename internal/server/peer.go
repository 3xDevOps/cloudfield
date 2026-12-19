package server

import (
	"context"
	"database/sql"
	"errors"
	"strconv"

	"github.com/3xDevOps/cloudfield/internal/assistant"
	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/peer"
	"github.com/3xDevOps/cloudfield/internal/protocol"
	"github.com/3xDevOps/cloudfield/internal/sshd"
	"github.com/3xDevOps/cloudfield/internal/store"
)

func (cfg *Config) checkTeamOptions() error {
	if cfg.AssistantTeamResponder && !cfg.AssistantTeam {
		return errors.New("server: -assistant-team-responder requires -assistant-team")
	}
	if !cfg.AssistantTeam {
		return nil
	}
	if !cfg.AssistantMemory {
		return errors.New("server: -assistant-team requires -assistant-memory")
	}
	if cfg.AssistantTeamResponder && !cfg.AssistantSandbox {
		return errors.New("server: -assistant-team-responder requires the Assistant sandbox")
	}
	return errors.New("server: -assistant-team requires active Assistant context checks")
}

func teamSignIn(found func(domain.MemberID, string) (bool, error)) func(context.Context, *sql.Tx, domain.MemberID) (bool, error) {
	return func(ctx context.Context, tx *sql.Tx, member domain.MemberID) (bool, error) {
		var agent string
		err := tx.QueryRowContext(ctx, "SELECT agent FROM assistant_sessions WHERE member_id=? AND first_prompt_at IS NOT NULL", member).Scan(&agent)
		if errors.Is(err, sql.ErrNoRows) {
			return false, nil
		}
		if err != nil {
			return false, err
		}
		return assistant.HasLogin(agent, func(name string) (bool, error) { return found(member, name) })
	}
}

func teamPreview(policy store.PeerPolicyStore) sshd.PeerPreviewFunc {
	return func(ctx context.Context, d peer.Device, ws domain.WorkspaceID, id string, version int) (*protocol.PeerPreviewQuote, error) {
		q, err := policy.PreviewMemory(ctx, d, ws, id, version)
		if err != nil || q == nil {
			return nil, err
		}
		if q.ID != id || q.Version != strconv.Itoa(version) {
			return nil, peer.ErrUnavailable
		}
		quote := teamQuote(*q, version)
		return &quote, nil
	}
}

func teamQuote(q peer.Quote, version int) protocol.PeerPreviewQuote {
	return protocol.PeerPreviewQuote{ID: q.ID, Version: version, Body: q.Body, SourceKind: q.SourceKind, WrittenBy: q.WrittenBy, UpdatedAt: q.UpdatedAt}
}

func teamSuggestions(policy store.PeerPolicyStore) sshd.PeerSuggestionsFunc {
	return func(ctx context.Context, d peer.Device, ws domain.WorkspaceID) ([]protocol.PeerSuggestion, error) {
		items, err := policy.Suggestions(ctx, d, ws)
		if err != nil {
			return nil, err
		}
		out := make([]protocol.PeerSuggestion, 0, len(items))
		for _, item := range items {
			v, err := strconv.Atoi(item.Quote.Version)
			if err != nil || v < 1 || strconv.Itoa(v) != item.Quote.Version {
				return nil, peer.ErrUnavailable
			}
			out = append(out, protocol.PeerSuggestion{Workspace: item.Workspace, Topic: item.Topic, Quote: teamQuote(item.Quote, v)})
		}
		return out, nil
	}
}
