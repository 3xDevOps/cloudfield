package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
)

// Runs
// RunWorktreeStore exposes the narrow compare-and-clear used by checkout GC.
// It cannot overwrite ownership or another lifecycle update with a stale
// full run snapshot.
type RunWorktreeStore interface {
	ClearRunWorktree(context.Context, domain.RunID, string, domain.RunStatus) error
}

// ReservedRunStore creates a run with an ID reserved by durable orchestration
// state. The reserved ID closes the reservation/CreateRun crash gap; ordinary
// launches continue to use CreateRun's generated IDs.
type ReservedRunStore interface {
	CreateRunWithID(context.Context, *domain.Run) error
}

func validateRun(r *domain.Run, op string) error {
	if len(r.Fallback.Order) != 0 {
		return fmt.Errorf("store: %s session: account fallback is not supported", op)
	}
	if !r.Status.Valid() {
		return fmt.Errorf("store: %s session: invalid status %q", op, r.Status)
	}
	if !r.Mode.Valid() {
		return fmt.Errorf("store: %s session: invalid launch mode %q", op, r.Mode)
	}
	if err := domain.ValidModel(r.Model); err != nil {
		return fmt.Errorf("store: %s session: %w", op, err)
	}
	if err := domain.ValidEffort(r.Effort); err != nil {
		return fmt.Errorf("store: %s session: %w", op, err)
	}
	permission, err := domain.ParsePermission(string(r.Permission))
	if err != nil {
		return fmt.Errorf("store: %s session: %w", op, err)
	}
	r.Permission = permission
	return nil
}
func (d *DB) CreateRun(ctx context.Context, r *domain.Run) error {
	return d.createRun(ctx, r, false, nil)
}

// CreateRunWithID is the reserved-ID variant used by child runs. It
// accepts only a caller-supplied ID and never silently substitutes another
// identity.
func (d *DB) CreateRunWithID(ctx context.Context, r *domain.Run) error {
	if r == nil || r.ID == "" {
		return errors.New("store: create reserved session: id is required")
	}
	return d.createRun(ctx, r, true, func(tx *sql.Tx) error { return carryParentAdoption(ctx, tx, r.ID) })
}

// carryParentAdoption marks subsession id when its parent waits to be
// adopted, so a session started from a received one is outside every
// grant until the parent's owner adopts them both.
func carryParentAdoption(ctx context.Context, tx *sql.Tx, id domain.RunID) error {
	if _, err := tx.ExecContext(ctx, `UPDATE runs SET adoption_needed = 1 WHERE id = ? AND EXISTS (
		SELECT 1 FROM run_children rc JOIN visible_runs parent ON parent.id = rc.parent_run_id
		WHERE rc.run_id = runs.id AND parent.adoption_needed = 1)`, id); err != nil {
		return fmt.Errorf("store: carry the parent's adoption to %s: %w", id, err)
	}
	return nil
}

