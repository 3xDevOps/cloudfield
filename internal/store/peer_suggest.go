package store

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/memstore"
	"github.com/3xDevOps/cloudfield/internal/peer"
	"github.com/3xDevOps/cloudfield/internal/permissions"
)

// markPeerEmpty runs at publication, after permission and deadline checks.
// Only the search observations are needed here. Matching belongs to the owner.
func markPeerEmpty(ctx context.Context, tx *sql.Tx, p peer.Record) error {
	methods := []string{sharedMethod}
	switch p.EffectiveKind {
	case "decision", "preference":
		methods = append(methods, teamMethod)
	case "why", "prefers", "doing":
	default:
		return nil
	}
	reads, err := peerReads(ctx, tx, p.ID)
	if err != nil || len(reads) != len(methods) {
		return err
	}
	for i, r := range reads {
		if r.Method != methods[i] || r.Target != string(p.Request.Workspace) || r.Version != "" || r.AsMember != p.Binding.Member {
			return nil
		}
	}
	_, err = tx.ExecContext(ctx, `UPDATE peer_request SET suggestion_disposition='empty'
		WHERE id=? AND state='pending' AND kind=effective_kind AND revoked=0 AND delivery_stopped=0`, p.ID)
	return err
}

type suggestionTarget struct {
	request, entry string
	version        int
}

func suggestionTargets(ctx context.Context, tx *sql.Tx, d peer.Device, ws domain.WorkspaceID, now time.Time, id string, version int) ([]*suggestionTarget, error) {
	query := `SELECT id,COALESCE(suggestion_id,''),COALESCE(suggestion_version,0) FROM peer_request
		WHERE to_member=? AND workspace_id=? AND state='unavailable' AND revoked=0 AND delivery_stopped=0
		AND created_at>? AND suggestion_disposition IN ('empty','offered')`
	args := []any{d.Member, ws, now.Add(-peerRetention).UnixNano()}
	if id != "" {
		query += " AND suggestion_id=? AND suggestion_version=?"
		args = append(args, id, version)
	}
	rows, err := tx.QueryContext(ctx, query+" ORDER BY created_at DESC,id", args...)
	if err != nil {
		return nil, err
	}
	return collect(rows, func(row interface{ Scan(...any) error }) (*suggestionTarget, error) {
		var target suggestionTarget
		return &target, row.Scan(&target.request, &target.entry, &target.version)
	})
}

func (s PeerPolicyStore) suggestionEntry(ctx context.Context, tx *sql.Tx, target *suggestionTarget) (memstore.Entry, peer.Quote, error) {
	var none memstore.Entry
	p, err := scanPeer(tx.QueryRowContext(ctx, "SELECT "+peerColumns+" FROM peer_request WHERE id=?", target.request))
	if err != nil {
		return none, peer.Quote{}, err
	}
	if _, err = s.quoteReach(ctx, tx, p.Record); err != nil {
		return none, peer.Quote{}, err
	}
	r := p.Request
	filter := `m.workspace_id=? AND m.slug=? AND m.share='mine' AND m.state='active'
		AND m.kind NOT IN ('private','rule') AND m.person_only=0 AND m.touched_private=0
		AND (m.until_at IS NULL OR m.until_at>?)
		AND NOT EXISTS (SELECT 1 FROM peer_suggestion_dismissal d WHERE d.entry_id=m.id AND d.version=m.version)`
	args := []any{r.Workspace, r.Topic, s.Now().UnixMilli()}
	switch r.Kind {
	case "decision":
		filter += " AND m.kind='decision'"
	case "preference":
		filter += " AND m.kind IN ('context','procedure')"
	}
	if target.entry != "" {
		filter += " AND m.id=? AND m.version=?"
		args = append(args, target.entry, target.version)
	}
	rows, err := tx.QueryContext(ctx, "SELECT "+memoryColumns+" FROM assistant_memory m WHERE m.member_id=? AND "+filter+
		" ORDER BY m.updated_at DESC,m.id", append([]any{r.To}, args...)...)
	if err != nil {
		return none, peer.Quote{}, err
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		e, err := scanMemoryEntry(rows)
		if err != nil {
			return none, peer.Quote{}, err
		}
		q, eligible, err := suggestionQuote(ctx, tx, e)
		if err != nil {
			return none, peer.Quote{}, err
		}
		if eligible {
			return e, q, nil
		}
	}
	return none, peer.Quote{}, rows.Err()
}

