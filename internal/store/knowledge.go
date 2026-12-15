package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/3xDevOps/cloudfield/internal/domain"
)

type KnowledgeType string

const (
	KnowledgeRule     KnowledgeType = "rule"
	KnowledgeFact     KnowledgeType = "knowledge"
	KnowledgeLesson   KnowledgeType = "lesson"
	KnowledgeDecision KnowledgeType = "decision"
)

type KnowledgeState string

const (
	KnowledgeProposed   KnowledgeState = "proposed"
	KnowledgeActive     KnowledgeState = "active"
	KnowledgeSuperseded KnowledgeState = "superseded"
	// KnowledgeInvalidated is an item a person withdrew or a proposal a
	// person rejected; a person may restore it.
	KnowledgeInvalidated KnowledgeState = "invalidated"
	// KnowledgeExpired is an item past its expires_at. Readers see an item
	// past it as expired before the sweep marks it.
	KnowledgeExpired KnowledgeState = "expired"
)

type KnowledgeTrust string

const (
	KnowledgeTrustAgent     KnowledgeTrust = "agent"
	KnowledgeTrustConfirmed KnowledgeTrust = "confirmed"
	KnowledgeTrustAuthority KnowledgeTrust = "authority"
)

// KnowledgeScope is where an item applies. A member scope names a member,
// a run scope a session, a repository scope a repository name and a path
// scope newline-joined globs; a workspace scope names nothing.
type KnowledgeScope string

const (
	KnowledgeScopeMember     KnowledgeScope = "member"
	KnowledgeScopeRun        KnowledgeScope = "run"
	KnowledgeScopeWorkspace  KnowledgeScope = "workspace"
	KnowledgeScopeRepository KnowledgeScope = "repository"
	KnowledgeScopePath       KnowledgeScope = "path"
)

const (
	KnowledgeMaxRuleBodyBytes = 2 << 10
	KnowledgeMaxBodyBytes     = 1 << 10
	KnowledgeDirectiveMaxLife = 24 * time.Hour
)

// knowledgePolicy is one row of the policy table: what a write of its type
// becomes. A proposed type waits for a person to activate it, and an
// authority type carries authority once a person has. Preferences and
// handoffs keep their own tables and are not items.
type knowledgePolicy struct {
	proposed  bool
	authority bool
	maxBody   int
}

var knowledgePolicies = map[KnowledgeType]knowledgePolicy{
	KnowledgeRule:     {proposed: true, authority: true, maxBody: KnowledgeMaxRuleBodyBytes},
	KnowledgeFact:     {maxBody: KnowledgeMaxBodyBytes},
	KnowledgeLesson:   {maxBody: KnowledgeMaxBodyBytes},
	KnowledgeDecision: {authority: true, maxBody: KnowledgeMaxBodyBytes},
}

// KnowledgeItem is one item at its current version. NoteKind is the kind
// of the memory note it was copied from, empty for an item no note made.
type KnowledgeItem struct {
	ID           string
	Type         KnowledgeType
	Directive    bool
	WorkspaceID  domain.WorkspaceID
	ScopeKind    KnowledgeScope
	ScopeRef     string
	State        KnowledgeState
	Trust        KnowledgeTrust
	Version      int
	SupersededBy string
	OwnerID      domain.MemberID
	PinnedBy     domain.MemberID
	PinnedAt     *time.Time
	ExpiresAt    *time.Time
	NoteKind     MemoryKind
	StateBy      domain.MemberID
	StateReason  string
	CreatedAt    time.Time
	UpdatedAt    time.Time
	Current      KnowledgeVersion
}

// KnowledgeVersion is one immutable version of an item's text with its
// provenance. ApprovedBy is the person who made this text active. Blobs
// holds the blob of each cited file at Commit, "" for a citation not
// resolved, and is nil until the server has looked them up.
type KnowledgeVersion struct {
	Version    int
	Title      string
	Body       string
	Files      []string
	Source     MemorySource
	SourceRef  string
	Hash       string
	AuthorID   domain.MemberID
	RunID      domain.RunID
	Harness    string
	Model      string
	Commit     string
	Blobs      []string
	ApprovedBy domain.MemberID
	ApprovedAt *time.Time
	CreatedAt  time.Time
}

const knowledgeVersionCols = `v.version, v.title, v.body, v.files, v.source, v.source_ref, v.hash, v.author_member_id, v.run_id,
	v.harness, v.model, v.commit_sha, v.cite_blobs, v.approved_by, v.approved_at, v.created_at`

const knowledgeCols = `i.id, i.type, i.directive, i.workspace_id, i.scope_kind, i.scope_ref, i.state, i.trust, i.version,
	i.superseded_by, i.owner_member_id, i.pinned_by, i.pinned_at, i.expires_at, i.note_kind, i.state_by, i.state_reason, i.created_at, i.updated_at, ` + knowledgeVersionCols

const knowledgeFrom = ` FROM knowledge_items i JOIN knowledge_versions v ON v.item_id = i.id AND v.version = i.version`