// createRun inserts r; also, when not nil, runs in the same transaction
// after the row exists, and its error undoes the insert.
func (d *DB) createRun(ctx context.Context, r *domain.Run, reserved bool, also func(*sql.Tx) error) error {
	if err := validateRun(r, "create"); err != nil {
		return err
	}
	if !r.PromptPolicy.Valid() {
		return fmt.Errorf("store: create session: invalid prompt policy %q", r.PromptPolicy)
	}
	r.AccountMemberID = r.AccountMember()
	if r.HomeMemberID == "" {
		r.HomeMemberID = r.MemberID
	}
	var id string
	id = string(r.ID)
	var ts time.Time
	var err error
	if reserved {
		ts = r.CreatedAt
		if ts.IsZero() {
			ts = time.Now().UTC()
		}
	} else {
		id, ts, err = prepareCreate("run", r.CreatedAt)
	}
	if err != nil {
		return err
	}
	createdAt, err := encodeTime(ts)
	if err != nil {
		return fmt.Errorf("store: create session: %w", err)
	}
	startedAt, err := encodeTimePtr(r.StartedAt)
	if err != nil {
		return fmt.Errorf("store: create session: started at: %w", err)
	}
	finishedAt, err := encodeTimePtr(r.FinishedAt)
	if err != nil {
		return fmt.Errorf("store: create session: finished at: %w", err)
	}
	lastCommitAt, err := encodeOptionalTime(r.LastCommitAt)
	if err != nil {
		return fmt.Errorf("store: create session: %w", err)
	}
	baseCheckedAt, err := encodeOptionalTime(r.BaseCheckedAt)
	if err != nil {
		return fmt.Errorf("store: create session: %w", err)
	}
	startPR, err := jsonText(r.StartPR, "")
	if err != nil {
		return fmt.Errorf("store: create session: pull request: %w", err)
	}
	tx, err := d.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("store: create session: begin: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	if !r.Spare && !r.Status.Terminal() {
		if err = liveSessionLimit(ctx, tx, r.MemberID); err != nil {
			return fmt.Errorf("store: create session: %w", err)
		}
	}
	if _, err = tx.ExecContext(ctx,
		`INSERT INTO runs (id, workspace_id, member_id, account_member_id, home_member_id, task, harness, mode, status,
		                   reason, branch, branch_source, working_branch, start_pr, worktree, protected, created_at, started_at,
		                   finished_at, profile_snapshot_id, title, last_commit, last_commit_at,
		                   harness_session_id, base_commit, base_branch, base_source, base_checked_at, acp,
		                   status_changed_at, requested_account_member_id, model, effort, permission, prompt_policy, via, cpu_limit, memory_limit_bytes, pids_limit, linear_issue_url, account_login, account_login_per_use, spare, machine, vm_generation, continued_branch)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, NULLIF(?, ''), ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		id, r.WorkspaceID, r.MemberID, r.AccountMemberID, r.HomeMemberID, r.Task, r.Harness, r.Mode, r.Status,
		r.Reason, r.Branch, r.BranchSource, r.WorkingBranch, startPR, r.Worktree, r.Protected, createdAt, startedAt, finishedAt,
		r.ProfileSnapshotID, r.Title, r.LastCommit, lastCommitAt, r.HarnessSessionID,
		r.BaseCommit, r.BaseBranch, r.BaseSource, baseCheckedAt, r.ACP, createdAt,
		r.RequestedAccountMemberID, r.Model, r.Effort, r.Permission, r.PromptPolicy, r.Via,
		r.Limits.CPUs, r.Limits.MemoryBytes, r.Limits.Pids, r.LinearIssueURL, r.AccountLogin, r.AccountLoginPerUse, r.Spare, r.Machine, r.VMGeneration,
		r.WorkingBranch,
	); err != nil {
		return fmt.Errorf("store: create session: %w", mapConstraint(err, ErrNotFound))
	}
	if pr := r.StartPR; pr != nil {
		repo := strings.ToLower(pr.Repository)
		url := fmt.Sprintf("https://github.com/%s/pull/%d", repo, pr.Number)
		if _, err = tx.ExecContext(ctx, `INSERT INTO run_pull_requests
			(run_id, workspace_id, repo, number, url, state, title, head_branch, base_branch, created_at, checked_at)
			VALUES (?, ?, ?, ?, ?, 'open', ?, ?, ?, ?, ?)`, id, r.WorkspaceID, repo, pr.Number, url, pr.Title, pr.HeadBranch, pr.BaseBranch, createdAt, baseCheckedAt); err != nil {
			return fmt.Errorf("store: link starting pull request: %w", err)
		}
	}
	// Readers judge a run by every workspace it touches, so its extras must exist as soon as it does.
	if err = upsertRunRepos(ctx, tx, domain.RunID(id), r.Extras); err != nil {
		return fmt.Errorf("store: create session: %w", err)
	}
	if also != nil {
		if err = also(tx); err != nil {
			return fmt.Errorf("store: create session: %w", err)
		}
	}
	launched := *r
	launched.ID = domain.RunID(id)
	adds := d.scope.begin()
	if err = d.markCarriedAtLaunch(ctx, tx, adds, &launched); err == nil && r.ChosenMachine != "" {
		err = giveRunMachine(ctx, tx, launched.ID, r.ChosenMachine, createdAt)
	}
	if err != nil {
		adds.end(false)
		return fmt.Errorf("store: create session: %w", err)
	}
	err = tx.Commit()
	adds.end(err == nil)
	if err != nil {
		return fmt.Errorf("store: create session: commit: %w", err)
	}
	r.ID, r.CreatedAt, r.StatusChangedAt = domain.RunID(id), ts, &ts
	return nil
}

func scanRun(row interface{ Scan(...any) error }) (*domain.Run, error) {
	var (
		r                     domain.Run
		createdAt             int64
		startedAt, finishedAt *int64
		lastCommitAt          *int64
		baseCheckedAt         *int64
		archivedAt            *int64
		statusChangedAt       *int64
		reviewChangedAt       *int64
		oldestUnacked         *int64
		sandboxReleasedAt     *int64
		lastUsedAt            *int64
		heldForOwnerAt        *int64
		subsessionsEndedAt    *int64
		startPR               string
	)
	if err := row.Scan(&r.ID, &r.WorkspaceID, &r.MemberID, &r.AccountMemberID, &r.HomeMemberID, &r.Task, &r.Harness,
		&r.Mode, &r.Status, &r.Reason, &r.Activity, &r.StatusSeq, &r.StatusChangedSeq, &r.Branch, &r.BranchSource, &r.WorkingBranch, &startPR, &r.Worktree, &r.Protected,
		&createdAt, &startedAt, &finishedAt, &r.ProfileSnapshotID, &r.Title,
		&r.LastCommit, &lastCommitAt, &r.HarnessSessionID, &r.BaseCommit, &r.BaseBranch,
		&r.BaseSource, &baseCheckedAt, &archivedAt, &r.OutcomeUnseen, &r.FinishUnopened, &statusChangedAt,
		&r.Review, &reviewChangedAt, &r.ACP,
		&r.RequestedAccountMemberID, &r.Model, &r.RefusedModel, &r.ModelError, &r.Effort, &r.Permission, &r.PromptPolicy, &r.Via,
		&r.Children, &r.ChildrenSetBy, &r.Limits.CPUs, &r.Limits.MemoryBytes, &r.Limits.Pids, &r.LinearIssueURL, &r.AccountLogin, &r.AccountLoginPerUse, &r.Spare, &r.Machine, &r.VMGeneration, &r.AdoptionNeeded, &sandboxReleasedAt, &lastUsedAt, &heldForOwnerAt, &r.HeldReason, &r.ChosenMachine, &r.UnansweredQuestions,
		&r.UnackedMessages, &oldestUnacked,
		&r.ParentRunID, &r.RootRunID, &r.ChildPurpose, &r.Detached, &r.OpenSubsessions, &subsessionsEndedAt); err != nil {
		return nil, err
	}
	if startPR != "" {
		if err := json.Unmarshal([]byte(startPR), &r.StartPR); err != nil {
			return nil, fmt.Errorf("store: decode session pull request: %w", err)
		}
	}
	r.CreatedAt = decodeTime(createdAt)
	r.StartedAt = decodeTimePtr(startedAt)
	r.FinishedAt = decodeTimePtr(finishedAt)
	r.SandboxReleasedAt = decodeTimePtr(sandboxReleasedAt)
	r.LastUsedAt = decodeTimePtr(lastUsedAt)
	r.HeldForOwnerAt = decodeTimePtr(heldForOwnerAt)
	r.OldestUnackedAt = decodeTimePtr(oldestUnacked)
	if lastCommitAt != nil {
		r.LastCommitAt = decodeTime(*lastCommitAt)
	}
	if baseCheckedAt != nil {
		r.BaseCheckedAt = decodeTime(*baseCheckedAt)
	}
	r.ArchivedAt = decodeTimePtr(archivedAt)
	r.StatusChangedAt = decodeTimePtr(statusChangedAt)
	r.ReviewChangedAt = decodeTimePtr(reviewChangedAt)
	r.SubsessionsEndedAt = decodeTimePtr(subsessionsEndedAt)
	return &r, nil
}

const runCols = `runs.id, runs.workspace_id, runs.member_id, runs.account_member_id, COALESCE(runs.home_member_id, ''), runs.task, runs.harness, runs.mode, runs.status,
	runs.reason, runs.activity, runs.status_seq, runs.status_changed_seq, runs.branch, runs.branch_source, runs.working_branch, runs.start_pr, runs.worktree, runs.protected, runs.created_at, runs.started_at, runs.finished_at, runs.profile_snapshot_id,
	runs.title, runs.last_commit, runs.last_commit_at, runs.harness_session_id, runs.base_commit, runs.base_branch, runs.base_source,
	runs.base_checked_at, runs.archived_at, runs.outcome_unseen, runs.finish_unopened, runs.status_changed_at,
	runs.review, runs.review_changed_at, runs.acp, COALESCE(runs.requested_account_member_id, ''), runs.model, runs.refused_model, runs.model_error, runs.effort, runs.permission, runs.prompt_policy, runs.via,
	runs.children, runs.children_set_by,
	runs.cpu_limit, runs.memory_limit_bytes, runs.pids_limit, runs.linear_issue_url, runs.account_login, runs.account_login_per_use, runs.spare, runs.machine, runs.vm_generation, runs.adoption_needed, runs.sandbox_released_at, runs.last_used_at, runs.held_for_owner_at, runs.held_reason,
	COALESCE((SELECT machine FROM run_machines WHERE run_id = runs.id), '')`

const unansweredRoomQuestion = `question.run_id = runs.id
	AND question.kind = 'question'
	AND question.actor_id <> runs.member_id
	AND question.state NOT IN ('denied', 'cancelled')
	AND NOT EXISTS (
		SELECT 1 FROM room_messages reply
		WHERE reply.run_id = question.run_id
		  AND reply.kind = 'reply'
		  AND reply.correlation_id = question.id
	)`

// RunPauseProtection checks one unreleased VM for an owner hold or a pending
// question. An undelivered answer can reopen a question independently of the
// session, so both kinds of question must be read with the session.
func (d *DB) RunPauseProtection(ctx context.Context, id domain.RunID, machine string, generation int64) (bool, error) {
	var keep bool
	err := d.db.QueryRowContext(ctx, `SELECT runs.held_for_owner_at IS NOT NULL
			OR EXISTS (SELECT 1 FROM questions WHERE run_id = runs.id AND state = 'open')
			OR EXISTS (SELECT 1 FROM room_messages question WHERE `+unansweredRoomQuestion+`)
		FROM `+d.runTable()+` AS runs
		WHERE runs.id = ? AND runs.machine = ? AND runs.vm_generation = ? AND runs.sandbox_released_at IS NULL`,
		id, machine, generation).Scan(&keep)
	if err != nil {
		return true, fmt.Errorf("store: pause protection of session %s: %w", id, mapNoRows(err))
	}
	return keep, nil
}

// runSnapshotQuery returns one grouped query for a snapshot of the runs in
// table, visible_runs or runs. Questions with a denied/cancelled state are
// not actionable, and a correlated reply removes its question from the count.
// Keeping this in the run read means list and single-run snapshots cannot
// disagree, without walking room history once per run.
func runSnapshotQuery(table, where string) string {
	return `SELECT ` + runCols + `, COUNT(question.id),
		(SELECT COUNT(*) FROM run_messages WHERE run_messages.to_run = runs.id AND ` + unreadMessage + `),
		(SELECT MIN(created_at) FROM run_messages WHERE run_messages.to_run = runs.id AND ` + unreadMessage + `),
		COALESCE(child.parent_run_id, ''), COALESCE(child.root_run_id, ''),
		COALESCE(child.purpose, ''), COALESCE(child.detached, 0),
		(SELECT COUNT(*) FROM run_children rc WHERE rc.parent_run_id = runs.id AND ` + openChild + `),
		(SELECT MAX(ended.finished_at) FROM run_children rc JOIN visible_runs ended ON ended.id = rc.run_id
			WHERE rc.parent_run_id = runs.id AND rc.detached = 0 AND ended.status IN (` + terminalStatuses + `))
		FROM ` + table + ` AS runs
		LEFT JOIN run_children child ON child.run_id = runs.id
		LEFT JOIN room_messages question ON ` + unansweredRoomQuestion + `
		WHERE ` + where + `
		GROUP BY runs.id`
}

// runTable is the table d's run snapshot reads select from.
func (d *DB) runTable() string {
	if d.spares {
		return "runs"
	}
	return "visible_runs"
}

func (d *DB) GetRun(ctx context.Context, id domain.RunID) (*domain.Run, error) {
	stmt, err := d.prepared(ctx, runSnapshotQuery(d.runTable(), `runs.id = ?`))
	if err != nil {
		return nil, fmt.Errorf("store: get session: %w", err)
	}
	r, err := scanRun(stmt.QueryRowContext(ctx, id))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("store: get session: %w", err)
	}
	if err := d.attachExtras(ctx, r); err != nil {
		return nil, err
	}
	return r, nil
}

func (d *DB) ListRunsByWorkspace(ctx context.Context, id domain.WorkspaceID) ([]*domain.Run, error) {
	return d.listRuns(ctx, "list sessions by workspace",
		runSnapshotQuery(d.runTable(), `runs.workspace_id = ?`)+` ORDER BY runs.created_at, runs.rowid`, id)
}

func (d *DB) ListRunsByMember(ctx context.Context, id domain.MemberID) ([]*domain.Run, error) {
	return d.listRuns(ctx, "list sessions by member",
		runSnapshotQuery(d.runTable(), `runs.member_id = ?`)+` ORDER BY runs.created_at, runs.rowid`, id)
}

// ListActiveRuns returns runs whose status is non-terminal. The status set
// is derived from domain.AllRunStatuses so it cannot drift from the enum.
func (d *DB) ListActiveRuns(ctx context.Context) ([]*domain.Run, error) {
	placeholders, args := liveStatusArgs()
	return d.listRuns(ctx, "list active sessions",
		runSnapshotQuery(d.runTable(), `runs.status IN (`+placeholders+`)`)+` ORDER BY runs.created_at, runs.rowid`, args...)
}

// ListLiveRunsOwnedBy returns member's runs whose status is non-terminal
// and that they need not adopt.
func (d *DB) ListLiveRunsOwnedBy(ctx context.Context, member domain.MemberID) ([]*domain.Run, error) {
	placeholders, args := liveStatusArgs()
	return d.listRuns(ctx, "list live sessions of a member",
		runSnapshotQuery(d.runTable(), `runs.member_id = ? AND runs.adoption_needed = 0 AND runs.status IN (`+placeholders+`)`)+
			` ORDER BY runs.created_at, runs.rowid`, append([]any{member}, args...)...)
}

// liveStatusArgs returns the SQL placeholders and arguments for every
// non-terminal run status.
func liveStatusArgs() (string, []any) {
	var placeholders []string
	var args []any
	for _, s := range domain.AllRunStatuses {
		if !s.Terminal() {
			placeholders = append(placeholders, "?")
			args = append(args, s)
		}
	}
	return strings.Join(placeholders, ", "), args
}

// RunSummary is the slim view of a live run that coordination lists. Task
// holds the requested task prefix in bytes, or the entire title for a run
// without a task. PersonTitle needs the uncut title to check authorship.
// TaskBytes is the full length. Extras lists the extra workspaces.
// Parent is the session that started the run, empty for a root.
// Untasked marks a run launched without a task, whose Task is its title.
type RunSummary struct {
	ID        domain.RunID
	Parent    domain.RunID
	MemberID  domain.MemberID
	Status    domain.RunStatus
	Activity  domain.RunActivity
	Reason    string
	Protected bool
	Task      string
	TaskBytes int
	Untasked  bool
	Extras    []domain.WorkspaceID

	// Only populated for SearchRunSummaries. BranchSource determines
	// whether a carried session's branch name may be searched.
	Title        string
	Branch       string
	BranchSource domain.BranchSource
}

// SearchRunSummaries requests the full task, title and branch for keyword
// lookup rather than a task prefix for display.
const SearchRunSummaries = -1

// ListLiveRunSummaries returns the non-terminal runs in workspace, most
// recently created or status-changed first.
func (d *DB) ListLiveRunSummaries(ctx context.Context, workspace domain.WorkspaceID, taskBytes int) ([]*RunSummary, error) {
	placeholders, statuses := liveStatusArgs()
	fields := `CASE WHEN task = '' THEN title ELSE CAST(substr(CAST(task AS BLOB), 1, ?) AS TEXT) END,
		length(CAST(CASE WHEN task = '' THEN title ELSE task END AS BLOB)), task = ''`
	args := []any{taskBytes, workspace}
	if taskBytes == SearchRunSummaries {
		fields = `task, title, branch, branch_source`
		args = []any{workspace}
	}
	rows, err := d.db.QueryContext(ctx,
		`SELECT id, COALESCE((SELECT parent_run_id FROM run_children WHERE run_id = visible_runs.id), ''), member_id, status, activity, reason, protected, `+fields+`
		 FROM visible_runs WHERE workspace_id = ? AND status IN (`+placeholders+`)
		 ORDER BY max(COALESCE(status_changed_at, created_at), created_at) DESC, rowid DESC`,
		append(args, statuses...)...)
	if err != nil {
		return nil, fmt.Errorf("store: list live session summaries: %w", err)
	}
	summaries, err := collect(rows, func(row interface{ Scan(...any) error }) (*RunSummary, error) {
		var r RunSummary
		if taskBytes == SearchRunSummaries {
			scanErr := row.Scan(&r.ID, &r.Parent, &r.MemberID, &r.Status, &r.Activity, &r.Reason, &r.Protected, &r.Task, &r.Title, &r.Branch, &r.BranchSource)
			if r.Task == "" {
				r.Untasked, r.Task = true, r.Title
			}
			r.TaskBytes = len(r.Task)
			return &r, scanErr
		}
		return &r, row.Scan(&r.ID, &r.Parent, &r.MemberID, &r.Status, &r.Activity, &r.Reason, &r.Protected, &r.Task, &r.TaskBytes, &r.Untasked)
	})
	if err != nil {
		return nil, err
	}
	if len(summaries) == 0 {
		return summaries, nil
	}
	byID := make(map[domain.RunID]*RunSummary, len(summaries))
	ids := make([]any, 0, len(summaries))
	for _, r := range summaries {
		byID[r.ID] = r
		ids = append(ids, r.ID)
	}
	// By ID, not status: a session that finished after the read above
	// keeps its extra workspaces, so it is never listed without them.
	extras, err := d.db.QueryContext(ctx,
		`SELECT run_id, workspace_id FROM run_repos
		 WHERE run_id IN (`+strings.TrimSuffix(strings.Repeat("?,", len(ids)), ",")+`) ORDER BY run_id, position`, ids...)
	if err != nil {
		return nil, fmt.Errorf("store: list live session extra repos: %w", err)
	}
	defer extras.Close() //nolint:errcheck // read-only iteration
	for extras.Next() {
		var (
			id domain.RunID
			ws domain.WorkspaceID
		)
		if err := extras.Scan(&id, &ws); err != nil {
			return nil, fmt.Errorf("store: scan live session extra repo: %w", err)
		}
		if r := byID[id]; r != nil {
			r.Extras = append(r.Extras, ws)
		}
	}
	if err := extras.Err(); err != nil {
		return nil, fmt.Errorf("store: list live session extra repos: %w", err)
	}
	return summaries, nil
}

// UpdateRun writes a run snapshot back. It never writes linear_issue_url,
// which is fixed at creation, or branch, which SetRunCheckout, SetRunBranch
// and a spare's claim write, or protected, which only a person's protect or
// unprotect writes. It never writes home_member_id: the
// home a run's container mounts is fixed when the row is created, and a
// stale or hand-built snapshot must not be able to change or clear it. It
// never writes archived_at, outcome_unseen or finish_unopened directly; a
// changed status or needs-attention reason clears outcome_unseen and sets
// finish_unopened to whether the new status is terminal, as UpdateRunStatus
// does. That same change is the only one that writes status_changed_at,
// review and review_changed_at, from the snapshot, so a caller that moves the
// status sets them and a rollback restores them. Activity is written only on a live status, and status_seq
// increases when status, reason or activity changes; status_changed_seq
// moves to it on the change that moves status_changed_at. r.StatusSeq and
// r.StatusChangedSeq are set to the stored values.
func (d *DB) UpdateRun(ctx context.Context, r *domain.Run) error {
	tx, err := d.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("store: update session: begin: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	if !r.Status.Terminal() {
		if err = reopenWithinLimit(ctx, tx, r.ID); err != nil {
			return fmt.Errorf("store: update session: %w", err)
		}
	}
	if err = updateRun(ctx, tx, r); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("store: update session: commit: %w", err)
	}
	return nil
}

// updateRun is UpdateRun's write in tx, without the live session limit.
func updateRun(ctx context.Context, tx *sql.Tx, r *domain.Run) error {
	if err := validateRun(r, "update"); err != nil {
		return err
	}
	r.AccountMemberID = r.AccountMember()
	startedAt, err := encodeTimePtr(r.StartedAt)
	if err != nil {
		return fmt.Errorf("store: update session: started at: %w", err)
	}
	finishedAt, err := encodeTimePtr(r.FinishedAt)
	if err != nil {
		return fmt.Errorf("store: update session: finished at: %w", err)
	}
	lastCommitAt, err := encodeOptionalTime(r.LastCommitAt)
	if err != nil {
		return fmt.Errorf("store: update session: last commit at: %w", err)
	}
	baseCheckedAt, err := encodeOptionalTime(r.BaseCheckedAt)
	if err != nil {
		return fmt.Errorf("store: update session: base checked at: %w", err)
	}
	statusChangedAt, err := encodeTimePtr(r.StatusChangedAt)
	if err != nil {
		return fmt.Errorf("store: update session: status changed at: %w", err)
	}
	reviewChangedAt, err := encodeTimePtr(r.ReviewChangedAt)
	if err != nil {
		return fmt.Errorf("store: update session: review changed at: %w", err)
	}
	activity := r.Activity
	if !r.Status.Live() {
		activity = ""
	}
	now, err := encodeTime(time.Now().UTC())
	if err != nil {
		return fmt.Errorf("store: update session: %w", err)
	}
	changed := now
	if statusChangedAt != nil {
		changed = *statusChangedAt
	}
	if err = recordTransition(ctx, tx, r.ID, r.Status, r.Reason, activity, changed, now); err != nil {
		return fmt.Errorf("store: update session: %w", err)
	}
	err = tx.QueryRowContext(ctx,
		`UPDATE runs SET workspace_id = ?, member_id = ?, account_member_id = ?, task = ?, harness = ?,
		     mode = ?, status = ?, reason = ?, worktree = ?,
		     started_at = ?, finished_at = ?,
		     profile_snapshot_id = ?, title = ?, last_commit = ?, last_commit_at = ?,
		     harness_session_id = ?, base_commit = ?, base_branch = ?, base_source = ?,
		     base_checked_at = ?, activity = ?,
		     status_seq = status_seq + CASE WHEN status = ? AND reason = ? AND activity = ? THEN 0 ELSE 1 END,
		     outcome_unseen = CASE WHEN status = ? AND (status <> 'needs-attention' OR reason = ?) THEN outcome_unseen ELSE 0 END,
		     finish_unopened = CASE WHEN status = ? AND (status <> 'needs-attention' OR reason = ?) THEN finish_unopened ELSE ? END,
		     status_changed_at = CASE WHEN status = ? AND (status <> 'needs-attention' OR reason = ?) THEN status_changed_at ELSE ? END,
		     status_changed_seq = CASE WHEN status = ? AND (status <> 'needs-attention' OR reason = ?) THEN status_changed_seq ELSE status_seq + 1 END,
		     review_changed_at = CASE WHEN status = ? AND (status <> 'needs-attention' OR reason = ?) THEN review_changed_at ELSE ? END,
		     review = CASE WHEN status = ? AND (status <> 'needs-attention' OR reason = ?) THEN review ELSE ? END
		 WHERE id = ? RETURNING status_seq, status_changed_seq`,
		r.WorkspaceID, r.MemberID, r.AccountMemberID, r.Task, r.Harness, r.Mode, r.Status,
		r.Reason, r.Worktree, startedAt, finishedAt,
		r.ProfileSnapshotID, r.Title, r.LastCommit, lastCommitAt, r.HarnessSessionID,
		r.BaseCommit, r.BaseBranch, r.BaseSource, baseCheckedAt, activity,
		r.Status, r.Reason, activity, r.Status, r.Reason,
		r.Status, r.Reason, r.Status.Terminal(),
		r.Status, r.Reason, statusChangedAt, r.Status, r.Reason,
		r.Status, r.Reason, reviewChangedAt, r.Status, r.Reason, r.Review, r.ID,
	).Scan(&r.StatusSeq, &r.StatusChangedSeq)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrNotFound
	}
	if err != nil {
		return fmt.Errorf("store: update session: %w", mapConstraint(err, ErrNotFound))
	}
	if err := endAutoAllow(ctx, tx, r.ID, r.Status); err != nil {
		return fmt.Errorf("store: update session: %w", err)
	}
	return nil
}

// recordTransition keeps a change of the run's status, reason or activity
// in run_state_transitions, at changed when the status or reason changes and
// at now when only the activity does. The caller writes the new status in
// the same transaction afterwards.
func recordTransition(ctx context.Context, tx *sql.Tx, id domain.RunID, status domain.RunStatus, reason string, activity domain.RunActivity, changed, now int64) error {
	if _, err := tx.ExecContext(ctx,
		`INSERT INTO run_state_transitions (run_id, workspace_id, from_status, to_status, reason, activity, at)
		 SELECT id, workspace_id, status, ?, ?, ?, CASE WHEN status = ? AND reason = ? THEN ? ELSE ? END
		 FROM visible_runs WHERE id = ? AND (status <> ? OR reason <> ? OR activity <> ?)`,
		status, reason, activity, status, reason, now, changed, id, status, reason, activity); err != nil {
		return fmt.Errorf("record transition: %w", err)
	}
	return nil
}

// RunResumedSince reports whether run id, parked on its agent's reported
// success at at, has since entered another live standing: whether it went
// back to work, so a later finish is not that report's.
func (d *DB) RunResumedSince(ctx context.Context, id domain.RunID, at time.Time) (bool, error) {
	n, err := encodeTime(at)
	if err != nil {
		return false, err
	}
	live, args := liveStatusArgs()
	var resumed bool
	if err := d.db.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM run_state_transitions
		WHERE run_id = ? AND at > ? AND reason <> ? AND to_status IN (`+live+`))`,
		append([]any{id, n, domain.ReportedSuccessReason}, args...)...).Scan(&resumed); err != nil {
		return false, fmt.Errorf("store: read session %s transitions: %w", id, err)
	}
	return resumed, nil
}

