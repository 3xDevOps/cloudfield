package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/memstore"
	"github.com/3xDevOps/cloudfield/internal/peer"
	"github.com/3xDevOps/cloudfield/internal/permissions"
)

const (
	sharedMethod = "assistant.memory.shared"
	teamMethod   = "memory.search"
)

func (s PeerPolicyStore) memoryReady(ctx context.Context, tx *sql.Tx, member domain.MemberID) error {
	if !s.DB.AssistantMemoryOn() {
		return peer.ErrUnavailable
	}
	var disabled bool
	err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM assistant_settings WHERE member_id=? AND preferences_enabled=0)
		OR EXISTS(SELECT 1 FROM assistant_sessions WHERE member_id=? AND temporary)`, member, member).Scan(&disabled)
	if err != nil {
		return err
	}
	if disabled {
		return peer.ErrUnavailable
	}
	return nil
}

func (s PeerPolicyStore) PreviewMemory(ctx context.Context, d peer.Device, ws domain.WorkspaceID, id string, expectedVersion int) (*peer.Quote, error) {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	var preview *peer.Quote
	err := s.device(ctx, d, ws, func(tx *sql.Tx, _ permissions.Actor) error {
		policy, err := peerMemberPolicy(ctx, tx, d.Member, ws)
		if err != nil {
			return err
		}
		workspace, err := peerWorkspacePolicy(ctx, tx, ws)
		if err != nil {
			return err
		}
		pause, err := getPause(ctx, tx, d.Member)
		if err != nil {
			return err
		}
		if !workspace.Enabled || policy.Mode != "automatic" || pause != nil {
			return nil
		}
		if err = s.ready(ctx, tx, d.Member, false); err != nil {
			return err
		}
		if err = s.memoryReady(ctx, tx, d.Member); err != nil {
			return err
		}
		quotes, err := sharedQuotes(ctx, tx, d.Member, ws, s.Now(), " AND m.id=? AND m.version=?", id, expectedVersion)
		if err != nil || len(quotes) == 0 {
			return err
		}
		var facts quoteFacts
		_, ok, err := facts.add(quotes[0])
		if ok {
			preview = &quotes[0]
		}
		return err
	})
	if ctx.Err() != nil {
		return nil, peer.ErrUnavailable
	}
	if err != nil {
		return nil, err
	}
	return preview, nil
}

type quoteFacts struct {
	Quotes []peer.Quote `json:"quotes"`
}

func (f *quoteFacts) add(q peer.Quote) (json.RawMessage, bool, error) {
	if len(f.Quotes) >= 5 || len(q.Body) > 4096 || !utf8.ValidString(q.Body) {
		return nil, false, nil
	}
	next := quoteFacts{Quotes: append(f.Quotes, q)}
	raw, err := json.Marshal(next)
	if err != nil {
		return nil, false, fmt.Errorf("store: encode shared quotes: %w", err)
	}
	if len(raw) > 4096 {
		return nil, false, nil
	}
	*f = next
	return raw, true, nil
}

func sharedQuotes(ctx context.Context, tx *sql.Tx, owner domain.MemberID, ws domain.WorkspaceID, now time.Time, filter string, args ...any) ([]peer.Quote, error) {
	const eligible = ` AND m.kind <> 'rule' AND (m.until_at IS NULL OR m.until_at > ?)
		AND EXISTS (SELECT 1 FROM assistant_memory_versions v JOIN member_devices d ON d.id=v.device
			WHERE v.entry_id=m.id AND v.version=m.version AND v.change='share' AND v.share='shareable' AND v.changed_by='person'
			AND v.workspace_id=m.workspace_id AND v.body=m.body AND d.member_id=m.member_id)`
	entries, err := sharedMemoryEntriesTx(ctx, tx, owner, ws, memstore.Audience{Kind: memstore.AudienceKindTeammate},
		memstore.MaxActiveEntries, eligible+filter, append([]any{now.UnixMilli()}, args...)...)
	if err != nil {
		return nil, err
	}
	var out []peer.Quote
	for _, e := range entries {
		q, ok, err := peerEntryQuote(ctx, tx, e)
		if err != nil {
			return nil, err
		}
		if ok {
			out = append(out, q)
		}
	}
	return out, nil
}

func peerEntryQuote(ctx context.Context, tx *sql.Tx, e memstore.Entry) (peer.Quote, bool, error) {
	if memstore.NeverShareable(e) != nil {
		return peer.Quote{}, false, nil
	}
	if end := e.UntilEvent; end != nil {
		var status domain.RunStatus
		var expired bool
		onEnd := end.Kind == memstore.UntilSessionEnded
		// Count resumes since the current end condition was set. A later
		// share of the same text does not restart that interval.
		err := tx.QueryRowContext(ctx, `SELECT r.status, EXISTS (
			SELECT 1 FROM run_state_transitions t WHERE t.run_id=r.id AND t.at>=COALESCE((
				SELECT v.created_at * 1000000 FROM assistant_memory_versions v
				JOIN assistant_memory_versions prev ON prev.entry_id=v.entry_id AND prev.version=v.version-1
				WHERE v.entry_id=? AND v.until_event=? AND prev.until_event IS NOT v.until_event
				ORDER BY v.version DESC LIMIT 1
			), ?)
			AND (t.from_status='merged' OR (? AND t.from_status IN (`+terminalStatuses+`)))
		) FROM visible_runs r WHERE r.id=? AND r.workspace_id=? AND r.member_id=?`,
			e.ID, untilEventText(end), e.CreatedAt.UnixNano(), onEnd, end.RunID, e.WorkspaceID, e.Member).Scan(&status, &expired)
		if errors.Is(err, sql.ErrNoRows) {
			return peer.Quote{}, false, nil
		}
		if err != nil {
			return peer.Quote{}, false, fmt.Errorf("store: check memory end event: %w", err)
		}
		if expired || !status.Valid() || status == domain.RunMerged || onEnd && status.Terminal() {
			return peer.Quote{}, false, nil
		}
	}
	trust := memstore.LevelTeam
	if e.Trust == memstore.LevelOutside {
		trust = e.Trust
	}
	return peer.Quote{ID: e.ID, Version: strconv.Itoa(e.Version), Body: e.Body, SourceKind: e.SourceKind, WrittenBy: e.WrittenBy, UpdatedAt: e.UpdatedAt, Trust: string(trust)}, true, nil
}

func (s PeerPolicyStore) quoteReach(ctx context.Context, tx *sql.Tx, p peer.Record) ([]any, error) {
	r := p.Request
	if p.ID == "" || p.EffectiveKind != r.Kind || r.Validate(p.Binding) != nil {
		return nil, peer.ErrUnavailable
	}
	switch r.Kind {
	case "decision", "preference", "why", "prefers", "doing":
	default:
		return nil, peer.ErrUnavailable
	}
	decision, err := s.Decide(ctx, tx, p.Binding, r)
	if err != nil {
		return nil, err
	}
	if decision.Kind != r.Kind {
		return nil, peer.ErrUnavailable
	}
	for _, member := range []domain.MemberID{p.Binding.Member, r.To} {
		if err = s.memoryReady(ctx, tx, member); err != nil {
			return nil, err
		}
	}
	return peerSubjectReach(ctx, tx, p.Binding, r)
}

func peerSubjectReach(ctx context.Context, tx *sql.Tx, sender peer.Binding, r peer.Request) ([]any, error) {
	a, b, err := PeerActors(ctx, tx, sender, r)
	if err != nil {
		return nil, err
	}
	if a.Role == domain.RoleSuperAdmin {
		a, b = b, a
	}
	var reach []any
	if a.Role != domain.RoleSuperAdmin {
		var both []domain.WorkspaceID
		for _, set := range []map[domain.WorkspaceID]bool{a.Access.Owned, a.Access.Granted} {
			for ws := range set {
				if a.Reaches(ws) && b.Reaches(ws) {
					both = append(both, ws)
				}
			}
		}
		reach, err = reachArgs(both)
		if err != nil {
			return nil, err
		}
	}
	if sub := r.Subject; sub.Run != "" {
		query := `SELECT r.status FROM visible_runs r WHERE r.id=? AND r.workspace_id=?`
		args := []any{sub.Run, r.Workspace}
		if r.Kind != "fyi" {
			query += " AND r.member_id=?"
			args = append(args, r.To)
		}
		if reach != nil {
			query += " AND " + runReached
			args = append(args, reach...)
		}
		if sub.Number != 0 {
			query += ` AND EXISTS (SELECT 1 FROM run_pull_requests pr WHERE pr.run_id=r.id AND pr.workspace_id=r.workspace_id
				AND pr.repo_workspace_id='' AND pr.repo=? AND pr.number=? AND pr.state IN ('open','closed','merged'))`
			args = append(args, strings.ToLower(sub.Repository), sub.Number)
		}
		var status domain.RunStatus
		err := tx.QueryRowContext(ctx, query, args...).Scan(&status)
		if errors.Is(err, sql.ErrNoRows) || err == nil && !status.Valid() {
			return nil, peer.ErrUnavailable
		}
		if err != nil {
			return nil, fmt.Errorf("store: check shared session: %w", err)
		}
	}
	return reach, nil
}

var errEmptySearch = fmt.Errorf("store: no shared quote: %w", peer.ErrUnavailable)

// Lookup reads an admitted reservation in Snapshot. Pass its observations
// to Finish even when the search returned no quotes.
func (s PeerPolicyStore) Lookup(ctx context.Context, tx *sql.Tx, p peer.Record, now time.Time) (peer.Answer, []peer.Read, error) {
	if p.State != "pending" || p.ExpiresAt == nil || now.Before(p.CreatedAt) || !now.Before(*p.ExpiresAt) || ctx.Err() != nil {
		return peer.Answer{}, nil, peer.ErrUnavailable
	}
	ctx, cancel := context.WithTimeout(ctx, min(5*time.Second, p.ExpiresAt.Sub(now)))
	defer cancel()
	a, reads, err := s.quotes(ctx, tx, p, now, nil)
	if ctx.Err() != nil {
		return peer.Answer{}, reads, peer.ErrUnavailable
	}
	return a, reads, err
}

// Recheck validates the recorded sources in the publication or delivery
// transaction. Later additions to a topic do not replace those sources.
func (s PeerPolicyStore) Recheck(ctx context.Context, tx *sql.Tx, p peer.Record, reads []peer.Read, now time.Time) error {
	if len(reads) == 0 || len(reads) > 7 || p.State != "pending" && p.State != "answered" {
		return peer.ErrUnavailable
	}
	var ids []any
	for _, r := range reads {
		if r.Version != "" {
			ids = append(ids, r.Target)
		}
	}
	if len(ids) == 0 {
		return peer.ErrUnavailable
	}
	_, current, err := s.quotes(ctx, tx, p, now, ids)
	if err != nil {
		return err
	}
	if len(current) != len(reads) {
		return peer.ErrUnavailable
	}
	for i, r := range reads {
		c := current[i]
		if c.Method != r.Method || c.Target != r.Target || c.Version != r.Version || c.AsMember != r.AsMember {
			return peer.ErrUnavailable
		}
	}
	return nil
}

func (s PeerPolicyStore) quotes(ctx context.Context, tx *sql.Tx, p peer.Record, now time.Time, ids []any) (peer.Answer, []peer.Read, error) {
	reach, err := s.quoteReach(ctx, tx, p)
	if err != nil {
		return peer.Answer{}, nil, err
	}
	r := p.Request
	var reads []peer.Read
	observe := func(method, target, version string) {
		reads = append(reads, peer.Read{Method: method, Target: target, Version: version, AsMember: p.Binding.Member, At: now})
	}
	filter := ` AND (m.slug=? OR (?<>'' AND m.source_kind='session' AND m.source_ref=?))`
	args := []any{r.Topic, r.Subject.Run, r.Subject.Run}
	switch r.Kind {
	case "decision":
		filter += " AND m.kind='decision'"
	case "preference":
		filter += " AND m.kind IN ('context','procedure')"
	}
	var selected string
	if ids != nil {
		selected = " AND m.id IN (" + placeholders(len(ids)) + ")"
		args = append(args, ids...)
	}
	observe(sharedMethod, string(r.Workspace), "")
	shared, err := sharedQuotes(ctx, tx, r.To, r.Workspace, now, filter+selected, args...)
	if err != nil {
		return peer.Answer{}, reads, err
	}
	var facts quoteFacts
	answer := peer.Answer{Kind: r.Kind, ObservedAt: now}
	add := func(method string, q peer.Quote) error {
		raw, ok, err := facts.add(q)
		if err != nil || !ok {
			return err
		}
		answer.Facts = raw
		answer.Cites = append(answer.Cites, peer.Citation{Method: method, Target: q.ID, Version: q.Version})
		observe(method, q.ID, q.Version)
		return nil
	}
	// Both sources are ordered by update time and id. Stream the workspace
	// notes, merging in the bounded set of Assistant entries as we go.
	before := func(note *peer.Quote) error {
		for len(shared) != 0 && len(facts.Quotes) < 5 {
			q := shared[0]
			if note != nil && (q.UpdatedAt.Before(note.UpdatedAt) || q.UpdatedAt.Equal(note.UpdatedAt) && q.ID > note.ID) {
				break
			}
			shared = shared[1:]
			if err := add(sharedMethod, q); err != nil {
				return err
			}
		}
		return nil
	}
	if r.Kind == "decision" || r.Kind == "preference" {
		observe(teamMethod, string(r.Workspace), "")
		query := `SELECT m.id,m.body,m.source,m.updated_at FROM memory m
			WHERE m.workspace_id=? AND m.scope='workspace' AND m.author_member_id=? AND ` + memoryLive + `
			AND (m.kind=? OR (?='preference' AND m.kind='convention'))`
		args = []any{r.Workspace, r.To, r.Kind, r.Kind}
		if reach != nil {
			query += " AND " + memoryReached
			args = append(args, reach...)
		}
		query += ` AND (EXISTS (SELECT 1 FROM memory_fts WHERE rowid=m.rowid AND memory_fts MATCH ?)
			OR (?<>'' AND instr(char(10)||m.files||char(10),char(10)||?||char(10))>0))`
		args = append(args, ftsPhrase(r.Topic), r.Subject.Path, r.Subject.Path)
		args = append(args, ids...)
		rows, err := tx.QueryContext(ctx, query+selected+" ORDER BY m.updated_at DESC,m.id", args...)
		if err != nil {
			return peer.Answer{}, reads, fmt.Errorf("store: search team notes: %w", err)
		}
		defer func() { _ = rows.Close() }()
		for len(facts.Quotes) < 5 && rows.Next() {
			var q peer.Quote
			var updated int64
			if err := rows.Scan(&q.ID, &q.Body, &q.SourceKind, &updated); err != nil {
				return peer.Answer{}, reads, err
			}
			switch MemorySource(q.SourceKind) {
			case MemoryFromAgent:
				q.WrittenBy = "agent"
			case MemoryFromMember, "answer":
				q.WrittenBy = memstore.ByPerson
			case MemoryFromReport:
				q.WrittenBy = memstore.ByServer
			default:
				continue
			}
			q.Version, q.UpdatedAt, q.Trust = strconv.FormatInt(updated, 10), decodeTime(updated), string(memstore.LevelTeam)
			if err := before(&q); err != nil {
				return peer.Answer{}, reads, err
			}
			if err := add(teamMethod, q); err != nil {
				return peer.Answer{}, reads, err
			}
		}
		if err := rows.Err(); err != nil {
			return peer.Answer{}, reads, fmt.Errorf("store: read team notes: %w", err)
		}
	}
	if err := before(nil); err != nil {
		return peer.Answer{}, reads, err
	}
	if len(facts.Quotes) == 0 {
		return peer.Answer{}, reads, errEmptySearch
	}
	return answer, reads, nil
}
