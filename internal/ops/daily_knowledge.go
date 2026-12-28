package ops

import (
	"cmp"
	"context"
	"fmt"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/protocol"
)

type teamKnowledgeInput struct {
	Action      string     `json:"action"`
	WorkspaceID string     `json:"workspace_id"`
	Type        string     `json:"type,omitempty"`
	Directive   *bool      `json:"directive,omitempty" jsonschema:"list: rules with it or not; propose: a directive"`
	Words       string     `json:"words,omitempty"`
	ID          string     `json:"id,omitempty"`
	Text        string     `json:"text,omitempty"`
	Scope       string     `json:"scope,omitempty"`
	ScopeRef    string     `json:"scope_ref,omitempty"`
	ExpiresAt   *time.Time `json:"expires_at,omitempty" jsonschema:"a directive's, within 24h"`
}

func init() {
	op := opOf("cloudfield_team_knowledge", "Team knowledge", "", false, nextWorkspaces,
		"A workspace's team rules and knowledge: list, search and show run at once; "+
			"propose proposes a rule a person then approves in Knowledge."+untrustedRule, teamKnowledge).
		enum("action", protocol.DailyKnowledgeList, protocol.DailyKnowledgeSearch, protocol.DailyKnowledgeShow, "propose").
		hints(false, false).offer(TierConfirmed).behindAccess().
		calling(protocol.MethodDailyKnowledgeRead, protocol.MethodDailyKnowledgePropose)
	op.Daily = true
	Ops = append(Ops, op)
}

// knowledgeItem is a team item as the assistant reads it; its text is a
// teammate's or an agent's.
type knowledgeItem struct {
	ID        string   `json:"id"`
	Type      string   `json:"type"`
	Directive bool     `json:"directive,omitempty"`
	Scope     string   `json:"scope"`
	ScopeRef  string   `json:"scope_ref,omitempty"`
	State     string   `json:"state"`
	Version   int      `json:"version"`
	ExpiresAt *string  `json:"expires_at,omitempty"`
	Title     string   `json:"title,omitempty"`
	Body      string   `json:"body"`
	Files     []string `json:"files,omitempty"`
	AuthorID  string   `json:"author_id,omitempty"`
	Approved  string   `json:"approved_by,omitempty"`
	UpdatedAt string   `json:"updated_at"`
}

func teamKnowledge(ctx context.Context, c calls, in teamKnowledgeInput) (string, any, error) {
	if in.Action == "propose" {
		p := protocol.KnowledgeWriteParams{WorkspaceID: in.WorkspaceID, ID: in.ID, Type: cmp.Or(in.Type, "rule"), Text: in.Text, Scope: in.Scope, ScopeRef: in.ScopeRef,
			Directive: in.Directive != nil && *in.Directive, ExpiresAt: in.ExpiresAt}
		var out protocol.KnowledgeItemResult
		if err := c.act(ctx, protocol.MethodDailyKnowledgePropose, p, &out); err != nil {
			return "", nil, err
		}
		return fmt.Sprintf("Proposed rule %s; it applies once a person approves it in Knowledge.", out.Item.ID),
			map[string]any{"write": writeDone, "id": out.Item.ID, "state": out.Item.State}, nil
	}
	var res protocol.DailyKnowledgeReadResult
	err := c.read(ctx, protocol.MethodDailyKnowledgeRead, protocol.DailyKnowledgeReadParams{Action: in.Action, WorkspaceID: in.WorkspaceID,
		Type: in.Type, Directive: in.Directive, Words: in.Words, ID: in.ID}, &res)
	if err != nil {
		return "", nil, err
	}
	body := maxText
	if in.Action == protocol.DailyKnowledgeShow {
		body = protocol.KnowledgeAuthorityBytes
	}
	items := make([]knowledgeItem, len(res.Items))
	for i, it := range res.Items {
		items[i] = knowledgeItem{ID: it.ID, Type: it.Type, Directive: it.Directive, Scope: it.Scope, ScopeRef: it.ScopeRef, State: it.State,
			Version: it.Version, ExpiresAt: it.ExpiresAt, Title: clip(it.Title, maxReport), Body: clip(it.Body, body), Files: it.Files,
			AuthorID: it.AuthorID, Approved: it.ApprovedBy, UpdatedAt: it.UpdatedAt}
	}
	out := knowledgeRead{}
	out.Untrusted.Items, out.Untrusted.Versions = items, res.Versions
	return fmt.Sprintf("%d items.", len(items)), out, nil
}

// knowledgeRead is a read's result, a struct so that it carries no write
// outcome.
type knowledgeRead struct {
	Untrusted struct {
		Items    []knowledgeItem             `json:"items"`
		Versions []protocol.KnowledgeVersion `json:"versions,omitempty"`
	} `json:"untrusted"`
}