// knowledgeReached keeps an item whose stored reach lies within the JSON
// array bound to it. An item whose session was gone when it was copied
// has no reach and is left out, as memory leaves out its note.
const knowledgeReached = `(i.reach IS NOT NULL AND NOT EXISTS (
	SELECT 1 FROM json_each(i.reach) WHERE value NOT IN (SELECT value FROM json_each(?))))`

// knowledgeSessionSees holds for an item session ? may read: a rule only
// once a person approved a version of it, unless that session proposed it,
// whatever state it is in now.
const knowledgeSessionSees = `(i.type <> 'rule'
	OR EXISTS (SELECT 1 FROM knowledge_versions a WHERE a.item_id = i.id AND a.approved_by <> '')
	OR EXISTS (SELECT 1 FROM knowledge_versions p WHERE p.item_id = i.id AND p.version = 1 AND p.run_id = ?))`

// knowledgeRunReach is the reach of session ?1 now: [] for none, NULL for
// a session that does not exist.
const knowledgeRunReach = `SELECT CASE WHEN ?1 = '' THEN '[]' WHEN EXISTS (SELECT 1 FROM visible_runs WHERE id = ?1) THEN (
	SELECT json_group_array(w) FROM (SELECT workspace_id AS w FROM visible_runs WHERE id = ?1
		UNION SELECT workspace_id FROM run_repos WHERE run_id = ?1)) END`

func scanKnowledgeVersion(row interface{ Scan(...any) error }, extra ...any) (*KnowledgeVersion, error) {
	var (
		v        KnowledgeVersion
		files    string
		blobs    *string
		approved *int64
		created  int64
	)
	dest := append(extra, &v.Version, &v.Title, &v.Body, &files, &v.Source, &v.SourceRef, &v.Hash, &v.AuthorID, &v.RunID,
		&v.Harness, &v.Model, &v.Commit, &blobs, &v.ApprovedBy, &approved, &created)
	if err := row.Scan(dest...); err != nil {
		return nil, err
	}
	if blobs != nil {
		if err := json.Unmarshal([]byte(*blobs), &v.Blobs); err != nil {
			return nil, fmt.Errorf("decode the cited blobs of version %d: %w", v.Version, err)
		}
	}
	if files != "" {
		v.Files = strings.Split(files, "\n")
	}
	v.ApprovedAt, v.CreatedAt = decodeTimePtr(approved), decodeTime(created)
	return &v, nil
}

func scanKnowledge(row interface{ Scan(...any) error }) (*KnowledgeItem, error) {
	var (
		item             KnowledgeItem
		pinned, expires  *int64
		created, updated int64
	)
	v, err := scanKnowledgeVersion(row, &item.ID, &item.Type, &item.Directive, &item.WorkspaceID, &item.ScopeKind, &item.ScopeRef,
		&item.State, &item.Trust, &item.Version, &item.SupersededBy, &item.OwnerID, &item.PinnedBy, &pinned, &expires,
		&item.NoteKind, &item.StateBy, &item.StateReason, &created, &updated)
	if err != nil {
		return nil, err
	}
	item.Current = *v
	item.PinnedAt, item.ExpiresAt = decodeTimePtr(pinned), decodeTimePtr(expires)
	if (item.State == KnowledgeActive || item.State == KnowledgeProposed) && item.ExpiresAt != nil && !item.ExpiresAt.After(time.Now()) {
		item.State, item.StateReason = KnowledgeExpired, "expired"
	}
	item.CreatedAt, item.UpdatedAt = decodeTime(created), decodeTime(updated)
	return &item, nil
}