// ClearRunWorktree clears only a checkout path that still has the expected
// terminal status and value. A concurrent ownership transfer therefore
// survives even when GC started from an older run snapshot.
func (d *DB) ClearRunWorktree(ctx context.Context, id domain.RunID, expected string, status domain.RunStatus) error {
	if !status.Valid() {
		return fmt.Errorf("store: clear session worktree: invalid status %q", status)
	}
	result, err := d.db.ExecContext(ctx,
		`UPDATE runs SET worktree = ? WHERE id = ? AND worktree = ? AND status = ?`,
		"", id, expected, status)
	if err != nil {
		return fmt.Errorf("store: clear session worktree: %w", err)
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return fmt.Errorf("store: clear session worktree: %w", err)
	}
	if affected > 0 {
		return nil
	}
	current, err := d.GetRun(ctx, id)
	if err != nil {
		return err
	}
	if current.Worktree == "" {
		return nil
	}
	return ErrConflict
}

// UpdateRunCommit updates only the metadata for the latest published branch
// commit, so concurrent lifecycle writes cannot clobber it.
func (d *DB) UpdateRunCommit(ctx context.Context, id domain.RunID, commit string, at time.Time) error {
	lastCommitAt, err := encodeTime(at)
	if err != nil {
		return fmt.Errorf("store: update session commit: %w", err)
	}
	err = notFoundOnZeroRows(d.db.ExecContext(ctx,
		`UPDATE runs SET last_commit = ?, last_commit_at = ? WHERE id = ?`,
		commit, lastCommitAt, id))
	if err != nil && !errors.Is(err, ErrNotFound) {
		return fmt.Errorf("store: update session commit: %w", err)
	}
	return err
}

