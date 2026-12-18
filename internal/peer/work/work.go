// Package work projects a teammate's work into dated, read-only facts.
package work

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/3xDevOps/cloudfield/internal/carry"
	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/events"
	"github.com/3xDevOps/cloudfield/internal/gitengine"
	"github.com/3xDevOps/cloudfield/internal/peer"
	"github.com/3xDevOps/cloudfield/internal/permissions"
	"github.com/3xDevOps/cloudfield/internal/protocol"
	"github.com/3xDevOps/cloudfield/internal/store"
)

const (
	maxMatches   = 5
	maxSnapshots = 20
)

type session struct {
	ID                domain.RunID     `json:"run_id"`
	Status            domain.RunStatus `json:"status"`
	SnapshotAt        *time.Time       `json:"snapshot_at,omitempty"`
	created, sequence int64
}

type ownership struct {
	Run        domain.RunID    `json:"run_id"`
	Owner      domain.MemberID `json:"owner_id"`
	Controller domain.MemberID `json:"controller_id,omitempty"`
}

type pullRequest struct {
	Run        domain.RunID `json:"run_id"`
	Repository string       `json:"repository"`
	Number     int          `json:"number"`
	State      string       `json:"state"`
	CheckedAt  time.Time    `json:"checked_at"`
}

type projection struct {
	tx           *sql.Tx
	request      peer.Request
	asker, owner permissions.Actor
	// carried hides from each reader what a carried session wrote.
	carried *carry.Service
	now     time.Time
	reads   []peer.Read
}

func open(ctx context.Context, tx *sql.Tx, r peer.Record, carried *carry.Service) (*projection, error) {
	if r.ID == "" || r.Request.Kind != r.EffectiveKind {
		return nil, peer.ErrUnavailable
	}
	switch r.Request.Kind {
	case "working_on", "owner_of", "status":
	default:
		return nil, peer.ErrUnavailable
	}
	if err := gitengine.ValidatePath(r.Request.Subject.Path); err != nil {
		return nil, peer.ErrUnavailable
	}
	a, b, err := store.PeerActors(ctx, tx, r.Binding, r.Request)
	if errors.Is(err, peer.ErrInvalid) {
		return nil, peer.ErrUnavailable
	}
	if err != nil {
		return nil, fmt.Errorf("work: resolve participants: %w", err)
	}
	return &projection{tx: tx, request: r.Request, asker: a, owner: b, carried: carried}, nil
}

// Lookup runs in a read-only snapshot for an admitted request. The caller
// records reads even for an unavailable result and commits before publication.
// Events read as carried shows them to each reader.
func Lookup(ctx context.Context, tx *sql.Tx, r peer.Record, carried *carry.Service, now time.Time) (peer.Answer, []peer.Read, error) {
	if r.State != "pending" || r.ExpiresAt == nil || !now.Before(*r.ExpiresAt) || now.Before(r.CreatedAt) || ctx.Err() != nil {
		return peer.Answer{}, nil, peer.ErrUnavailable
	}
	ctx, cancel := context.WithTimeout(ctx, min(2*time.Second, r.ExpiresAt.Sub(now)))
	defer cancel()
	p, err := open(ctx, tx, r, carried)
	if ctx.Err() != nil {
		return peer.Answer{}, nil, peer.ErrUnavailable
	}
	if err != nil {
		return peer.Answer{}, nil, err
	}
	p.now = now
	a, err := p.lookup(ctx)
	if ctx.Err() != nil {
		return peer.Answer{}, p.reads, peer.ErrUnavailable
	}
	if err != nil {
		return peer.Answer{}, p.reads, err
	}
	return a, p.reads, nil
}

func (p *projection) observe(method, target, version string) peer.Citation {
	p.reads = append(p.reads, peer.Read{Method: method, Target: target, Version: version, AsMember: p.asker.ID, At: p.now})
	return peer.Citation{Method: method, Target: target, Version: version}
}