// hideUnreachedSuccessor clears item's link to the item that replaced it
// when that one lies outside workspaces.
func hideUnreachedSuccessor(ctx context.Context, q memoryQuerier, item *KnowledgeItem, workspaces []domain.WorkspaceID) error {
	if item.SupersededBy == "" {
		return nil
	}
	reach, err := reachArgs(workspaces)
	if err != nil {
		return err
	}
	var seen bool
	if err = q.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM knowledge_items i WHERE i.id = ? AND `+knowledgeReached+`)`,
		item.SupersededBy, reach[0]).Scan(&seen); err != nil {
		return err
	}
	if !seen {
		item.SupersededBy = ""
	}
	return nil
}

func readKnowledge(ctx context.Context, q memoryQuerier, workspace domain.WorkspaceID, id string, workspaces []domain.WorkspaceID) (*KnowledgeItem, error) {
	where, args := `i.workspace_id = ? AND i.id = ?`, []any{workspace, id}
	if workspaces != nil {
		reach, err := reachArgs(workspaces)
		if err != nil {
			return nil, fmt.Errorf("store: read knowledge item %s: %w", id, err)
		}
		where, args = where+` AND `+knowledgeReached, append(args, reach[0])
	}
	item, err := scanKnowledge(q.QueryRowContext(ctx, `SELECT `+knowledgeCols+knowledgeFrom+` WHERE `+where, args...))
	if err == nil && workspaces != nil {
		if err = hideUnreachedSuccessor(ctx, q, item, workspaces); err != nil {
			return nil, fmt.Errorf("store: read knowledge item %s: %w", id, err)
		}
	}
	if err == nil {
		return item, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return nil, fmt.Errorf("store: read knowledge item %s: %w", id, err)
	}
	var reason string
	where = `i.workspace_id = ? AND i.item_id = ?`
	if workspaces != nil {
		where += ` AND ` + knowledgeReached
	}
	err = q.QueryRowContext(ctx, `SELECT reason FROM knowledge_purges i WHERE `+where, args...).Scan(&reason)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		return nil, fmt.Errorf("%w: knowledge item %s", ErrNotFound, id)
	case err != nil:
		return nil, fmt.Errorf("store: read knowledge item %s: %w", id, err)
	}
	return nil, fmt.Errorf("%w: knowledge item %s was purged: %s", ErrNotFound, id, reason)
}

func checkKnowledge(item *KnowledgeItem) (knowledgePolicy, error) {
	policy, ok := knowledgePolicies[item.Type]
	switch {
	case item.WorkspaceID == "":
		return policy, errors.New("store: knowledge: workspace is required")
	case !ok:
		return policy, fmt.Errorf("store: knowledge: type must be rule, knowledge, lesson or decision; got %q", item.Type)
	}
	switch item.ScopeKind {
	case KnowledgeScopeWorkspace:
		if item.ScopeRef != "" {
			return policy, errors.New("store: knowledge: a workspace scope names nothing")
		}
	case KnowledgeScopeMember, KnowledgeScopeRun, KnowledgeScopeRepository, KnowledgeScopePath:
		if item.ScopeRef == "" {
			return policy, fmt.Errorf("store: knowledge: a %s scope names what it applies to", item.ScopeKind)
		}
	default:
		return policy, fmt.Errorf("store: knowledge: scope must be member, run, workspace, repository or path; got %q", item.ScopeKind)
	}
	if item.Directive {
		if item.Type != KnowledgeRule {
			return policy, errors.New("store: knowledge: only a rule can be a directive")
		}
		if now := time.Now(); item.ExpiresAt == nil || !item.ExpiresAt.After(now) || item.ExpiresAt.After(now.Add(KnowledgeDirectiveMaxLife)) {
			return policy, fmt.Errorf("store: knowledge: a directive expires within %s", KnowledgeDirectiveMaxLife)
		}
	}
	return policy, checkKnowledgeVersion(item.Type, policy, &item.Current)
}

// checkKnowledgeVersion refuses a version a person or an agent may not
// write and fills in its title from its first line.
func checkKnowledgeVersion(typ KnowledgeType, policy knowledgePolicy, v *KnowledgeVersion) error {
	body := strings.TrimSpace(v.Body)
	switch {
	case v.Source != MemoryFromAgent && v.Source != MemoryFromMember:
		return fmt.Errorf("store: knowledge: source must be agent or member; got %q", v.Source)
	case body == "":
		return errors.New("store: knowledge: text is required")
	case len(body) > policy.maxBody:
		return fmt.Errorf("store: knowledge: a %s holds at most %d bytes; got %d", typ, policy.maxBody, len(body))
	case len(v.Files) > MemoryMaxFiles:
		return fmt.Errorf("store: knowledge: an item cites at most %d files; got %d", MemoryMaxFiles, len(v.Files))
	}
	v.Body, v.Title = body, memoryTitle(body)
	return nil
}

func insertKnowledgeVersion(ctx context.Context, tx *sql.Tx, id string, version int, v *KnowledgeVersion, created int64) error {
	if _, err := tx.ExecContext(ctx, `INSERT INTO knowledge_versions (item_id, version, title, body, files, source, source_ref, hash,
			author_member_id, run_id, harness, model, commit_sha, created_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		id, version, v.Title, v.Body, strings.Join(v.Files, "\n"), v.Source, v.SourceRef, MemoryHash(v.Body),
		v.AuthorID, v.RunID, v.Harness, v.Model, v.Commit, created); err != nil {
		return fmt.Errorf("store: write version %d of knowledge item %s: %w", version, id, err)
	}
	return nil
}

func runReach(ctx context.Context, tx *sql.Tx, run domain.RunID) (*string, error) {
	var reach *string
	if err := tx.QueryRowContext(ctx, knowledgeRunReach, run).Scan(&reach); err != nil {
		return nil, fmt.Errorf("store: read the workspaces session %s reaches: %w", run, err)
	}
	return reach, nil
}

// CreateKnowledge stores item at version 1, item.Current, and reads it
// back into item. Its type's policy sets its state and trust: an agent's
// write is at trust agent, a person's at confirmed unless it waits for
// activation. It stores the workspaces the authoring session reaches now.
func (d *DB) CreateKnowledge(ctx context.Context, item *KnowledgeItem) error {
	if item == nil {
		return errors.New("store: create knowledge: item is required")
	}
	tx, err := d.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("store: create knowledge: begin: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	if err = createKnowledge(ctx, tx, item, ""); err != nil {
		return err
	}
	if err = tx.Commit(); err != nil {
		return fmt.Errorf("store: create knowledge: commit: %w", err)
	}
	return nil
}