// SetRunAgentSession updates only the run's harness_session_id.
func (d *DB) SetRunAgentSession(ctx context.Context, id domain.RunID, session string) error {
	err := notFoundOnZeroRows(d.db.ExecContext(ctx,
		`UPDATE runs SET harness_session_id = ? WHERE id = ?`, session, id))
	if err != nil && !errors.Is(err, ErrNotFound) {
		err = fmt.Errorf("store: set session agent session: %w", err)
	}
	return err
}

// AgentSessionRecordedElsewhere reports whether a session other than run
// records session as its agent's conversation.
func (d *DB) AgentSessionRecordedElsewhere(ctx context.Context, run domain.RunID, session string) (bool, error) {
	var found bool
	err := d.db.QueryRowContext(ctx,
		`SELECT EXISTS (SELECT 1 FROM `+d.runTable()+` WHERE harness_session_id = ? AND id <> ?)`, session, run).Scan(&found)
	if err != nil {
		return false, fmt.Errorf("store: find sessions that record an agent session: %w", err)
	}
	return found, nil
}

// RunAgentCost is the agent's running cost the run was last charged. known
// is false for a session from before the server recorded it, and for one
// CopyAgentCosts has yet to fill.
func (d *DB) RunAgentCost(ctx context.Context, id domain.RunID) (cost float64, known bool, err error) {
	var c sql.NullFloat64
	err = d.db.QueryRowContext(ctx, `SELECT agent_cost FROM `+d.runTable()+` WHERE id = ?`, id).Scan(&c)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, false, ErrNotFound
	}
	if err != nil {
		return 0, false, fmt.Errorf("store: read session agent cost: %w", err)
	}
	if c.Float64 < 0 {
		return 0, false, nil
	}
	return c.Float64, c.Valid, nil
}