func (p *projection) lookup(ctx context.Context) (peer.Answer, error) {
	req := p.request
	method := protocol.MethodRunGet
	limit := 1
	if req.Kind == "working_on" {
		method = protocol.MethodRunList
		limit = maxMatches
		if req.Subject.Path != "" {
			limit = maxSnapshots
		}
	}
	runs, err := p.sessions(ctx, req.Subject.Run, limit)
	if err != nil {
		return peer.Answer{}, fmt.Errorf("work: read sessions: %w", err)
	}
	if len(runs) == 0 {
		p.observe(method, string(req.Workspace), "")
		return peer.Answer{}, peer.ErrUnavailable
	}
	a := peer.Answer{Kind: req.Kind, ObservedAt: p.now}
	var facts any
	switch req.Kind {
	case "owner_of":
		run := runs[0]
		a.Cites = []peer.Citation{p.observe(method, string(run.ID), run.version())}
		facts = ownership{Run: run.ID, Owner: p.owner.ID}
	case "status":
		pr, err := p.recordedPR(ctx)
		if err == nil && pr.CheckedAt.After(p.now) {
			err = peer.ErrUnavailable
		}
		if err != nil {
			p.observe(method, string(runs[0].ID), "")
			return peer.Answer{}, err
		}
		a.Cites = []peer.Citation{p.observe(method, string(runs[0].ID), pr.version())}
		facts = pr
	case "working_on":
		var matches []session
		for _, run := range runs {
			cite := p.observe(method, string(run.ID), run.version())
			if req.Subject.Path != "" {
				at, version, err := p.matchPath(ctx, run.ID)
				cite = p.observe(protocol.MethodWorkspaceTimeline, string(run.ID), version)
				if err != nil {
					return peer.Answer{}, err
				}
				if at == nil {
					continue
				}
				run.SnapshotAt = at
			}
			matches = append(matches, run)
			a.Cites = append(a.Cites, cite)
			if len(matches) == maxMatches {
				break
			}
		}
		if len(matches) == 0 {
			return peer.Answer{}, peer.ErrUnavailable
		}
		facts = struct {
			Sessions []session `json:"sessions"`
			Sample   bool      `json:"sample,omitempty"`
		}{matches, req.Subject.Path != ""}
	}
	raw, marshalErr := json.Marshal(facts)
	if marshalErr != nil {
		return peer.Answer{}, fmt.Errorf("work: encode facts: %w", marshalErr)
	}
	if len(raw) > 4096 {
		return peer.Answer{}, peer.ErrUnavailable
	}
	a.Facts = raw
	return a, nil
}

// WithController adds the controller sampled outside the database before Recheck.
func WithController(r peer.Record, answer peer.Answer, controller domain.MemberID, sampledAt time.Time) (peer.Answer, error) {
	if answer.Kind != "owner_of" || r.Request.Kind != answer.Kind || len(answer.Cites) != 1 ||
		answer.Cites[0].Target != string(r.Request.Subject.Run) || sampledAt.Before(answer.ObservedAt) ||
		r.ExpiresAt == nil || !sampledAt.Before(*r.ExpiresAt) {
		return peer.Answer{}, peer.ErrUnavailable
	}
	facts, err := json.Marshal(ownership{Run: r.Request.Subject.Run, Owner: r.Request.To, Controller: controller})
	if err != nil {
		return peer.Answer{}, fmt.Errorf("work: encode controller: %w", err)
	}
	answer.Facts, answer.ObservedAt = facts, sampledAt
	return answer, nil
}

func (s session) version() string {
	return fmt.Sprintf("%d/%d/%s", s.created, s.sequence, s.Status)
}

func (p *projection) sessions(ctx context.Context, id domain.RunID, limit int) ([]session, error) {
	query := `SELECT r.id,r.status,r.created_at,r.status_seq,
        (SELECT json_group_array(workspace_id) FROM run_repos WHERE run_id=r.id)
        FROM visible_runs r WHERE r.workspace_id=? AND r.member_id=?`
	args := []any{p.request.Workspace, p.owner.ID}
	if id != "" {
		query += " AND r.id=?"
		args = append(args, id)
	}
	// The two members are distinct. Only a launch branch can be shared
	// by both readers once the session has a carried writer.
	if branch := p.request.Subject.Branch; branch != "" {
		query += " AND r.branch=? AND (r.carried_writer IS NULL OR r.branch_source=?)"
		args = append(args, branch, domain.BranchLaunch)
	}
	if p.request.Subject.Path != "" {
		query += " AND r.carried_writer IS NULL"
	}
	rows, err := p.tx.QueryContext(ctx, query+" ORDER BY r.id", args...)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var runs []session
	for rows.Next() {
		var run session
		var extras string
		if err := rows.Scan(&run.ID, &run.Status, &run.created, &run.sequence, &extras); err != nil {
			return nil, err
		}
		if !run.Status.Valid() || p.request.Kind == "working_on" && run.Status.Terminal() {
			continue
		}
		target := permissions.Target{Workspace: p.request.Workspace, Owner: p.owner.ID}
		if err := json.Unmarshal([]byte(extras), &target.Extra); err != nil {
			return nil, err
		}
		if permissions.Check(permissions.View, p.asker, target) != nil || permissions.Check(permissions.View, p.owner, target) != nil {
			continue
		}
		runs = append(runs, run)
		if len(runs) == limit {
			break
		}
	}
	return runs, rows.Err()
}

func (pr pullRequest) version() string {
	return fmt.Sprintf("%s#%d/%s/%d", pr.Repository, pr.Number, pr.State, pr.CheckedAt.UnixNano())
}

func (p *projection) recordedPR(ctx context.Context) (pullRequest, error) {
	s := p.request.Subject
	var pr pullRequest
	var checked int64
	err := p.tx.QueryRowContext(ctx, `SELECT run_id,repo,number,state,checked_at FROM run_pull_requests
        WHERE run_id=? AND workspace_id=? AND repo_workspace_id='' AND repo=? AND number=?
        AND state IN ('open','closed','merged')`, s.Run, p.request.Workspace, strings.ToLower(s.Repository), s.Number).Scan(&pr.Run, &pr.Repository, &pr.Number, &pr.State, &checked)
	if errors.Is(err, sql.ErrNoRows) {
		return pr, peer.ErrUnavailable
	}
	if err != nil {
		return pr, fmt.Errorf("work: read recorded pull request: %w", err)
	}
	pr.CheckedAt = time.Unix(0, checked).UTC()
	return pr, nil
}