func suggestionQuote(ctx context.Context, tx *sql.Tx, e memstore.Entry) (peer.Quote, bool, error) {
	q, ok, err := peerEntryQuote(ctx, tx, e)
	if err != nil || !ok {
		return peer.Quote{}, false, err
	}
	var facts quoteFacts
	_, fits, err := facts.add(q)
	return q, fits, err
}

func (s PeerPolicyStore) Suggestions(ctx context.Context, d peer.Device, ws domain.WorkspaceID) ([]peer.Suggestion, error) {
	if !s.DB.memory.team.Load() {
		return nil, peer.ErrUnavailable
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	var out []peer.Suggestion
	err := s.device(ctx, d, ws, func(tx *sql.Tx, _ permissions.Actor) error {
		policy, err := peerMemberPolicy(ctx, tx, d.Member, ws)
		if err != nil || policy.Mode != "automatic" {
			return err
		}
		if err = s.ready(ctx, tx, d.Member, false); err != nil {
			return err
		}
		targets, err := suggestionTargets(ctx, tx, d, ws, s.Now(), "", 0)
		if err != nil {
			return err
		}
		seen := make(map[string]bool)
		for _, target := range targets {
			e, q, err := s.suggestionEntry(ctx, tx, target)
			if errors.Is(err, peer.ErrUnavailable) {
				continue
			}
			if err != nil {
				return err
			}
			if e.ID == "" {
				if _, err = tx.ExecContext(ctx, `UPDATE peer_request SET suggestion_id=NULL, suggestion_version=NULL,
					suggestion_disposition=NULL WHERE id=?`, target.request); err != nil {
					return err
				}
				continue
			}
			if target.entry == "" {
				if _, err := tx.ExecContext(ctx, `UPDATE peer_request SET suggestion_id=?,suggestion_version=?,
					suggestion_disposition='offered' WHERE id=?`, e.ID, e.Version, target.request); err != nil {
					return err
				}
			}
			if !seen[e.ID] {
				out = append(out, peer.Suggestion{Workspace: ws, Topic: e.Slug, Quote: q})
				seen[e.ID] = true
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

func (s PeerPolicyStore) ResolveSuggestion(ctx context.Context, d peer.Device, ws domain.WorkspaceID, id string, expectedVersion int, action string) error {
	if !s.DB.memory.team.Load() {
		return peer.ErrUnavailable
	}
	if id == "" || expectedVersion < 1 || action != "share" && action != "dismiss" {
		return peer.ErrInvalid
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	return s.device(ctx, d, ws, func(tx *sql.Tx, _ permissions.Actor) error {
		targets, err := suggestionTargets(ctx, tx, d, ws, s.Now(), id, expectedVersion)
		if err != nil {
			return err
		}
		for _, target := range targets {
			e, _, err := s.suggestionEntry(ctx, tx, target)
			if errors.Is(err, peer.ErrUnavailable) {
				continue
			}
			if err != nil {
				return err
			}
			if e.ID == "" {
				continue
			}
			if action == "dismiss" {
				if _, err = tx.ExecContext(ctx, `INSERT INTO peer_suggestion_dismissal(entry_id,version) VALUES(?,?)`, e.ID, e.Version); err != nil {
					return err
				}
				_, err = tx.ExecContext(ctx, `UPDATE peer_request SET suggestion_id=NULL, suggestion_version=NULL, suggestion_disposition=NULL
					WHERE to_member=? AND workspace_id=? AND suggestion_id=? AND suggestion_version=?`, d.Member, ws, id, expectedVersion)
				return err
			}
			device := string(d.ID)
			change := s.DB.memoryShareChange(ctx, d.Member, memstore.ShareShareable, device)
			next, kind, err := change(tx, e)
			if err != nil {
				return err
			}
			shared, err := writeMemoryVersionTx(ctx, tx, e, next, kind, memstore.ByPerson, device)
			if err != nil {
				return err
			}
			// Sharing advances the version and timestamp in the 4 KiB answer.
			_, fits, err := suggestionQuote(ctx, tx, shared)
			if err != nil {
				return err
			}
			if !fits {
				return peer.ErrUnavailable
			}
			return nil
		}
		return peer.ErrUnavailable
	})
}