// CopyAgentCosts gives each session that predates the agent_cost column
// its cost in costs, and leaves the rest of them with a cost that is not
// known. The column's migration marks those sessions, so the copy happens
// once per migration, again after a restored database migrates again.
func (d *DB) CopyAgentCosts(ctx context.Context, costs map[domain.RunID]float64) error {
	err := d.inTx(ctx, func(tx *sql.Tx) error {
		for id, cost := range costs {
			if _, err := tx.ExecContext(ctx, `UPDATE runs SET agent_cost = ? WHERE id = ? AND agent_cost = -1`, cost, id); err != nil {
				return err
			}
		}
		_, err := tx.ExecContext(ctx, `UPDATE runs SET agent_cost = NULL WHERE agent_cost = -1`)
		return err
	})
	if err != nil {
		return fmt.Errorf("store: copy session agent costs: %w", err)
	}
	return nil
}

// SetRunAgentCost updates only the run's agent_cost.
func (d *DB) SetRunAgentCost(ctx context.Context, id domain.RunID, cost float64) error {
	err := notFoundOnZeroRows(d.db.ExecContext(ctx,
		`UPDATE runs SET agent_cost = ? WHERE id = ?`, cost, id))
	if err != nil && !errors.Is(err, ErrNotFound) {
		err = fmt.Errorf("store: set session agent cost: %w", err)
	}
	return err
}

func (d *DB) RunRefusals(ctx context.Context, id domain.RunID, conversation string) (turns int, since time.Time, err error) {
	var at *int64
	err = d.db.QueryRowContext(ctx, `SELECT refused_turns, refused_since FROM `+d.runTable()+`
		WHERE id = ? AND refused_turns > 0 AND refused_conversation = ?`, id, conversation).Scan(&turns, &at)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, time.Time{}, nil
	}
	if err != nil {
		return 0, time.Time{}, fmt.Errorf("store: read session refused turns: %w", err)
	}
	if at != nil {
		since = decodeTime(*at)
	}
	return turns, since, nil
}

func (d *DB) SetRunRefusals(ctx context.Context, id domain.RunID, conversation string, turns int, since time.Time) error {
	var at *int64
	if !since.IsZero() {
		encoded, err := encodeTime(since)
		if err != nil {
			return fmt.Errorf("store: set session refused turns: %w", err)
		}
		at = &encoded
	}
	err := notFoundOnZeroRows(d.db.ExecContext(ctx,
		`UPDATE runs SET refused_turns = ?, refused_since = ?, refused_conversation = ? WHERE id = ?`, turns, at, conversation, id))
	if err != nil && !errors.Is(err, ErrNotFound) {
		err = fmt.Errorf("store: set session refused turns: %w", err)
	}
	return err
}

// SetRunTitle updates only the run's title, leaving all other columns
// untouched.
func (d *DB) SetRunTitle(ctx context.Context, id domain.RunID, title string) error {
	err := notFoundOnZeroRows(d.db.ExecContext(ctx,
		`UPDATE runs SET title = ? WHERE id = ?`, title, id))
	if err != nil && !errors.Is(err, ErrNotFound) {
		err = fmt.Errorf("store: set session title: %w", err)
	}
	return err
}

// SetRunBranch records the run's branch and who named it, leaving every
// other column untouched.
func (d *DB) SetRunBranch(ctx context.Context, id domain.RunID, branch string, source domain.BranchSource) error {
	err := notFoundOnZeroRows(d.db.ExecContext(ctx,
		`UPDATE runs SET branch = ?1, branch_source = ?2, working_branch = CASE WHEN working_branch = ?1 THEN '' ELSE working_branch END WHERE id = ?3`, branch, source, id))
	if err != nil && !errors.Is(err, ErrNotFound) {
		err = fmt.Errorf("store: set session branch: %w", err)
	}
	return err
}

// BranchFinal is why run's branch may no longer be renamed, as the store
// knows it: someone named it, a pull request was recorded for it, or a
// subsession was started from it. Empty when none of these holds.
func (d *DB) BranchFinal(ctx context.Context, id domain.RunID) (string, error) {
	var source string
	var pulls, children bool
	err := d.db.QueryRowContext(ctx, `SELECT branch_source,
		EXISTS (SELECT 1 FROM run_pull_requests WHERE run_id = runs.id),
		EXISTS (SELECT 1 FROM run_children WHERE parent_run_id = runs.id)
		FROM `+d.runTable()+` AS runs WHERE id = ?`, id).Scan(&source, &pulls, &children)
	if errors.Is(err, sql.ErrNoRows) {
		return "", ErrNotFound
	}
	if err != nil {
		return "", fmt.Errorf("store: read whether session %s may rename its branch: %w", id, err)
	}
	switch {
	case source == string(domain.BranchByAgent):
		return "the agent already named it", nil
	case source == string(domain.BranchLaunch):
		return "it was named at launch", nil
	case pulls:
		return "a pull request was recorded for this session", nil
	case children:
		return "a subsession was started from it", nil
	case source != "":
		return "Cloudfield locked the name when the first turn ended, the branch was pulled or pushed, or the session ended", nil
	}
	return "", nil
}

// SetRunBranches records each session's branch as branches names it, for
// a server that stopped after a rename moved the branch and before the
// store took the name; spares keep theirs. It returns how many changed.
func (d *DB) SetRunBranches(ctx context.Context, branches map[domain.RunID]string) (int, error) {
	changed := 0
	for id, branch := range branches {
		res, err := d.db.ExecContext(ctx,
			`UPDATE runs SET branch = ? WHERE id = ? AND spare = 0 AND branch <> ?`, branch, id, branch)
		if err != nil {
			return changed, fmt.Errorf("store: set the branch of session %s: %w", id, err)
		}
		if n, err := res.RowsAffected(); err == nil {
			changed += int(n)
		}
	}
	return changed, nil
}

func (d *DB) SetRunCheckout(ctx context.Context, id domain.RunID, worktree, branch string) error {
	err := notFoundOnZeroRows(d.db.ExecContext(ctx,
		`UPDATE runs SET worktree = ?, branch = ? WHERE id = ?`, worktree, branch, id))
	if err != nil && !errors.Is(err, ErrNotFound) {
		err = fmt.Errorf("store: set session checkout: %w", err)
	}
	return err
}

func (d *DB) UpdateRunStatus(ctx context.Context, id domain.RunID, status domain.RunStatus, reason string, activity domain.RunActivity, startedAt, finishedAt *time.Time) (RunStatusStamp, error) {
	return d.updateRunStatus(ctx, id, status, reason, activity, startedAt, finishedAt, false, false, holdKept, "", "")
}

// FinishRunReported records an agent's success/failure outcome, either
// parking an interactive run or finishing a background run, and marks it
// unseen and unopened.
func (d *DB) FinishRunReported(ctx context.Context, id domain.RunID, status domain.RunStatus, reason string, activity domain.RunActivity, startedAt, finishedAt *time.Time) (RunStatusStamp, error) {
	return d.updateRunStatus(ctx, id, status, reason, activity, startedAt, finishedAt, true, false, holdKept, "", "")
}

// FinishRunByMember records a close or kill a member asked for. The member
// has dealt with the run, so it ends opened whatever it was before.
func (d *DB) FinishRunByMember(ctx context.Context, id domain.RunID, status domain.RunStatus, reason string, activity domain.RunActivity, startedAt, finishedAt *time.Time) (RunStatusStamp, error) {
	return d.updateRunStatus(ctx, id, status, reason, activity, startedAt, finishedAt, false, true, holdKept, "", "")
}