// The partial index orders each checkout separately. Read the newest event
// even when its snapshot is marked not current.
const latestPrimary = ` FROM events INDEXED BY idx_events_run_diff_repo
    WHERE run_id=? AND type='run.diff' AND json_extract(payload,'$.repo') IS NULL AND workspace_id=?
    ORDER BY seq DESC LIMIT 1`

func (p *projection) matchPath(ctx context.Context, id domain.RunID) (*time.Time, string, error) {
	var seq, ts int64
	var raw []byte
	err := p.tx.QueryRowContext(ctx, "SELECT seq,ts,payload"+latestPrimary, id, p.request.Workspace).Scan(&seq, &ts, &raw)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, "", nil
	}
	if err != nil {
		return nil, "", fmt.Errorf("work: read diff observation: %w", err)
	}
	version := strconv.FormatInt(seq, 10)
	var diff events.RunDiffPayload
	if err := json.Unmarshal(raw, &diff); err != nil {
		return nil, version, fmt.Errorf("work: decode diff observation: %w", err)
	}
	at := time.Unix(0, ts).UTC()
	if diff.NotCurrent != nil || diff.Repo != "" || at.After(p.now) {
		return nil, version, nil
	}
	ev := events.Event{WorkspaceID: p.request.Workspace, RunID: id, Type: events.TypeRunDiff, Payload: diff}
	for _, actor := range []permissions.Actor{p.asker, p.owner} {
		reads := p.carried.Reads(carry.Viewer{Member: actor.ID})
		scope := events.Scope{Workspace: actor.Reaches, Run: func(run domain.RunID) bool { return run == id },
			Carried: func(e events.Event) events.Event { return reads.Event(ctx, e) }}
		if !events.VisibleTo(ev, actor.ID) || !events.Reachable(ev, scope) {
			return nil, version, peer.ErrUnavailable
		}
		ev = events.Scoped(ev, scope)
	}
	diff, _ = ev.Payload.(events.RunDiffPayload)
	path := strings.TrimSuffix(p.request.Subject.Path, "/")
	for _, file := range diff.Files {
		if file.Path == path || strings.HasPrefix(file.Path, path+"/") {
			return &at, version, nil
		}
	}
	return nil, version, nil
}

// Recheck validates the work references in the publication or delivery
// transaction. A diff event's sequence is its immutable revision.
func Recheck(ctx context.Context, tx *sql.Tx, r peer.Record, carried *carry.Service, reads []peer.Read) error {
	p, err := open(ctx, tx, r, carried)
	if err != nil {
		return err
	}
	if len(reads) == 0 {
		return peer.ErrUnavailable
	}
	method := protocol.MethodRunGet
	if r.Request.Kind == "working_on" {
		method = protocol.MethodRunList
	}
	for i := 0; i < len(reads); i++ {
		read := reads[i]
		if read.Method != method || read.AsMember != p.asker.ID || read.Target == "" {
			return peer.ErrUnavailable
		}
		if read.Version == "" && read.Target == string(p.request.Workspace) && len(reads) == 1 && r.State == "pending" {
			return nil
		}
		id := domain.RunID(read.Target)
		if subject := p.request.Subject.Run; subject != "" && subject != id {
			return peer.ErrUnavailable
		}
		runs, err := p.sessions(ctx, id, 1)
		if err != nil {
			return fmt.Errorf("work: recheck session: %w", err)
		}
		if len(runs) != 1 {
			return peer.ErrUnavailable
		}
		version := runs[0].version()
		if r.Request.Kind == "status" {
			pr, err := p.recordedPR(ctx)
			if read.Version == "" && r.State == "pending" && (errors.Is(err, peer.ErrUnavailable) || err == nil && pr.CheckedAt.After(read.At)) {
				return nil
			}
			if err != nil {
				return err
			}
			version = pr.version()
		}
		if read.Version != version {
			return peer.ErrUnavailable
		}
		if p.request.Subject.Path != "" {
			i++
			if i == len(reads) {
				return peer.ErrUnavailable
			}
			diff := reads[i]
			if diff.Method != protocol.MethodWorkspaceTimeline || diff.AsMember != p.asker.ID || diff.Target != read.Target {
				return peer.ErrUnavailable
			}
			var seq int64
			err := tx.QueryRowContext(ctx, "SELECT seq"+latestPrimary, id, p.request.Workspace).Scan(&seq)
			if errors.Is(err, sql.ErrNoRows) && diff.Version == "" {
				continue
			}
			if errors.Is(err, sql.ErrNoRows) || err == nil && diff.Version != strconv.FormatInt(seq, 10) {
				return peer.ErrUnavailable
			}
			if err != nil {
				return fmt.Errorf("work: recheck diff observation: %w", err)
			}
		}
	}
	return nil
}