// refuseEqualRule refuses rule item, other than the rule exclude names,
// when its current text, directive flag and scope equal an active rule's
// in its workspace, or with ownProposals a proposal its author wrote from
// the same session, so no write, activation or restore leaves a second
// hold behind. Another author's proposal, and a rule reaching a workspace
// a reader of item, with reach and its workspace, may not, are never
// matched, so the conflict names only what every such reader may read.
func refuseEqualRule(ctx context.Context, tx *sql.Tx, item *KnowledgeItem, reach *string, exclude string, ownProposals bool) error {
	if item.Type != KnowledgeRule {
		return nil
	}
	var effective []domain.WorkspaceID
	if reach != nil {
		if err := json.Unmarshal([]byte(*reach), &effective); err != nil {
			return fmt.Errorf("store: look for a rule equal to %s: %w", item.ID, err)
		}
	}
	readers, err := reachArgs(append(effective, item.WorkspaceID))
	if err != nil {
		return fmt.Errorf("store: look for a rule equal to %s: %w", item.ID, err)
	}
	var id, state string
	err = tx.QueryRowContext(ctx, `SELECT i.id, i.state FROM knowledge_items i
		JOIN knowledge_versions v ON v.item_id = i.id AND v.version = i.version
		WHERE i.workspace_id = ? AND i.id <> ? AND i.type = 'rule' AND i.directive = ? AND i.scope_kind = ? AND i.scope_ref = ? AND v.hash = ?
			AND (i.expires_at IS NULL OR i.expires_at > ?) AND `+knowledgeReached+`
			AND (i.state = 'active' OR (? AND i.state = 'proposed' AND EXISTS (SELECT 1 FROM knowledge_versions p
				WHERE p.item_id = i.id AND p.version = 1 AND p.author_member_id = ? AND p.run_id = ?)))
		LIMIT 1`,
		item.WorkspaceID, exclude, item.Directive, item.ScopeKind, item.ScopeRef, MemoryHash(item.Current.Body), time.Now().UnixNano(), readers[0],
		ownProposals, item.Current.AuthorID, item.Current.RunID).Scan(&id, &state)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		return nil
	case err != nil:
		return fmt.Errorf("store: look for a rule equal to %s: %w", item.ID, err)
	}
	return fmt.Errorf("%w: an equal rule is already %s in this scope: %s", ErrConflict, state, id)
}

// refuseEqualActiveRule refuses to make stored rule item active, or give
// it new active text, beside an equal active rule.
func refuseEqualActiveRule(ctx context.Context, tx *sql.Tx, item *KnowledgeItem) error {
	return refuseEqualStoredRule(ctx, tx, item, false)
}

// refuseEqualStoredRule runs refuseEqualRule for stored item at its
// stored reach, leaving the item out, as written by the author and
// session of its first version; ownProposals is refuseEqualRule's.
func refuseEqualStoredRule(ctx context.Context, tx *sql.Tx, item *KnowledgeItem, ownProposals bool) error {
	var reach *string
	probe := *item
	if err := tx.QueryRowContext(ctx, `SELECT i.reach, v.author_member_id, v.run_id FROM knowledge_items i
		JOIN knowledge_versions v ON v.item_id = i.id AND v.version = 1 WHERE i.id = ?`, item.ID).Scan(&reach, &probe.Current.AuthorID, &probe.Current.RunID); err != nil {
		return fmt.Errorf("store: read the reach of knowledge item %s: %w", item.ID, err)
	}
	return refuseEqualRule(ctx, tx, &probe, reach, item.ID, ownProposals)
}