func (d *DB) StartedRunStatus(ctx context.Context, id domain.RunID, status domain.RunStatus, reason string, activity domain.RunActivity, startedAt, finishedAt *time.Time) (RunStatusStamp, error) {
	return d.updateRunStatus(ctx, id, status, reason, activity, startedAt, finishedAt, false, false, holdEnded, "", "")
}

// holdWrite is what a status write does to a hold of the run's start for
// its owner.
type holdWrite int

const (
	// holdKept leaves the hold as it is, except that a running run holds
	// none.
	holdKept holdWrite = iota
	// holdBegun holds the start: a hold still in force keeps its start,
	// and any other begins now.
	holdBegun
	// holdEnded ends the hold.
	holdEnded
)

func (d *DB) HoldRunForOwner(ctx context.Context, id domain.RunID, status domain.RunStatus, reason string, activity domain.RunActivity, startedAt, finishedAt *time.Time, heldReason string) (RunStatusStamp, error) {
	return d.updateRunStatus(ctx, id, status, reason, activity, startedAt, finishedAt, false, false, holdBegun, heldReason, "")
}

func (d *DB) FinishRunForParent(ctx context.Context, id domain.RunID, status domain.RunStatus, reason string, activity domain.RunActivity, startedAt, finishedAt *time.Time) (RunStatusStamp, error) {
	stamp, err := d.updateRunStatus(ctx, id, status, reason, activity, startedAt, finishedAt, false, true, holdKept, "", attachedRun)
	if errors.Is(err, ErrNotFound) {
		err = fmt.Errorf("store: finish session %s: %w", id, ErrConflict)
	}
	return stamp, err
}

// attachedRun narrows a write on runs to a run that is no detached child.
const attachedRun = ` AND NOT EXISTS (SELECT 1 FROM run_children WHERE run_id = runs.id AND detached = 1)`