// createKnowledge stores item; replacing names the item it replaces, which
// an equal rule may duplicate and whose reach item keeps as well as its
// own. A run scope takes its session's reach, so it is refused once that
// session is gone.
func createKnowledge(ctx context.Context, tx *sql.Tx, item *KnowledgeItem, replacing string) error {
	policy, err := checkKnowledge(item)
	if err != nil {
		return err
	}
	id, ts, err := prepareCreate("kn", time.Time{})
	if err != nil {
		return err
	}
	now, err := encodeTime(ts)
	if err != nil {
		return fmt.Errorf("store: create knowledge: %w", err)
	}
	expires, err := encodeTimePtr(item.ExpiresAt)
	if err != nil {
		return fmt.Errorf("store: create knowledge: %w", err)
	}
	state, trust := KnowledgeActive, KnowledgeTrustAgent
	if policy.proposed {
		state = KnowledgeProposed
	} else if item.Current.Source == MemoryFromMember {
		trust = KnowledgeTrustConfirmed
	}
	reachOf := item.Current.RunID
	if item.ScopeKind == KnowledgeScopeRun {
		reachOf = domain.RunID(item.ScopeRef)
	}
	reach, err := runReach(ctx, tx, reachOf)
	if err != nil {
		return err
	}
	if reach == nil {
		return fmt.Errorf("%w: session %s", ErrNotFound, reachOf)
	}
	if replacing != "" {
		if err = tx.QueryRowContext(ctx, `SELECT CASE WHEN o.reach IS NULL THEN NULL ELSE (SELECT json_group_array(value) FROM (
				SELECT value FROM json_each(?1) UNION SELECT value FROM json_each(o.reach))) END
			FROM knowledge_items o WHERE o.id = ?2`, *reach, replacing).Scan(&reach); err != nil {
			return fmt.Errorf("store: read the reach of knowledge item %s: %w", replacing, err)
		}
	}
	if err = refuseEqualRule(ctx, tx, item, reach, replacing, true); err != nil {
		return err
	}
	if _, err = tx.ExecContext(ctx, `INSERT INTO knowledge_items (id, type, directive, workspace_id, scope_kind, scope_ref, state, trust,
			owner_member_id, expires_at, reach, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		id, item.Type, item.Directive, item.WorkspaceID, item.ScopeKind, item.ScopeRef, state, trust,
		item.Current.AuthorID, expires, reach, now, now); err != nil {
		return fmt.Errorf("store: create knowledge: %w", mapConstraint(err, ErrNotFound))
	}
	if err = insertKnowledgeVersion(ctx, tx, id, 1, &item.Current, now); err != nil {
		return err
	}
	stored, err := readKnowledge(ctx, tx, item.WorkspaceID, id, nil)
	if err != nil {
		return err
	}
	*item = *stored
	return nil
}

// ReviseKnowledge stores v as the next version of a proposed or active
// item, refusing it unless the item is still at version from. Approval
// never carries over to new text: an item with authority takes a new
// version only from a person, with approvedBy the person who makes that
// text active, recorded on it; any other revision passes no approver. An
// active item without authority takes the trust of the new text's
// source, as CreateKnowledge sets it; a proposal keeps its own. The
// item's reach widens to the reviser's session, so it never reaches a
// reader the new text could not.
func (d *DB) ReviseKnowledge(ctx context.Context, workspace domain.WorkspaceID, id string, from int, v KnowledgeVersion, approvedBy domain.MemberID) (*KnowledgeItem, error) {
	tx, err := d.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, fmt.Errorf("store: revise knowledge item %s: begin: %w", id, err)
	}
	defer func() { _ = tx.Rollback() }()
	item, err := readKnowledge(ctx, tx, workspace, id, nil)
	if err != nil {
		return nil, err
	}
	if item.State != KnowledgeProposed && item.State != KnowledgeActive {
		return nil, fmt.Errorf("%w: %s %s is %s; only a proposed or active item takes a new version", ErrConflict, item.Type, id, item.State)
	}
	if item.Version != from {
		return nil, fmt.Errorf("%w: %s %s changed since you opened it (now v%d); review v%d and save again",
			ErrConflict, item.Type, id, item.Version, item.Version)
	}
	authority := item.Trust == KnowledgeTrustAuthority
	switch {
	case authority && (v.Source != MemoryFromMember || approvedBy == ""):
		return nil, fmt.Errorf("%w: %s %s has authority; only a person who approves the new text may change it", ErrConflict, item.Type, id)
	case !authority && approvedBy != "":
		return nil, fmt.Errorf("store: revise knowledge item %s: only a change to an item with authority is approved", id)
	}
	if err = checkKnowledgeVersion(item.Type, knowledgePolicies[item.Type], &v); err != nil {
		return nil, err
	}
	trust := item.Trust
	if item.State == KnowledgeActive && !authority {
		trust = KnowledgeTrustAgent
		if v.Source == MemoryFromMember {
			trust = KnowledgeTrustConfirmed
		}
	}
	now, err := encodeTime(time.Now().UTC())
	if err != nil {
		return nil, err
	}
	reach, err := runReach(ctx, tx, v.RunID)
	if err != nil {
		return nil, err
	}
	if err = insertKnowledgeVersion(ctx, tx, id, from+1, &v, now); err != nil {
		return nil, err
	}
	if authority {
		if err = approveKnowledge(ctx, tx, id, from+1, approvedBy, now); err != nil {
			return nil, err
		}
	}
	if _, err = tx.ExecContext(ctx, `UPDATE knowledge_items SET version = ?1, updated_at = ?2, trust = ?5,
			reach = CASE WHEN reach IS NULL OR ?3 IS NULL THEN NULL ELSE (SELECT json_group_array(value) FROM (
				SELECT value FROM json_each(reach) UNION SELECT value FROM json_each(?3))) END
		WHERE id = ?4`, from+1, now, reach, id, trust); err != nil {
		return nil, fmt.Errorf("store: revise knowledge item %s: %w", id, err)
	}
	if item, err = readKnowledge(ctx, tx, workspace, id, nil); err != nil {
		return nil, err
	}
	if err = refuseEqualStoredRule(ctx, tx, item, item.State == KnowledgeProposed); err != nil {
		return nil, err
	}
	if err = tx.Commit(); err != nil {
		return nil, fmt.Errorf("store: revise knowledge item %s: commit: %w", id, err)
	}
	return item, nil
}

// approveKnowledge records by as the person who made version active and
// as the owner who answers for the item.
func approveKnowledge(ctx context.Context, tx *sql.Tx, id string, version int, by domain.MemberID, now int64) error {
	if _, err := tx.ExecContext(ctx, `UPDATE knowledge_versions SET approved_by = ?, approved_at = ? WHERE item_id = ? AND version = ?`,
		by, now, id, version); err != nil {
		return fmt.Errorf("store: approve version %d of knowledge item %s: %w", version, id, err)
	}
	if _, err := tx.ExecContext(ctx, `UPDATE knowledge_items SET owner_member_id = ? WHERE id = ?`, by, id); err != nil {
		return fmt.Errorf("store: approve knowledge item %s: %w", id, err)
	}
	return nil
}

// ActivateKnowledge makes a proposal active at version, the one the
// person by reviewed, recording by as its approver and the item's owner.
// A proposal revised since is refused. An authority type gains authority.
func (d *DB) ActivateKnowledge(ctx context.Context, workspace domain.WorkspaceID, id string, version int, by domain.MemberID) (*KnowledgeItem, error) {
	if by == "" {
		return nil, errors.New("store: activate knowledge: member is required")
	}
	tx, err := d.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, fmt.Errorf("store: activate knowledge item %s: begin: %w", id, err)
	}
	defer func() { _ = tx.Rollback() }()
	item, err := readKnowledge(ctx, tx, workspace, id, nil)
	if err != nil {
		return nil, err
	}
	if item.State != KnowledgeProposed {
		return nil, fmt.Errorf("%w: %s %s is %s; only a proposal can be activated", ErrConflict, item.Type, id, item.State)
	}
	if item.Version != version {
		return nil, fmt.Errorf("%w: %s %s changed since you reviewed it (now v%d); review v%d and activate it again",
			ErrConflict, item.Type, id, item.Version, item.Version)
	}
	if err = refuseEqualActiveRule(ctx, tx, item); err != nil {
		return nil, err
	}
	trust := item.Trust
	if knowledgePolicies[item.Type].authority {
		trust = KnowledgeTrustAuthority
	}
	now, err := encodeTime(time.Now().UTC())
	if err != nil {
		return nil, err
	}
	if _, err = tx.ExecContext(ctx, `UPDATE knowledge_items SET state = 'active', trust = ?, updated_at = ? WHERE id = ?`, trust, now, id); err != nil {
		return nil, fmt.Errorf("store: activate knowledge item %s: %w", id, err)
	}
	if err = approveKnowledge(ctx, tx, id, version, by, now); err != nil {
		return nil, err
	}
	if item, err = readKnowledge(ctx, tx, workspace, id, nil); err != nil {
		return nil, err
	}
	if err = tx.Commit(); err != nil {
		return nil, fmt.Errorf("store: activate knowledge item %s: commit: %w", id, err)
	}
	return item, nil
}

// GetKnowledge returns an item and its versions up to the current one,
// oldest first, read together. A non-nil workspaces leaves out an item
// whose stored reach lies outside it, and the replacement it names when
// that lies outside. A purged item reads as missing, with the purge's
// reason only for a reader inside the item's reach.
func (d *DB) GetKnowledge(ctx context.Context, workspace domain.WorkspaceID, id string, workspaces []domain.WorkspaceID) (*KnowledgeItem, []*KnowledgeVersion, error) {
	tx, err := d.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return nil, nil, fmt.Errorf("store: read knowledge item %s: begin: %w", id, err)
	}
	defer func() { _ = tx.Rollback() }()
	item, err := readKnowledge(ctx, tx, workspace, id, workspaces)
	if err != nil {
		return nil, nil, err
	}
	rows, err := tx.QueryContext(ctx, `SELECT `+knowledgeVersionCols+` FROM knowledge_versions v
		WHERE v.item_id = ? AND v.version <= ? ORDER BY v.version`, id, item.Version)
	if err != nil {
		return nil, nil, fmt.Errorf("store: read versions of knowledge item %s: %w", id, err)
	}
	versions, err := collect(rows, func(row interface{ Scan(...any) error }) (*KnowledgeVersion, error) {
		return scanKnowledgeVersion(row)
	})
	if err != nil {
		return nil, nil, fmt.Errorf("store: read versions of knowledge item %s: %w", id, err)
	}
	return item, versions, nil
}

// KnowledgeCiteCheck is a version whose cited files the server has not
// looked up yet. Seq orders the checks.
type KnowledgeCiteCheck struct {
	Seq         int64
	ItemID      string
	Version     int
	WorkspaceID domain.WorkspaceID
	Commit      string
	Files       []string
}

// PendingKnowledgeCites returns up to limit versions after seq whose
// cited files have not been looked up, in order.
func (d *DB) PendingKnowledgeCites(ctx context.Context, after int64, limit int) ([]*KnowledgeCiteCheck, error) {
	rows, err := d.db.QueryContext(ctx, `SELECT v.rowid, v.item_id, v.version, i.workspace_id, v.commit_sha, v.files
		FROM knowledge_versions v JOIN knowledge_items i ON i.id = v.item_id
		WHERE v.rowid > ? AND v.files <> '' AND v.cite_blobs IS NULL ORDER BY v.rowid LIMIT ?`, after, limit)
	if err != nil {
		return nil, fmt.Errorf("store: list knowledge citations to look up: %w", err)
	}
	return collect(rows, func(row interface{ Scan(...any) error }) (*KnowledgeCiteCheck, error) {
		var c KnowledgeCiteCheck
		var files string
		if err := row.Scan(&c.Seq, &c.ItemID, &c.Version, &c.WorkspaceID, &c.Commit, &files); err != nil {
			return nil, err
		}
		c.Files = strings.Split(files, "\n")
		return &c, nil
	})
}

// RecordKnowledgeCites stores the blob of each cited file of a version,
// in the order of its files, "" for a citation not resolved. A version
// already looked up keeps its blobs.
func (d *DB) RecordKnowledgeCites(ctx context.Context, id string, version int, blobs []string) error {
	encoded, err := json.Marshal(blobs)
	if err != nil {
		return fmt.Errorf("store: record the citations of knowledge item %s: %w", id, err)
	}
	tx, err := d.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("store: record the citations of knowledge item %s: begin: %w", id, err)
	}
	defer func() { _ = tx.Rollback() }()
	var files string
	var recorded bool
	err = tx.QueryRowContext(ctx, `SELECT files, cite_blobs IS NOT NULL FROM knowledge_versions WHERE item_id = ? AND version = ?`,
		id, version).Scan(&files, &recorded)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		return fmt.Errorf("%w: version %d of knowledge item %s", ErrNotFound, version, id)
	case err != nil:
		return fmt.Errorf("store: record the citations of knowledge item %s: %w", id, err)
	case recorded:
		return nil
	case len(blobs) != len(strings.Split(files, "\n")):
		return fmt.Errorf("store: record the citations of knowledge item %s: %d blobs for %d files", id, len(blobs), len(strings.Split(files, "\n")))
	}
	if _, err = tx.ExecContext(ctx, `UPDATE knowledge_versions SET cite_blobs = ? WHERE item_id = ? AND version = ?`,
		string(encoded), id, version); err != nil {
		return fmt.Errorf("store: record the citations of knowledge item %s: %w", id, err)
	}
	if err = tx.Commit(); err != nil {
		return fmt.Errorf("store: record the citations of knowledge item %s: commit: %w", id, err)
	}
	return nil
}

// KnowledgeQuery selects items in States, active ones when empty, an item
// past its expiry counting as expired. Words match any word in the
// current version's title, body and files, titles weighing most; without
// words the newest come first. Session outcomes copied from memory are
// left out unless Sessions asks for them alone. A non-nil Workspaces
// leaves out items whose stored reach lies outside it. A set Run is the
// session that reads: of the rules no person approved, it gets only those it
// proposed. A set Trust keeps only items at that trust. A non-nil Members
// keeps a member-scope item only when it is for every one of them.
// Recorded keeps only unpinned items without authority. A non-empty Cites
// keeps only items whose current version cites one of those files.
type KnowledgeQuery struct {
	Workspace  domain.WorkspaceID
	Workspaces []domain.WorkspaceID
	Words      string
	Type       KnowledgeType
	Trust      KnowledgeTrust
	Members    []domain.MemberID
	Recorded   bool
	Cites      []string
	States     []KnowledgeState
	Sessions   bool
	Run        domain.RunID
	Limit      int
	// Directive, when set, keeps only the rules whose directive mark equals
	// it; Scope, when set, only the items of that scope kind and ScopeRef.
	Directive *bool
	Scope     KnowledgeScope
	ScopeRef  string
}

// SearchKnowledge ranks matches as SearchMemory does: bm25 decayed by age.
func (d *DB) SearchKnowledge(ctx context.Context, q KnowledgeQuery) ([]*KnowledgeItem, error) {
	if q.Workspace == "" || q.Limit <= 0 {
		return nil, errors.New("store: search knowledge: workspace and a positive limit are required")
	}
	states := q.States
	if len(states) == 0 {
		states = []KnowledgeState{KnowledgeActive}
	}
	encoded, err := json.Marshal(states)
	if err != nil {
		return nil, fmt.Errorf("store: search knowledge: %w", err)
	}
	outcome := `<>`
	if q.Sessions {
		outcome = `=`
	}
	where := `i.workspace_id = ? AND i.note_kind ` + outcome + ` 'outcome'
		AND CASE WHEN i.state IN ('active', 'proposed') AND i.expires_at <= ? THEN 'expired' ELSE i.state END IN (SELECT value FROM json_each(?))`
	args := []any{q.Workspace, time.Now().UnixNano(), string(encoded)}
	if q.Run != "" {
		where += ` AND ` + knowledgeSessionSees
		args = append(args, q.Run)
	}
	if q.Type != "" {
		where += ` AND i.type = ?`
		args = append(args, q.Type)
	}
	if q.Directive != nil {
		where += ` AND i.directive = ?`
		args = append(args, *q.Directive)
	}
	if q.Scope != "" {
		where += ` AND i.scope_kind = ? AND i.scope_ref = ?`
		args = append(args, q.Scope, q.ScopeRef)
	}
	if q.Trust != "" {
		where += ` AND i.trust = ?`
		args = append(args, q.Trust)
	}
	if q.Members != nil {
		members, membersErr := json.Marshal(q.Members)
		if membersErr != nil {
			return nil, fmt.Errorf("store: search knowledge: %w", membersErr)
		}
		where += ` AND (i.scope_kind <> 'member' OR NOT EXISTS (SELECT 1 FROM json_each(?) WHERE value <> i.scope_ref))`
		args = append(args, string(members))
	}
	if q.Recorded {
		where += ` AND i.pinned_at IS NULL AND i.trust <> 'authority'`
	}
	if len(q.Cites) > 0 {
		cites, citesErr := json.Marshal(q.Cites)
		if citesErr != nil {
			return nil, fmt.Errorf("store: search knowledge: %w", citesErr)
		}
		where += ` AND EXISTS (SELECT 1 FROM json_each(?) c WHERE instr(char(10) || v.files || char(10), char(10) || c.value || char(10)) > 0)`
		args = append(args, string(cites))
	}
	if q.Workspaces != nil {
		reach, reachErr := reachArgs(q.Workspaces)
		if reachErr != nil {
			return nil, fmt.Errorf("store: search knowledge: %w", reachErr)
		}
		where += ` AND ` + knowledgeReached
		args = append(args, reach[0])
	}
	var words []string
	for _, word := range strings.Fields(q.Words) {
		words = append(words, ftsPhrase(word))
	}
	query := `SELECT ` + knowledgeCols + knowledgeFrom + ` WHERE ` + where + ` ORDER BY i.created_at DESC, i.rowid DESC LIMIT ?`
	if len(words) > 0 {
		query = `SELECT ` + knowledgeCols + ` FROM knowledge_fts f JOIN knowledge_items i ON i.rowid = f.rowid
			JOIN knowledge_versions v ON v.item_id = i.id AND v.version = i.version
			WHERE knowledge_fts MATCH ? AND ` + where + `
			ORDER BY bm25(knowledge_fts, 4.0, 1.0, 2.0) / (1 + (? - i.created_at) / 86400e9 / 30), i.created_at DESC LIMIT ?`
		args = append([]any{strings.Join(words, " OR ")}, args...)
		args = append(args, time.Now().UnixNano())
	}
	rows, err := d.db.QueryContext(ctx, query, append(args, q.Limit)...)
	if err != nil {
		return nil, fmt.Errorf("store: search knowledge: %w", err)
	}
	items, err := collect(rows, scanKnowledge)
	if err != nil || q.Workspaces == nil {
		return items, err
	}
	for _, item := range items {
		if err = hideUnreachedSuccessor(ctx, d.db, item, q.Workspaces); err != nil {
			return nil, fmt.Errorf("store: search knowledge: %w", err)
		}
	}
	return items, nil
}

// purgeRunKnowledge erases what deleting session run erases, requirement
// R3 of the knowledge layer plan: its unpinned notes, from memory too, and
// its unpinned knowledge and lessons still at trust agent, each judged by the
// session that wrote its current text. A pinned item, one with authority and
// one a person activated stay; a kept outcome note loses every earlier
// version of its report, as overwriting it in memory erased that text. The
// pin is read from the knowledge store. Each purged item leaves a tombstone
// carrying its reach.
func purgeRunKnowledge(ctx context.Context, tx *sql.Tx, run domain.RunID) error {
	now, err := encodeTime(time.Now().UTC())
	if err != nil {
		return err
	}
	rows, err := tx.QueryContext(ctx, `INSERT INTO knowledge_purges (item_id, workspace_id, reach, reason, run_id, purged_at)
		SELECT i.id, i.workspace_id, i.reach, 'session deleted', ?1, ?2 FROM knowledge_items i
		WHERE i.id IN (SELECT c.item_id FROM knowledge_versions c JOIN knowledge_items ci ON ci.id = c.item_id AND ci.version = c.version WHERE c.run_id = ?1)
			AND i.pinned_at IS NULL AND i.trust <> 'authority'
			AND (i.note_kind <> '' OR (i.type IN ('knowledge', 'lesson') AND i.trust = 'agent'))
			AND NOT EXISTS (SELECT 1 FROM knowledge_versions a WHERE a.item_id = i.id AND a.approved_by <> '')
		RETURNING item_id`, run, now)
	if err != nil {
		return fmt.Errorf("purge the knowledge of session %s: %w", run, err)
	}
	purged, err := collect(rows, func(row interface{ Scan(...any) error }) (*string, error) {
		var id string
		return &id, row.Scan(&id)
	})
	if err != nil {
		return fmt.Errorf("purge the knowledge of session %s: %w", run, err)
	}
	ids, err := json.Marshal(purged)
	if err != nil {
		return fmt.Errorf("purge the knowledge of session %s: %w", run, err)
	}
	if _, err = deleteMemory(ctx, tx, `id IN (SELECT value FROM json_each(?))`, string(ids)); err != nil {
		return fmt.Errorf("purge the notes of session %s: %w", run, err)
	}
	if _, err = tx.ExecContext(ctx, `DELETE FROM knowledge_items WHERE id IN (SELECT value FROM json_each(?))`, string(ids)); err != nil {
		return fmt.Errorf("purge the knowledge of session %s: %w", run, err)
	}
	if _, err = tx.ExecContext(ctx, `DELETE FROM knowledge_versions AS v WHERE v.item_id IN (
			SELECT i.id FROM knowledge_items i JOIN knowledge_versions f ON f.item_id = i.id AND f.version = 1
			WHERE f.run_id = ? AND i.note_kind = 'outcome')
		AND v.version < (SELECT i.version FROM knowledge_items i WHERE i.id = v.item_id)`, run); err != nil {
		return fmt.Errorf("erase the earlier reports of session %s: %w", run, err)
	}
	return nil
}