// updateRunStatus sets outcome_unseen when reported, keeps it for the same
// outcome, and clears it when status or an idle reason changes. Terminal
// retention relabels keep it. finish_unopened follows the same rule, except
// that byMember clears it and any other change into a terminal status sets
// it. status_changed_at moves to now, and status_changed_seq to the new
// status_seq, on the changes that do not keep the flags and on every write
// that holds a start for the run's owner, so each held start is its own
// while held_for_owner_at keeps the first of the current hold, which ends
// once the run is running. Every write increases status_seq, since each is
// published. SET expressions see the row before the update.
func (d *DB) updateRunStatus(ctx context.Context, id domain.RunID, status domain.RunStatus, reason string, activity domain.RunActivity, startedAt, finishedAt *time.Time, reported, byMember bool, hold holdWrite, heldReason, attached string) (RunStatusStamp, error) {
	held := hold == holdBegun
	if !status.Valid() {
		return RunStatusStamp{}, fmt.Errorf("store: update session status: invalid status %q", status)
	}
	if activity != "" && !status.Live() {
		return RunStatusStamp{}, fmt.Errorf("store: update session status: activity %q on a %s session", activity, status)
	}
	started, err := encodeTimePtr(startedAt)
	if err != nil {
		return RunStatusStamp{}, fmt.Errorf("store: update session status: started at: %w", err)
	}
	finished, err := encodeTimePtr(finishedAt)
	if err != nil {
		return RunStatusStamp{}, fmt.Errorf("store: update session status: finished at: %w", err)
	}
	changed, err := encodeTime(time.Now().UTC())
	if err != nil {
		return RunStatusStamp{}, fmt.Errorf("store: update session status: %w", err)
	}
	tx, err := d.db.BeginTx(ctx, nil)
	if err != nil {
		return RunStatusStamp{}, fmt.Errorf("store: update session status: begin: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	if err = recordTransition(ctx, tx, id, status, reason, activity, changed, changed); err != nil {
		return RunStatusStamp{}, fmt.Errorf("store: update session status: %w", err)
	}
	// A write that keeps the run's standing keeps its review, so a replayed
	// report cannot re-arm one the owner already put off or accepted. A
	// success reported over an exit's reason on the same terminal status is
	// new, so it asks for review.
	const review = `(CASE WHEN ? AND review = '' AND reason <> ? THEN 'ready' WHEN status = ? AND (status <> 'needs-attention' OR reason = ?) THEN review WHEN ? THEN 'ready' ELSE '' END)`
	success := reported && (activity == domain.ActivityFinished || status == domain.RunCompleted)
	var (
		stamp                               RunStatusStamp
		reviewChangedAt, heldAt, startedNow *int64
	)
	err = tx.QueryRowContext(ctx,
		`UPDATE runs SET status = ?, reason = ?, activity = ?, status_seq = status_seq + 1,
		     started_at = COALESCE(?, started_at),
		     finished_at = COALESCE(?, finished_at),
		     outcome_unseen = CASE WHEN ? THEN 1 WHEN status = ? AND (status <> 'needs-attention' OR reason = ?) THEN outcome_unseen ELSE 0 END,
		     finish_unopened = CASE WHEN ? THEN 1 WHEN ? THEN 0 WHEN status = ? AND (status <> 'needs-attention' OR reason = ?) THEN finish_unopened ELSE ? END,
		     status_changed_at = CASE WHEN ? THEN ? WHEN status = ? AND (status <> 'needs-attention' OR reason = ?) THEN status_changed_at ELSE ? END,
		     status_changed_seq = CASE WHEN ? THEN status_seq + 1 WHEN status = ? AND (status <> 'needs-attention' OR reason = ?) THEN status_changed_seq ELSE status_seq + 1 END,
		     review_changed_at = CASE WHEN `+review+` = review THEN review_changed_at ELSE ? END,
		     review = `+review+`,
		     branch_source = CASE WHEN ? AND branch_source = '' AND spare = 0 THEN 'fallback' ELSE branch_source END,
		     held_for_owner_at = CASE WHEN ? THEN (CASE WHEN status = 'needs-attention' AND held_for_owner_at IS NOT NULL AND (started_at IS NULL OR started_at < held_for_owner_at) THEN held_for_owner_at ELSE ? END) WHEN ? OR ? = 'running' THEN NULL ELSE held_for_owner_at END,
		     held_reason = CASE WHEN ? THEN ? ELSE held_reason END
		 WHERE id = ?`+attached+` RETURNING status_seq, outcome_unseen, finish_unopened, review, review_changed_at, held_for_owner_at, started_at`,
		status, reason, activity, started, finished, reported, status, reason,
		reported, byMember, status, reason, status.Terminal(),
		held, changed, status, reason, changed, held, status, reason,
		success, reason, status, reason, success, changed,
		success, reason, status, reason, success, status.Terminal(), held, changed, hold == holdEnded, status, held, heldReason, id).Scan(&stamp.StatusSeq, &stamp.OutcomeUnseen, &stamp.FinishUnopened, &stamp.Review, &reviewChangedAt, &heldAt, &startedNow)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		return RunStatusStamp{}, ErrNotFound
	case err != nil:
		return RunStatusStamp{}, fmt.Errorf("store: update session status: %w", err)
	}
	if err := endAutoAllow(ctx, tx, id, status); err != nil {
		return RunStatusStamp{}, fmt.Errorf("store: update session status: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return RunStatusStamp{}, fmt.Errorf("store: update session status: commit: %w", err)
	}
	stamp.ReviewChangedAt = decodeTimePtr(reviewChangedAt)
	stamp.HeldSince = (&domain.Run{Status: status, HeldForOwnerAt: decodeTimePtr(heldAt), StartedAt: decodeTimePtr(startedNow)}).HeldSince()
	return stamp, nil
}

// RunStatusStamp is a run's status_seq, outcome flags and review as a status
// write left them, for the event that announces the write.
type RunStatusStamp struct {
	StatusSeq       int64
	OutcomeUnseen   bool
	FinishUnopened  bool
	Review          domain.RunReview
	ReviewChangedAt *time.Time
	// HeldSince is when the run's current hold for its owner began, nil
	// when it is not held: the age a person reads for its status.
	HeldSince *time.Time
}

// SetRunReview moves the run's review to review when it is one of from. The
// reported bool is whether this call changed it; false with a nil error also
// covers a run that does not exist.
func (d *DB) SetRunReview(ctx context.Context, id domain.RunID, review domain.RunReview, from ...domain.RunReview) (RunStatusStamp, bool, error) {
	return d.setRunReview(ctx, id, review, "", from...)
}

func (d *DB) SetAttachedRunReview(ctx context.Context, id domain.RunID, review domain.RunReview, from ...domain.RunReview) (RunStatusStamp, bool, error) {
	return d.setRunReview(ctx, id, review, attachedRun, from...)
}

func (d *DB) setRunReview(ctx context.Context, id domain.RunID, review domain.RunReview, attached string, from ...domain.RunReview) (RunStatusStamp, bool, error) {
	changed, err := encodeTime(time.Now().UTC())
	if err != nil {
		return RunStatusStamp{}, false, fmt.Errorf("store: set session review: %w", err)
	}
	args := []any{review, changed, id}
	marks := make([]string, len(from))
	for i, f := range from {
		marks[i] = "?"
		args = append(args, f)
	}
	var (
		stamp RunStatusStamp
		at    *int64
	)
	err = d.db.QueryRowContext(ctx,
		`UPDATE runs SET review = ?, review_changed_at = ?, status_seq = status_seq + 1
		 WHERE id = ?`+attached+` AND review IN (`+strings.Join(marks, ", ")+`)
		 RETURNING status_seq, outcome_unseen, finish_unopened, review, review_changed_at`, args...,
	).Scan(&stamp.StatusSeq, &stamp.OutcomeUnseen, &stamp.FinishUnopened, &stamp.Review, &at)
	if errors.Is(err, sql.ErrNoRows) {
		return RunStatusStamp{}, false, nil
	}
	if err != nil {
		return RunStatusStamp{}, false, fmt.Errorf("store: set session review: %w", err)
	}
	stamp.ReviewChangedAt = decodeTimePtr(at)
	return stamp, true, nil
}

// TransferRun reassigns a run's owner and, unless the owner stays the same,
// marks it as needing adoption. Existence of the new owner is
// enforced by the runs.member_id REFERENCES members(id) foreign key
// (foreign_keys pragma is on): a bogus member surfaces as ErrConflict
// via mapConstraint rather than being silently accepted.
func (d *DB) TransferRun(ctx context.Context, id domain.RunID, to domain.MemberID) error {
	tx, err := d.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("store: transfer session: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	if err = refuseSharedVM(ctx, tx, id); err != nil {
		return fmt.Errorf("store: transfer session: %w", err)
	}
	var changed bool
	if err = tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM visible_runs WHERE id = ? AND member_id <> ?)`, id, to).Scan(&changed); err != nil {
		return fmt.Errorf("store: transfer session: %w", err)
	}
	if err = notFoundOnZeroRows(tx.ExecContext(ctx, `UPDATE runs SET member_id = ?1, adoption_needed = MAX(adoption_needed, member_id <> ?1) WHERE id = ?2`, to, id)); err != nil {
		if errors.Is(err, ErrNotFound) {
			return err
		}
		return fmt.Errorf("store: transfer session: %w", mapConstraint(err, ErrNotFound))
	}
	if _, err = tx.ExecContext(ctx, autoAllowOffDetached, id, to, time.Now().UnixNano()); err != nil {
		return fmt.Errorf("store: transfer session: %w", err)
	}
	if _, err = tx.ExecContext(ctx, detachTransferred, id, to); err != nil {
		return fmt.Errorf("store: transfer session: %w", err)
	}
	if _, err = tx.ExecContext(ctx, autoAllowOffAtHandoff, id, time.Now().UnixNano()); err != nil {
		return fmt.Errorf("store: transfer session: %w", err)
	}
	if _, err = tx.ExecContext(ctx, `UPDATE questions SET owner_member_id = ? WHERE run_id = ?`, to, id); err != nil {
		return fmt.Errorf("store: transfer session questions: %w", err)
	}
	if err = dropTransferredEvents(ctx, tx, id, to, time.Now()); err != nil {
		return fmt.Errorf("store: transfer session events: %w", err)
	}
	if err = endTransferredHolds(ctx, tx, id, to, time.Now()); err != nil {
		return fmt.Errorf("store: transfer session watches: %w", err)
	}
	if changed {
		if err = endTransferredWaits(ctx, tx, id, to, time.Now()); err != nil {
			return fmt.Errorf("store: transfer session waits: %w", err)
		}
	}
	if err = tx.Commit(); err != nil {
		return fmt.Errorf("store: transfer session: %w", err)
	}
	return nil
}

// AdoptRun clears the run's adoption mark while member owns it; another
// owner is ErrNotFound.
func (d *DB) AdoptRun(ctx context.Context, id domain.RunID, member domain.MemberID) error {
	return d.inTx(ctx, func(tx *sql.Tx) error {
		err := notFoundOnZeroRows(tx.ExecContext(ctx,
			`UPDATE runs SET adoption_needed = 0 WHERE id = ? AND member_id = ?`, id, member))
		if err != nil {
			if !errors.Is(err, ErrNotFound) {
				err = fmt.Errorf("store: adopt session: %w", err)
			}
			return err
		}
		if _, err = tx.ExecContext(ctx, `UPDATE runs SET adoption_needed = 0 WHERE member_id = ?
			AND id IN (SELECT run_id FROM run_children WHERE parent_run_id = ? AND detached = 0)`, member, id); err != nil {
			return fmt.Errorf("store: adopt session: its subsessions: %w", err)
		}
		return nil
	})
}

// SetRunMode updates only the run's launch mode and whether it runs over ACP.
func (d *DB) SetRunMode(ctx context.Context, id domain.RunID, mode domain.LaunchMode, acp bool) error {
	err := notFoundOnZeroRows(d.db.ExecContext(ctx,
		`UPDATE runs SET mode = ?, acp = ? WHERE id = ?`, mode, acp, id))
	if err != nil && !errors.Is(err, ErrNotFound) {
		err = fmt.Errorf("store: set session mode: %w", err)
	}
	return err
}

// SetRunHarness commits the new agent and its conversation together. No
// reader may try to resume one agent's conversation with another agent.
func (d *DB) SetRunHarness(ctx context.Context, id domain.RunID, owner domain.MemberID, harness, conversation string, perUse bool) error {
	err := notFoundOnZeroRows(d.db.ExecContext(ctx,
		`UPDATE runs SET harness = ?, harness_session_id = ?, account_login_per_use = ?, agent_cost = 0,
		 model = '', refused_model = '', model_error = '', effort = ''
		 WHERE id = ? AND member_id = ? AND mode = ? AND status IN (?, ?)`,
		harness, conversation, perUse, id, owner, domain.LaunchACP, domain.RunRunning, domain.RunNeedsAttention))
	if err != nil {
		return fmt.Errorf("store: record the new agent: %w", err)
	}
	return nil
}

// SetRunModel updates only the run's agent model, clearing a refusal.
func (d *DB) SetRunModel(ctx context.Context, id domain.RunID, model string) error {
	if err := domain.ValidModel(model); err != nil {
		return fmt.Errorf("store: set session model: %w", err)
	}
	err := notFoundOnZeroRows(d.db.ExecContext(ctx,
		`UPDATE runs SET model = ?, refused_model = '', model_error = '' WHERE id = ?`, model, id))
	if err != nil && !errors.Is(err, ErrNotFound) {
		err = fmt.Errorf("store: set session model: %w", err)
	}
	return err
}

// maxModelError bounds the agent's error kept with a refused model.
const maxModelError = 1024

// RefuseRunModel records that the agent refused model and runs on running,
// empty for its default, and reports whether it did; a run whose model changed
// since keeps it.
func (d *DB) RefuseRunModel(ctx context.Context, id domain.RunID, model, running, reason string) (bool, error) {
	if err := domain.ValidModel(running); err != nil {
		return false, fmt.Errorf("store: record the refused session model: %w", err)
	}
	if len(reason) > maxModelError {
		reason = strings.ToValidUTF8(reason[:maxModelError], "")
	}
	res, err := d.db.ExecContext(ctx, `UPDATE runs SET model = ?, refused_model = ?, model_error = ? WHERE id = ? AND model = ?`,
		running, model, reason, id, model)
	if err != nil {
		return false, fmt.Errorf("store: record the refused session model: %w", err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return false, fmt.Errorf("store: record the refused session model: %w", err)
	}
	return n > 0, nil
}

// SetRunEffort updates only the run's effort level.
func (d *DB) SetRunEffort(ctx context.Context, id domain.RunID, effort string) error {
	if err := domain.ValidEffort(effort); err != nil {
		return fmt.Errorf("store: set session effort: %w", err)
	}
	err := notFoundOnZeroRows(d.db.ExecContext(ctx,
		`UPDATE runs SET effort = ? WHERE id = ?`, effort, id))
	if err != nil && !errors.Is(err, ErrNotFound) {
		err = fmt.Errorf("store: set session effort: %w", err)
	}
	return err
}

func (d *DB) SetRunProtected(ctx context.Context, id domain.RunID, protected bool) error {
	err := notFoundOnZeroRows(d.db.ExecContext(ctx,
		`UPDATE runs SET protected = ? WHERE id = ?`, protected, id))
	if err != nil && !errors.Is(err, ErrNotFound) {
		err = fmt.Errorf("store: set session protected: %w", err)
	}
	return err
}

func (d *DB) SetRunsLastUsed(ctx context.Context, used map[domain.RunID]time.Time) error {
	if len(used) == 0 {
		return nil
	}
	err := d.inTx(ctx, func(tx *sql.Tx) error {
		for id, at := range used {
			n, err := encodeTime(at)
			if err == nil {
				_, err = tx.ExecContext(ctx, `UPDATE runs SET last_used_at = ? WHERE id = ?`, n, id)
			}
			if err != nil {
				return fmt.Errorf("%s: %w", id, err)
			}
		}
		return nil
	})
	if err != nil {
		return fmt.Errorf("store: set the last use of sessions: %w", err)
	}
	return nil
}

// SetRunArchived is the narrow, conditional archive/restore mutator.
// Archiving (at != nil) takes effect only on a Final, unarchived run;
// restoring (at == nil) takes effect only on an archived run. The
// reported bool is whether this call changed the column; false with a
// nil error also covers a run that does not exist.
func (d *DB) SetRunArchived(ctx context.Context, id domain.RunID, at *time.Time) (bool, error) {
	var affected int64
	err := d.inTx(ctx, func(tx *sql.Tx) error {
		var (
			result sql.Result
			err    error
			ts     int64
		)
		if at != nil {
			if ts, err = encodeTime(*at); err != nil {
				return err
			}
			var placeholders []string
			args := []any{ts, id}
			for _, s := range domain.AllRunStatuses {
				if s.Archivable() {
					placeholders = append(placeholders, "?")
					args = append(args, s)
				}
			}
			// A member who archives a run has dealt with it.
			query := `UPDATE runs SET archived_at = ?, finish_unopened = 0 WHERE id = ? AND archived_at IS NULL AND status IN (` +
				strings.Join(placeholders, ", ") + `)`
			result, err = tx.ExecContext(ctx, query, args...)
		} else {
			result, err = tx.ExecContext(ctx,
				`UPDATE runs SET archived_at = NULL, finish_unopened = 0 WHERE id = ? AND archived_at IS NOT NULL`, id)
		}
		if err != nil {
			return err
		}
		if affected, err = result.RowsAffected(); err != nil || affected == 0 || at == nil {
			return err
		}
		if _, err = tx.ExecContext(ctx, dismissQuestions, ts, id); err != nil {
			return err
		}
		return revealQuestions(ctx, tx, false, `q.run_id = ? AND q.closed_at = ?`, id, ts)
	})
	if err != nil {
		return false, fmt.Errorf("store: set session archived: %w", err)
	}
	return affected > 0, nil
}

// ClearRunOutcomeUnseen clears outcome_unseen when owner still owns the
// run. The reported bool is whether this call changed the column; false
// with a nil error also covers a run that does not exist.
func (d *DB) ClearRunOutcomeUnseen(ctx context.Context, id domain.RunID, owner domain.MemberID) (bool, error) {
	result, err := d.db.ExecContext(ctx,
		`UPDATE runs SET outcome_unseen = 0, status_seq = status_seq + 1 WHERE id = ? AND member_id = ? AND outcome_unseen = 1`, id, owner)
	if err != nil {
		return false, fmt.Errorf("store: clear session outcome unseen: %w", err)
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return false, fmt.Errorf("store: clear session outcome unseen: %w", err)
	}
	return affected > 0, nil
}

// ClearRunFinishUnopened clears finish_unopened. The reported bool is whether
// this call changed the column; false with a nil error also covers a run that
// does not exist.
func (d *DB) ClearRunFinishUnopened(ctx context.Context, id domain.RunID) (bool, error) {
	result, err := d.db.ExecContext(ctx,
		`UPDATE runs SET finish_unopened = 0, status_seq = status_seq + 1 WHERE id = ? AND finish_unopened = 1`, id)
	if err != nil {
		return false, fmt.Errorf("store: clear session finish unopened: %w", err)
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return false, fmt.Errorf("store: clear session finish unopened: %w", err)
	}
	return affected > 0, nil
}

func (d *DB) DeleteRun(ctx context.Context, id domain.RunID) error {
	tx, err := d.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("store: delete session: begin: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	if err := deleteRunRows(ctx, tx, id); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("store: delete session: commit: %w", err)
	}
	return nil
}

func deleteRunRows(ctx context.Context, tx *sql.Tx, id domain.RunID) error {
	deletes := []struct {
		query string
		args  []any
	}{
		// Fold the run's cost into its workspace/member accumulator before
		// the row it came from is gone; see foldDeletedRunCostSQL.
		{foldDeletedRunCostSQL, []any{id}},
		{`DELETE FROM run_costs WHERE run_id = ?`, []any{id}},
		// Mail about the run goes with it only where it wrote as a carried
		// session; other mail about it stays, about no session.
		{`DELETE FROM run_messages WHERE from_run = ?1 OR to_run = ?1 OR (source_run = ?1 AND ` + writerOf(`?1`) + ` IS NOT NULL)`, []any{id}},
		{`UPDATE run_messages SET source_run = NULL WHERE source_run = ?`, []any{id}},
		// The task and purpose the run gave its subsessions stay its text.
		{`UPDATE run_children SET parent_writer = ` + writerOf(`?1`) + ` WHERE parent_run_id = ?1 AND parent_writer IS NULL`, []any{id}},
		{`DELETE FROM run_steerers WHERE run_id = ?`, []any{id}},
		{`DELETE FROM events WHERE run_id = ? AND seq < (SELECT MAX(seq) FROM events)`, []any{id}},
	}
	for _, deletion := range deletes {
		if _, execErr := tx.ExecContext(ctx, deletion.query, deletion.args...); execErr != nil {
			return fmt.Errorf("store: delete session: %w", mapConstraint(execErr, ErrInUse))
		}
	}
	if err := purgeRunKnowledge(ctx, tx, id); err != nil {
		return fmt.Errorf("store: delete session: %w", err)
	}

	result, err := tx.ExecContext(ctx, `DELETE FROM runs WHERE id = ?`, id)
	if err != nil {
		return fmt.Errorf("store: delete session: %w", mapConstraint(err, ErrInUse))
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return fmt.Errorf("store: delete session: rows affected: %w", err)
	}
	if affected == 0 {
		return fmt.Errorf("store: delete session: %w", ErrNotFound)
	}
	return nil
}

// Run steerers

// AddRunSteerer records that a member other than the run's owner steered
// it - injected a message or typed into its terminal. The set is what the
// run's commits credit as co-authors. Returns whether this call was the
// one that added the member, so a caller can stamp the timeline and
// refresh the container's list exactly once.
func (d *DB) AddRunSteerer(ctx context.Context, run domain.RunID, member domain.MemberID) (bool, error) {
	res, err := d.db.ExecContext(ctx,
		`INSERT INTO run_steerers (run_id, member_id) VALUES (?, ?)
		 ON CONFLICT (run_id, member_id) DO NOTHING`, run, member)
	if err != nil {
		return false, fmt.Errorf("store: add session steerer: %w", mapConstraint(err, ErrNotFound))
	}
	added, err := res.RowsAffected()
	if err != nil {
		return false, fmt.Errorf("store: add session steerer: %w", err)
	}
	return added > 0, nil
}

// ListRunSteerers returns the members who steered the run. It is a set -
// when they joined is on the timeline - so the order is by member ID,
// which keeps the trailers it produces stable across calls.
func (d *DB) ListRunSteerers(ctx context.Context, run domain.RunID) ([]*domain.Member, error) {
	rows, err := d.db.QueryContext(ctx,
		`SELECT `+memberCols+` FROM members
		 WHERE id IN (SELECT member_id FROM run_steerers WHERE run_id = ?)
		 ORDER BY id`, run)
	if err != nil {
		return nil, fmt.Errorf("store: list session steerers: %w", err)
	}
	return collect(rows, scanMember)
}
