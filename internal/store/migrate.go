package store

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"fmt"
	"log/slog"
	"time"

	sqlite "modernc.org/sqlite"
	sqlite3 "modernc.org/sqlite/lib"
)

// migrations is the ordered, append-only schema history. Entry i applies
// schema version i+1. Never edit an entry that has shipped; append a new
// one instead.
var migrations = []string{
	`
CREATE TABLE workspaces (
	id           TEXT PRIMARY KEY,
	name         TEXT NOT NULL,
	image        TEXT NOT NULL,
	env          TEXT NOT NULL,
	setup_script TEXT NOT NULL,
	created_at   INTEGER NOT NULL
);

CREATE TABLE sessions (
	id           TEXT PRIMARY KEY,
	workspace_id TEXT NOT NULL REFERENCES workspaces(id),
	name         TEXT NOT NULL,
	base_branch  TEXT NOT NULL,
	created_at   INTEGER NOT NULL
);
CREATE INDEX idx_sessions_workspace ON sessions(workspace_id);

CREATE TABLE members (
	id           TEXT PRIMARY KEY,
	display_name TEXT NOT NULL,
	public_key   TEXT NOT NULL UNIQUE,
	color        TEXT NOT NULL,
	role         TEXT NOT NULL,
	created_at   INTEGER NOT NULL
);

CREATE TABLE runs (
	id          TEXT PRIMARY KEY,
	session_id  TEXT NOT NULL REFERENCES sessions(id),
	member_id   TEXT NOT NULL REFERENCES members(id),
	task        TEXT NOT NULL,
	harness     TEXT NOT NULL,
	mode        TEXT NOT NULL,
	status      TEXT NOT NULL,
	branch      TEXT NOT NULL,
	worktree    TEXT NOT NULL,
	created_at  INTEGER NOT NULL,
	started_at  INTEGER,
	finished_at INTEGER
);
CREATE INDEX idx_runs_session ON runs(session_id);
CREATE INDEX idx_runs_member ON runs(member_id);
CREATE INDEX idx_runs_status ON runs(status);
`,
	// v2: tailnet identity. Members gain tailnet_login (empty = none) and
	// pending (awaiting admin approval); public_key becomes optional so
	// key-less tailnet members exist, but at least one identity is
	// required. The table is rebuilt because SQLite cannot drop the old
	// inline UNIQUE(public_key), which would reject a second key-less
	// member; deferring FK checks keeps runs.member_id references intact
	// across the rebuild.
	`
PRAGMA defer_foreign_keys = ON;
CREATE TABLE members_migrate AS
	SELECT id, display_name, public_key, color, role, created_at FROM members;
DROP TABLE members;
CREATE TABLE members (
	id            TEXT PRIMARY KEY,
	display_name  TEXT NOT NULL,
	public_key    TEXT NOT NULL DEFAULT '',
	tailnet_login TEXT NOT NULL DEFAULT '',
	pending       INTEGER NOT NULL DEFAULT 0,
	color         TEXT NOT NULL,
	role          TEXT NOT NULL,
	created_at    INTEGER NOT NULL,
	CHECK (public_key <> '' OR tailnet_login <> '')
);
INSERT INTO members (id, display_name, public_key, color, role, created_at)
	SELECT id, display_name, public_key, color, role, created_at FROM members_migrate;
DROP TABLE members_migrate;
CREATE UNIQUE INDEX idx_members_public_key ON members(public_key) WHERE public_key <> '';
CREATE UNIQUE INDEX idx_members_tailnet_login ON members(tailnet_login) WHERE tailnet_login <> '';
`,
	// v3: content-addressed agent profile snapshots, file blobs, latest
	// heads, and a per-run pin column. Empty profile_snapshot_id means
	// unpinned; it is not a foreign key so runs can exist without one.
	`
CREATE TABLE profile_snapshots (
	id         TEXT PRIMARY KEY,
	member_id  TEXT NOT NULL REFERENCES members(id),
	harness    TEXT NOT NULL,
	digest     TEXT NOT NULL,
	created_at INTEGER NOT NULL,
	UNIQUE (member_id, harness, digest)
);
CREATE INDEX idx_profile_snapshots_member_harness ON profile_snapshots(member_id, harness, created_at);

CREATE TABLE profile_blobs (
	digest  TEXT PRIMARY KEY,
	content BLOB NOT NULL
);

CREATE TABLE profile_files (
	snapshot_id TEXT NOT NULL REFERENCES profile_snapshots(id) ON DELETE CASCADE,
	path        TEXT NOT NULL,
	mode        INTEGER NOT NULL,
	blob_digest TEXT NOT NULL REFERENCES profile_blobs(digest),
	PRIMARY KEY (snapshot_id, path)
);
CREATE INDEX idx_profile_files_blob ON profile_files(blob_digest);

CREATE TABLE profile_heads (
	member_id   TEXT NOT NULL,
	harness     TEXT NOT NULL,
	snapshot_id TEXT NOT NULL REFERENCES profile_snapshots(id),
	PRIMARY KEY (member_id, harness)
);

ALTER TABLE runs ADD COLUMN profile_snapshot_id TEXT NOT NULL DEFAULT '';
`,
	// v4: permission model. Sessions gain steer_others ('' = permissive
	// default, 'admins_only' = restrict steering/killing others' runs to
	// owner and admins); runs gain protected (0 = default, 1 = steer/kill
	// restricted to owner and admins). Defaults preserve the previously
	// unconditional permissive behavior.
	`
ALTER TABLE sessions ADD COLUMN steer_others TEXT NOT NULL DEFAULT '';
ALTER TABLE runs ADD COLUMN protected INTEGER NOT NULL DEFAULT 0;
`,
	// v5: the shared approval inbox. One row per permission request raised
	// by a run; decision is 'requested' until a steer-holder decides it,
	// after which decided_by and decided_at carry the attribution.
	// source_id is the raising request's own identity within its run (the
	// agent's tool-use id), unique per run so a replayed event cannot raise
	// the same request twice; '' means no identity and no deduplication.
	`
CREATE TABLE approvals (
	id         TEXT PRIMARY KEY,
	session_id TEXT NOT NULL REFERENCES sessions(id),
	run_id     TEXT NOT NULL REFERENCES runs(id),
	source_id  TEXT NOT NULL DEFAULT '',
	action     TEXT NOT NULL,
	detail     TEXT NOT NULL DEFAULT '',
	decision   TEXT NOT NULL,
	decided_by TEXT NOT NULL DEFAULT '',
	created_at INTEGER NOT NULL,
	decided_at INTEGER
);
CREATE INDEX idx_approvals_session ON approvals(session_id, decision);
CREATE UNIQUE INDEX idx_approvals_source ON approvals(run_id, source_id) WHERE source_id <> '';
`,
	// v6: cost attribution and session budgets. One run_costs row per run,
	// metered=0 meaning the run's usage was never measured (no harness
	// adapter) rather than measured as zero. session_budgets holds the cap,
	// the soft warning threshold (0 = none), and the admin override that
	// lets new runs start past the cap.
	`
CREATE TABLE run_costs (
	run_id        TEXT PRIMARY KEY REFERENCES runs(id),
	session_id    TEXT NOT NULL REFERENCES sessions(id),
	member_id     TEXT NOT NULL REFERENCES members(id),
	input_tokens  INTEGER NOT NULL DEFAULT 0,
	output_tokens INTEGER NOT NULL DEFAULT 0,
	cost_usd      REAL NOT NULL DEFAULT 0,
	metered       INTEGER NOT NULL DEFAULT 0,
	recorded_at   INTEGER NOT NULL
);
CREATE INDEX idx_run_costs_session ON run_costs(session_id);
CREATE INDEX idx_run_costs_member ON run_costs(member_id);

CREATE TABLE session_budgets (
	session_id TEXT PRIMARY KEY REFERENCES sessions(id),
	limit_usd  REAL NOT NULL,
	warn_usd   REAL NOT NULL DEFAULT 0,
	override   INTEGER NOT NULL DEFAULT 0,
	updated_by TEXT NOT NULL DEFAULT '',
	updated_at INTEGER NOT NULL
);
`,
	// v7: task templates and their cron schedules. A template is a named,
	// parameterized run definition on a session; params is a JSON object
	// of placeholder defaults. At most one schedule per template, and it
	// dies with the template. member_id is the schedule's creator: every
	// fire is attributed to them and re-checked against their role.
	`
CREATE TABLE templates (
	id         TEXT PRIMARY KEY,
	session_id TEXT NOT NULL REFERENCES sessions(id),
	name       TEXT NOT NULL,
	task       TEXT NOT NULL,
	harness    TEXT NOT NULL,
	mode       TEXT NOT NULL,
	params     TEXT NOT NULL DEFAULT '{}',
	budget_usd REAL NOT NULL DEFAULT 0,
	created_at INTEGER NOT NULL,
	UNIQUE (session_id, name)
);

CREATE TABLE schedules (
	id            TEXT PRIMARY KEY,
	template_id   TEXT NOT NULL UNIQUE REFERENCES templates(id) ON DELETE CASCADE,
	cron          TEXT NOT NULL,
	member_id     TEXT NOT NULL REFERENCES members(id),
	created_at    INTEGER NOT NULL,
	last_fired_at INTEGER
);
`,
	// v8: the run-to-run coordination mailbox. One row per message between
	// two runs the conflict radar put in file conflict. delivery_token is
	// the opaque run-scoped token that binds one delivered batch: it is
	// written together with delivered_at, handed to the reader, and
	// acknowledged as a unit by the next read, so a response lost between
	// the server and the agent redelivers the same batch instead of losing
	// it. An empty token means undelivered; a NULL acked_at means unread.
	`
CREATE TABLE run_messages (
	id             TEXT PRIMARY KEY,
	session_id     TEXT NOT NULL REFERENCES sessions(id),
	from_run       TEXT NOT NULL REFERENCES runs(id),
	to_run         TEXT NOT NULL REFERENCES runs(id),
	body           TEXT NOT NULL,
	delivery_token TEXT NOT NULL DEFAULT '',
	created_at     INTEGER NOT NULL,
	delivered_at   INTEGER,
	acked_at       INTEGER
);
CREATE INDEX idx_run_messages_inbox ON run_messages(to_run, acked_at, id);
`,
	// v9: first-class workspace environments and immutable per-member tool
	// snapshots. Legacy workspace columns remain for on-disk compatibility,
	// while environment is the sole runtime representation.
	`
ALTER TABLE workspaces ADD COLUMN environment TEXT NOT NULL DEFAULT '{}';
UPDATE workspaces
SET environment = json_object(
	'custom_image', image,
	'neutral_image', CASE WHEN image = '' THEN json('true') ELSE json('false') END,
	'variables', CASE WHEN json_valid(env) THEN json(env) ELSE json('{}') END,
	'setup_policy', json_object('script', setup_script)
);
ALTER TABLE runs ADD COLUMN tool_snapshot_id TEXT NOT NULL DEFAULT '';

CREATE TABLE tool_snapshots (
	id           TEXT PRIMARY KEY,
	workspace_id TEXT NOT NULL REFERENCES workspaces(id) ON DELETE CASCADE,
	member_id    TEXT NOT NULL REFERENCES members(id) ON DELETE CASCADE,
	digest       TEXT NOT NULL,
	manifest     TEXT NOT NULL,
	created_at   INTEGER NOT NULL,
	UNIQUE (workspace_id, member_id, digest)
);
CREATE INDEX idx_tool_snapshots_scope ON tool_snapshots(member_id, workspace_id, created_at);

CREATE TABLE tool_heads (
	member_id    TEXT NOT NULL REFERENCES members(id) ON DELETE CASCADE,
	workspace_id TEXT NOT NULL REFERENCES workspaces(id) ON DELETE CASCADE,
	snapshot_id  TEXT NOT NULL REFERENCES tool_snapshots(id),
	PRIMARY KEY (member_id, workspace_id)
);

CREATE TABLE pending_workspace_shells (
	id           TEXT PRIMARY KEY,
	workspace_id TEXT NOT NULL REFERENCES workspaces(id) ON DELETE CASCADE,
	member_id    TEXT NOT NULL REFERENCES members(id) ON DELETE CASCADE,
	snapshot_id  TEXT NOT NULL DEFAULT '',
	staging_id   TEXT NOT NULL DEFAULT '',
	created_at   INTEGER NOT NULL,
	updated_at   INTEGER NOT NULL
);
CREATE INDEX idx_pending_workspace_shells_scope
	ON pending_workspace_shells(member_id, workspace_id);
`,
	// v10: member-owned custom harness definitions, keyed by (member, name).
	// The definition column is an opaque JSON blob validated by callers.
	`
CREATE TABLE harness_definitions (
	member_id  TEXT NOT NULL REFERENCES members(id) ON DELETE CASCADE,
	name       TEXT NOT NULL,
	definition TEXT NOT NULL,
	created_at INTEGER NOT NULL,
	updated_at INTEGER NOT NULL,
	PRIMARY KEY (member_id, name)
);
`,
	// v11: runs gain reason, the last run.status reason (already sanitized
	// by the scheduler before persistence). Empty when the last transition
	// carried no reason.
	`
ALTER TABLE runs ADD COLUMN reason TEXT NOT NULL DEFAULT '';
`,
	// v12: the session layer is removed. Runs and everything that hung off
	// a session now hang off the workspace directly, and the workspace
	// absorbs the session's base branch and steer-others policy.
	//
	// Tables are rebuilt rather than altered because SQLite cannot drop a
	// column that carries a foreign key. The rebuild follows the v2
	// pattern - stage into a scratch table, drop, recreate under the
	// original name - because ALTER TABLE ... RENAME re-parses every other
	// table's schema, which fails while a referenced table is missing.
	// Deferred foreign keys hold the referencing tables together until the
	// migration commits.
	//
	// Collapse rules, chosen so nothing silently widens: the base branch
	// comes from the workspace's oldest session, the steer-others policy is
	// restrictive if any session was restrictive, merged budgets take the
	// tightest cap and drop any single session's admin override, and a
	// template name claimed by two sessions keeps the older definition
	// with its schedule remapped onto it.
	//
	// The events table is rebuilt here too. It is created by
	// internal/events.OpenSQLiteLog outside this ladder, but it lives in
	// the same file, and only this migration can still read the sessions
	// table it needs to rescope its rows. Keep eventsSchema in
	// internal/events/sqlitelog.go in step with the shape below.
	`
PRAGMA defer_foreign_keys = ON;

ALTER TABLE workspaces ADD COLUMN base_branch TEXT NOT NULL DEFAULT 'main';
ALTER TABLE workspaces ADD COLUMN steer_others TEXT NOT NULL DEFAULT '';
UPDATE workspaces SET base_branch = COALESCE((
	SELECT s.base_branch FROM sessions s
	WHERE s.workspace_id = workspaces.id AND s.base_branch <> ''
	ORDER BY s.created_at, s.id LIMIT 1
), 'main');
UPDATE workspaces SET steer_others = 'admins_only' WHERE EXISTS (
	SELECT 1 FROM sessions s
	WHERE s.workspace_id = workspaces.id AND s.steer_others = 'admins_only'
);

CREATE TABLE runs_migrate AS
	SELECT r.id, s.workspace_id, r.member_id, r.task, r.harness, r.mode, r.status,
	       r.reason, r.branch, r.worktree, r.protected, r.profile_snapshot_id,
	       r.tool_snapshot_id, r.created_at, r.started_at, r.finished_at
	FROM runs r JOIN sessions s ON s.id = r.session_id;
CREATE TABLE approvals_migrate AS
	SELECT a.id, s.workspace_id, a.run_id, a.source_id, a.action, a.detail,
	       a.decision, a.decided_by, a.created_at, a.decided_at
	FROM approvals a JOIN sessions s ON s.id = a.session_id;
CREATE TABLE run_costs_migrate AS
	SELECT c.run_id, s.workspace_id, c.member_id, c.input_tokens, c.output_tokens,
	       c.cost_usd, c.metered, c.recorded_at
	FROM run_costs c JOIN sessions s ON s.id = c.session_id;
-- Merging budgets must never widen one. The tightest cap wins, an admin
-- override on any single session is dropped rather than extended over the
-- whole workspace, and a warning threshold that ends up at or above the
-- surviving cap is cleared, because a warning that can only fire once
-- spending is already refused is noise. An admin re-grants the override
-- deliberately after the upgrade.
CREATE TABLE workspace_budgets_migrate AS
	SELECT s.workspace_id AS workspace_id,
	       COALESCE(MIN(NULLIF(b.limit_usd, 0)), 0) AS limit_usd,
	       CASE
	            WHEN COALESCE(MIN(NULLIF(b.warn_usd, 0)), 0)
	                 < COALESCE(MIN(NULLIF(b.limit_usd, 0)), 0)
	            THEN COALESCE(MIN(NULLIF(b.warn_usd, 0)), 0)
	            ELSE 0
	       END AS warn_usd,
	       0 AS override,
	       (SELECT b2.updated_by FROM session_budgets b2
	        JOIN sessions s2 ON s2.id = b2.session_id
	        WHERE s2.workspace_id = s.workspace_id
	        ORDER BY b2.updated_at DESC, b2.session_id DESC LIMIT 1) AS updated_by,
	       MAX(b.updated_at) AS updated_at
	FROM session_budgets b JOIN sessions s ON s.id = b.session_id
	GROUP BY s.workspace_id;
CREATE TABLE templates_migrate AS
	SELECT MIN(t.id) AS id, s.workspace_id AS workspace_id, t.name AS name,
	       t.task AS task, t.harness AS harness, t.mode AS mode, t.params AS params,
	       t.budget_usd AS budget_usd, t.created_at AS created_at
	FROM templates t JOIN sessions s ON s.id = t.session_id
	GROUP BY s.workspace_id, t.name;
-- Templates de-duplicate by (workspace, name), so a schedule may point at
-- a template ID that no longer exists. Remap it onto the survivor rather
-- than dropping it: a workspace must not silently stop running scheduled
-- work because of an upgrade. At most one schedule exists per template
-- and templates keep one row per name, so when two collapsed templates
-- both carried a schedule the oldest wins, matching the template rule.
CREATE TABLE schedules_migrate AS
	SELECT MIN(sc.id) AS id, keep.id AS template_id, sc.cron AS cron,
	       sc.member_id AS member_id, sc.created_at AS created_at,
	       sc.last_fired_at AS last_fired_at
	FROM schedules sc
	JOIN templates t ON t.id = sc.template_id
	JOIN sessions s ON s.id = t.session_id
	JOIN templates_migrate keep
	  ON keep.workspace_id = s.workspace_id AND keep.name = t.name
	GROUP BY keep.id;
CREATE TABLE run_messages_migrate AS
	SELECT m.id, s.workspace_id, m.from_run, m.to_run, m.body, m.delivery_token,
	       m.created_at, m.delivered_at, m.acked_at
	FROM run_messages m JOIN sessions s ON s.id = m.session_id;

-- The event log is created by internal/events.OpenSQLiteLog, not by this
-- ladder, so on a fresh database it does not exist yet. Creating it in the
-- old shape first makes the rebuild below uniform either way, and staging
-- it here is what lets it read the sessions table before that table goes.
CREATE TABLE IF NOT EXISTS events (
	seq        INTEGER PRIMARY KEY AUTOINCREMENT,
	id         TEXT NOT NULL UNIQUE,
	ts         INTEGER NOT NULL,
	session_id TEXT NOT NULL,
	run_id     TEXT NOT NULL,
	actor_id   TEXT NOT NULL,
	type       TEXT NOT NULL,
	payload    TEXT NOT NULL
);
-- The four session-scoped event type strings were renamed with the scope
-- they name. The decoder resolves a payload codec by exact type string, so
-- a row left under its old name is not merely mislabelled: reading it back
-- fails the whole page with "unknown event type".
CREATE TABLE events_migrate AS
	SELECT e.seq, e.id, e.ts, s.workspace_id, e.run_id, e.actor_id,
	       CASE e.type
	            WHEN 'session.presence' THEN 'workspace.presence'
	            WHEN 'session.approval' THEN 'workspace.approval'
	            WHEN 'session.timeline' THEN 'workspace.timeline'
	            WHEN 'session.budget'   THEN 'workspace.budget'
	            ELSE e.type
	       END AS type,
	       e.payload
	FROM events e JOIN sessions s ON s.id = e.session_id;

DROP TABLE schedules;
DROP TABLE run_messages;
DROP TABLE run_costs;
DROP TABLE session_budgets;
DROP TABLE approvals;
DROP TABLE templates;
DROP TABLE runs;
DROP TABLE sessions;

CREATE TABLE runs (
	id                  TEXT PRIMARY KEY,
	workspace_id        TEXT NOT NULL REFERENCES workspaces(id),
	member_id           TEXT NOT NULL REFERENCES members(id),
	task                TEXT NOT NULL,
	harness             TEXT NOT NULL,
	mode                TEXT NOT NULL,
	status              TEXT NOT NULL,
	reason              TEXT NOT NULL DEFAULT '',
	branch              TEXT NOT NULL,
	worktree            TEXT NOT NULL,
	protected           INTEGER NOT NULL DEFAULT 0,
	profile_snapshot_id TEXT NOT NULL DEFAULT '',
	tool_snapshot_id    TEXT NOT NULL DEFAULT '',
	created_at          INTEGER NOT NULL,
	started_at          INTEGER,
	finished_at         INTEGER
);
INSERT INTO runs SELECT * FROM runs_migrate;
CREATE INDEX idx_runs_workspace ON runs(workspace_id);
CREATE INDEX idx_runs_member ON runs(member_id);
CREATE INDEX idx_runs_status ON runs(status);

CREATE TABLE approvals (
	id           TEXT PRIMARY KEY,
	workspace_id TEXT NOT NULL REFERENCES workspaces(id),
	run_id       TEXT NOT NULL REFERENCES runs(id),
	source_id    TEXT NOT NULL DEFAULT '',
	action       TEXT NOT NULL,
	detail       TEXT NOT NULL DEFAULT '',
	decision     TEXT NOT NULL,
	decided_by   TEXT NOT NULL DEFAULT '',
	created_at   INTEGER NOT NULL,
	decided_at   INTEGER
);
INSERT INTO approvals SELECT * FROM approvals_migrate;
CREATE INDEX idx_approvals_workspace ON approvals(workspace_id, decision);
CREATE UNIQUE INDEX idx_approvals_source ON approvals(run_id, source_id) WHERE source_id <> '';

CREATE TABLE run_costs (
	run_id        TEXT PRIMARY KEY REFERENCES runs(id),
	workspace_id  TEXT NOT NULL REFERENCES workspaces(id) ON DELETE CASCADE,
	member_id     TEXT NOT NULL REFERENCES members(id),
	input_tokens  INTEGER NOT NULL DEFAULT 0,
	output_tokens INTEGER NOT NULL DEFAULT 0,
	cost_usd      REAL NOT NULL DEFAULT 0,
	metered       INTEGER NOT NULL DEFAULT 0,
	recorded_at   INTEGER NOT NULL
);
INSERT INTO run_costs SELECT * FROM run_costs_migrate;
CREATE INDEX idx_run_costs_workspace ON run_costs(workspace_id);
CREATE INDEX idx_run_costs_member ON run_costs(member_id);

CREATE TABLE workspace_budgets (
	workspace_id TEXT PRIMARY KEY REFERENCES workspaces(id),
	limit_usd    REAL NOT NULL,
	warn_usd     REAL NOT NULL DEFAULT 0,
	override     INTEGER NOT NULL DEFAULT 0,
	updated_by   TEXT NOT NULL DEFAULT '',
	updated_at   INTEGER NOT NULL
);
INSERT INTO workspace_budgets SELECT * FROM workspace_budgets_migrate;

CREATE TABLE templates (
	id           TEXT PRIMARY KEY,
	workspace_id TEXT NOT NULL REFERENCES workspaces(id),
	name         TEXT NOT NULL,
	task         TEXT NOT NULL,
	harness      TEXT NOT NULL,
	mode         TEXT NOT NULL,
	params       TEXT NOT NULL DEFAULT '{}',
	budget_usd   REAL NOT NULL DEFAULT 0,
	created_at   INTEGER NOT NULL,
	UNIQUE (workspace_id, name)
);
INSERT INTO templates SELECT * FROM templates_migrate;

CREATE TABLE schedules (
	id            TEXT PRIMARY KEY,
	template_id   TEXT NOT NULL UNIQUE REFERENCES templates(id) ON DELETE CASCADE,
	cron          TEXT NOT NULL,
	member_id     TEXT NOT NULL REFERENCES members(id),
	created_at    INTEGER NOT NULL,
	last_fired_at INTEGER
);
INSERT INTO schedules SELECT * FROM schedules_migrate;

CREATE TABLE run_messages (
	id             TEXT PRIMARY KEY,
	workspace_id   TEXT NOT NULL REFERENCES workspaces(id),
	from_run       TEXT NOT NULL REFERENCES runs(id),
	to_run         TEXT NOT NULL REFERENCES runs(id),
	body           TEXT NOT NULL,
	delivery_token TEXT NOT NULL DEFAULT '',
	created_at     INTEGER NOT NULL,
	delivered_at   INTEGER,
	acked_at       INTEGER
);
INSERT INTO run_messages SELECT * FROM run_messages_migrate;
CREATE INDEX idx_run_messages_inbox ON run_messages(to_run, acked_at, id);

DROP TABLE events;
CREATE TABLE events (
	seq          INTEGER PRIMARY KEY AUTOINCREMENT,
	id           TEXT NOT NULL UNIQUE,
	ts           INTEGER NOT NULL,
	workspace_id TEXT NOT NULL,
	run_id       TEXT NOT NULL,
	actor_id     TEXT NOT NULL,
	type         TEXT NOT NULL,
	payload      TEXT NOT NULL
);
INSERT INTO events SELECT * FROM events_migrate;
CREATE INDEX idx_events_workspace_seq ON events (workspace_id, seq);

DROP TABLE runs_migrate;
DROP TABLE approvals_migrate;
DROP TABLE run_costs_migrate;
DROP TABLE workspace_budgets_migrate;
DROP TABLE templates_migrate;
DROP TABLE schedules_migrate;
DROP TABLE run_messages_migrate;
DROP TABLE events_migrate;
`,
	// v13: versioned workspace environment definitions. The definition
	// column is the JSON-encoded environment definition; the version,
	// status, failure_detail, and timestamp columns are authoritative for
	// the fields they mirror. The partial unique index enforces the
	// one-active-version-per-workspace invariant in the schema itself.
	`
CREATE TABLE environment_definitions (
	workspace_id   TEXT NOT NULL REFERENCES workspaces(id) ON DELETE CASCADE,
	version        INTEGER NOT NULL,
	definition     TEXT NOT NULL,
	status         TEXT NOT NULL,
	failure_detail TEXT NOT NULL DEFAULT '',
	created_at     INTEGER NOT NULL,
	updated_at     INTEGER NOT NULL,
	PRIMARY KEY (workspace_id, version)
);
CREATE UNIQUE INDEX idx_environment_definitions_active
	ON environment_definitions(workspace_id) WHERE status = 'active';
`,
	// v14: the server's own update state. One row, id 1: at most one
	// pending self-update (a second request replaces it) plus the outcome
	// of the last attempt, so both survive the restart the update causes.
	`
CREATE TABLE server_update_state (
	id                   INTEGER PRIMARY KEY CHECK (id = 1),
	pending_version      TEXT NOT NULL DEFAULT '',
	pending_requested_by TEXT NOT NULL DEFAULT '',
	pending_requested_at INTEGER NOT NULL DEFAULT 0,
	last_version         TEXT NOT NULL DEFAULT '',
	last_outcome         TEXT NOT NULL DEFAULT '',
	last_detail          TEXT NOT NULL DEFAULT '',
	last_at              INTEGER NOT NULL DEFAULT 0
);
`,
	// v15: one persistent home per member supersedes workspace tool
	// snapshots and pending workspace shells. tool_heads references
	// tool_snapshots, so the child table drops first: DROP TABLE runs an
	// implicit DELETE and the FK would otherwise reject the parent drop.
	`
DROP TABLE tool_heads;
DROP TABLE pending_workspace_shells;
DROP TABLE tool_snapshots;
ALTER TABLE runs DROP COLUMN tool_snapshot_id;
CREATE TABLE member_terminals (
	member_id    TEXT PRIMARY KEY,
	container_id TEXT NOT NULL,
	image        TEXT NOT NULL,
	started_at   INTEGER NOT NULL
);
`,
	// v16: runs gain the latest title reported by the agent's terminal.
	`
ALTER TABLE runs ADD COLUMN title TEXT NOT NULL DEFAULT '';
`,
	// v17: published run commit metadata. The SHA is empty until the first
	// branch publication; the timestamp remains nullable for that state.
	`
ALTER TABLE runs ADD COLUMN last_commit TEXT NOT NULL DEFAULT '';
ALTER TABLE runs ADD COLUMN last_commit_at INTEGER;
`,
	// v18: the harness conversation ID pinned at launch, so a relaunch
	// resumes the interrupted run's own conversation by name. Empty on
	// every existing row: those relaunch with the old best-effort flag.
	`
ALTER TABLE runs ADD COLUMN harness_session_id TEXT NOT NULL DEFAULT '';
`,
	// v19: workspace environments retain only variables and setup policy.
	// Backfill rows that still rely on the legacy columns before dropping
	// those columns and the obsolete environment definition table.
	`
UPDATE workspaces
SET environment = json_object(
	'variables', CASE
		WHEN json_valid(env) AND json_type(env) = 'object' THEN json(env)
		ELSE json('{}')
	END,
	'setup_policy', json_object('script', setup_script)
)
WHERE environment IN ('', '{}');
DROP TABLE environment_definitions;
ALTER TABLE workspaces DROP COLUMN image;
ALTER TABLE workspaces DROP COLUMN env;
ALTER TABLE workspaces DROP COLUMN setup_script;
`,
	// v20: saved per-member environment image references.
	`
ALTER TABLE members ADD COLUMN image TEXT NOT NULL DEFAULT '';
`,
	// v21: opt-in member account sharing. Runs retain their authenticated
	// owner in member_id and separately pin the environment/vendor account
	// they used. Existing rows fall back to member_id in domain.Run.
	`
ALTER TABLE runs ADD COLUMN account_member_id TEXT REFERENCES members(id);
UPDATE runs SET account_member_id = member_id;
CREATE TABLE account_shares (
	owner_member_id   TEXT NOT NULL REFERENCES members(id) ON DELETE CASCADE,
	grantee_member_id TEXT NOT NULL REFERENCES members(id) ON DELETE CASCADE,
	created_at        INTEGER NOT NULL,
	PRIMARY KEY (owner_member_id, grantee_member_id),
	CHECK (owner_member_id <> grantee_member_id)
);
CREATE INDEX idx_account_shares_grantee ON account_shares(grantee_member_id);
`,
	// v22: per-member git identity, and the set of members other than the
	// owner who steered a run - the co-authors its commits credit.
	`
ALTER TABLE members ADD COLUMN git_name TEXT NOT NULL DEFAULT '';
ALTER TABLE members ADD COLUMN git_email TEXT NOT NULL DEFAULT '';
CREATE TABLE run_steerers (
	run_id    TEXT NOT NULL REFERENCES runs(id) ON DELETE CASCADE,
	member_id TEXT NOT NULL REFERENCES members(id) ON DELETE CASCADE,
	PRIMARY KEY (run_id, member_id)
);
`,
	// v23: the upstream git URL a workspace's run checkouts push to.
	`
ALTER TABLE workspaces ADD COLUMN origin TEXT NOT NULL DEFAULT '';
`,
	// v24: index per-workspace cost history for filtering and detailed
	// listing.
	`
CREATE INDEX idx_run_costs_workspace_recorded
	ON run_costs(workspace_id, recorded_at, run_id);
`,
	// v25: one optional upstream mirror configuration per workspace. Private
	// key material is operator-managed and intentionally never persisted.
	`
CREATE TABLE workspace_mirrors (
	workspace_id     TEXT PRIMARY KEY REFERENCES workspaces(id) ON DELETE CASCADE,
	source_url       TEXT NOT NULL,
	source_identity  TEXT NOT NULL,
	branch           TEXT NOT NULL,
	auth             TEXT NOT NULL,
	generation       INTEGER NOT NULL,
	status           TEXT NOT NULL,
	observed_commit  TEXT NOT NULL DEFAULT '',
	accepted_commit  TEXT NOT NULL DEFAULT '',
	key_fingerprint  TEXT NOT NULL DEFAULT '',
	last_error       TEXT NOT NULL DEFAULT '',
	created_at       INTEGER NOT NULL,
	updated_at       INTEGER NOT NULL,
	last_attempt_at  INTEGER,
	last_success_at  INTEGER
);
`,
	// v26: durable provenance for the base used by each run. Text fields are
	// empty for rows created before provenance tracking; the nullable
	// timestamp preserves the domain zero time for those rows.
	`
ALTER TABLE runs ADD COLUMN base_commit TEXT NOT NULL DEFAULT '';
ALTER TABLE runs ADD COLUMN base_branch TEXT NOT NULL DEFAULT '';
ALTER TABLE runs ADD COLUMN base_source TEXT NOT NULL DEFAULT '';
ALTER TABLE runs ADD COLUMN base_checked_at INTEGER;
`,
	// v27: durable run-room messages. Bodies and attachments remain bounded
	// by the collaboration service; this table stores their authoritative
	// state, idempotency identity, and immutable actor display snapshot.
	`
CREATE TABLE room_messages (
	id                 TEXT PRIMARY KEY,
	workspace_id       TEXT NOT NULL REFERENCES workspaces(id) ON DELETE CASCADE,
	run_id             TEXT NOT NULL REFERENCES runs(id) ON DELETE CASCADE,
	actor_id           TEXT NOT NULL,
	actor_display_name TEXT NOT NULL,
	kind               TEXT NOT NULL CHECK (kind IN ('comment', 'steer_request', 'question', 'reply', 'system')),
	body               TEXT NOT NULL,
	attachments        TEXT NOT NULL DEFAULT '[]',
	anchor             TEXT,
	correlation_id     TEXT NOT NULL DEFAULT '',
	idempotency_key    TEXT NOT NULL,
	state              TEXT NOT NULL CHECK (state IN ('queued', 'sent', 'not_sent', 'uncertain', 'denied', 'cancelled')),
	deliver_after      INTEGER,
	decided_by         TEXT NOT NULL DEFAULT '',
	decided_at         INTEGER,
	delivered_at       INTEGER,
	failure            TEXT,
	created_at         INTEGER NOT NULL,
	updated_at         INTEGER NOT NULL,
	UNIQUE (actor_id, run_id, idempotency_key)
);
CREATE INDEX idx_room_messages_scope
	ON room_messages(workspace_id, run_id, created_at DESC, id DESC);
CREATE INDEX idx_room_messages_state
	ON room_messages(workspace_id, run_id, state, created_at DESC, id DESC);
CREATE INDEX idx_room_messages_correlation
	ON room_messages(workspace_id, correlation_id, created_at DESC)
	WHERE correlation_id <> '';
`,
	// v28: durable evidence packets and handoff publication state. Evidence
	// metadata points at retained objects but never stores their contents or
	// host paths. Handoff rows are an outbox so publication can resume after
	// a restart without recapturing evidence.
	`
CREATE TABLE evidence_packets (
	id                       TEXT PRIMARY KEY,
	workspace_id             TEXT NOT NULL REFERENCES workspaces(id) ON DELETE CASCADE,
	run_id                   TEXT NOT NULL REFERENCES runs(id) ON DELETE CASCADE,
	origin_kind              TEXT NOT NULL DEFAULT 'human' CHECK (origin_kind IN ('human', 'run', 'server')),
	origin_id                TEXT NOT NULL DEFAULT '',
	owner_id                 TEXT NOT NULL DEFAULT '',
	creator_id               TEXT NOT NULL DEFAULT '',
	publication_owner        TEXT NOT NULL DEFAULT 'generic' CHECK (publication_owner IN ('generic', 'coord_report')),
	trigger                  TEXT NOT NULL CHECK (trigger IN ('finish', 'handoff', 'report')),
	objective                TEXT NOT NULL,
	captured_at              INTEGER NOT NULL,
	expires_at               INTEGER,
	availability             TEXT NOT NULL DEFAULT 'available' CHECK (availability IN ('available', 'expired')),
	expired_at               INTEGER,
	event_boundary           INTEGER NOT NULL DEFAULT 0,
	base_revision            TEXT NOT NULL DEFAULT '',
	retained_revision        TEXT NOT NULL DEFAULT '',
	changed_files            TEXT NOT NULL DEFAULT '[]',
	sources                  TEXT NOT NULL DEFAULT '[]',
	related_room_message_ids TEXT NOT NULL DEFAULT '[]',
	unresolved_facts         TEXT NOT NULL DEFAULT '[]',
	next_action              TEXT NOT NULL DEFAULT '',
	provenance               TEXT NOT NULL DEFAULT '',
	idempotency_key          TEXT NOT NULL,
	created_at               INTEGER NOT NULL,
	updated_at               INTEGER NOT NULL,
	UNIQUE (origin_kind, origin_id, run_id, idempotency_key)
);
CREATE INDEX idx_evidence_packets_scope
	ON evidence_packets(workspace_id, run_id, captured_at DESC, id DESC);
CREATE INDEX idx_evidence_packets_trigger
	ON evidence_packets(workspace_id, trigger, captured_at DESC, id DESC);
CREATE INDEX idx_evidence_packets_expiry
	ON evidence_packets(availability, expires_at, id);
CREATE TABLE evidence_publications (
	packet_id       TEXT PRIMARY KEY REFERENCES evidence_packets(id) ON DELETE CASCADE,
	event_id        TEXT NOT NULL UNIQUE,
	attempts        INTEGER NOT NULL DEFAULT 0,
	next_attempt_at INTEGER NOT NULL,
	last_error      TEXT NOT NULL DEFAULT '',
	published_at    INTEGER,
	created_at      INTEGER NOT NULL,
	updated_at      INTEGER NOT NULL
);
CREATE INDEX idx_evidence_publications_pending
	ON evidence_publications(published_at, next_attempt_at, created_at, packet_id);
CREATE TABLE evidence_staging (
	id             TEXT PRIMARY KEY,
	workspace_id   TEXT NOT NULL REFERENCES workspaces(id) ON DELETE CASCADE,
	run_id         TEXT NOT NULL REFERENCES runs(id) ON DELETE CASCADE,
	origin_kind    TEXT NOT NULL DEFAULT 'human' CHECK (origin_kind IN ('human', 'run', 'server')),
	origin_id      TEXT NOT NULL DEFAULT '',
	creator_id     TEXT NOT NULL DEFAULT '',
	idempotency_key TEXT NOT NULL,
	expires_at     INTEGER NOT NULL,
	created_at     INTEGER NOT NULL
);
CREATE INDEX idx_evidence_staging_expiry
	ON evidence_staging(expires_at, created_at, id);

CREATE TABLE handoff_outbox (
	id                 TEXT PRIMARY KEY,
	workspace_id       TEXT NOT NULL REFERENCES workspaces(id) ON DELETE CASCADE,
	run_id             TEXT NOT NULL REFERENCES runs(id) ON DELETE CASCADE,
	actor_id           TEXT NOT NULL,
	from_member_id     TEXT NOT NULL,
	to_member_id       TEXT NOT NULL,
	evidence_packet_id TEXT NOT NULL DEFAULT '',
	evidence_state     TEXT NOT NULL CHECK (evidence_state IN ('pending', 'available', 'unavailable')),
	publication_state  TEXT NOT NULL CHECK (publication_state IN ('pending', 'published')),
	timeline_state     TEXT NOT NULL DEFAULT 'pending' CHECK (timeline_state IN ('pending', 'published')),
	coauthor_state     TEXT NOT NULL DEFAULT 'pending' CHECK (coauthor_state IN ('pending', 'published')),
	created_at         INTEGER NOT NULL,
	updated_at         INTEGER NOT NULL,
	published_at       INTEGER
);
CREATE INDEX idx_handoff_outbox_pending ON handoff_outbox(publication_state, created_at);
CREATE INDEX idx_handoff_outbox_phases
	ON handoff_outbox(timeline_state, coauthor_state, evidence_state, publication_state, created_at);
`,
	// v29: coordination metadata, durable one-report reservations, and
	// persisted peer accounting. Existing mailbox rows retain ordinary
	// message defaults and no idempotency key.
	`
ALTER TABLE run_messages ADD COLUMN kind TEXT NOT NULL DEFAULT 'message'
CHECK (kind IN ('message', 'question', 'reply'));
ALTER TABLE run_messages ADD COLUMN correlation_id TEXT NOT NULL DEFAULT '';
ALTER TABLE run_messages ADD COLUMN idempotency_key TEXT NOT NULL DEFAULT '';
CREATE UNIQUE INDEX idx_run_messages_idempotency
	ON run_messages(from_run, idempotency_key)
	WHERE idempotency_key <> '';
CREATE INDEX idx_run_messages_correlation
	ON run_messages(correlation_id, created_at)
	WHERE correlation_id <> '';

CREATE TABLE coord_peers (
	from_run   TEXT NOT NULL REFERENCES runs(id) ON DELETE CASCADE,
	to_run     TEXT NOT NULL REFERENCES runs(id) ON DELETE CASCADE,
	created_at INTEGER NOT NULL,
	PRIMARY KEY (from_run, to_run),
	CHECK (from_run <> to_run)
);
CREATE INDEX idx_coord_peers_from ON coord_peers(from_run, created_at, to_run);

CREATE TABLE coord_reports (
	id              TEXT PRIMARY KEY,
	workspace_id    TEXT NOT NULL REFERENCES workspaces(id) ON DELETE CASCADE,
	run_id          TEXT NOT NULL REFERENCES runs(id) ON DELETE CASCADE,
	outcome         TEXT NOT NULL CHECK (outcome IN ('success', 'failure', 'blocked')),
	summary         TEXT NOT NULL,
	next_action     TEXT NOT NULL DEFAULT '',
	evidence_refs   TEXT NOT NULL DEFAULT '[]',
	input_evidence_refs TEXT NOT NULL DEFAULT '[]',
	idempotency_key TEXT NOT NULL,
	state           TEXT NOT NULL DEFAULT 'pending' CHECK (state IN ('pending', 'finalized')),
	created_at      INTEGER NOT NULL,
	finalized_at    INTEGER,
	published_at    INTEGER,
	UNIQUE (run_id),
	UNIQUE (run_id, idempotency_key)
);
CREATE INDEX idx_coord_reports_run
	ON coord_reports(workspace_id, run_id, created_at DESC, id DESC);
CREATE TABLE coord_report_publications (
	report_id         TEXT PRIMARY KEY REFERENCES coord_reports(id) ON DELETE CASCADE,
	event_id          TEXT NOT NULL UNIQUE,
	publication_state TEXT NOT NULL DEFAULT 'pending' CHECK (publication_state IN ('pending', 'published')),
	attempts          INTEGER NOT NULL DEFAULT 0,
	next_attempt_at   INTEGER NOT NULL DEFAULT 0,
	last_error        TEXT NOT NULL DEFAULT '',
	quarantined_at    INTEGER,
	quarantine_error  TEXT NOT NULL DEFAULT '',
	created_at        INTEGER NOT NULL,
	published_at      INTEGER
);
CREATE INDEX idx_coord_report_publications_due
	ON coord_report_publications(publication_state, quarantined_at, next_attempt_at, created_at, report_id);

CREATE TABLE coord_audit_publications (
	message_id        TEXT PRIMARY KEY,
	event_id          TEXT NOT NULL UNIQUE,
	workspace_id      TEXT NOT NULL,
	from_run          TEXT NOT NULL,
	to_run            TEXT NOT NULL,
	body              TEXT NOT NULL,
	publication_state TEXT NOT NULL DEFAULT 'pending' CHECK (publication_state IN ('pending', 'published')),
	attempts          INTEGER NOT NULL DEFAULT 0,
	next_attempt_at   INTEGER NOT NULL DEFAULT 0,
	last_error        TEXT NOT NULL DEFAULT '',
	quarantined_at    INTEGER,
	quarantine_error  TEXT NOT NULL DEFAULT '',
	created_at        INTEGER NOT NULL,
	published_at      INTEGER
);
CREATE INDEX idx_coord_audit_publications_due
	ON coord_audit_publications(publication_state, quarantined_at, next_attempt_at, created_at, message_id);

-- Published rows are only an event-log reconciliation cache. Pending and
-- quarantined rows retain their immutable projections until an operator can
-- inspect or retry them, even after mailbox/run retirement.
DELETE FROM coord_audit_publications
WHERE publication_state = 'published'
  AND NOT EXISTS (SELECT 1 FROM run_messages WHERE run_messages.id = coord_audit_publications.message_id);

UPDATE coord_reports SET published_at = NULL WHERE state = 'finalized';
INSERT OR IGNORE INTO coord_report_publications (report_id, event_id, publication_state, created_at, published_at)
	SELECT id, 'coord-report:' || id, 'pending', COALESCE(finalized_at, created_at), NULL
	FROM coord_reports
	WHERE state = 'finalized';
`,
	// v30: fold a deleted run's cost into its workspace and member instead
	// of losing it. run_costs.run_id is PRIMARY KEY REFERENCES runs(id), so
	// its row cannot outlive the run; one run_cost_deletions row per
	// (workspace, member) accumulates what DeleteRun folds in, and the cost
	// summaries add it back so counted spend and budget admission cannot
	// change just because a run was deleted. member_id carries no foreign
	// key: this is history keyed by id, and it must survive the member
	// being removed (see store.DeleteMember).
	`
CREATE TABLE run_cost_deletions (
	workspace_id  TEXT NOT NULL REFERENCES workspaces(id) ON DELETE CASCADE,
	member_id     TEXT NOT NULL,
	runs          INTEGER NOT NULL DEFAULT 0,
	metered       INTEGER NOT NULL DEFAULT 0,
	unmetered     INTEGER NOT NULL DEFAULT 0,
	input_tokens  INTEGER NOT NULL DEFAULT 0,
	output_tokens INTEGER NOT NULL DEFAULT 0,
	cost_usd      REAL NOT NULL DEFAULT 0,
	PRIMARY KEY (workspace_id, member_id)
);
`,
	// v31: archived_at hides a finished run from the board; its data is
	// kept. Nullable with no default, so existing rows read as not
	// archived.
	`
ALTER TABLE runs ADD COLUMN archived_at INTEGER;
`,
	// v32: durable integration candidate aggregates. Candidate rows are
	// deliberately independent of runs (and therefore source-run deletion);
	// payload carries the aggregate's protocol JSON while the immutable
	// envelope columns support idempotency and CAS updates.
	`
CREATE TABLE integration_candidates (
	id              TEXT PRIMARY KEY,
	workspace_id    TEXT NOT NULL,
	actor_key       TEXT NOT NULL,
	idempotency_key TEXT NOT NULL,
	digest          TEXT NOT NULL,
	state           TEXT NOT NULL,
	version         INTEGER NOT NULL CHECK (version > 0),
	payload         TEXT NOT NULL,
	created_at      INTEGER NOT NULL,
	expires_at      INTEGER NOT NULL
);
CREATE UNIQUE INDEX idx_integration_candidates_key
	ON integration_candidates(workspace_id, actor_key, idempotency_key);
CREATE INDEX idx_integration_candidates_workspace
	ON integration_candidates(workspace_id, created_at DESC, id DESC);
CREATE INDEX idx_integration_candidates_cleanup
	ON integration_candidates(state, expires_at, created_at, id);
`,
	// v33: durable missions, immutable task specifications, fenced attempts,
	// exact-version submissions, and acceptance records. Mission state is
	// deliberately separate from Store so compatibility stores can opt in.
	`
CREATE TABLE missions (
	id                        TEXT PRIMARY KEY,
	workspace_id              TEXT NOT NULL REFERENCES workspaces(id) ON DELETE CASCADE,
	objective                 TEXT NOT NULL,
	accountable_human_id      TEXT NOT NULL REFERENCES members(id),
	integrator_account_member_id TEXT NOT NULL DEFAULT '',
	integrator_harness        TEXT NOT NULL DEFAULT '',
	integrator_mode           TEXT NOT NULL DEFAULT 'headless',
	execution_choices         TEXT NOT NULL DEFAULT '[]',
	max_concurrent_attempts   INTEGER NOT NULL CHECK (max_concurrent_attempts > 0),
	max_total_attempts        INTEGER NOT NULL CHECK (max_total_attempts > 0),
	current_integrator_run_id TEXT,
	integrator_generation     INTEGER NOT NULL DEFAULT 1,
	accepted_set_version      INTEGER NOT NULL DEFAULT 0,
	idempotency_key           TEXT NOT NULL,
	created_at                INTEGER NOT NULL,
	updated_at                INTEGER NOT NULL,
	CHECK (json_valid(execution_choices)),
	UNIQUE (workspace_id, idempotency_key)
);
CREATE INDEX idx_missions_workspace ON missions(workspace_id, created_at, id);

CREATE TABLE mission_tasks (
	id               TEXT PRIMARY KEY,
	mission_id       TEXT NOT NULL REFERENCES missions(id) ON DELETE CASCADE,
	current_revision INTEGER NOT NULL DEFAULT 1 CHECK (current_revision > 0),
	abandoned_at     INTEGER,
	created_at       INTEGER NOT NULL,
	updated_at       INTEGER NOT NULL
);
CREATE INDEX idx_mission_tasks_mission ON mission_tasks(mission_id, created_at, id);

CREATE TABLE mission_task_revisions (
	task_id               TEXT NOT NULL REFERENCES mission_tasks(id) ON DELETE CASCADE,
	revision              INTEGER NOT NULL CHECK (revision > 0),
	title                 TEXT NOT NULL,
	objective             TEXT NOT NULL,
	scope                 TEXT NOT NULL DEFAULT '{}',
	evidence_requirements TEXT NOT NULL DEFAULT '[]',
	status                TEXT NOT NULL CHECK (status IN ('proposed', 'accepted', 'superseded', 'abandoned')),
	proposed_by_run_id    TEXT NOT NULL DEFAULT '',
	supersedes_revision   INTEGER NOT NULL DEFAULT 0,
	created_at            INTEGER NOT NULL,
	accepted_at           INTEGER,
	PRIMARY KEY (task_id, revision),
	CHECK (json_valid(scope)),
	CHECK (json_valid(evidence_requirements))
);
CREATE INDEX idx_mission_task_revisions_status
	ON mission_task_revisions(task_id, status, revision DESC);

CREATE TABLE mission_task_dependencies (
	task_id             TEXT NOT NULL REFERENCES mission_tasks(id) ON DELETE CASCADE,
	task_revision       INTEGER NOT NULL,
	depends_on_task_id  TEXT NOT NULL REFERENCES mission_tasks(id) ON DELETE CASCADE,
	depends_on_revision INTEGER NOT NULL CHECK (depends_on_revision > 0),
	output_ref          TEXT NOT NULL DEFAULT '',
	created_at          INTEGER NOT NULL,
	PRIMARY KEY (task_id, task_revision, depends_on_task_id, depends_on_revision),
	CHECK (task_id <> depends_on_task_id),
	FOREIGN KEY (task_id, task_revision)
		REFERENCES mission_task_revisions(task_id, revision) ON DELETE CASCADE
);
CREATE INDEX idx_mission_task_dependencies_source
	ON mission_task_dependencies(depends_on_task_id, depends_on_revision);

CREATE TABLE mission_attempts (
	id                    TEXT PRIMARY KEY,
	mission_id            TEXT NOT NULL REFERENCES missions(id) ON DELETE CASCADE,
	task_id               TEXT NOT NULL REFERENCES mission_tasks(id) ON DELETE CASCADE,
	task_revision         INTEGER NOT NULL,
	number                INTEGER NOT NULL CHECK (number > 0),
	dispatch_key          TEXT NOT NULL,
	harness               TEXT NOT NULL DEFAULT '',
	mode                  TEXT NOT NULL DEFAULT 'headless',
	state                 TEXT NOT NULL CHECK (state IN ('reserved', 'launching', 'running', 'unknown', 'submitted', 'completed', 'failed', 'cancelled', 'superseded', 'abandoned')),
	run_id                TEXT,
	actor_run_id          TEXT NOT NULL DEFAULT '',
	authorizing_human_id  TEXT NOT NULL DEFAULT '',
	run_owner_id          TEXT NOT NULL DEFAULT '',
	account_owner_id      TEXT NOT NULL DEFAULT '',
	authority_generation  INTEGER NOT NULL DEFAULT 0,
	integrator_generation INTEGER NOT NULL DEFAULT 0,
	created_at            INTEGER NOT NULL,
	reserved_at           INTEGER NOT NULL,
	started_at            INTEGER,
	finished_at           INTEGER,
	UNIQUE (mission_id, dispatch_key),
	FOREIGN KEY (task_id, task_revision)
		REFERENCES mission_task_revisions(task_id, revision)
);
CREATE INDEX idx_mission_attempts_active
	ON mission_attempts(mission_id, state, created_at, id);
CREATE INDEX idx_mission_attempts_task
	ON mission_attempts(task_id, number DESC, created_at DESC);

CREATE TABLE mission_submissions (
	id                    TEXT PRIMARY KEY,
	mission_id            TEXT NOT NULL REFERENCES missions(id) ON DELETE CASCADE,
	task_id               TEXT NOT NULL REFERENCES mission_tasks(id) ON DELETE CASCADE,
	task_revision         INTEGER NOT NULL,
	attempt_id            TEXT NOT NULL REFERENCES mission_attempts(id) ON DELETE CASCADE,
	workspace_id          TEXT NOT NULL REFERENCES workspaces(id),
	run_id                TEXT NOT NULL REFERENCES runs(id),
	evidence_ref          TEXT NOT NULL,
	retained_revision     TEXT NOT NULL,
	evidence               TEXT NOT NULL DEFAULT '[]',
	state                 TEXT NOT NULL CHECK (state IN ('proposed', 'accepted', 'rejected', 'superseded', 'abandoned')),
	proposed_by_run_id    TEXT NOT NULL,
	integrator_generation INTEGER NOT NULL,
	created_at            INTEGER NOT NULL,
	decided_at            INTEGER,
	decision_by_run_id    TEXT NOT NULL DEFAULT '',
	FOREIGN KEY (task_id, task_revision)
		REFERENCES mission_task_revisions(task_id, revision),
	UNIQUE (attempt_id)
);
CREATE INDEX idx_mission_submissions_task
	ON mission_submissions(task_id, task_revision, state, created_at DESC);

CREATE TABLE mission_acceptances (
	submission_id          TEXT PRIMARY KEY REFERENCES mission_submissions(id),
	mission_id             TEXT NOT NULL REFERENCES missions(id) ON DELETE CASCADE,
	task_id                TEXT NOT NULL REFERENCES mission_tasks(id) ON DELETE CASCADE,
	task_revision          INTEGER NOT NULL,
	accepted_set_version   INTEGER NOT NULL,
	integrator_generation  INTEGER NOT NULL,
	accepted_by_run_id     TEXT NOT NULL,
	accepted_at            INTEGER NOT NULL,
	FOREIGN KEY (task_id, task_revision)
		REFERENCES mission_task_revisions(task_id, revision),
	UNIQUE (mission_id, accepted_set_version),
	UNIQUE (task_id, task_revision)
);
CREATE INDEX idx_mission_acceptances_mission
	ON mission_acceptances(mission_id, accepted_set_version);

CREATE TABLE mission_worker_takeovers (
	worker_run_id TEXT PRIMARY KEY,
	mission_id    TEXT NOT NULL REFERENCES missions(id) ON DELETE CASCADE,
	task_id       TEXT NOT NULL REFERENCES mission_tasks(id) ON DELETE CASCADE,
	attempt_id    TEXT NOT NULL REFERENCES mission_attempts(id) ON DELETE CASCADE,
	member_id     TEXT NOT NULL,
	active        INTEGER NOT NULL CHECK (active IN (0, 1)),
	generation    INTEGER NOT NULL DEFAULT 1,
	updated_at    INTEGER NOT NULL
);
CREATE INDEX idx_mission_worker_takeovers_mission
	ON mission_worker_takeovers(mission_id, active, updated_at);
CREATE TABLE mission_control_changes (
	mission_id          TEXT PRIMARY KEY REFERENCES missions(id) ON DELETE CASCADE,
	generation          INTEGER NOT NULL DEFAULT 0,
	published_generation INTEGER NOT NULL DEFAULT 0
);
CREATE TABLE mission_integrator_replacements (
	mission_id       TEXT NOT NULL REFERENCES missions(id) ON DELETE CASCADE,
	idempotency_key  TEXT NOT NULL,
	account_member_id TEXT NOT NULL,
	harness           TEXT NOT NULL,
	mode              TEXT NOT NULL,
	generation       INTEGER NOT NULL,
	run_id           TEXT NOT NULL DEFAULT '',
	created_at       INTEGER NOT NULL,
	PRIMARY KEY (mission_id, idempotency_key)
);
CREATE TABLE mission_create_receipts (
	workspace_id        TEXT NOT NULL REFERENCES workspaces(id) ON DELETE CASCADE,
	idempotency_key     TEXT NOT NULL,
	mission_id          TEXT NOT NULL UNIQUE REFERENCES missions(id) ON DELETE CASCADE,
	objective           TEXT NOT NULL,
	accountable_human_id TEXT NOT NULL,
	integrator_account_member_id TEXT NOT NULL,
	integrator_harness  TEXT NOT NULL,
	integrator_mode     TEXT NOT NULL,
	execution_choices   TEXT NOT NULL,
	max_concurrent_attempts INTEGER NOT NULL,
	max_total_attempts  INTEGER NOT NULL,
	created_at          INTEGER NOT NULL,
	PRIMARY KEY (workspace_id, idempotency_key)
);
CREATE INDEX idx_mission_integrator_replacements_mission
	ON mission_integrator_replacements(mission_id, generation);
`,
	`
CREATE TABLE mission_mutation_receipts (
	mission_id       TEXT NOT NULL REFERENCES missions(id) ON DELETE CASCADE,
	operation        TEXT NOT NULL,
	idempotency_key  TEXT NOT NULL,
	payload          TEXT NOT NULL,
	result_id        TEXT NOT NULL DEFAULT '',
	result_revision  INTEGER NOT NULL DEFAULT 0,
	created_at       INTEGER NOT NULL,
	PRIMARY KEY (mission_id, operation, idempotency_key)
);
CREATE INDEX idx_mission_mutation_receipts_result
	ON mission_mutation_receipts(result_id);
`,
	`
ALTER TABLE mission_submissions ADD COLUMN scope_violations TEXT NOT NULL DEFAULT '[]';
ALTER TABLE mission_acceptances ADD COLUMN scope_disposition TEXT NOT NULL DEFAULT '';
`,
	`
ALTER TABLE missions ADD COLUMN integrator_authorizing_human_id TEXT NOT NULL DEFAULT '';
ALTER TABLE missions ADD COLUMN integrator_run_owner_id TEXT NOT NULL DEFAULT '';
ALTER TABLE mission_integrator_replacements ADD COLUMN authorizing_human_id TEXT NOT NULL DEFAULT '';
ALTER TABLE mission_integrator_replacements ADD COLUMN run_owner_id TEXT NOT NULL DEFAULT '';
`,
	`
ALTER TABLE mission_attempts ADD COLUMN cancel_requested_at INTEGER;
ALTER TABLE mission_attempts ADD COLUMN cancellation_actor_run_id TEXT NOT NULL DEFAULT '';
ALTER TABLE mission_attempts ADD COLUMN cancellation_generation INTEGER NOT NULL DEFAULT 0;
ALTER TABLE mission_attempts ADD COLUMN last_error TEXT NOT NULL DEFAULT '';
`,
	`
ALTER TABLE mission_create_receipts ADD COLUMN initial_run_id TEXT NOT NULL DEFAULT '';
`,
	`
ALTER TABLE missions ADD COLUMN phase TEXT NOT NULL DEFAULT 'active'
	CHECK (phase IN ('planning', 'clarified', 'plan_review', 'active', 'amendment_review', 'rejected'));
ALTER TABLE missions ADD COLUMN plan_version INTEGER NOT NULL DEFAULT 0;

ALTER TABLE mission_task_revisions ADD COLUMN material INTEGER NOT NULL DEFAULT 0;
ALTER TABLE mission_task_revisions ADD COLUMN accepted_by_member_id TEXT NOT NULL DEFAULT '';
ALTER TABLE mission_task_revisions ADD COLUMN accepted_by_run_id TEXT NOT NULL DEFAULT '';

CREATE TABLE mission_questions (
	id                    TEXT PRIMARY KEY,
	mission_id            TEXT NOT NULL REFERENCES missions(id) ON DELETE CASCADE,
	seq                   INTEGER NOT NULL CHECK (seq > 0),
	body                  TEXT NOT NULL,
	asked_by_run_id       TEXT NOT NULL,
	asked_at              INTEGER NOT NULL,
	answer                TEXT NOT NULL DEFAULT '',
	answered_by_member_id TEXT NOT NULL DEFAULT '',
	answered_at           INTEGER,
	UNIQUE (mission_id, seq)
);
CREATE INDEX idx_mission_questions_open ON mission_questions(mission_id, answered_at);

CREATE TABLE mission_plan_reviews (
	mission_id           TEXT NOT NULL REFERENCES missions(id) ON DELETE CASCADE,
	plan_version         INTEGER NOT NULL CHECK (plan_version > 0),
	summary              TEXT NOT NULL,
	submitted_by_run_id  TEXT NOT NULL,
	submitted_at         INTEGER NOT NULL,
	submitted_phase      TEXT NOT NULL CHECK (submitted_phase IN ('clarified', 'active')),
	decision             TEXT NOT NULL DEFAULT '' CHECK (decision IN ('', 'approve', 'revise', 'reject')),
	feedback             TEXT NOT NULL DEFAULT '',
	decided_by_member_id TEXT NOT NULL DEFAULT '',
	decided_at           INTEGER,
	PRIMARY KEY (mission_id, plan_version)
);

CREATE TABLE mission_plan_items (
	mission_id   TEXT NOT NULL,
	plan_version INTEGER NOT NULL,
	task_id      TEXT NOT NULL REFERENCES mission_tasks(id) ON DELETE CASCADE,
	revision     INTEGER NOT NULL,
	new_task     INTEGER NOT NULL DEFAULT 0,
	material     INTEGER NOT NULL DEFAULT 0,
	widening     TEXT NOT NULL DEFAULT '[]',
	PRIMARY KEY (mission_id, plan_version, task_id),
	FOREIGN KEY (mission_id, plan_version) REFERENCES mission_plan_reviews(mission_id, plan_version) ON DELETE CASCADE,
	CHECK (json_valid(widening))
);
`,
	// mission.cancel refuses a key already used on another mission, which
	// looks a receipt up without its mission_id.
	`
CREATE INDEX idx_mission_mutation_receipts_key
	ON mission_mutation_receipts(operation, idempotency_key);
`,
	`
ALTER TABLE missions ADD COLUMN integrator_launch_error TEXT NOT NULL DEFAULT '';
ALTER TABLE missions ADD COLUMN integrator_launch_error_at INTEGER;
`,
	// Every existing integrator counts as launched, so an upgrade relaunches
	// nothing: a missing row cannot tell a run a human deleted before the
	// upgrade from one that never launched. The rare pre-upgrade integrator
	// that truly never launched needs Replace integrator.
	`
ALTER TABLE missions ADD COLUMN integrator_run_launched INTEGER NOT NULL DEFAULT 0;
UPDATE missions SET integrator_run_launched = 1 WHERE current_integrator_run_id <> '';
`,
	`
CREATE INDEX idx_missions_integrator_run ON missions(current_integrator_run_id);
CREATE INDEX idx_mission_attempts_run ON mission_attempts(run_id, mission_id);
`,
	`
ALTER TABLE evidence_packets ADD COLUMN captures TEXT NOT NULL DEFAULT '[]';
ALTER TABLE evidence_packets ADD COLUMN verification_notes TEXT NOT NULL DEFAULT '';
`,
	// v45: edge identities. A member may now have neither a public key nor
	// a tailnet login when an edge identity names it, which the members
	// CHECK cannot express, so the table is rebuilt the v2 way. Several
	// tables now reference members ON DELETE CASCADE, and DROP TABLE fires
	// those cascades, so this version runs with foreign keys off (see
	// foreignKeysOffMigrations). Invitations and devices go with the member
	// who created or owns them. A device waiting on an invitation has no
	// member yet: it goes with its invitation. A device outlives its edge
	// identity only when revoked, so its account has no foreign key and
	// the store deletes an identity's devices itself. Approval codes are
	// derived from device keys, so two devices may share one; the code
	// index is not unique.
	`
CREATE TABLE members_migrate AS
	SELECT id, display_name, public_key, tailnet_login, pending, color, role, created_at,
	       image, git_name, git_email
	FROM members;
DROP TABLE members;
CREATE TABLE members (
	id            TEXT PRIMARY KEY,
	display_name  TEXT NOT NULL,
	public_key    TEXT NOT NULL DEFAULT '',
	tailnet_login TEXT NOT NULL DEFAULT '',
	pending       INTEGER NOT NULL DEFAULT 0,
	color         TEXT NOT NULL,
	role          TEXT NOT NULL,
	created_at    INTEGER NOT NULL,
	image         TEXT NOT NULL DEFAULT '',
	git_name      TEXT NOT NULL DEFAULT '',
	git_email     TEXT NOT NULL DEFAULT ''
);
INSERT INTO members (id, display_name, public_key, tailnet_login, pending, color, role, created_at,
                     image, git_name, git_email)
	SELECT id, display_name, public_key, tailnet_login, pending, color, role, created_at,
	       image, git_name, git_email
	FROM members_migrate;
DROP TABLE members_migrate;
CREATE UNIQUE INDEX idx_members_public_key ON members(public_key) WHERE public_key <> '';
CREATE UNIQUE INDEX idx_members_tailnet_login ON members(tailnet_login) WHERE tailnet_login <> '';

CREATE TABLE member_identities (
	provider   TEXT NOT NULL,
	subject    TEXT NOT NULL,
	member_id  TEXT NOT NULL REFERENCES members(id) ON DELETE CASCADE,
	email      TEXT NOT NULL DEFAULT '',
	login      TEXT NOT NULL DEFAULT '',
	created_at INTEGER NOT NULL,
	PRIMARY KEY (provider, subject)
);
CREATE INDEX idx_member_identities_member ON member_identities(member_id);

CREATE TABLE identity_invitations (
	id          TEXT PRIMARY KEY,
	provider    TEXT NOT NULL,
	login       TEXT NOT NULL,
	email       TEXT NOT NULL,
	role        TEXT NOT NULL,
	member_id   TEXT REFERENCES members(id) ON DELETE CASCADE,
	created_by  TEXT NOT NULL REFERENCES members(id) ON DELETE CASCADE,
	created_at  INTEGER NOT NULL,
	expires_at  INTEGER NOT NULL,
	consumed_at INTEGER,
	CHECK ((login = '') <> (email = ''))
);

CREATE TABLE member_devices (
	id            TEXT PRIMARY KEY,
	member_id     TEXT REFERENCES members(id) ON DELETE CASCADE,
	invitation_id TEXT REFERENCES identity_invitations(id) ON DELETE CASCADE,
	provider      TEXT NOT NULL,
	subject       TEXT NOT NULL,
	email         TEXT NOT NULL DEFAULT '',
	login         TEXT NOT NULL DEFAULT '',
	name          TEXT NOT NULL DEFAULT '',
	credential    TEXT NOT NULL UNIQUE,
	label         TEXT NOT NULL,
	status        TEXT NOT NULL CHECK (status IN ('registered', 'pending', 'approved', 'revoked')),
	approval_code TEXT NOT NULL DEFAULT '',
	created_at    INTEGER NOT NULL,
	last_seen_at  INTEGER,
	approved_by   TEXT NOT NULL DEFAULT '',
	CHECK ((member_id IS NULL) <> (invitation_id IS NULL)),
	CHECK (invitation_id IS NULL OR status IN ('pending', 'revoked')),
	CHECK ((status IN ('registered', 'pending')) = (approval_code <> ''))
);
CREATE INDEX idx_member_devices_member ON member_devices(member_id);
CREATE INDEX idx_member_devices_invitation ON member_devices(invitation_id);
CREATE INDEX idx_member_devices_identity ON member_devices(provider, subject);
CREATE INDEX idx_member_devices_approval_code
	ON member_devices(approval_code) WHERE approval_code <> '';
`,
	// v46: whose persistent home a run's container mounts, fixed at launch;
	// a handoff changes member_id, never this. No backfill: NULL marks a row
	// from before account shares were narrowed, when a run's container
	// mounted its account's whole home.
	`
ALTER TABLE runs ADD COLUMN home_member_id TEXT REFERENCES members(id);
`,
	// v47: a run keeps one active terminal report instead of one report.
	// Blocked reports no longer use the slot, and a relaunch supersedes the
	// terminal report so the reopened agent can report again. SQLite cannot
	// drop the inline UNIQUE (run_id), so the table is rebuilt; publications
	// reference it ON DELETE CASCADE, so this version runs with foreign keys
	// off (see foreignKeysOffMigrations).
	`
CREATE TABLE coord_reports_migrate AS
	SELECT id, workspace_id, run_id, outcome, summary, next_action, evidence_refs,
	       input_evidence_refs, idempotency_key, state, created_at, finalized_at, published_at
	FROM coord_reports;
DROP TABLE coord_reports;
CREATE TABLE coord_reports (
	id              TEXT PRIMARY KEY,
	workspace_id    TEXT NOT NULL REFERENCES workspaces(id) ON DELETE CASCADE,
	run_id          TEXT NOT NULL REFERENCES runs(id) ON DELETE CASCADE,
	outcome         TEXT NOT NULL CHECK (outcome IN ('success', 'failure', 'blocked')),
	summary         TEXT NOT NULL,
	next_action     TEXT NOT NULL DEFAULT '',
	evidence_refs   TEXT NOT NULL DEFAULT '[]',
	input_evidence_refs TEXT NOT NULL DEFAULT '[]',
	idempotency_key TEXT NOT NULL,
	state           TEXT NOT NULL DEFAULT 'pending' CHECK (state IN ('pending', 'finalized')),
	created_at      INTEGER NOT NULL,
	finalized_at    INTEGER,
	published_at    INTEGER,
	superseded_at   INTEGER,
	UNIQUE (run_id, idempotency_key)
);
INSERT INTO coord_reports (id, workspace_id, run_id, outcome, summary, next_action, evidence_refs,
                           input_evidence_refs, idempotency_key, state, created_at, finalized_at, published_at)
	SELECT id, workspace_id, run_id, outcome, summary, next_action, evidence_refs,
	       input_evidence_refs, idempotency_key, state, created_at, finalized_at, published_at
	FROM coord_reports_migrate;
DROP TABLE coord_reports_migrate;
CREATE INDEX idx_coord_reports_run
	ON coord_reports(workspace_id, run_id, created_at DESC, id DESC);
CREATE UNIQUE INDEX idx_coord_reports_active_terminal
	ON coord_reports(run_id)
	WHERE outcome IN ('success', 'failure') AND superseded_at IS NULL;
`,
	// v48: outcome_unseen marks a run an agent's report finished that its
	// owner has not opened yet.
	`
ALTER TABLE runs ADD COLUMN outcome_unseen INTEGER NOT NULL DEFAULT 0;
`,
	// v49: missions lose their human plan gate. The phases are planning,
	// active, completed and cancelled; plan rounds, the material flag and the
	// two attempt limits go.
	// A mission waiting on a plan decision returns to planning with its
	// proposals intact, so its integrator runs mission start; one waiting on
	// an amendment is active with its proposals still acceptable; a rejected
	// one is cancelled. SQLite cannot change a CHECK in place, so missions is
	// rebuilt; its children reference it ON DELETE CASCADE, so this version
	// runs with foreign keys off (see foreignKeysOffMigrations).
	`
DROP TABLE mission_plan_items;
DROP TABLE mission_plan_reviews;
ALTER TABLE mission_task_revisions DROP COLUMN material;
ALTER TABLE mission_create_receipts DROP COLUMN max_concurrent_attempts;
ALTER TABLE mission_create_receipts DROP COLUMN max_total_attempts;
CREATE TABLE missions_migrate AS SELECT * FROM missions;
DROP TABLE missions;
CREATE TABLE missions (
	id                              TEXT PRIMARY KEY,
	workspace_id                    TEXT NOT NULL REFERENCES workspaces(id) ON DELETE CASCADE,
	objective                       TEXT NOT NULL,
	accountable_human_id            TEXT NOT NULL REFERENCES members(id),
	integrator_account_member_id    TEXT NOT NULL DEFAULT '',
	integrator_harness              TEXT NOT NULL DEFAULT '',
	integrator_mode                 TEXT NOT NULL DEFAULT 'headless',
	execution_choices               TEXT NOT NULL DEFAULT '[]',
	current_integrator_run_id       TEXT,
	integrator_generation           INTEGER NOT NULL DEFAULT 1,
	accepted_set_version            INTEGER NOT NULL DEFAULT 0,
	idempotency_key                 TEXT NOT NULL,
	created_at                      INTEGER NOT NULL,
	updated_at                      INTEGER NOT NULL,
	integrator_authorizing_human_id TEXT NOT NULL DEFAULT '',
	integrator_run_owner_id         TEXT NOT NULL DEFAULT '',
	phase                           TEXT NOT NULL DEFAULT 'planning'
		CHECK (phase IN ('planning', 'active', 'completed', 'cancelled')),
	integrator_launch_error         TEXT NOT NULL DEFAULT '',
	integrator_launch_error_at      INTEGER,
	integrator_run_launched         INTEGER NOT NULL DEFAULT 0,
	CHECK (json_valid(execution_choices)),
	UNIQUE (workspace_id, idempotency_key)
);
INSERT INTO missions (id, workspace_id, objective, accountable_human_id, integrator_account_member_id,
                      integrator_harness, integrator_mode, execution_choices,
                      current_integrator_run_id, integrator_generation,
                      accepted_set_version, idempotency_key, created_at, updated_at,
                      integrator_authorizing_human_id, integrator_run_owner_id, phase,
                      integrator_launch_error, integrator_launch_error_at, integrator_run_launched)
	SELECT id, workspace_id, objective, accountable_human_id, integrator_account_member_id,
	       integrator_harness, integrator_mode, execution_choices,
	       current_integrator_run_id, integrator_generation,
	       accepted_set_version, idempotency_key, created_at, updated_at,
	       integrator_authorizing_human_id, integrator_run_owner_id,
	       CASE phase
	           WHEN 'clarified' THEN 'planning'
	           WHEN 'plan_review' THEN 'planning'
	           WHEN 'amendment_review' THEN 'active'
	           WHEN 'rejected' THEN 'cancelled'
	           ELSE phase
	       END,
	       integrator_launch_error, integrator_launch_error_at, integrator_run_launched
	FROM missions_migrate;
DROP TABLE missions_migrate;
CREATE INDEX idx_missions_workspace ON missions(workspace_id, created_at, id);
CREATE INDEX idx_missions_integrator_run ON missions(current_integrator_run_id);
`,
	// v50: agent messages stay as history with their sender's swarm, and the
	// audit outbox holds only unpublished typed message and acknowledgement
	// events, never bodies.
	`
ALTER TABLE run_messages ADD COLUMN mission_id TEXT;
ALTER TABLE run_messages ADD COLUMN retired_at INTEGER;
CREATE INDEX idx_run_messages_workspace ON run_messages(workspace_id, created_at, id);
CREATE INDEX idx_run_messages_mission ON run_messages(mission_id, created_at, id) WHERE mission_id IS NOT NULL;
CREATE INDEX idx_run_messages_from ON run_messages(from_run, created_at, id);
CREATE INDEX idx_run_messages_to ON run_messages(to_run, created_at, id);
CREATE TABLE coord_audit_publications_v50 (
	event_id          TEXT PRIMARY KEY,
	event_type        TEXT NOT NULL CHECK (event_type IN ('coord.message', 'coord.message.acked')),
	message_id        TEXT NOT NULL,
	workspace_id      TEXT NOT NULL,
	mission_id        TEXT NOT NULL DEFAULT '',
	from_run          TEXT NOT NULL,
	to_run            TEXT NOT NULL,
	kind              TEXT NOT NULL,
	correlation_id    TEXT NOT NULL DEFAULT '',
	acked_at          INTEGER,
	attempts          INTEGER NOT NULL DEFAULT 0,
	next_attempt_at   INTEGER NOT NULL DEFAULT 0,
	last_error        TEXT NOT NULL DEFAULT '',
	quarantined_at    INTEGER,
	quarantine_error  TEXT NOT NULL DEFAULT '',
	created_at        INTEGER NOT NULL
);
INSERT INTO coord_audit_publications_v50
	(event_id, event_type, message_id, workspace_id, from_run, to_run, kind, correlation_id,
	 attempts, next_attempt_at, last_error, quarantined_at, quarantine_error, created_at)
	SELECT a.event_id, 'coord.message', a.message_id, a.workspace_id, a.from_run, a.to_run,
	       COALESCE(m.kind, 'message'), COALESCE(m.correlation_id, ''),
	       a.attempts, a.next_attempt_at, a.last_error, a.quarantined_at,
	       a.quarantine_error, a.created_at
	FROM coord_audit_publications a LEFT JOIN run_messages m ON m.id = a.message_id
	WHERE a.publication_state = 'pending';
DROP TABLE coord_audit_publications;
ALTER TABLE coord_audit_publications_v50 RENAME TO coord_audit_publications;
CREATE INDEX idx_coord_audit_publications_due
	ON coord_audit_publications(quarantined_at, next_attempt_at, created_at, event_id);
`,
	// v51: a run whose agent the server drives over the Agent Client
	// Protocol: every enhanced run, and a background run whose agent
	// serves it.
	`
ALTER TABLE runs ADD COLUMN acp INTEGER NOT NULL DEFAULT 0;
UPDATE runs SET acp = 1 WHERE mode = 'acp';
`,
	// v52: archived_at hides a finished swarm from the default swarm list,
	// as runs.archived_at does for runs.
	`
ALTER TABLE missions ADD COLUMN archived_at INTEGER;
`,
	// v53: whether an enhanced run's agent has taken a steer it queued
	// behind a running turn.
	`
ALTER TABLE room_messages ADD COLUMN agent_delivery TEXT NOT NULL DEFAULT '';
`,
	// v54: a swarm's change counter, and per kind of change the counter of
	// its latest one the integrator did not make, so an enhanced
	// integrator is woken for an ask and answer within one turn.
	`
ALTER TABLE missions ADD COLUMN change_seq INTEGER NOT NULL DEFAULT 0;
ALTER TABLE missions ADD COLUMN change_kinds TEXT NOT NULL DEFAULT '{}';
`,
	// v55: non-secret GitHub source authorization binding. Retain it when a
	// member is removed so refresh fails closed without deleting the base.
	`
ALTER TABLE workspace_mirrors ADD COLUMN github_member_id TEXT NOT NULL DEFAULT '';
ALTER TABLE workspace_mirrors ADD COLUMN github_user_id INTEGER NOT NULL DEFAULT 0;
`,
	// v56: finish_unopened marks a finished run no member has opened since
	// it finished. Runs that finished before this version count as opened.
	`
ALTER TABLE runs ADD COLUMN finish_unopened INTEGER NOT NULL DEFAULT 0;
`,
	// v57: status_changed_at is when a run entered its current status, or
	// its current reason while it needs attention. Rows written before this
	// version have none.
	`
ALTER TABLE runs ADD COLUMN status_changed_at INTEGER;
`,
	// v58: Web Push subscriptions, one row per browser a member turned
	// notifications on in. The endpoint is the push service's own name for
	// that browser, so it is the key.
	`
CREATE TABLE push_subscriptions (
	endpoint  TEXT PRIMARY KEY,
	member_id TEXT NOT NULL REFERENCES members(id) ON DELETE CASCADE,
	p256dh    TEXT NOT NULL,
	auth      TEXT NOT NULL
);
CREATE INDEX idx_push_subscriptions_member ON push_subscriptions(member_id);
`,
	// v59: the agent model a run, attempt, template or integrator launches
	// with; empty keeps the agent's default.
	`
ALTER TABLE runs ADD COLUMN model TEXT NOT NULL DEFAULT '';
ALTER TABLE mission_attempts ADD COLUMN model TEXT NOT NULL DEFAULT '';
ALTER TABLE templates ADD COLUMN model TEXT NOT NULL DEFAULT '';
ALTER TABLE missions ADD COLUMN integrator_model TEXT NOT NULL DEFAULT '';
ALTER TABLE mission_create_receipts ADD COLUMN integrator_model TEXT NOT NULL DEFAULT '';
ALTER TABLE mission_integrator_replacements ADD COLUMN model TEXT NOT NULL DEFAULT '';
`,
	// v60: the hash of an invitation's join secret. An open invitation
	// created before this version has none and could never be joined, so it
	// is deleted with the devices waiting on it.
	`
ALTER TABLE identity_invitations ADD COLUMN secret_hash TEXT NOT NULL DEFAULT '';
DELETE FROM identity_invitations WHERE consumed_at IS NULL;
`,
	// v61: usage fallback. A run records the account its launcher asked
	// for when exhausted usage moved it to another, and the launcher's
	// fallback policy (fallback_order is a JSON array of member IDs, empty
	// for automatic); a swarm records the policy its runs follow; an
	// attempt records the account its run launches on. Earlier rows read
	// as automatic and launched on the requested account; a run's requested
	// account is NULL unless it differs from the one it runs on.
	`
ALTER TABLE runs ADD COLUMN requested_account_member_id TEXT REFERENCES members(id);
ALTER TABLE runs ADD COLUMN fallback_disabled INTEGER NOT NULL DEFAULT 0;
ALTER TABLE runs ADD COLUMN fallback_order TEXT NOT NULL DEFAULT '[]';
ALTER TABLE missions ADD COLUMN fallback_disabled INTEGER NOT NULL DEFAULT 0;
ALTER TABLE missions ADD COLUMN fallback_order TEXT NOT NULL DEFAULT '[]';
ALTER TABLE mission_attempts ADD COLUMN launch_account_id TEXT NOT NULL DEFAULT '';
`,
	// v62: reactive usage fallback. A run keeps its account history as
	// segments, appended when it moves to another account and never
	// rewritten; a run with no rows never moved. Cost rows are kept per run
	// and segment so cost metered before a move stays with the account that
	// spent it; existing rows are segment 0.
	`
CREATE TABLE run_account_segments (
	run_id            TEXT NOT NULL REFERENCES runs(id) ON DELETE CASCADE,
	seq               INTEGER NOT NULL,
	account_member_id TEXT NOT NULL REFERENCES members(id),
	reason            TEXT NOT NULL,
	started_at        INTEGER NOT NULL,
	PRIMARY KEY (run_id, seq)
);
CREATE TABLE run_costs_migrate AS SELECT * FROM run_costs;
DROP TABLE run_costs;
CREATE TABLE run_costs (
	run_id        TEXT NOT NULL REFERENCES runs(id),
	segment       INTEGER NOT NULL DEFAULT 0,
	workspace_id  TEXT NOT NULL REFERENCES workspaces(id) ON DELETE CASCADE,
	member_id     TEXT NOT NULL REFERENCES members(id),
	input_tokens  INTEGER NOT NULL DEFAULT 0,
	output_tokens INTEGER NOT NULL DEFAULT 0,
	cost_usd      REAL NOT NULL DEFAULT 0,
	metered       INTEGER NOT NULL DEFAULT 0,
	recorded_at   INTEGER NOT NULL,
	PRIMARY KEY (run_id, segment)
);
INSERT INTO run_costs (run_id, workspace_id, member_id, input_tokens, output_tokens, cost_usd, metered, recorded_at)
	SELECT run_id, workspace_id, member_id, input_tokens, output_tokens, cost_usd, metered, recorded_at
	FROM run_costs_migrate;
DROP TABLE run_costs_migrate;
CREATE INDEX idx_run_costs_workspace ON run_costs(workspace_id);
CREATE INDEX idx_run_costs_member ON run_costs(member_id);
CREATE INDEX idx_run_costs_workspace_recorded ON run_costs(workspace_id, recorded_at, run_id);
`,
	// v63: member merge. A merged member stays as a tombstone naming its
	// survivor in merged_into, so history keeps pointing at it. A merge
	// code is kept as its SHA-256 hash; the member who enters it records a
	// proposal on the same row, and the minter's acceptance consumes it and
	// records merge_id. A merge's audit row keeps the absorbed member and
	// the settings it discarded; survivor_id has no foreign key, so the
	// record outlives the survivor's removal.
	`
ALTER TABLE members ADD COLUMN merged_into TEXT NOT NULL DEFAULT '';
CREATE TABLE member_merge_codes (
	code_hash           TEXT PRIMARY KEY,
	member_id           TEXT NOT NULL REFERENCES members(id) ON DELETE CASCADE,
	created_at          INTEGER NOT NULL,
	expires_at          INTEGER NOT NULL,
	proposal_id         TEXT NOT NULL DEFAULT '',
	proposed_by         TEXT NOT NULL DEFAULT '',
	keep_settings_of    TEXT NOT NULL DEFAULT '',
	proposer_keep_admin INTEGER NOT NULL DEFAULT 0,
	plan_digest         TEXT NOT NULL DEFAULT '',
	proposed_at         INTEGER,
	consumed_at         INTEGER,
	merge_id            TEXT NOT NULL DEFAULT ''
);
CREATE INDEX idx_member_merge_codes_member ON member_merge_codes(member_id);
CREATE UNIQUE INDEX idx_member_merge_codes_proposal ON member_merge_codes(proposal_id) WHERE proposal_id <> '';
CREATE TABLE member_merges (
	id                   TEXT PRIMARY KEY,
	survivor_id          TEXT NOT NULL,
	absorbed_id          TEXT NOT NULL,
	confirmed_by_kind    TEXT NOT NULL,
	confirmed_by         TEXT NOT NULL,
	survivor_role_before TEXT NOT NULL,
	absorbed_role_before TEXT NOT NULL,
	role_after           TEXT NOT NULL,
	discarded            TEXT NOT NULL CHECK (json_valid(discarded)),
	absorbed             TEXT NOT NULL CHECK (json_valid(absorbed)),
	archive_path         TEXT NOT NULL DEFAULT '',
	code_hash            TEXT NOT NULL,
	created_at           INTEGER NOT NULL
);
CREATE INDEX idx_member_merges_survivor ON member_merges(survivor_id);
`,
	// v64: the assistant. One row per member names the agent and harness
	// session their assistant resumes, the adapter exec to stop before the
	// next one starts, and the conversation generation a reset bumps. The
	// last prompt keys per generation let a retry after a restart be ignored.
	`
CREATE TABLE assistant_sessions (
	member_id          TEXT PRIMARY KEY REFERENCES members(id) ON DELETE CASCADE,
	agent              TEXT NOT NULL,
	harness_session_id TEXT NOT NULL,
	exec_identity      TEXT NOT NULL DEFAULT '',
	generation         INTEGER NOT NULL DEFAULT 0,
	updated_at         INTEGER NOT NULL
);
CREATE TABLE assistant_prompt_keys (
	member_id  TEXT NOT NULL REFERENCES members(id) ON DELETE CASCADE,
	generation INTEGER NOT NULL,
	key        TEXT NOT NULL,
	PRIMARY KEY (member_id, generation, key)
);
`,
	// v65: the runs a member's assistant launched or messaged, which Cloudfield
	// follows for them. notified_key is the last state announced, so a
	// restart does not announce it again.
	`
CREATE TABLE assistant_follows (
	member_id    TEXT NOT NULL REFERENCES members(id) ON DELETE CASCADE,
	run_id       TEXT NOT NULL REFERENCES runs(id) ON DELETE CASCADE,
	created_at   INTEGER NOT NULL,
	notified_key TEXT NOT NULL DEFAULT '',
	PRIMARY KEY (member_id, run_id)
);
CREATE INDEX idx_assistant_follows_run ON assistant_follows(run_id);
`,
	// v66: a member's assistant settings. auto_approve lets the assistant's
	// confirmed tools run without a card.
	`
CREATE TABLE assistant_settings (
	member_id    TEXT PRIMARY KEY REFERENCES members(id) ON DELETE CASCADE,
	auto_approve INTEGER NOT NULL DEFAULT 0,
	updated_at   INTEGER NOT NULL
);
`,
	// v67: share_view sends the assistant the member's dashboard view context.
	`ALTER TABLE assistant_settings ADD COLUMN share_view INTEGER NOT NULL DEFAULT 1;`,
	// v68: insights. Every run status or reason change is kept as a
	// transition, and every pull request a run opened with the state Cloudfield
	// last observed; both go with their run.
	// swarm_run marks a swarm's worker and integrator runs on the run itself,
	// so they stay out of top-level counts after their swarm is deleted.
	`
CREATE TABLE run_state_transitions (
	run_id       TEXT NOT NULL REFERENCES runs(id) ON DELETE CASCADE,
	workspace_id TEXT NOT NULL REFERENCES workspaces(id) ON DELETE CASCADE,
	from_status  TEXT NOT NULL,
	to_status    TEXT NOT NULL,
	reason       TEXT NOT NULL,
	at           INTEGER NOT NULL
);
CREATE INDEX idx_run_state_transitions_run ON run_state_transitions(run_id, at);
CREATE TABLE run_pull_requests (
	run_id       TEXT NOT NULL REFERENCES runs(id) ON DELETE CASCADE,
	workspace_id TEXT NOT NULL REFERENCES workspaces(id) ON DELETE CASCADE,
	repo         TEXT NOT NULL,
	number       INTEGER NOT NULL,
	url          TEXT NOT NULL,
	state        TEXT NOT NULL,
	created_at   INTEGER NOT NULL,
	merged_at    INTEGER,
	checked_at   INTEGER NOT NULL,
	PRIMARY KEY (run_id, repo, number)
);
CREATE INDEX idx_runs_member_created ON runs(member_id, created_at);
CREATE INDEX idx_runs_workspace_created ON runs(workspace_id, created_at);
CREATE INDEX idx_runs_member_finished ON runs(member_id, finished_at);
CREATE INDEX idx_runs_workspace_finished ON runs(workspace_id, finished_at);
ALTER TABLE runs ADD COLUMN swarm_run INTEGER NOT NULL DEFAULT 0;
UPDATE runs SET swarm_run = 1 WHERE id IN (
	SELECT run_id FROM mission_attempts
	UNION SELECT current_integrator_run_id FROM missions
	UNION SELECT initial_run_id FROM mission_create_receipts
	UNION SELECT run_id FROM mission_integrator_replacements);
`,
	// v69: a live run's activity, which the scheduler derives, and
	// status_seq, which every published status change increases from 1.
	// Live runs from before this version get their activity at the
	// scheduler's recovery.
	`
ALTER TABLE runs ADD COLUMN activity TEXT NOT NULL DEFAULT '';
ALTER TABLE runs ADD COLUMN status_seq INTEGER NOT NULL DEFAULT 1;
`,
	// v70: when to suggest turning auto-approval on. manual_approvals counts
	// cards approved by hand since the last decline, timeout or answer to
	// the suggestion; suggest_after is the unix time a "later" answer
	// snoozes it until; suggest_off stops it for good.
	`
ALTER TABLE assistant_settings ADD COLUMN manual_approvals INTEGER NOT NULL DEFAULT 0;
ALTER TABLE assistant_settings ADD COLUMN suggest_snoozes INTEGER NOT NULL DEFAULT 0;
ALTER TABLE assistant_settings ADD COLUMN suggest_after INTEGER NOT NULL DEFAULT 0;
ALTER TABLE assistant_settings ADD COLUMN suggest_off INTEGER NOT NULL DEFAULT 0;
`,
	// v71: the activity a run moved to, so an activity change is a
	// transition too. Older rows keep '', unknown.
	`ALTER TABLE run_state_transitions ADD COLUMN activity TEXT NOT NULL DEFAULT '';`,
	// v72: whether the owner dealt with the success a run's agent reported.
	// Every older run starts at '', so none of them asks for review.
	`
ALTER TABLE runs ADD COLUMN review TEXT NOT NULL DEFAULT '';
ALTER TABLE runs ADD COLUMN review_changed_at INTEGER;
`,
	// v73: deleting a run deletes its events, which needs a run_id index.
	`
CREATE INDEX idx_events_run ON events (run_id);
`,
	// v74: the remote MCP connectors members authorized. Tokens
	// are kept as SHA-256 hashes and are good only for resource, the
	// connector URL they were minted for. device_id is the edge device the
	// pairing code was minted on, NULL over a member SSH key or a tailnet.
	// connector_rotated_tokens remembers each refresh token a connector
	// rotated away, and when, until it would have lapsed, so presenting
	// one again revokes the connector.
	`
CREATE TABLE connectors (
	id                 TEXT PRIMARY KEY,
	member_id          TEXT NOT NULL REFERENCES members(id) ON DELETE CASCADE,
	device_id          TEXT REFERENCES member_devices(id) ON DELETE CASCADE,
	client_id          TEXT NOT NULL,
	client_name        TEXT NOT NULL,
	redirect_host      TEXT NOT NULL,
	resource           TEXT NOT NULL,
	created_at         INTEGER NOT NULL,
	last_used_at       INTEGER,
	access_hash        TEXT NOT NULL UNIQUE,
	access_expires_at  INTEGER NOT NULL,
	refresh_hash       TEXT NOT NULL UNIQUE,
	refresh_expires_at INTEGER NOT NULL
);
CREATE INDEX idx_connectors_member ON connectors(member_id);
CREATE INDEX idx_connectors_device ON connectors(device_id);
CREATE TABLE connector_rotated_tokens (
	refresh_hash TEXT PRIMARY KEY,
	connector_id TEXT NOT NULL REFERENCES connectors(id) ON DELETE CASCADE,
	rotated_at   INTEGER NOT NULL,
	expires_at   INTEGER NOT NULL
);
CREATE INDEX idx_connector_rotated_tokens_connector ON connector_rotated_tokens(connector_id);
`,
	// v75: team memory. A note is attributed to a member, and to the run,
	// harness, commit and files it came from; run_id has no foreign key so
	// a pinned note outlives its run. A live note has invalid_at NULL; a
	// replaced one also names its replacement in superseded_by. Two live
	// agent or member notes never share a body hash, a run has one live
	// outcome note and a mission question one answer note. memory_fts
	// indexes the notes through the triggers, which also fire on the
	// workspace cascade.
	`
CREATE TABLE memory (
	rowid            INTEGER PRIMARY KEY,
	id               TEXT NOT NULL UNIQUE,
	workspace_id     TEXT NOT NULL REFERENCES workspaces(id) ON DELETE CASCADE,
	kind             TEXT NOT NULL CHECK (kind IN ('decision', 'convention', 'gotcha', 'preference', 'outcome')),
	scope            TEXT NOT NULL DEFAULT 'workspace' CHECK (scope IN ('workspace', 'member')),
	source           TEXT NOT NULL CHECK (source IN ('agent', 'member', 'report', 'answer')),
	source_ref       TEXT NOT NULL DEFAULT '',
	title            TEXT NOT NULL,
	body             TEXT NOT NULL,
	files            TEXT NOT NULL DEFAULT '',
	author_member_id TEXT NOT NULL DEFAULT '',
	run_id           TEXT NOT NULL DEFAULT '',
	harness          TEXT NOT NULL DEFAULT '',
	commit_sha       TEXT NOT NULL DEFAULT '',
	hash             TEXT NOT NULL,
	superseded_by    TEXT NOT NULL DEFAULT '',
	invalid_at       INTEGER,
	pinned_by        TEXT NOT NULL DEFAULT '',
	pinned_at        INTEGER,
	created_at       INTEGER NOT NULL,
	updated_at       INTEGER NOT NULL
);
CREATE UNIQUE INDEX idx_memory_hash ON memory(workspace_id, hash)
	WHERE invalid_at IS NULL AND source IN ('agent', 'member');
CREATE UNIQUE INDEX idx_memory_report ON memory(run_id) WHERE source = 'report' AND invalid_at IS NULL;
CREATE UNIQUE INDEX idx_memory_answer ON memory(source_ref) WHERE source = 'answer';
CREATE INDEX idx_memory_pinned ON memory(workspace_id, pinned_at);
CREATE INDEX idx_memory_created ON memory(workspace_id, created_at);
CREATE INDEX idx_memory_run ON memory(run_id);
CREATE VIRTUAL TABLE memory_fts USING fts5(
	title, body, files, content = 'memory', content_rowid = 'rowid', tokenize = 'porter unicode61');
CREATE TRIGGER memory_fts_insert AFTER INSERT ON memory BEGIN
	INSERT INTO memory_fts (rowid, title, body, files) VALUES (new.rowid, new.title, new.body, new.files);
END;
CREATE TRIGGER memory_fts_update AFTER UPDATE OF title, body, files ON memory BEGIN
	INSERT INTO memory_fts (memory_fts, rowid, title, body, files) VALUES ('delete', old.rowid, old.title, old.body, old.files);
	INSERT INTO memory_fts (rowid, title, body, files) VALUES (new.rowid, new.title, new.body, new.files);
END;
CREATE TRIGGER memory_fts_delete AFTER DELETE ON memory BEGIN
	INSERT INTO memory_fts (memory_fts, rowid, title, body, files) VALUES ('delete', old.rowid, old.title, old.body, old.files);
END;
`,
	// v76: when a swarm completed or was cancelled, so insights buckets it
	// by a time later updated_at bumps cannot move. Finished swarms are
	// backfilled with their last update, the best time recorded.
	`
ALTER TABLE missions ADD COLUMN finished_at INTEGER;
UPDATE missions SET finished_at = updated_at WHERE phase IN ('completed', 'cancelled');
`,
	// v77: indexes for reads on hot paths. A run snapshot finds the run's
	// questions and their replies by run, the overdue sweep reads only
	// queued steer requests, and a run's timeline finds the agent messages
	// addressed to it without scanning its workspace's events.
	`
CREATE INDEX idx_room_messages_run_kind ON room_messages(run_id, kind, correlation_id);
CREATE INDEX idx_room_messages_queued_steer ON room_messages(workspace_id, created_at)
	WHERE kind = 'steer_request' AND state = 'queued';
CREATE INDEX idx_events_coord_to_run ON events (json_extract(payload, '$.to_run_id'))
	WHERE type = 'coord.message';
`,
	// v78: the scopes a member granted a connector on its consent page,
	// space-separated; connectors authorized before scopes keep every one.
	// via names the connector client, such as ChatGPT, a run was launched
	// or a room message posted through, '' for every other caller.
	`
ALTER TABLE connectors ADD COLUMN scopes TEXT NOT NULL DEFAULT 'read write control';
ALTER TABLE runs ADD COLUMN via TEXT NOT NULL DEFAULT '';
ALTER TABLE room_messages ADD COLUMN via TEXT NOT NULL DEFAULT '';
`,
	// v79: the run each idempotent run.launch or template.launch started,
	// reserved with an empty run_id before the launch. run_id has no
	// foreign key: a retry after the run was deleted must not start it
	// again.
	`
CREATE TABLE run_launch_receipts (
	member_id       TEXT NOT NULL REFERENCES members(id) ON DELETE CASCADE,
	idempotency_key TEXT NOT NULL,
	fingerprint     TEXT NOT NULL,
	run_id          TEXT NOT NULL,
	created_at      INTEGER NOT NULL,
	PRIMARY KEY (member_id, idempotency_key)
);
`,
	`
CREATE TABLE run_repos (
	run_id       TEXT NOT NULL REFERENCES runs(id) ON DELETE CASCADE,
	position     INTEGER NOT NULL CHECK (position > 0),
	workspace_id TEXT NOT NULL,
	name         TEXT NOT NULL,
	mount_path   TEXT NOT NULL,
	branch       TEXT NOT NULL DEFAULT '',
	base_branch  TEXT NOT NULL,
	base_commit  TEXT NOT NULL,
	worktree     TEXT NOT NULL DEFAULT '',
	PRIMARY KEY (run_id, position)
);
CREATE INDEX idx_run_repos_workspace ON run_repos(workspace_id);
ALTER TABLE run_pull_requests ADD COLUMN repo_workspace_id TEXT NOT NULL DEFAULT '';
`,
	// v81: the approval inbox is gone. Its events go too: the log refuses to
	// decode an event type it does not know.
	`
DROP TABLE approvals;
DELETE FROM events WHERE type = 'workspace.approval';
`,
	// v82: the Slack account each member linked to the server's bot, and
	// the one direct message the bot keeps per run, which a reply in its
	// thread or a click on its buttons names.
	`
CREATE TABLE slack_links (
	member_id  TEXT PRIMARY KEY REFERENCES members(id) ON DELETE CASCADE,
	device_id  TEXT REFERENCES member_devices(id) ON DELETE CASCADE,
	team_id    TEXT NOT NULL,
	user_id    TEXT NOT NULL,
	channel_id TEXT NOT NULL,
	created_at INTEGER NOT NULL,
	UNIQUE (team_id, user_id)
);
CREATE INDEX idx_slack_links_device ON slack_links(device_id);
CREATE TABLE slack_messages (
	run_id     TEXT PRIMARY KEY REFERENCES runs(id) ON DELETE CASCADE,
	channel_id TEXT NOT NULL,
	ts         TEXT NOT NULL,
	need_key   TEXT NOT NULL,
	UNIQUE (channel_id, ts)
);
`,
	// v83: the edge account whose sign-in authorized a connector on the
	// universal connector URL instead of a pairing code, '' for one
	// authorized with a code.
	`
ALTER TABLE connectors ADD COLUMN provider TEXT NOT NULL DEFAULT '';
ALTER TABLE connectors ADD COLUMN subject TEXT NOT NULL DEFAULT '';
`,
	// v84: the receipt of each waiting or needs-input report, so a reused
	// idempotency key with different inputs is refused instead of dropped.
	`
CREATE TABLE coord_state_reports (
	run_id          TEXT NOT NULL REFERENCES runs(id) ON DELETE CASCADE,
	idempotency_key TEXT NOT NULL,
	outcome         TEXT NOT NULL CHECK (outcome IN ('needs-input', 'waiting')),
	waiting_for     TEXT NOT NULL DEFAULT '',
	summary         TEXT NOT NULL,
	created_at      INTEGER NOT NULL,
	applied_at      INTEGER,
	PRIMARY KEY (run_id, idempotency_key)
);
`,
	// v85: answered reports take a receipt too.
	`
CREATE TABLE coord_state_reports_v85 (
	run_id          TEXT NOT NULL REFERENCES runs(id) ON DELETE CASCADE,
	idempotency_key TEXT NOT NULL,
	outcome         TEXT NOT NULL CHECK (outcome IN ('needs-input', 'waiting', 'answered')),
	waiting_for     TEXT NOT NULL DEFAULT '',
	summary         TEXT NOT NULL,
	created_at      INTEGER NOT NULL,
	applied_at      INTEGER,
	PRIMARY KEY (run_id, idempotency_key)
);
INSERT INTO coord_state_reports_v85 SELECT run_id, idempotency_key, outcome, waiting_for, summary, created_at, applied_at FROM coord_state_reports;
DROP TABLE coord_state_reports;
ALTER TABLE coord_state_reports_v85 RENAME TO coord_state_reports;
`,
	// v86: the extra repositories every run of a swarm checks out, a JSON
	// array of workspace IDs.
	`
ALTER TABLE missions ADD COLUMN extra_workspace_ids TEXT NOT NULL DEFAULT '[]';
`,
	// v87: child runs. A run_children row is reserved under the child's
	// pre-minted run ID before its run row exists, so queued children have
	// no run, and outlives its parent's row so a deleted parent's children
	// are still stopped. tree_key is the swarm or root run whose limits the
	// child shares. Member and run settings decide who may delegate; workspace
	// columns bound every tree.
	`
CREATE TABLE run_children (
	run_id            TEXT PRIMARY KEY,
	parent_run_id     TEXT NOT NULL,
	root_run_id       TEXT NOT NULL,
	tree_key          TEXT NOT NULL,
	mission_id        TEXT NOT NULL DEFAULT '',
	workspace_id      TEXT NOT NULL REFERENCES workspaces(id) ON DELETE CASCADE,
	owner_member_id   TEXT NOT NULL,
	account_member_id TEXT NOT NULL,
	harness           TEXT NOT NULL,
	mode              TEXT NOT NULL,
	model             TEXT NOT NULL DEFAULT '',
	purpose           TEXT NOT NULL,
	task              TEXT NOT NULL,
	depth             INTEGER NOT NULL,
	base_commit       TEXT NOT NULL,
	base_branch       TEXT NOT NULL DEFAULT '',
	fallback_disabled INTEGER NOT NULL DEFAULT 0,
	fallback_order    TEXT NOT NULL DEFAULT '[]',
	idempotency_key   TEXT NOT NULL,
	request_hash      TEXT NOT NULL,
	state             TEXT NOT NULL CHECK (state IN ('queued', 'launching', 'started', 'cancelled', 'refused')),
	detached          INTEGER NOT NULL DEFAULT 0,
	error             TEXT NOT NULL DEFAULT '',
	end_notified      INTEGER NOT NULL DEFAULT 0,
	created_at        INTEGER NOT NULL,
	started_at        INTEGER,
	UNIQUE (parent_run_id, idempotency_key)
);
CREATE INDEX run_children_tree ON run_children(tree_key, state);
CREATE INDEX run_children_parent ON run_children(parent_run_id);
CREATE TABLE child_settings (
	member_id     TEXT PRIMARY KEY REFERENCES members(id) ON DELETE CASCADE,
	enabled       INTEGER NOT NULL DEFAULT 0,
	fallback      INTEGER NOT NULL DEFAULT 1,
	shared_missing INTEGER NOT NULL DEFAULT 0,
	configured    INTEGER NOT NULL DEFAULT 0,
	nudge_snoozes INTEGER NOT NULL DEFAULT 0,
	nudge_until   INTEGER,
	nudge_off     INTEGER NOT NULL DEFAULT 0,
	updated_at    INTEGER NOT NULL
);
ALTER TABLE runs ADD COLUMN children TEXT NOT NULL DEFAULT '';
ALTER TABLE runs ADD COLUMN children_set_by TEXT NOT NULL DEFAULT '';
ALTER TABLE runs ADD COLUMN child_refused INTEGER NOT NULL DEFAULT 0;
ALTER TABLE workspaces ADD COLUMN child_max_live INTEGER NOT NULL DEFAULT 8;
ALTER TABLE workspaces ADD COLUMN child_max_depth INTEGER NOT NULL DEFAULT 3;
ALTER TABLE workspaces ADD COLUMN child_max_total INTEGER NOT NULL DEFAULT 100;
`,
	// v88: watches, the durable subscriptions a member keeps on a run, a
	// swarm or a pull request; the notifications each recorded, unique per
	// condition and dedup key so no retry or concurrent evaluation records
	// one twice; every delivery attempt; each member's notification
	// preferences; and the last event sequence the watch service applied.
	`
CREATE TABLE watches (
	id              TEXT PRIMARY KEY,
	member_id       TEXT NOT NULL REFERENCES members(id) ON DELETE CASCADE,
	workspace_id    TEXT REFERENCES workspaces(id) ON DELETE CASCADE,
	target_kind     TEXT NOT NULL CHECK (target_kind IN ('run', 'mission', 'pr')),
	run_id          TEXT REFERENCES runs(id) ON DELETE CASCADE,
	mission_id      TEXT REFERENCES missions(id) ON DELETE CASCADE,
	repo            TEXT NOT NULL DEFAULT '',
	pr_number       INTEGER NOT NULL DEFAULT 0,
	target_title    TEXT NOT NULL DEFAULT '',
	conditions      TEXT NOT NULL,
	label           TEXT NOT NULL DEFAULT '',
	source          TEXT NOT NULL,
	state           TEXT NOT NULL CHECK (state IN ('active', 'paused', 'error', 'done', 'expired')),
	error           TEXT NOT NULL DEFAULT '',
	failures        INTEGER NOT NULL DEFAULT 0,
	observed        TEXT NOT NULL DEFAULT '{}',
	fired           TEXT NOT NULL DEFAULT '{}',
	idempotency_key TEXT,
	created_at      INTEGER NOT NULL,
	updated_at      INTEGER NOT NULL,
	expires_at      INTEGER NOT NULL,
	last_check_at   INTEGER,
	next_check_at   INTEGER,
	ended_at        INTEGER,
	version         INTEGER NOT NULL DEFAULT 1
);
CREATE INDEX idx_watches_member ON watches(member_id);
CREATE INDEX idx_watches_workspace ON watches(workspace_id) WHERE workspace_id IS NOT NULL;
CREATE INDEX idx_watches_run ON watches(run_id) WHERE run_id IS NOT NULL;
CREATE INDEX idx_watches_mission ON watches(mission_id) WHERE mission_id IS NOT NULL;
CREATE UNIQUE INDEX idx_watches_idempotency ON watches(member_id, idempotency_key) WHERE idempotency_key IS NOT NULL;
CREATE TABLE watch_notifications (
	id            TEXT PRIMARY KEY,
	watch_id      TEXT NOT NULL REFERENCES watches(id) ON DELETE CASCADE,
	condition     TEXT NOT NULL,
	dedup_key     TEXT NOT NULL,
	title         TEXT NOT NULL,
	body          TEXT NOT NULL,
	link          TEXT NOT NULL,
	created_at    INTEGER NOT NULL,
	push_state    TEXT NOT NULL CHECK (push_state IN ('none', 'pending', 'held', 'withdraw')),
	push_attempts INTEGER NOT NULL DEFAULT 0,
	push_next_at  INTEGER,
	UNIQUE (watch_id, condition, dedup_key)
);
CREATE INDEX idx_watch_notifications_push ON watch_notifications(push_next_at) WHERE push_state <> 'none';
CREATE TABLE watch_deliveries (
	id              INTEGER PRIMARY KEY AUTOINCREMENT,
	notification_id TEXT NOT NULL REFERENCES watch_notifications(id) ON DELETE CASCADE,
	channel         TEXT NOT NULL,
	status          TEXT NOT NULL,
	detail          TEXT NOT NULL DEFAULT '',
	at              INTEGER NOT NULL
);
CREATE INDEX idx_watch_deliveries_notification ON watch_deliveries(notification_id);
CREATE TABLE notify_prefs (
	member_id   TEXT PRIMARY KEY REFERENCES members(id) ON DELETE CASCADE,
	push        INTEGER NOT NULL DEFAULT 1,
	quiet_start TEXT NOT NULL DEFAULT '',
	quiet_end   TEXT NOT NULL DEFAULT '',
	quiet_tz    TEXT NOT NULL DEFAULT ''
);
CREATE TABLE watch_cursor (
	id  INTEGER PRIMARY KEY CHECK (id = 1),
	seq INTEGER NOT NULL
);
`,
	// v89: the last read of each pull request a member's watches follow,
	// with its ETags, so a restart asks GitHub conditionally.
	`
CREATE TABLE watch_pr_snapshots (
	member_id  TEXT NOT NULL REFERENCES members(id) ON DELETE CASCADE,
	repo       TEXT NOT NULL,
	pr_number  INTEGER NOT NULL,
	snapshot   TEXT NOT NULL,
	checked_at INTEGER NOT NULL,
	PRIMARY KEY (member_id, repo, pr_number)
);
CREATE INDEX idx_watch_pr_snapshots_checked ON watch_pr_snapshots(checked_at);
`,
	// v90: the assistant's follows become source=assistant watches on
	// needs_you and finished that expire in 14 days, keyed as the assistant
	// keys the watch it keeps on a run, the state each follow
	// last announced carried over as the key its condition fired on, so
	// nothing is announced twice. Follows of runs that already ended are
	// dropped, as a follow ended with its run. Each is due for a check, so
	// one whose first check fails is retried. Pending assistant
	// deliveries are indexed for the watch service to retry.
	`
INSERT INTO watches (id, member_id, workspace_id, target_kind, run_id, conditions, source, state, idempotency_key, fired,
	created_at, updated_at, expires_at, next_check_at)
SELECT 'wat-' || lower(hex(randomblob(5))), f.member_id, r.workspace_id, 'run', f.run_id,
	'["needs_you","finished"]', 'assistant', 'active', 'assistant:' || f.run_id,
	CASE
		WHEN f.notified_key LIKE 'input:%' THEN json_object('needs_you', f.notified_key)
		WHEN f.notified_key LIKE 'attention:%' THEN json_object('needs_you', 'status:' || substr(f.notified_key, 11))
		WHEN f.notified_key = 'finished:completed' AND r.reason LIKE 'agent reported success%'
			THEN json_object('finished', 'reported|' || COALESCE(r.status_changed_at, ''))
		WHEN f.notified_key = 'finished:completed' THEN json_object('finished', 'completed')
		WHEN f.notified_key LIKE 'finished:%' THEN json_object('finished', 'reported|live|' || COALESCE(r.status_changed_at, ''))
		ELSE '{}'
	END,
	f.created_at * 1000000000, unixepoch() * 1000000000, (unixepoch() + 14 * 86400) * 1000000000, unixepoch() * 1000000000
FROM assistant_follows f JOIN runs r ON r.id = f.run_id
WHERE r.status NOT IN ('merged', 'abandoned', 'failed', 'interrupted');
DROP TABLE assistant_follows;
CREATE INDEX idx_watch_deliveries_assistant ON watch_deliveries(notification_id)
	WHERE channel = 'assistant' AND status = 'pending';
`,
	// v91: the launch choices a member saved, so every device and the
	// assistant start from them.
	`
CREATE TABLE launch_defaults (
	revision          INTEGER PRIMARY KEY AUTOINCREMENT,
	member_id         TEXT NOT NULL UNIQUE REFERENCES members(id) ON DELETE CASCADE,
	agent             TEXT NOT NULL DEFAULT '',
	agents            TEXT NOT NULL DEFAULT '{}',
	account_member_id TEXT NOT NULL DEFAULT '',
	fallback_policy   TEXT NOT NULL DEFAULT '' CHECK (fallback_policy IN ('', 'automatic', 'ordered', 'off')),
	fallback_order    TEXT NOT NULL DEFAULT '[]',
	source            TEXT NOT NULL CHECK (source IN ('member', 'assistant')),
	updated_at        INTEGER NOT NULL
);
`,
	// v92: server-wide run limits an admin sets from the dashboard, and a
	// run's own override of them. Zero means unset.
	`
CREATE TABLE server_run_limits (
	id           INTEGER PRIMARY KEY CHECK (id = 1),
	cpus         REAL    NOT NULL DEFAULT 0,
	memory_bytes INTEGER NOT NULL DEFAULT 0,
	pids         INTEGER NOT NULL DEFAULT 0
);
ALTER TABLE runs ADD COLUMN cpu_limit REAL NOT NULL DEFAULT 0;
ALTER TABLE runs ADD COLUMN memory_limit_bytes INTEGER NOT NULL DEFAULT 0;
ALTER TABLE runs ADD COLUMN pids_limit INTEGER NOT NULL DEFAULT 0;
`,
	// v93: the effort or thinking level a run, attempt, template or
	// integrator launches with; empty keeps the agent's default.
	`
ALTER TABLE runs ADD COLUMN effort TEXT NOT NULL DEFAULT '';
ALTER TABLE mission_attempts ADD COLUMN effort TEXT NOT NULL DEFAULT '';
ALTER TABLE templates ADD COLUMN effort TEXT NOT NULL DEFAULT '';
ALTER TABLE missions ADD COLUMN integrator_effort TEXT NOT NULL DEFAULT '';
ALTER TABLE mission_create_receipts ADD COLUMN integrator_effort TEXT NOT NULL DEFAULT '';
ALTER TABLE mission_integrator_replacements ADD COLUMN effort TEXT NOT NULL DEFAULT '';
`,
	// v94: audit history of writes by connectors and the assistant, and of
	// connector, account-share, member and Slack link changes. Rows hold
	// ids, never params, and outlive the members and connectors they name;
	// security marks a change that took effect, which is kept apart from
	// call entries.
	`
CREATE TABLE audit (
	seq          INTEGER PRIMARY KEY AUTOINCREMENT,
	ts           INTEGER NOT NULL,
	member_id    TEXT NOT NULL,
	via          TEXT NOT NULL,
	connector_id TEXT NOT NULL DEFAULT '',
	client       TEXT NOT NULL DEFAULT '',
	method       TEXT NOT NULL,
	workspace_id TEXT NOT NULL DEFAULT '',
	target       TEXT NOT NULL DEFAULT '',
	code         INTEGER NOT NULL,
	security     INTEGER NOT NULL
);
CREATE INDEX audit_member ON audit(member_id, seq);
CREATE INDEX audit_kept ON audit(member_id, security, seq);
CREATE INDEX audit_connector ON audit(connector_id, seq);
CREATE INDEX audit_target ON audit(target, seq);
`,
	// v95: each member's private assistant preferences, the setting that
	// lets the assistant use them, and temporary conversations that do not.
	`
CREATE TABLE member_preferences (
	id           TEXT PRIMARY KEY,
	member_id    TEXT NOT NULL REFERENCES members(id) ON DELETE CASCADE,
	workspace_id TEXT,
	text         TEXT NOT NULL CHECK (length(text) BETWEEN 1 AND 500),
	enabled      INTEGER NOT NULL DEFAULT 1,
	source       TEXT NOT NULL,
	source_ref   TEXT NOT NULL DEFAULT '',
	created_at   INTEGER NOT NULL,
	updated_at   INTEGER NOT NULL,
	last_used_at INTEGER
);
CREATE INDEX idx_member_preferences_member ON member_preferences(member_id);
ALTER TABLE assistant_settings ADD COLUMN preferences_enabled INTEGER NOT NULL DEFAULT 1;
ALTER TABLE assistant_sessions ADD COLUMN temporary INTEGER NOT NULL DEFAULT 0;
`,
	// v96: child runs are on by default and one level deep, and any run
	// may message any run: members who never saved the setting follow the
	// default, and the depth, total, fallback, shared-account, nudge and
	// peer-cap state goes away.
	`
UPDATE child_settings SET enabled = 1 WHERE configured = 0;
ALTER TABLE child_settings DROP COLUMN fallback;
ALTER TABLE child_settings DROP COLUMN shared_missing;
ALTER TABLE child_settings DROP COLUMN configured;
ALTER TABLE child_settings DROP COLUMN nudge_snoozes;
ALTER TABLE child_settings DROP COLUMN nudge_until;
ALTER TABLE child_settings DROP COLUMN nudge_off;
ALTER TABLE workspaces DROP COLUMN child_max_depth;
ALTER TABLE workspaces DROP COLUMN child_max_total;
ALTER TABLE run_children DROP COLUMN depth;
ALTER TABLE runs DROP COLUMN child_refused;
DROP TABLE coord_peers;
`,
	// v97: each run's permission tier. Runs from before tiers ran as root.
	`
ALTER TABLE runs ADD COLUMN permission TEXT NOT NULL DEFAULT 'root';
ALTER TABLE launch_defaults ADD COLUMN permission TEXT NOT NULL DEFAULT '';
`,
	// v98: candidate integration is gone: its aggregates and events go with it, and
	// watches stop waiting on the delivered condition.
	`
DROP TABLE integration_candidates;
DELETE FROM events WHERE type = 'integration.changed';
UPDATE watches SET state = 'expired', ended_at = updated_at, next_check_at = NULL, version = version + 1
WHERE conditions LIKE '%"delivered"%' AND state IN ('active', 'paused', 'error')
	AND NOT EXISTS (SELECT 1 FROM json_each(conditions) WHERE value <> 'delivered');
UPDATE watches SET conditions = (SELECT json_group_array(value) FROM json_each(conditions) WHERE value <> 'delivered')
WHERE conditions LIKE '%"delivered"%' AND EXISTS (SELECT 1 FROM json_each(conditions) WHERE value <> 'delivered');
`,
	// v99: swarms are gone. A swarm's current integrator becomes a run with
	// children: every worker run and every earlier integrator of the swarm
	// becomes a started child of it, with the purpose its task or role gave
	// it. A swarm with no integrator run has nothing to attach to, and its
	// runs stay ordinary runs. Runs that ended already told their parent, and
	// children of an ended parent are detached so history is not settled
	// again, as are children another member owns. Every current integrator
	// may start child runs, as it could before. The mission tables and
	// everything that pointed at a swarm go with it, watches on swarms
	// included.
	`
INSERT INTO run_children (run_id, parent_run_id, root_run_id, tree_key, workspace_id, owner_member_id,
	account_member_id, harness, mode, model, purpose, task, base_commit, base_branch, fallback_disabled,
	fallback_order, idempotency_key, request_hash, state, end_notified, detached, created_at, started_at)
WITH integrators AS (
	SELECT id AS mission_id, current_integrator_run_id AS parent FROM missions
	WHERE current_integrator_run_id IN (SELECT id FROM runs)
), members AS (
	SELECT a.run_id AS run_id, a.mission_id AS mission_id, 0 AS rank, COALESCE((SELECT t.title FROM mission_task_revisions t
		WHERE t.task_id = a.task_id AND t.revision = a.task_revision), '') AS purpose
	FROM mission_attempts a WHERE a.run_id IN (SELECT id FROM runs)
	UNION ALL SELECT run_id, mission_id, 1, 'earlier swarm integrator' FROM mission_integrator_replacements
		WHERE run_id IN (SELECT id FROM runs)
	UNION ALL SELECT initial_run_id, mission_id, 1, 'earlier swarm integrator' FROM mission_create_receipts
		WHERE initial_run_id IN (SELECT id FROM runs)
), picked AS (
	SELECT run_id, mission_id, purpose FROM (
		SELECT *, ROW_NUMBER() OVER (PARTITION BY run_id ORDER BY rank, mission_id) AS n FROM members
	) WHERE n = 1
)
SELECT r.id, i.parent, i.parent, i.parent, r.workspace_id, r.member_id, COALESCE(r.account_member_id, r.member_id), r.harness, r.mode,
	r.model, COALESCE(NULLIF(trim(p.purpose), ''), replace(substr(r.task, 1, 80), char(10), ' ')), r.task,
	r.base_commit, r.base_branch, r.fallback_disabled, r.fallback_order, 'swarm:' || r.id, 'swarm', 'started',
	r.status IN ('completed', 'merged', 'abandoned', 'failed', 'interrupted'),
	pr.status IN ('completed', 'merged', 'abandoned', 'failed', 'interrupted') OR r.member_id <> pr.member_id,
	r.created_at, r.started_at
FROM picked p JOIN integrators i ON i.mission_id = p.mission_id JOIN runs r ON r.id = p.run_id JOIN runs pr ON pr.id = i.parent
WHERE p.run_id <> i.parent
	AND p.run_id NOT IN (SELECT parent FROM integrators)
	AND p.run_id NOT IN (SELECT run_id FROM run_children);
UPDATE run_children SET tree_key = root_run_id WHERE mission_id <> '';
UPDATE runs SET children = 'on', children_set_by = member_id
WHERE id IN (SELECT current_integrator_run_id FROM missions);
DELETE FROM watch_deliveries WHERE notification_id IN (SELECT n.id FROM watch_notifications n JOIN watches w ON w.id = n.watch_id WHERE w.target_kind = 'mission');
DELETE FROM watch_notifications WHERE watch_id IN (SELECT id FROM watches WHERE target_kind = 'mission');
DELETE FROM watches WHERE target_kind = 'mission';
DELETE FROM events WHERE type = 'mission.changed';
CREATE TABLE watches_v98 (
	id              TEXT PRIMARY KEY,
	member_id       TEXT NOT NULL REFERENCES members(id) ON DELETE CASCADE,
	workspace_id    TEXT REFERENCES workspaces(id) ON DELETE CASCADE,
	target_kind     TEXT NOT NULL CHECK (target_kind IN ('run', 'pr')),
	run_id          TEXT REFERENCES runs(id) ON DELETE CASCADE,
	repo            TEXT NOT NULL DEFAULT '',
	pr_number       INTEGER NOT NULL DEFAULT 0,
	target_title    TEXT NOT NULL DEFAULT '',
	conditions      TEXT NOT NULL,
	label           TEXT NOT NULL DEFAULT '',
	source          TEXT NOT NULL,
	state           TEXT NOT NULL CHECK (state IN ('active', 'paused', 'error', 'done', 'expired')),
	error           TEXT NOT NULL DEFAULT '',
	failures        INTEGER NOT NULL DEFAULT 0,
	observed        TEXT NOT NULL DEFAULT '{}',
	fired           TEXT NOT NULL DEFAULT '{}',
	idempotency_key TEXT,
	created_at      INTEGER NOT NULL,
	updated_at      INTEGER NOT NULL,
	expires_at      INTEGER NOT NULL,
	last_check_at   INTEGER,
	next_check_at   INTEGER,
	ended_at        INTEGER,
	version         INTEGER NOT NULL DEFAULT 1
);
INSERT INTO watches_v98 (id, member_id, workspace_id, target_kind, run_id, repo, pr_number, target_title, conditions,
	label, source, state, error, failures, observed, fired, idempotency_key, created_at, updated_at, expires_at,
	last_check_at, next_check_at, ended_at, version)
SELECT id, member_id, workspace_id, target_kind, run_id, repo, pr_number, target_title, conditions,
	label, source, state, error, failures, observed, fired, idempotency_key, created_at, updated_at, expires_at,
	last_check_at, next_check_at, ended_at, version FROM watches;
DROP TABLE watches;
ALTER TABLE watches_v98 RENAME TO watches;
CREATE INDEX idx_watches_member ON watches(member_id);
CREATE INDEX idx_watches_workspace ON watches(workspace_id) WHERE workspace_id IS NOT NULL;
CREATE INDEX idx_watches_run ON watches(run_id) WHERE run_id IS NOT NULL;
CREATE UNIQUE INDEX idx_watches_idempotency ON watches(member_id, idempotency_key) WHERE idempotency_key IS NOT NULL;
DROP INDEX idx_run_messages_mission;
ALTER TABLE run_messages DROP COLUMN mission_id;
ALTER TABLE coord_audit_publications DROP COLUMN mission_id;
ALTER TABLE run_children DROP COLUMN mission_id;
ALTER TABLE runs DROP COLUMN swarm_run;
DROP TABLE mission_acceptances;
DROP TABLE mission_submissions;
DROP TABLE mission_worker_takeovers;
DROP TABLE mission_attempts;
DROP TABLE mission_task_dependencies;
DROP TABLE mission_task_revisions;
DROP TABLE mission_tasks;
DROP TABLE mission_questions;
DROP TABLE mission_control_changes;
DROP TABLE mission_integrator_replacements;
DROP TABLE mission_create_receipts;
DROP TABLE mission_mutation_receipts;
DROP TABLE missions;
`,
	// v100: the conditions a run registers with coord.report until, kept as
	// watches its owner run owns: one row per condition, the conditions of
	// one report sharing a revision, which they get when the report is
	// applied. The wait columns hold the state the run is told about and
	// its delivery to the run's inbox. A state
	// report's receipt records its conditions, so a retry with other ones
	// is refused.
	`
ALTER TABLE watches ADD COLUMN owner_run_id TEXT REFERENCES runs(id) ON DELETE CASCADE;
ALTER TABLE watches ADD COLUMN wait_revision INTEGER NOT NULL DEFAULT 0;
ALTER TABLE watches ADD COLUMN wait_report_key TEXT NOT NULL DEFAULT '';
ALTER TABLE watches ADD COLUMN wait_spec TEXT NOT NULL DEFAULT '';
ALTER TABLE watches ADD COLUMN wait_kind TEXT NOT NULL DEFAULT '';
ALTER TABLE watches ADD COLUMN wait_target_run TEXT NOT NULL DEFAULT '';
ALTER TABLE watches ADD COLUMN wait_state TEXT NOT NULL DEFAULT '';
ALTER TABLE watches ADD COLUMN wait_outcome TEXT NOT NULL DEFAULT '';
ALTER TABLE watches ADD COLUMN wait_summary TEXT NOT NULL DEFAULT '';
ALTER TABLE watches ADD COLUMN wait_cause TEXT NOT NULL DEFAULT '';
ALTER TABLE watches ADD COLUMN wait_ended_by TEXT NOT NULL DEFAULT '';
ALTER TABLE watches ADD COLUMN wait_head_sha TEXT NOT NULL DEFAULT '';
ALTER TABLE watches ADD COLUMN wait_observation TEXT NOT NULL DEFAULT '';
ALTER TABLE watches ADD COLUMN wait_detail TEXT NOT NULL DEFAULT '';
ALTER TABLE watches ADD COLUMN wait_source_checked_at INTEGER;
ALTER TABLE watches ADD COLUMN wait_error_at INTEGER;
ALTER TABLE watches ADD COLUMN wait_resolved_at INTEGER;
ALTER TABLE watches ADD COLUMN wait_delivered_at INTEGER;
ALTER TABLE watches ADD COLUMN wait_delivery_attempts INTEGER NOT NULL DEFAULT 0;
ALTER TABLE watches ADD COLUMN wait_delivery_next_at INTEGER;
ALTER TABLE watches ADD COLUMN wait_delivery_error TEXT NOT NULL DEFAULT '';
CREATE INDEX idx_watches_owner_run ON watches(owner_run_id, wait_revision) WHERE owner_run_id IS NOT NULL;
CREATE UNIQUE INDEX idx_watches_wait_report ON watches(owner_run_id, wait_report_key, wait_spec) WHERE owner_run_id IS NOT NULL;
CREATE INDEX idx_watches_wait_target ON watches(wait_target_run) WHERE wait_target_run <> '';
CREATE INDEX idx_watches_wait_delivery ON watches(wait_delivery_next_at) WHERE wait_delivery_next_at IS NOT NULL;
ALTER TABLE coord_state_reports ADD COLUMN until_conditions TEXT NOT NULL DEFAULT '';
`,
	// v101: the sessions a watch relays its notices to, and one delivery
	// row per notice and session, with its attempts and when it is due.
	`
ALTER TABLE watches ADD COLUMN relay_to TEXT NOT NULL DEFAULT '[]';
ALTER TABLE watch_deliveries ADD COLUMN run_id TEXT NOT NULL DEFAULT '';
ALTER TABLE watch_deliveries ADD COLUMN attempts INTEGER NOT NULL DEFAULT 0;
ALTER TABLE watch_deliveries ADD COLUMN next_at INTEGER;
CREATE UNIQUE INDEX idx_watch_deliveries_relay ON watch_deliveries(notification_id, run_id) WHERE channel = 'relay';
CREATE INDEX idx_watch_deliveries_relay_due ON watch_deliveries(next_at) WHERE channel = 'relay' AND next_at IS NOT NULL;
`,
	// v102: a member's assistant approval rules, each passing the cards
	// whose typed key fields equal its own. workspace_id and
	// account_member_id carry no foreign key: a rule whose workspace or
	// account is gone stays listed as inactive. rule_streak_key and
	// rule_streak count the cards of one rule key approved in a row.
	`
CREATE TABLE assistant_rules (
	id                TEXT PRIMARY KEY,
	member_id         TEXT NOT NULL REFERENCES members(id) ON DELETE CASCADE,
	method            TEXT NOT NULL,
	workspace_id      TEXT NOT NULL DEFAULT '',
	agent             TEXT NOT NULL DEFAULT '',
	account_member_id TEXT NOT NULL DEFAULT '',
	mode              TEXT NOT NULL DEFAULT '',
	model             TEXT NOT NULL DEFAULT '',
	effort            TEXT NOT NULL DEFAULT '',
	permission        TEXT NOT NULL DEFAULT '',
	no_fallback       INTEGER NOT NULL DEFAULT 0,
	wording           TEXT NOT NULL,
	summary           TEXT NOT NULL,
	created_at        INTEGER NOT NULL,
	last_used_at      INTEGER,
	uses              INTEGER NOT NULL DEFAULT 0
);
CREATE UNIQUE INDEX idx_assistant_rules_key ON assistant_rules(member_id, method, workspace_id, agent, account_member_id, mode, model, effort, permission, no_fallback);
ALTER TABLE assistant_settings ADD COLUMN rule_streak_key TEXT NOT NULL DEFAULT '';
ALTER TABLE assistant_settings ADD COLUMN rule_streak INTEGER NOT NULL DEFAULT 0;
`,
	// v103: approval_chosen records that the member chose how the assistant
	// acts, so the dashboard asks once. Turning auto-approval on or answering
	// the suggestion to was a choice.
	`
ALTER TABLE assistant_settings ADD COLUMN approval_chosen INTEGER NOT NULL DEFAULT 0;
UPDATE assistant_settings SET approval_chosen = 1 WHERE auto_approve = 1 OR suggest_off = 1 OR suggest_snoozes > 0;
`,
	// v104: assistant approval cards outlive the turn that raised them. A
	// card holds the exact call it approves and the conversation generation
	// it belongs to; state 'running' is the claim taken before that call
	// runs, so it runs at most once.
	`
CREATE TABLE assistant_cards (
	id          TEXT PRIMARY KEY,
	member_id   TEXT NOT NULL REFERENCES members(id) ON DELETE CASCADE,
	generation  INTEGER NOT NULL,
	method      TEXT NOT NULL,
	params      TEXT NOT NULL,
	card        TEXT NOT NULL,
	origin      TEXT NOT NULL,
	state       TEXT NOT NULL,
	action_id   TEXT NOT NULL DEFAULT '',
	result      TEXT NOT NULL DEFAULT '',
	error       TEXT NOT NULL DEFAULT '',
	shown_at    INTEGER NOT NULL DEFAULT 0,
	decided_at  INTEGER NOT NULL DEFAULT 0,
	created_at  INTEGER NOT NULL,
	expires_at  INTEGER NOT NULL,
	updated_at  INTEGER NOT NULL
);
CREATE INDEX idx_assistant_cards_member ON assistant_cards(member_id, created_at);
CREATE INDEX idx_assistant_cards_open ON assistant_cards(state) WHERE state IN ('pending', 'approved', 'running');
`,
	// v105: each member's assistant prompt queue, in seq order. A key names
	// one entry per conversation; one that failed before it was sent frees
	// it.
	`
CREATE TABLE assistant_queue (
	seq        INTEGER PRIMARY KEY AUTOINCREMENT,
	id         TEXT NOT NULL UNIQUE,
	member_id  TEXT NOT NULL REFERENCES members(id) ON DELETE CASCADE,
	generation INTEGER NOT NULL,
	key        TEXT NOT NULL,
	text       TEXT NOT NULL,
	view       TEXT NOT NULL,
	origin     TEXT NOT NULL,
	state      TEXT NOT NULL,
	error      TEXT NOT NULL DEFAULT '',
	reply      TEXT NOT NULL DEFAULT '',
	message_id TEXT NOT NULL DEFAULT '',
	cards      TEXT NOT NULL DEFAULT '',
	sent       INTEGER NOT NULL DEFAULT 0,
	created_at INTEGER NOT NULL,
	updated_at INTEGER NOT NULL
);
CREATE UNIQUE INDEX idx_assistant_queue_key ON assistant_queue(member_id, generation, key) WHERE state <> 'failed' OR sent = 1;
CREATE INDEX idx_assistant_queue_member ON assistant_queue(member_id, state, seq);
`,
	// v106: how often a member is notified, and the digest the server
	// writes for what it does not push at once: one row per item waiting
	// for the member's next digest, overnight when quiet hours held it.
	// Quiet hours now hand watch pushes to the digest, so the watch's own
	// held state goes.
	`
ALTER TABLE notify_prefs ADD COLUMN level TEXT NOT NULL DEFAULT 'batched' CHECK (level IN ('blockers', 'batched', 'all'));
ALTER TABLE notify_prefs ADD COLUMN digest_at TEXT NOT NULL DEFAULT '09:00';
ALTER TABLE notify_prefs ADD COLUMN digest_tz TEXT NOT NULL DEFAULT '';
CREATE TABLE push_digest (
	member_id  TEXT NOT NULL REFERENCES members(id) ON DELETE CASCADE,
	source     TEXT NOT NULL,
	key        TEXT NOT NULL,
	kind       TEXT NOT NULL,
	workspace  TEXT NOT NULL DEFAULT '',
	title      TEXT NOT NULL,
	body       TEXT NOT NULL DEFAULT '',
	url        TEXT NOT NULL DEFAULT '',
	run_id     TEXT NOT NULL DEFAULT '',
	overnight  INTEGER NOT NULL DEFAULT 0,
	created_at INTEGER NOT NULL,
	PRIMARY KEY (member_id, source, key)
);
UPDATE watch_notifications SET push_state = 'pending', push_next_at = 0 WHERE push_state = 'held';
`,
	// v107: the assistant cards pushed to a member's devices, so a server
	// that restarts still withdraws the push of one decided meanwhile.
	`
CREATE TABLE push_cards (
	member_id TEXT NOT NULL REFERENCES members(id) ON DELETE CASCADE,
	card_id   TEXT NOT NULL,
	PRIMARY KEY (member_id, card_id)
);
`,
	// v108: let a comment's author, the run's owner, or an admin complete or
	// delete it. resolved_at is nullable because unresolved is itself
	// meaningful; resolved_by/resolution follow the zero-default convention.
	`
ALTER TABLE room_messages ADD COLUMN resolved_at INTEGER;
ALTER TABLE room_messages ADD COLUMN resolved_by TEXT NOT NULL DEFAULT '';
ALTER TABLE room_messages ADD COLUMN resolution TEXT NOT NULL DEFAULT '' CHECK (resolution IN ('', 'done', 'deleted'));
`,
	// v109: type-filtered event reads, such as a replaying subscriber, a
	// run's diff snapshots or a workspace's timeline, scanned every event
	// in their range for their types. internal/events.readQuery names these
	// indexes.
	`
CREATE INDEX IF NOT EXISTS idx_events_type ON events (type);
CREATE INDEX IF NOT EXISTS idx_events_run_type ON events (run_id, type);
CREATE INDEX IF NOT EXISTS idx_events_workspace_type ON events (workspace_id, type);
`,
	// v110: the model an Enhanced run's agent refused and why; the run's
	// model is then the one the session runs on, empty for the agent's default.
	`
ALTER TABLE runs ADD COLUMN refused_model TEXT NOT NULL DEFAULT '';
ALTER TABLE runs ADD COLUMN model_error TEXT NOT NULL DEFAULT '';
`,
	// v111: workspace-scoped access. A workspace has an owner and members
	// reach it through a grant. The earliest live admin, the server's
	// creator, becomes super admin and owns every existing workspace, and
	// every approved member keeps the access they had, which was every
	// workspace, as grants. Pending members had none and get none. An
	// invitation carries the workspaces it grants, a JSON array of ids.
	//
	// The event log is rescoped to what publishers now write, so its
	// history names no workspace past the one a reader is checked
	// against: a run.pr from an extra repository gains that repository's
	// workspace as repo, and one whose repository cannot be told any more
	// goes; a coordination message or ack to a run in another workspace
	// drops that run. Both are refresh hints, so dropping one loses no
	// data.
	`
ALTER TABLE workspaces ADD COLUMN owner_member_id TEXT NOT NULL DEFAULT '';
ALTER TABLE identity_invitations ADD COLUMN workspaces TEXT NOT NULL DEFAULT '[]';
CREATE TABLE workspace_grants (
	workspace_id TEXT NOT NULL REFERENCES workspaces(id) ON DELETE CASCADE,
	member_id    TEXT NOT NULL REFERENCES members(id) ON DELETE CASCADE,
	granted_by   TEXT NOT NULL DEFAULT '',
	created_at   INTEGER NOT NULL,
	PRIMARY KEY (workspace_id, member_id)
);
CREATE INDEX idx_workspace_grants_member ON workspace_grants(member_id);
UPDATE members SET role = 'super_admin' WHERE id = (
	SELECT id FROM members WHERE role = 'admin' AND pending = 0 AND merged_into = ''
	ORDER BY created_at, rowid LIMIT 1);
UPDATE workspaces SET owner_member_id = COALESCE(
	(SELECT id FROM members WHERE role = 'super_admin' ORDER BY created_at, rowid LIMIT 1), '');
INSERT INTO workspace_grants (workspace_id, member_id, granted_by, created_at)
	SELECT w.id, m.id, '', unixepoch() * 1000000000
	FROM workspaces w, members m
	WHERE m.pending = 0 AND m.merged_into = '' AND m.role <> 'super_admin';
UPDATE events SET payload = json_set(payload, '$.repo', (
	SELECT p.repo_workspace_id FROM run_pull_requests p
	WHERE p.run_id = events.run_id AND p.url = json_extract(events.payload, '$.url') AND p.repo_workspace_id <> ''
	ORDER BY p.created_at LIMIT 1))
WHERE type = 'run.pr' AND json_extract(payload, '$.repo') IS NULL AND EXISTS (
	SELECT 1 FROM run_pull_requests p
	WHERE p.run_id = events.run_id AND p.url = json_extract(events.payload, '$.url') AND p.repo_workspace_id <> '');
DELETE FROM events
WHERE type = 'run.pr' AND json_extract(payload, '$.repo') IS NULL
	AND EXISTS (SELECT 1 FROM run_repos rr WHERE rr.run_id = events.run_id)
	AND NOT EXISTS (SELECT 1 FROM run_pull_requests p
		WHERE p.run_id = events.run_id AND p.url = json_extract(events.payload, '$.url') AND p.repo_workspace_id = '');
UPDATE events SET payload = json_set(payload, '$.to_run_id', '')
WHERE type = 'coord.message' AND json_extract(payload, '$.to_run_id') <> '' AND NOT EXISTS (
	SELECT 1 FROM runs r WHERE r.id = json_extract(events.payload, '$.to_run_id') AND r.workspace_id = events.workspace_id);
UPDATE events SET run_id = '', payload = json_set(payload, '$.to_run_id', '')
WHERE type = 'coord.message.acked' AND json_extract(payload, '$.to_run_id') <> '' AND NOT EXISTS (
	SELECT 1 FROM runs r WHERE r.id = json_extract(events.payload, '$.to_run_id') AND r.workspace_id = events.workspace_id);
`,
	// v112: the agents and accounts a member's subsessions may not use, a
	// JSON array of {harness, account_member_id}.
	`
ALTER TABLE child_settings ADD COLUMN off TEXT NOT NULL DEFAULT '[]';
`,
	// v113: the release channel the server follows, set by a super admin.
	// Empty means not chosen yet: a new server chooses from the channel
	// pointers at its first release check. A server that existed before
	// channels follows beta (existingDatabaseMigrations). The declined
	// build is the one the server no longer schedules by itself.
	`
ALTER TABLE server_update_state ADD COLUMN release_channel TEXT NOT NULL DEFAULT '';
ALTER TABLE server_update_state ADD COLUMN declined_version TEXT NOT NULL DEFAULT '';
ALTER TABLE server_update_state ADD COLUMN declined_build INTEGER NOT NULL DEFAULT 0;
ALTER TABLE server_update_state ADD COLUMN declined_hotfix INTEGER NOT NULL DEFAULT 0;
`,
	// v114: the Linear issue a session works on, as its canonical URL; empty
	// when it has none. Set when the session starts and never changed.
	`
ALTER TABLE runs ADD COLUMN linear_issue_url TEXT NOT NULL DEFAULT '';
`,
	// v115: a member's logins of an agent beside the one in their home, in
	// the order Cloudfield tries them. A member who adds none has no row;
	// adding the first also writes the home login's row, id 'default'.
	// shared is whether the member's account shares reach the login.
	`
CREATE TABLE agent_logins (
	member_id  TEXT NOT NULL REFERENCES members(id) ON DELETE CASCADE,
	agent      TEXT NOT NULL,
	id         TEXT NOT NULL,
	name       TEXT NOT NULL,
	position   INTEGER NOT NULL,
	automatic  INTEGER NOT NULL,
	shared     INTEGER NOT NULL,
	created_at INTEGER NOT NULL,
	PRIMARY KEY (member_id, agent, id),
	UNIQUE (member_id, agent, name)
);
CREATE UNIQUE INDEX idx_agent_logins_id ON agent_logins (agent, id) WHERE id <> 'default';
`,
	// v116: the body a success, failure or blocked report carries beside
	// its summary, such as a review's findings; empty for none.
	`
ALTER TABLE coord_reports ADD COLUMN body TEXT NOT NULL DEFAULT '';
`,
	// v117: the added login of its account a run, an account segment and a
	// queued subsession spend, empty for the default login, so every
	// existing row keeps meaning what it meant; and whether the run's login
	// is billed per use.
	`
ALTER TABLE runs ADD COLUMN account_login TEXT NOT NULL DEFAULT '';
ALTER TABLE run_account_segments ADD COLUMN account_login TEXT NOT NULL DEFAULT '';
ALTER TABLE run_children ADD COLUMN account_login TEXT NOT NULL DEFAULT '';
ALTER TABLE runs ADD COLUMN account_login_per_use INTEGER NOT NULL DEFAULT 0;
`,
	// v118: what the server did for want of memory or disk, counted per
	// hour and counter (store/capacity.go).
	`
CREATE TABLE capacity_counts (
	hour               INTEGER NOT NULL,
	kind               TEXT NOT NULL,
	op                 TEXT NOT NULL,
	cause              TEXT NOT NULL,
	count              INTEGER NOT NULL,
	available_bytes    INTEGER NOT NULL,
	floor_bytes        INTEGER NOT NULL,
	used_bytes         INTEGER NOT NULL,
	idle_hour_bytes    INTEGER NOT NULL,
	vm_bytes           INTEGER NOT NULL,
	waited_seconds     INTEGER NOT NULL,
	max_waited_seconds INTEGER NOT NULL,
	last_at            INTEGER NOT NULL,
	last_run           TEXT NOT NULL,
	last_text          TEXT NOT NULL,
	PRIMARY KEY (hour, kind, op, cause)
) WITHOUT ROWID;
`,
	// v119: the server's latest count of its session VMs, one row.
	`
CREATE TABLE capacity_vms (
	id     INTEGER PRIMARY KEY CHECK (id = 1),
	at     INTEGER NOT NULL,
	awake  INTEGER NOT NULL,
	frozen INTEGER NOT NULL,
	paused  INTEGER NOT NULL,
	saved   INTEGER NOT NULL,
	stopped INTEGER NOT NULL,
	closed  INTEGER NOT NULL
);
`,
	// v120: the launches that wait for room (store/launch_intents.go). id
	// is the session ID reserved for one and has no foreign key: no
	// session row exists until it is started. An open intent is unique to
	// its member and key, when its request had one.
	`
CREATE TABLE launch_intents (
	id              TEXT PRIMARY KEY,
	member_id       TEXT NOT NULL REFERENCES members(id) ON DELETE CASCADE,
	workspace_id    TEXT NOT NULL REFERENCES workspaces(id) ON DELETE CASCADE,
	idempotency_key TEXT NOT NULL,
	method          TEXT NOT NULL,
	params          TEXT NOT NULL,
	harness         TEXT NOT NULL,
	task            TEXT NOT NULL,
	base_commit     TEXT NOT NULL,
	base_branch     TEXT NOT NULL,
	base_source     TEXT NOT NULL,
	base_checked_at INTEGER NOT NULL,
	via             TEXT NOT NULL,
	connector       TEXT NOT NULL,
	device          TEXT NOT NULL,
	state           TEXT NOT NULL CHECK (state IN ('waiting', 'starting', 'started', 'cancelled', 'expired', 'refused')),
	refusal         TEXT NOT NULL,
	attempts        INTEGER NOT NULL,
	failures        INTEGER NOT NULL,
	passed          INTEGER NOT NULL,
	created_at      INTEGER NOT NULL,
	attempted_at    INTEGER NOT NULL,
	ended_at        INTEGER
);
CREATE UNIQUE INDEX launch_intents_open_key ON launch_intents (member_id, idempotency_key)
	WHERE state IN ('waiting', 'starting') AND idempotency_key <> '';
CREATE INDEX launch_intents_key ON launch_intents (member_id, idempotency_key);
CREATE INDEX launch_intents_state ON launch_intents (state, created_at);
CREATE INDEX launch_intents_ended ON launch_intents (ended_at);
CREATE INDEX launch_intents_made ON launch_intents (member_id, created_at);
`,
	// v121: answering an agent's permission requests without a person
	// (store/auto_allow.go). A run_auto_allow row is on the one session a
	// person acted on; a member_auto_allow row exists while the
	// member's own sessions are answered that way.
	`
CREATE TABLE run_auto_allow (
	run_id TEXT PRIMARY KEY REFERENCES runs(id) ON DELETE CASCADE,
	state  TEXT NOT NULL CHECK (state IN ('on', 'off')),
	set_by TEXT NOT NULL,
	set_at INTEGER NOT NULL,
	source TEXT NOT NULL CHECK (source IN ('card', 'launch', 'settings', 'handoff')),
	client TEXT NOT NULL CHECK (client IN ('dashboard', 'cli', 'connector', ''))
);
CREATE TABLE member_auto_allow (
	member_id TEXT PRIMARY KEY REFERENCES members(id) ON DELETE CASCADE,
	set_at    INTEGER NOT NULL,
	source    TEXT NOT NULL CHECK (source IN ('card', 'settings')),
	client    TEXT NOT NULL CHECK (client = 'dashboard')
);
`,
	// v122: a spare session, made ahead of a launch and hidden from every
	// member until a launch claims it. Reads of runs go through
	// visible_runs, which names rowid because a view has none. A migration
	// that rebuilds runs drops the view first and creates it again after:
	// renaming a table checks every view.
	`
ALTER TABLE runs ADD COLUMN spare INTEGER NOT NULL DEFAULT 0;
CREATE VIEW visible_runs AS SELECT rowid, * FROM runs WHERE spare = 0;
`,
	// v123: the off row that ends an Always allow choice whose chooser may
	// no longer steer the session has source steer-lost
	// (store/auto_allow.go). SQLite changes a CHECK only by rebuilding the
	// table, which no other table references.
	`
CREATE TABLE run_auto_allow_v123 (
	run_id TEXT PRIMARY KEY REFERENCES runs(id) ON DELETE CASCADE,
	state  TEXT NOT NULL CHECK (state IN ('on', 'off')),
	set_by TEXT NOT NULL,
	set_at INTEGER NOT NULL,
	source TEXT NOT NULL CHECK (source IN ('card', 'launch', 'settings', 'handoff', 'steer-lost')),
	client TEXT NOT NULL CHECK (client IN ('dashboard', 'cli', 'connector', ''))
);
INSERT INTO run_auto_allow_v123 (run_id, state, set_by, set_at, source, client)
SELECT run_id, state, set_by, set_at, source, client FROM run_auto_allow;
DROP TABLE run_auto_allow;
ALTER TABLE run_auto_allow_v123 RENAME TO run_auto_allow;
`,
	// v124: when the server applies a release by itself (store/serverupdate.go).
	`
ALTER TABLE server_update_state ADD COLUMN auto_update TEXT NOT NULL DEFAULT '';
ALTER TABLE server_update_state ADD COLUMN auto_update_note INTEGER NOT NULL DEFAULT 0;
ALTER TABLE server_update_state ADD COLUMN prompted_version TEXT NOT NULL DEFAULT '';
ALTER TABLE server_update_state ADD COLUMN last_rule TEXT NOT NULL DEFAULT '';
-- A server that has members updated itself when idle until now. It keeps a
-- note for its admins, 2 when the update it had scheduled itself is dropped
-- with the change. A new database has no members yet and gets neither.
INSERT INTO server_update_state (id, auto_update_note)
	SELECT 1, 1 WHERE EXISTS (SELECT 1 FROM members)
	ON CONFLICT (id) DO UPDATE SET
	  auto_update_note = CASE WHEN pending_requested_by = 'server' THEN 2 ELSE 1 END;
UPDATE server_update_state SET
	  pending_version = '', pending_requested_by = '', pending_requested_at = 0
	WHERE pending_requested_by = 'server';
`,
	// v125: what a waiting launch's own limits were held to when it was
	// accepted, as JSON; empty on a launch that waited before this.
	`
ALTER TABLE launch_intents ADD COLUMN limits TEXT NOT NULL DEFAULT '';
`,
	// v126: the machine a session's VM is on, '' for this server, and how
	// many times that VM has been created anew.
	`
ALTER TABLE runs ADD COLUMN machine TEXT NOT NULL DEFAULT '';
ALTER TABLE runs ADD COLUMN vm_generation INTEGER NOT NULL DEFAULT 0;
`,
	// v127: the machines that run session VMs for this server (hosts), the
	// one code a new host joins with, and who lets each host serve what. A
	// removed host keeps its row so that its key stays refused. Times are
	// nanoseconds.
	`
CREATE TABLE hosts (
	id TEXT PRIMARY KEY,
	name TEXT NOT NULL,
	public_key TEXT NOT NULL UNIQUE,
	mode TEXT NOT NULL DEFAULT 'joined' CHECK (mode IN ('joined', 'named', 'on', 'off')),
	session_cap INTEGER NOT NULL DEFAULT 0,
	joined_at INTEGER NOT NULL,
	joined_addr TEXT NOT NULL DEFAULT '',
	enabled_by TEXT NOT NULL DEFAULT '',
	enabled_at INTEGER,
	release TEXT NOT NULL DEFAULT '',
	protocol INTEGER NOT NULL DEFAULT 0,
	last_seen_at INTEGER,
	last_addr TEXT NOT NULL DEFAULT '',
	removed_at INTEGER,
	lost_at INTEGER
);
CREATE TABLE host_join_codes (
	id INTEGER PRIMARY KEY CHECK (id = 1),
	hash TEXT NOT NULL,
	expires_at INTEGER NOT NULL,
	attempts_left INTEGER NOT NULL
);
CREATE TABLE host_workspaces (
	host_id TEXT NOT NULL REFERENCES hosts(id) ON DELETE CASCADE,
	workspace_id TEXT NOT NULL REFERENCES workspaces(id) ON DELETE CASCADE,
	allowed_by TEXT NOT NULL,
	created_at INTEGER NOT NULL,
	PRIMARY KEY (host_id, workspace_id)
);
CREATE INDEX idx_host_workspaces_workspace ON host_workspaces(workspace_id);
CREATE TABLE host_members (
	host_id TEXT NOT NULL REFERENCES hosts(id) ON DELETE CASCADE,
	member_id TEXT NOT NULL REFERENCES members(id) ON DELETE CASCADE,
	created_at INTEGER NOT NULL,
	PRIMARY KEY (host_id, member_id)
);
CREATE INDEX idx_host_members_member ON host_members(member_id);
`,
	// v128: every call this server made to a host, written before the call
	// leaves and updated with its answer. seq counts the calls on one
	// session's VM at one generation; a call about the host has run_id ''
	// and seq 0. Times are nanoseconds.
	`
CREATE TABLE host_ops (
	id TEXT PRIMARY KEY,
	host_id TEXT NOT NULL REFERENCES hosts(id),
	run_id TEXT NOT NULL DEFAULT '',
	generation INTEGER NOT NULL DEFAULT 0,
	seq INTEGER NOT NULL DEFAULT 0,
	op TEXT NOT NULL CHECK (op IN ('admit', 'create', 'boot', 'stop', 'save', 'restore', 'pause', 'resume', 'destroy', 'end', 'hold', 'release', 'egress', 'thaw', 'freeze', 'list', 'state')),
	state TEXT NOT NULL CHECK (state IN ('sent', 'done', 'failed', 'refused', 'interrupted', 'unknown')),
	error TEXT NOT NULL DEFAULT '',
	sent_at INTEGER NOT NULL,
	answered_at INTEGER
);
CREATE INDEX idx_host_ops_run ON host_ops(run_id, generation, seq);
CREATE INDEX idx_host_ops_open ON host_ops(host_id) WHERE state IN ('sent', 'unknown');
`,
	// v129: the runs a Needs you or active list reads, each kind on its own
	// partial index, so those lists do not read every run that ended. The
	// queries repeat each WHERE word for word, or SQLite cannot use it.
	`
CREATE INDEX idx_runs_live ON runs(workspace_id) WHERE status NOT IN ('completed', 'merged', 'abandoned', 'failed', 'interrupted');
CREATE INDEX idx_runs_review ON runs(workspace_id) WHERE status = 'completed' AND review IN ('ready', 'later');
CREATE INDEX idx_runs_ended_unopened ON runs(workspace_id, member_id, finished_at)
	WHERE finish_unopened = 1 AND status IN ('failed', 'interrupted') AND (status = 'interrupted' OR outcome_unseen = 0);
`,
	// v130: whether a member's next added login starts on for shares, the
	// choice of their last add that made one; on until they choose.
	`
ALTER TABLE members ADD COLUMN share_new_logins INTEGER NOT NULL DEFAULT 1;
`,
	// v131: the knowledge store. An item keeps its current state and every
	// version of its text; knowledge_fts indexes each item's latest version
	// under the item's rowid. reach is the JSON array of workspaces the
	// authoring session reached at write time: [] when no session wrote it,
	// NULL when that session was already gone. Every memory note is copied
	// with its id, and the memory triggers keep each copy in step while
	// memory is the store sessions and members write. A copy is at trust
	// agent whatever its source: a connector's memory.add is stored as
	// source member, so the source cannot prove a person wrote it.
	// knowledge_purges keeps each erased item's id, workspace, reach,
	// session, reason and time, never its text.
	// cite_blobs is the JSON array of the blob each cited file had at the
	// version's commit, "" for a citation not resolved, NULL until the
	// server has looked them up.
	`
CREATE TABLE knowledge_items (
	rowid           INTEGER PRIMARY KEY,
	id              TEXT NOT NULL UNIQUE,
	type            TEXT NOT NULL CHECK (type IN ('rule', 'knowledge', 'lesson', 'decision')),
	directive       INTEGER NOT NULL DEFAULT 0 CHECK (directive = 0 OR (directive = 1 AND type = 'rule' AND expires_at IS NOT NULL)),
	workspace_id    TEXT NOT NULL REFERENCES workspaces(id) ON DELETE CASCADE,
	scope_kind      TEXT NOT NULL CHECK (scope_kind IN ('member', 'run', 'workspace', 'repository', 'path')),
	scope_ref       TEXT NOT NULL DEFAULT '',
	state           TEXT NOT NULL CHECK (state IN ('proposed', 'active', 'superseded', 'invalidated', 'expired')),
	trust           TEXT NOT NULL CHECK (trust IN ('agent', 'validated', 'confirmed', 'authority')),
	version         INTEGER NOT NULL DEFAULT 1,
	superseded_by   TEXT NOT NULL DEFAULT '',
	owner_member_id TEXT NOT NULL DEFAULT '',
	pinned_by       TEXT NOT NULL DEFAULT '',
	pinned_at       INTEGER,
	expires_at      INTEGER,
	note_kind       TEXT NOT NULL DEFAULT '' CHECK (note_kind IN ('', 'decision', 'convention', 'gotcha', 'preference', 'outcome')),
	reach           TEXT,
	created_at      INTEGER NOT NULL,
	updated_at      INTEGER NOT NULL
);
CREATE INDEX idx_knowledge_items_workspace ON knowledge_items(workspace_id, state, type);
CREATE TABLE knowledge_versions (
	item_id          TEXT NOT NULL REFERENCES knowledge_items(id) ON DELETE CASCADE,
	version          INTEGER NOT NULL,
	title            TEXT NOT NULL,
	body             TEXT NOT NULL,
	files            TEXT NOT NULL DEFAULT '',
	source           TEXT NOT NULL CHECK (source IN ('agent', 'member', 'report', 'answer')),
	source_ref       TEXT NOT NULL DEFAULT '',
	hash             TEXT NOT NULL,
	author_member_id TEXT NOT NULL DEFAULT '',
	run_id           TEXT NOT NULL DEFAULT '',
	harness          TEXT NOT NULL DEFAULT '',
	model            TEXT NOT NULL DEFAULT '',
	commit_sha       TEXT NOT NULL DEFAULT '',
	approved_by      TEXT NOT NULL DEFAULT '',
	approved_at      INTEGER,
	cite_blobs       TEXT,
	created_at       INTEGER NOT NULL,
	PRIMARY KEY (item_id, version)
);
CREATE INDEX idx_knowledge_versions_run ON knowledge_versions(run_id, version);
CREATE INDEX idx_knowledge_versions_cites ON knowledge_versions(item_id) WHERE files <> '' AND cite_blobs IS NULL;
CREATE TABLE knowledge_purges (
	item_id      TEXT PRIMARY KEY,
	workspace_id TEXT NOT NULL REFERENCES workspaces(id) ON DELETE CASCADE,
	reason       TEXT NOT NULL,
	reach        TEXT,
	run_id       TEXT NOT NULL DEFAULT '',
	purged_at    INTEGER NOT NULL
);
CREATE VIRTUAL TABLE knowledge_fts USING fts5(title, body, files, tokenize = 'porter unicode61');
INSERT INTO knowledge_fts (knowledge_fts, rank) VALUES ('secure-delete', 1);
CREATE TRIGGER knowledge_fts_delete AFTER DELETE ON knowledge_items BEGIN
	DELETE FROM knowledge_fts WHERE rowid = old.rowid;
END;
INSERT INTO knowledge_items (id, type, workspace_id, scope_kind, scope_ref, state, trust, superseded_by, owner_member_id,
	pinned_by, pinned_at, note_kind, reach, created_at, updated_at)
SELECT m.id, CASE m.kind WHEN 'decision' THEN 'decision' ELSE 'knowledge' END, m.workspace_id,
	CASE m.scope WHEN 'member' THEN 'member' ELSE 'workspace' END,
	CASE m.scope WHEN 'member' THEN COALESCE(NULLIF(m.pinned_by, ''), NULLIF(author.merged_into, ''), m.author_member_id) ELSE '' END,
	CASE WHEN m.invalid_at IS NULL AND m.superseded_by = '' THEN 'active' ELSE 'superseded' END,
	'agent',
	m.superseded_by, COALESCE(NULLIF(author.merged_into, ''), m.author_member_id), m.pinned_by, m.pinned_at, m.kind,
	CASE WHEN m.run_id = '' THEN '[]'
		WHEN EXISTS (SELECT 1 FROM visible_runs WHERE id = m.run_id) THEN (SELECT json_group_array(w) FROM (
			SELECT workspace_id AS w FROM visible_runs WHERE id = m.run_id UNION SELECT workspace_id FROM run_repos WHERE run_id = m.run_id)) END,
	m.created_at, m.updated_at
FROM memory m LEFT JOIN members author ON author.id = m.author_member_id
ORDER BY m.rowid;
INSERT INTO knowledge_versions (item_id, version, title, body, files, source, source_ref, hash, author_member_id, run_id,
	harness, commit_sha, created_at)
SELECT id, 1, title, body, files, source, source_ref, hash, author_member_id, run_id, harness, commit_sha, created_at
FROM memory ORDER BY rowid;
INSERT INTO knowledge_fts (rowid, title, body, files)
SELECT i.rowid, v.title, v.body, v.files FROM knowledge_items i JOIN knowledge_versions v ON v.item_id = i.id AND v.version = i.version;
CREATE TRIGGER knowledge_fts_version AFTER INSERT ON knowledge_versions BEGIN
	DELETE FROM knowledge_fts WHERE rowid = (SELECT rowid FROM knowledge_items WHERE id = new.item_id);
	INSERT INTO knowledge_fts (rowid, title, body, files)
		SELECT rowid, new.title, new.body, new.files FROM knowledge_items WHERE id = new.item_id;
END;
CREATE TRIGGER knowledge_memory_insert AFTER INSERT ON memory BEGIN
	INSERT INTO knowledge_items (id, type, workspace_id, scope_kind, scope_ref, state, trust, superseded_by, owner_member_id,
		pinned_by, pinned_at, note_kind, reach, created_at, updated_at)
	VALUES (new.id, CASE new.kind WHEN 'decision' THEN 'decision' ELSE 'knowledge' END, new.workspace_id,
		CASE new.scope WHEN 'member' THEN 'member' ELSE 'workspace' END,
		CASE new.scope WHEN 'member' THEN COALESCE(NULLIF(new.pinned_by, ''),
			(SELECT NULLIF(merged_into, '') FROM members WHERE id = new.author_member_id), new.author_member_id) ELSE '' END,
		CASE WHEN new.invalid_at IS NULL AND new.superseded_by = '' THEN 'active' ELSE 'superseded' END,
		'agent',
		new.superseded_by, COALESCE((SELECT NULLIF(merged_into, '') FROM members WHERE id = new.author_member_id), new.author_member_id),
		new.pinned_by, new.pinned_at, new.kind,
		CASE WHEN new.run_id = '' THEN '[]'
			WHEN EXISTS (SELECT 1 FROM visible_runs WHERE id = new.run_id) THEN (SELECT json_group_array(w) FROM (
				SELECT workspace_id AS w FROM visible_runs WHERE id = new.run_id UNION SELECT workspace_id FROM run_repos WHERE run_id = new.run_id)) END,
		new.created_at, new.updated_at);
	INSERT INTO knowledge_versions (item_id, version, title, body, files, source, source_ref, hash, author_member_id, run_id,
		harness, commit_sha, created_at)
	VALUES (new.id, 1, new.title, new.body, new.files, new.source, new.source_ref, new.hash, new.author_member_id, new.run_id,
		new.harness, new.commit_sha, new.created_at);
END;
CREATE TRIGGER knowledge_memory_update AFTER UPDATE ON memory BEGIN
	UPDATE knowledge_items SET
		scope_kind = CASE new.scope WHEN 'member' THEN 'member' ELSE 'workspace' END,
		scope_ref = CASE new.scope WHEN 'member' THEN COALESCE(NULLIF(new.pinned_by, ''),
			(SELECT NULLIF(merged_into, '') FROM members WHERE id = new.author_member_id), new.author_member_id) ELSE '' END,
		state = CASE WHEN new.invalid_at IS NULL AND new.superseded_by = '' THEN 'active' ELSE 'superseded' END,
		superseded_by = new.superseded_by, pinned_by = new.pinned_by, pinned_at = new.pinned_at, updated_at = new.updated_at
	WHERE id = new.id;
END;
CREATE TRIGGER knowledge_memory_rewrite AFTER UPDATE OF title, body, files, source_ref, author_member_id, harness, commit_sha ON memory
WHEN new.title IS NOT old.title OR new.body IS NOT old.body OR new.files IS NOT old.files OR new.source_ref IS NOT old.source_ref
	OR new.author_member_id IS NOT old.author_member_id OR new.harness IS NOT old.harness OR new.commit_sha IS NOT old.commit_sha
BEGIN
	INSERT INTO knowledge_versions (item_id, version, title, body, files, source, source_ref, hash, author_member_id, run_id,
		harness, commit_sha, created_at)
	SELECT new.id, version + 1, new.title, new.body, new.files, new.source, new.source_ref, new.hash, new.author_member_id,
		new.run_id, new.harness, new.commit_sha, new.updated_at
	FROM knowledge_items WHERE id = new.id;
	UPDATE knowledge_items SET version = version + 1,
		owner_member_id = COALESCE((SELECT NULLIF(merged_into, '') FROM members WHERE id = new.author_member_id), new.author_member_id)
	WHERE id = new.id;
END;
CREATE TRIGGER knowledge_memory_delete AFTER DELETE ON memory BEGIN
	DELETE FROM knowledge_items WHERE id = old.id;
END;
`,
	// v132: questions a session asks its owner, kept only in workspaces
	// with questions on. source is ask, report or needs-input; options is
	// a JSON list of {id, label}; times are nanoseconds, deadline only with
	// a default. The deadline sweep reads idx_questions_due, Needs you
	// idx_questions_open.
	`
ALTER TABLE workspaces ADD COLUMN questions INTEGER NOT NULL DEFAULT 0;
CREATE TABLE questions (
	id TEXT PRIMARY KEY,
	run_id TEXT NOT NULL REFERENCES runs(id) ON DELETE CASCADE,
	workspace_id TEXT NOT NULL REFERENCES workspaces(id) ON DELETE CASCADE,
	owner_member_id TEXT NOT NULL,
	source TEXT NOT NULL CHECK (source IN ('ask', 'report', 'needs-input')),
	idempotency_key TEXT NOT NULL,
	text TEXT NOT NULL,
	options TEXT NOT NULL DEFAULT '[]',
	asker_pick TEXT NOT NULL DEFAULT '',
	asker_reason TEXT NOT NULL DEFAULT '',
	default_option TEXT NOT NULL DEFAULT '',
	deadline INTEGER,
	urgency TEXT NOT NULL CHECK (urgency IN ('blocking', 'soon', 'fyi')),
	in_person INTEGER NOT NULL DEFAULT 0,
	state TEXT NOT NULL CHECK (state IN ('open', 'answered', 'defaulted', 'answered_late', 'withdrawn',
		'answered_by_standing', 'overruled', 'superseded', 'dismissed')),
	answer TEXT NOT NULL DEFAULT '',
	answered_by TEXT NOT NULL DEFAULT '',
	answered_through TEXT NOT NULL DEFAULT '',
	answered_device TEXT NOT NULL DEFAULT '',
	created_at INTEGER NOT NULL,
	closed_at INTEGER,
	UNIQUE (run_id, idempotency_key)
);
CREATE INDEX idx_questions_open ON questions(workspace_id, owner_member_id) WHERE state = 'open';
CREATE INDEX idx_questions_due ON questions(deadline) WHERE state = 'open' AND deadline IS NOT NULL;
CREATE INDEX idx_questions_run ON questions(run_id, state);
`,
	// v133: who last moved an item out of active or proposed, and why, and
	// the expiries the sweep has yet to mark. A purge tombstone keeps the
	// item's stored reach, the hash of its normalized text, never the text,
	// and the member who removed it, so an import can tell a removed note.
	`
ALTER TABLE knowledge_items ADD COLUMN state_by TEXT NOT NULL DEFAULT '';
ALTER TABLE knowledge_items ADD COLUMN state_reason TEXT NOT NULL DEFAULT '';
CREATE INDEX idx_knowledge_items_expires ON knowledge_items(expires_at) WHERE expires_at IS NOT NULL AND state IN ('active', 'proposed');
ALTER TABLE knowledge_purges ADD COLUMN hash TEXT NOT NULL DEFAULT '';
ALTER TABLE knowledge_purges ADD COLUMN removed_by TEXT NOT NULL DEFAULT '';
`,
	// v134: Needs you lists the questions of a member's sessions that took
	// their default since the member last looked, live or ended.
	`
CREATE INDEX idx_questions_defaulted ON questions(workspace_id, owner_member_id, closed_at) WHERE state = 'defaulted';
`,
	// v135: the most live sessions, subsessions included, one member may
	// own; 0 is no limit.
	`
ALTER TABLE server_run_limits ADD COLUMN max_live_sessions_per_member INTEGER NOT NULL DEFAULT 0 CHECK (max_live_sessions_per_member >= 0);
`,
	// v136: what a member lets their delegate do per workspace without
	// asking, the most a workspace's admins let any grant in it reach, and
	// a member's Pause (store/delegate_grant.go). Every change is a new
	// version row; capabilities sit in their own tables so a new name
	// rebuilds only those. A workspace with no ceiling row has the default
	// ceiling. The audit columns say under which authority a call passed.
	`
CREATE TABLE delegate_grants (
	id            TEXT PRIMARY KEY,
	member_id     TEXT NOT NULL REFERENCES members(id) ON DELETE CASCADE,
	workspace_id  TEXT NOT NULL REFERENCES workspaces(id) ON DELETE CASCADE,
	delegate_kind TEXT NOT NULL,
	version       INTEGER NOT NULL CHECK (version >= 1),
	created_at    INTEGER NOT NULL,
	UNIQUE (member_id, workspace_id, delegate_kind)
);
CREATE TABLE delegate_grant_versions (
	grant_id       TEXT NOT NULL REFERENCES delegate_grants(id) ON DELETE CASCADE,
	version        INTEGER NOT NULL,
	revoked        INTEGER NOT NULL CHECK (revoked IN (0, 1)),
	expires_at     INTEGER,
	written_by     TEXT NOT NULL,
	written_via    TEXT NOT NULL,
	written_device TEXT NOT NULL DEFAULT '',
	from_card      TEXT NOT NULL DEFAULT '',
	created_at     INTEGER NOT NULL,
	PRIMARY KEY (grant_id, version)
);
CREATE TABLE delegate_grant_capabilities (
	grant_id   TEXT NOT NULL,
	version    INTEGER NOT NULL,
	capability TEXT NOT NULL CHECK (capability IN ('observe', 'answer.questions', 'answer.permissions',
		'act.message', 'act.launch', 'act.steer', 'act.close', 'act.pr_create', 'merge.when', 'directive.broadcast')),
	PRIMARY KEY (grant_id, version, capability),
	FOREIGN KEY (grant_id, version) REFERENCES delegate_grant_versions(grant_id, version) ON DELETE CASCADE
);
CREATE TABLE delegate_ceilings (
	workspace_id   TEXT NOT NULL REFERENCES workspaces(id) ON DELETE CASCADE,
	version        INTEGER NOT NULL CHECK (version >= 1),
	written_by     TEXT NOT NULL,
	written_via    TEXT NOT NULL,
	written_device TEXT NOT NULL DEFAULT '',
	created_at     INTEGER NOT NULL,
	PRIMARY KEY (workspace_id, version)
);
CREATE TABLE delegate_ceiling_capabilities (
	workspace_id TEXT NOT NULL,
	version      INTEGER NOT NULL,
	capability   TEXT NOT NULL CHECK (capability IN ('observe', 'answer.questions', 'answer.permissions',
		'act.message', 'act.launch', 'act.steer', 'act.close', 'act.pr_create', 'merge.when', 'directive.broadcast')),
	PRIMARY KEY (workspace_id, version, capability),
	FOREIGN KEY (workspace_id, version) REFERENCES delegate_ceilings(workspace_id, version) ON DELETE CASCADE
);
CREATE TABLE delegate_pauses (
	member_id TEXT PRIMARY KEY REFERENCES members(id) ON DELETE CASCADE,
	paused_at INTEGER NOT NULL,
	paused_by TEXT NOT NULL,
	via       TEXT NOT NULL,
	device    TEXT NOT NULL DEFAULT ''
);
ALTER TABLE audit ADD COLUMN origin TEXT NOT NULL DEFAULT '';
ALTER TABLE audit ADD COLUMN need_key TEXT NOT NULL DEFAULT '';
ALTER TABLE audit ADD COLUMN approval TEXT NOT NULL DEFAULT '' CHECK (approval IN ('', 'grant', 'rule', 'auto', 'card'));
ALTER TABLE audit ADD COLUMN grant_id TEXT NOT NULL DEFAULT '';
ALTER TABLE audit ADD COLUMN grant_version INTEGER NOT NULL DEFAULT 0;
ALTER TABLE audit ADD COLUMN card_id TEXT NOT NULL DEFAULT '';
`,
	// v137: the per-workspace knowledge switch, off (the old brief) for
	// every workspace until an admin turns it on.
	`
ALTER TABLE workspaces ADD COLUMN knowledge INTEGER NOT NULL DEFAULT 0;
`,
	// v138: when and by whom a person last set a workspace's questions,
	// read back from the timeline note the setting writes. A workspace
	// nobody set it in gets questions on, as a new workspace does.
	`
ALTER TABLE workspaces ADD COLUMN questions_set_at INTEGER;
ALTER TABLE workspaces ADD COLUMN questions_set_by TEXT;
WITH notes AS (
	SELECT workspace_id, ts, actor_id, ROW_NUMBER() OVER (PARTITION BY workspace_id ORDER BY seq DESC) AS latest
	FROM events WHERE type = 'workspace.timeline' AND json_extract(payload, '$.kind') = 'note'
		AND json_extract(payload, '$.message') IN ('workspace settings: questions set to on', 'workspace settings: questions set to off')
)
UPDATE workspaces SET (questions_set_at, questions_set_by) =
	(SELECT ts, actor_id FROM notes WHERE notes.workspace_id = workspaces.id AND latest = 1);
UPDATE workspaces SET questions = 1 WHERE questions_set_at IS NULL;
`,
	// v139: context packs and their deliveries. A delivery is one pack
	// given to a session, in id order per session; seq is the session's
	// context version. Its lines name every item version and session the
	// pack shows, in order, and outlive the pack: deleting a version, or a
	// session, deletes every pack that names it, since its text is in the
	// pack, and keeps the text-free delivery and lines. AUTOINCREMENT keeps
	// a deleted session's delivery id from naming another's. attempt names
	// the launch or open that gave the pack, so its retries find it.
	// knowledge_resolves marks a session whose context must be resolved
	// again: generation counts marks, resolved is the newest one a recorded
	// pack covers, recorded the newest generation that recorded a pack,
	// error the last failed resolve's. A purged line names a version or
	// session already gone when the pack was rendered, and shows no text.
	`
CREATE TABLE knowledge_deliveries (
	id           INTEGER PRIMARY KEY AUTOINCREMENT,
	run_id       TEXT NOT NULL REFERENCES runs(id) ON DELETE CASCADE,
	seq          INTEGER NOT NULL CHECK (seq > 0),
	hash         TEXT NOT NULL,
	event        TEXT NOT NULL CHECK (event IN ('launch', 'open', 'update')),
	channel      TEXT NOT NULL,
	attempt      TEXT NOT NULL DEFAULT '',
	file_state   TEXT NOT NULL CHECK (file_state IN ('pending', 'written', 'failed', 'superseded')),
	file_error   TEXT NOT NULL DEFAULT '',
	notice_state TEXT NOT NULL CHECK (notice_state IN ('none', 'owed', 'sent', 'retired')),
	notice_key   TEXT NOT NULL DEFAULT '',
	notice_error TEXT NOT NULL DEFAULT '',
	created_at   INTEGER NOT NULL,
	written_at   INTEGER,
	noticed_at   INTEGER
);
CREATE INDEX idx_knowledge_deliveries_run ON knowledge_deliveries(run_id, id);
CREATE INDEX idx_knowledge_deliveries_attempt ON knowledge_deliveries(run_id, attempt) WHERE attempt <> '';
CREATE TABLE knowledge_resolves (
	run_id     TEXT PRIMARY KEY REFERENCES runs(id) ON DELETE CASCADE,
	generation INTEGER NOT NULL CHECK (generation > 0),
	resolved   INTEGER NOT NULL DEFAULT 0,
	recorded   INTEGER NOT NULL DEFAULT 0,
	cause      TEXT NOT NULL,
	error      TEXT NOT NULL DEFAULT '',
	marked_at  INTEGER NOT NULL
);
CREATE TABLE knowledge_packs (
	delivery_id INTEGER PRIMARY KEY REFERENCES knowledge_deliveries(id) ON DELETE CASCADE,
	body        TEXT NOT NULL
);
CREATE TABLE knowledge_delivery_items (
	delivery_id INTEGER NOT NULL REFERENCES knowledge_deliveries(id) ON DELETE CASCADE,
	position    INTEGER NOT NULL,
	item_id     TEXT NOT NULL DEFAULT '',
	version     INTEGER NOT NULL DEFAULT 0,
	run_id      TEXT NOT NULL DEFAULT '',
	block       TEXT NOT NULL CHECK (block IN ('authority', 'reference')),
	shown       TEXT NOT NULL CHECK (shown IN ('full', 'indexed', 'title', 'withdrawn', 'omitted', 'purged')),
	why         TEXT NOT NULL DEFAULT '',
	PRIMARY KEY (delivery_id, position),
	CHECK ((item_id <> '' AND version > 0 AND run_id = '') OR (item_id = '' AND version = 0 AND run_id <> ''))
);
CREATE INDEX idx_knowledge_delivery_items_version ON knowledge_delivery_items(item_id, version);
CREATE INDEX idx_knowledge_delivery_items_run ON knowledge_delivery_items(run_id);
CREATE TRIGGER knowledge_packs_version_purge AFTER DELETE ON knowledge_versions BEGIN
	DELETE FROM knowledge_packs WHERE delivery_id IN (
		SELECT delivery_id FROM knowledge_delivery_items WHERE item_id = old.item_id AND version = old.version);
END;
CREATE TRIGGER knowledge_packs_run_purge AFTER DELETE ON runs BEGIN
	DELETE FROM knowledge_packs WHERE delivery_id IN (
		SELECT delivery_id FROM knowledge_delivery_items WHERE run_id = old.id);
END;
`,
	// v140: each checkout's latest run.diff of a session, read without
	// walking back through the session's other snapshots.
	`
CREATE INDEX idx_events_run_diff_repo ON events (run_id, json_extract(payload, '$.repo'), seq) WHERE type = 'run.diff';
`,
	// v141: a session whose owner received it by handoff and has not
	// adopted it, which no grant reaches. Before this, a session whose owner
	// was not its launcher stayed outside every grant, so those, and every
	// session a handoff ever moved, start marked.
	`
ALTER TABLE runs ADD COLUMN adoption_needed INTEGER NOT NULL DEFAULT 0;
UPDATE runs SET adoption_needed = 1 WHERE home_member_id IS NOT member_id
	OR EXISTS (SELECT 1 FROM handoff_outbox h WHERE h.run_id = runs.id);
UPDATE runs SET adoption_needed = 1 WHERE id IN (
	SELECT rc.run_id FROM run_children rc JOIN runs parent ON parent.id = rc.parent_run_id
	WHERE rc.detached = 0 AND parent.adoption_needed = 1);
`,
	// v142: no table changes. A server from here on reads the cloudfield
	// data directory, database and config names; one from before refuses
	// this database, so it never starts on a host that uses them.
	`
SELECT 1;
`,
	// v143: one row per need a member's delegate acted on
	// (store/delegate_action.go), written intended before the call runs, so
	// a second call for the need is refused and one a restart cut off is
	// found uncertain. grant_id is '' for a call a person approved on a card.
	`
CREATE TABLE delegate_actions (
	member_id     TEXT NOT NULL REFERENCES members(id) ON DELETE CASCADE,
	need_key      TEXT NOT NULL,
	call          TEXT NOT NULL,
	grant_id      TEXT NOT NULL DEFAULT '',
	grant_version INTEGER NOT NULL DEFAULT 0,
	state         TEXT NOT NULL CHECK (state IN ('intended', 'done', 'failed', 'uncertain')),
	at            INTEGER NOT NULL,
	UNIQUE (member_id, need_key)
);
`,
	// v144: each branch of an ended session Cloudfield has not published,
	// one row per repository (store/publish_refusals.go). updated_at is
	// nanoseconds.
	`
CREATE TABLE run_publish_refusals (
	run_id       TEXT NOT NULL REFERENCES runs(id) ON DELETE CASCADE,
	repo_key     TEXT NOT NULL,
	workspace_id TEXT NOT NULL,
	branch       TEXT NOT NULL,
	refused_tip  TEXT NOT NULL,
	head         TEXT NOT NULL,
	size         INTEGER NOT NULL CHECK (size >= 0),
	whole        INTEGER NOT NULL CHECK (whole IN (0, 1)),
	bound        INTEGER NOT NULL CHECK (bound > 0),
	outcome      TEXT NOT NULL CHECK (outcome IN ('refused', 'branch-moved', 'branch-deleted')),
	updated_at   INTEGER NOT NULL,
	PRIMARY KEY (run_id, repo_key)
);
`,
	// v145: each member's queue of events, one per need
	// (store/member_event.go). payload holds the typed fields the policy
	// step routed on, never agent text; objective_id waits for objectives.
	`
CREATE TABLE member_events (
	id           TEXT PRIMARY KEY,
	member_id    TEXT NOT NULL REFERENCES members(id) ON DELETE CASCADE,
	need_key     TEXT NOT NULL,
	kind         TEXT NOT NULL,
	priority     INTEGER NOT NULL,
	run_id       TEXT NOT NULL DEFAULT '',
	objective_id TEXT NOT NULL DEFAULT '',
	payload      TEXT NOT NULL,
	state        TEXT NOT NULL CHECK (state IN ('open', 'handled', 'digest', 'inbox', 'woken', 'dropped', 'over_budget')),
	attempts     INTEGER NOT NULL DEFAULT 0,
	created_at   INTEGER NOT NULL,
	handled_at   INTEGER,
	UNIQUE (member_id, need_key)
);
`,
	// v146: each member's wake batches (store/wake_batch.go), and the
	// watches a grant keeps from expiring (store/watch_hold.go).
	`
CREATE TABLE wake_batches (
	id        TEXT PRIMARY KEY,
	member_id TEXT NOT NULL REFERENCES members(id) ON DELETE CASCADE,
	state     TEXT NOT NULL CHECK (state IN ('open', 'closed')),
	blocking  INTEGER NOT NULL CHECK (blocking IN (0, 1)),
	deadline  INTEGER,
	opened_at INTEGER NOT NULL,
	closes_at INTEGER NOT NULL,
	closed_at INTEGER
);
CREATE UNIQUE INDEX idx_wake_batches_open ON wake_batches(member_id) WHERE state = 'open';
ALTER TABLE member_events ADD COLUMN batch_id TEXT REFERENCES wake_batches(id) ON DELETE SET NULL;
CREATE INDEX idx_member_events_batch ON member_events(batch_id) WHERE batch_id IS NOT NULL;
ALTER TABLE watches ADD COLUMN held INTEGER NOT NULL DEFAULT 0 CHECK (held IN (0, 1));
CREATE INDEX idx_watches_held ON watches(created_at) WHERE held = 1;
`,
	// v147: the member each context pack was resolved for, '' for a pack
	// recorded before this, and whether a pack that goes with a session's
	// first message was given: '' for a pack whose route gives it at
	// launch, waiting until that message is sent, then given or not_given
	// with the reason. A session that ends, or switches to Standard, leaves
	// no pack waiting, in the same write.
	`
ALTER TABLE knowledge_deliveries ADD COLUMN member_id TEXT NOT NULL DEFAULT '';
ALTER TABLE knowledge_deliveries ADD COLUMN first_message TEXT NOT NULL DEFAULT ''
	CHECK (first_message IN ('', 'waiting', 'given', 'not_given'));
ALTER TABLE knowledge_deliveries ADD COLUMN first_message_reason TEXT NOT NULL DEFAULT '';
CREATE TRIGGER knowledge_first_message_run_end AFTER UPDATE OF status ON runs
WHEN new.status IN ('completed', 'merged', 'abandoned', 'failed', 'interrupted') BEGIN
	UPDATE knowledge_deliveries SET first_message = 'not_given', first_message_reason = 'the session ended before its first message'
	WHERE run_id = new.id AND first_message = 'waiting';
END;
CREATE TRIGGER knowledge_first_message_to_standard AFTER UPDATE OF acp ON runs
WHEN old.acp = 1 AND new.acp = 0 BEGIN
	UPDATE knowledge_deliveries SET first_message = 'not_given', first_message_reason = 'the session switched to Standard before its first message'
	WHERE run_id = new.id AND first_message = 'waiting';
END;
`,
	// v148: a delivery holds two forms of its pack: body, the whole pack,
	// and inline_body, what its route gave the agent, '' where the route
	// gave nothing. Each line names its form, and positions count within
	// it. A pack recorded before this was given on its route whole, so it
	// is both forms. unreached is an open whose route gave the running
	// agent nothing, kept on the delivery so a purge of its pack leaves it.
	// The purge triggers name the rebuilt table, so they are created again
	// after it.
	`
ALTER TABLE knowledge_deliveries ADD COLUMN unreached INTEGER NOT NULL DEFAULT 0 CHECK (unreached IN (0, 1));
ALTER TABLE knowledge_packs ADD COLUMN inline_body TEXT NOT NULL DEFAULT '';
UPDATE knowledge_packs SET inline_body = body;
DROP TRIGGER knowledge_packs_version_purge;
DROP TRIGGER knowledge_packs_run_purge;
CREATE TABLE knowledge_delivery_items_v148 (
	delivery_id INTEGER NOT NULL REFERENCES knowledge_deliveries(id) ON DELETE CASCADE,
	form        TEXT NOT NULL CHECK (form IN ('inline', 'file')),
	position    INTEGER NOT NULL,
	item_id     TEXT NOT NULL DEFAULT '',
	version     INTEGER NOT NULL DEFAULT 0,
	run_id      TEXT NOT NULL DEFAULT '',
	block       TEXT NOT NULL CHECK (block IN ('authority', 'reference')),
	shown       TEXT NOT NULL CHECK (shown IN ('full', 'indexed', 'title', 'withdrawn', 'omitted', 'purged')),
	why         TEXT NOT NULL DEFAULT '',
	PRIMARY KEY (delivery_id, form, position),
	CHECK ((item_id <> '' AND version > 0 AND run_id = '') OR (item_id = '' AND version = 0 AND run_id <> ''))
);
INSERT INTO knowledge_delivery_items_v148 (delivery_id, form, position, item_id, version, run_id, block, shown, why)
SELECT i.delivery_id, f.form, i.position, i.item_id, i.version, i.run_id, i.block, i.shown, i.why
FROM knowledge_delivery_items i CROSS JOIN (SELECT 'inline' AS form UNION ALL SELECT 'file') f;
DROP TABLE knowledge_delivery_items;
ALTER TABLE knowledge_delivery_items_v148 RENAME TO knowledge_delivery_items;
CREATE INDEX idx_knowledge_delivery_items_version ON knowledge_delivery_items(item_id, version);
CREATE INDEX idx_knowledge_delivery_items_run ON knowledge_delivery_items(run_id);
CREATE TRIGGER knowledge_packs_version_purge AFTER DELETE ON knowledge_versions BEGIN
	DELETE FROM knowledge_packs WHERE delivery_id IN (
		SELECT delivery_id FROM knowledge_delivery_items WHERE item_id = old.item_id AND version = old.version);
END;
CREATE TRIGGER knowledge_packs_run_purge AFTER DELETE ON runs BEGIN
	DELETE FROM knowledge_packs WHERE delivery_id IN (
		SELECT delivery_id FROM knowledge_delivery_items WHERE run_id = old.id);
END;
`,
	// v149: the model each member's assistant uses, for the agent
	// model_agent names, '' leaving the agent's default; and the model the
	// agent reported when it created the assistant's harness session, ''
	// where unknown (store/assistant.go).
	`
ALTER TABLE assistant_settings ADD COLUMN model TEXT NOT NULL DEFAULT '';
ALTER TABLE assistant_settings ADD COLUMN model_agent TEXT NOT NULL DEFAULT '';
ALTER TABLE assistant_sessions ADD COLUMN default_model TEXT NOT NULL DEFAULT '';
`,
	// v150: the member turned the assistant off (store/assistant.go); a
	// member who never did keeps it on. A watch the member made that the
	// assistant adopted keeps notifying while it is off (store/watch.go).
	`
ALTER TABLE assistant_settings ADD COLUMN assistant_off INTEGER NOT NULL DEFAULT 0;
ALTER TABLE watches ADD COLUMN adopted INTEGER NOT NULL DEFAULT 0;
`,
	// v151: run_publish_refusals also keeps a session's final commit or
	// publish that failed, with git's error, and a checkout the server
	// kept; those rows have no bound. The table is rebuilt to change its
	// checks.
	`
CREATE TABLE run_publish_refusals_v151 (
	run_id       TEXT NOT NULL REFERENCES runs(id) ON DELETE CASCADE,
	repo_key     TEXT NOT NULL,
	workspace_id TEXT NOT NULL,
	branch       TEXT NOT NULL,
	refused_tip  TEXT NOT NULL,
	head         TEXT NOT NULL,
	size         INTEGER NOT NULL CHECK (size >= 0),
	whole        INTEGER NOT NULL CHECK (whole IN (0, 1)),
	bound        INTEGER NOT NULL,
	outcome      TEXT NOT NULL CHECK (outcome IN ('refused', 'branch-moved', 'branch-deleted', 'commit-failed', 'publish-failed', 'checkout-kept')),
	error        TEXT NOT NULL DEFAULT '' CHECK (length(error) <= 2048),
	updated_at   INTEGER NOT NULL,
	PRIMARY KEY (run_id, repo_key),
	CHECK (bound > 0 OR outcome IN ('commit-failed', 'publish-failed', 'checkout-kept'))
);
INSERT INTO run_publish_refusals_v151 (run_id, repo_key, workspace_id, branch, refused_tip, head, size, whole, bound, outcome, updated_at)
SELECT run_id, repo_key, workspace_id, branch, refused_tip, head, size, whole, bound, outcome, updated_at FROM run_publish_refusals;
DROP TABLE run_publish_refusals;
ALTER TABLE run_publish_refusals_v151 RENAME TO run_publish_refusals;
`,
	// v152: the history of a member's questions reads the closed questions
	// of their sessions, the last closed first.
	`
CREATE INDEX idx_questions_closed ON questions(owner_member_id, closed_at, id) WHERE state <> 'open';
`,
	// v153: a session's pull requests keep their title, branches and draft
	// state (store/insights.go).
	`
ALTER TABLE run_pull_requests ADD COLUMN title TEXT NOT NULL DEFAULT '';
ALTER TABLE run_pull_requests ADD COLUMN head_branch TEXT NOT NULL DEFAULT '';
ALTER TABLE run_pull_requests ADD COLUMN base_branch TEXT NOT NULL DEFAULT '';
ALTER TABLE run_pull_requests ADD COLUMN draft INTEGER NOT NULL DEFAULT 0;
`,
	// v154: no device waits for approval (sshd/edge.go). A member's
	// pending device is registered. An open invitation whose device was
	// denied is revoked, since it would now admit that account. A device
	// on an invitation is deleted: its account registers a device again
	// when it signs in with the invitation, as accepting one always
	// deleted them.
	`
UPDATE member_devices SET status = 'registered' WHERE status = 'pending' AND member_id IS NOT NULL;
DELETE FROM identity_invitations WHERE consumed_at IS NULL AND id IN
	(SELECT invitation_id FROM member_devices WHERE invitation_id IS NOT NULL AND status = 'revoked');
DELETE FROM member_devices WHERE invitation_id IS NOT NULL;
`,
	// v155: the sign-in accounts the server let go (store/identity.go):
	// by removing their member, unlinking them, or the edge deleting them.
	// Binding the account again forgets it.
	`
CREATE TABLE removed_accounts (
	provider   TEXT NOT NULL,
	subject    TEXT NOT NULL,
	removed_at INTEGER NOT NULL,
	reason     TEXT NOT NULL CHECK (reason IN ('member-removed', 'unlinked', 'account-deleted')),
	PRIMARY KEY (provider, subject)
);
`,
	// v156: a tailnet login admits nobody new (sshd/whois.go). A member one
	// left pending never had access and is deleted, unless it owns
	// sessions, schedules, workspaces or grants, or rows that reference
	// members without ON DELETE CASCADE; the server lists those at start.
	`
DELETE FROM members WHERE pending = 1 AND merged_into = ''
	AND NOT EXISTS (SELECT 1 FROM runs WHERE members.id IN (member_id, account_member_id, home_member_id, requested_account_member_id))
	AND NOT EXISTS (SELECT 1 FROM run_account_segments WHERE account_member_id = members.id)
	AND NOT EXISTS (SELECT 1 FROM run_costs WHERE member_id = members.id)
	AND NOT EXISTS (SELECT 1 FROM schedules WHERE member_id = members.id)
	AND NOT EXISTS (SELECT 1 FROM profile_snapshots WHERE member_id = members.id)
	AND NOT EXISTS (SELECT 1 FROM workspaces WHERE owner_member_id = members.id)
	AND NOT EXISTS (SELECT 1 FROM workspace_grants WHERE member_id = members.id)
	AND NOT EXISTS (SELECT 1 FROM account_shares WHERE members.id IN (owner_member_id, grantee_member_id));
`,
	// v157: the agent's running cost a session was last charged
	// (store/runs.go). -1 is a session from before the column, until
	// CopyAgentCosts fills it at the server's first start.
	`
ALTER TABLE runs ADD COLUMN agent_cost REAL DEFAULT 0;
UPDATE runs SET agent_cost = -1;
`,
	// v158: the side questions people ask a session's agent beside its
	// conversation (store/side_questions.go); times are nanoseconds. A
	// session has at most one pending.
	`
CREATE TABLE side_questions (
	id TEXT PRIMARY KEY,
	run_id TEXT NOT NULL REFERENCES runs(id) ON DELETE CASCADE,
	workspace_id TEXT NOT NULL REFERENCES workspaces(id) ON DELETE CASCADE,
	asker_member_id TEXT NOT NULL,
	conversation TEXT NOT NULL,
	question TEXT NOT NULL,
	answer TEXT NOT NULL DEFAULT '',
	state TEXT NOT NULL CHECK (state IN ('pending', 'answered', 'failed')),
	error TEXT NOT NULL DEFAULT '',
	idempotency_key TEXT NOT NULL,
	created_at INTEGER NOT NULL,
	answered_at INTEGER,
	UNIQUE (run_id, idempotency_key)
);
CREATE UNIQUE INDEX idx_side_questions_pending ON side_questions(run_id) WHERE state = 'pending';
`,
	// v159: a session can be open with no sandbox (store/session_cap.go):
	// sandbox_released_at is when its sandbox was found gone, and such a
	// session does not count toward the live session limit. cause is why a
	// message waits in the room for the agent (store/collaboration.go).
	`
ALTER TABLE runs ADD COLUMN sandbox_released_at INTEGER;
ALTER TABLE room_messages ADD COLUMN cause TEXT NOT NULL DEFAULT ''
	CHECK (cause IN ('', 'sandbox', 'agent_not_running', 'conversation_not_open'));
`,
	// v160: when the edge last vouched for a device (sshd/device_lease.go),
	// which a direct or tailnet connection of it needs within the lease. A
	// device from before counts as vouched for at the upgrade.
	`
ALTER TABLE member_devices ADD COLUMN signed_in_at INTEGER NOT NULL DEFAULT 0;
UPDATE member_devices SET signed_in_at = unixepoch() * 1000000000;
`,
	// v161: existing sessions keep their launch behavior. Every existing
	// member choice was on; an explicit off now survives too.
	`
ALTER TABLE runs ADD COLUMN prompt_policy TEXT NOT NULL DEFAULT '' CHECK (prompt_policy IN ('', 'ask', 'allow'));
ALTER TABLE member_auto_allow ADD COLUMN state TEXT NOT NULL DEFAULT 'on' CHECK (state IN ('on', 'off'));
`,
	// v162: who named a session's branch (store/runs.go): empty while the
	// name may still change, agent, fallback (the server, at the end of the
	// first turn, when something outside took the name or when the session
	// ended), or launch. The sessions before it keep the names they have.
	`
ALTER TABLE runs ADD COLUMN branch_source TEXT NOT NULL DEFAULT ''
	CHECK (branch_source IN ('', 'agent', 'fallback', 'launch'));
UPDATE runs SET branch_source = 'fallback' WHERE spare = 0;
`,
	// v163: no session keeps its sandbox after it ends, so an ended
	// session's reason no longer says it does: the retained suffix goes,
	// and the reasons for a kept sandbox that went read closed. A cleanup
	// note after either stays.
	`
WITH rewrite(retained, closed) AS (VALUES
	('closed; retained container', 'closed'),
	('agent reported success; retained container', 'agent reported success'),
	('agent reported failure; retained container', 'agent reported failure'),
	('retained container expired', 'closed'),
	('retained container unavailable', 'closed'),
	('retained container reclaimed for disk space', 'closed'))
UPDATE runs SET reason = closed || substr(reason, length(retained) + 1) FROM rewrite
WHERE status IN ('completed', 'merged', 'abandoned', 'failed', 'interrupted')
	AND (reason = retained OR substr(reason, 1, length(retained) + 2) = retained || '; ');
`,
	// v164: the prefix of the branch names Cloudfield gives a workspace's
	// sessions (store/sqlite.go): NULL until an admin sets one, which reads
	// as domain.DefaultBranchPrefix; '' names them at the top level.
	`
ALTER TABLE workspaces ADD COLUMN branch_prefix TEXT;
`,
	// v165: when a person last used an open session (store/runs.go), which
	// releases its sandbox once it is old enough. The server fills it for
	// the open sessions from before at its first start.
	`
ALTER TABLE runs ADD COLUMN last_used_at INTEGER;
`,
	// v166: versioned questions (store/questions.go). question_versions
	// keeps every version a question had, each under the idempotency key
	// that asked it, so a retry compares against what that key asked and
	// history shows replaced pictures. The answer columns record what a
	// person or the deadline chose and the version chosen from; answer
	// stays as it was for rows from before them. A default never names a
	// person, and a person's answer is never a default. deadline_minutes is
	// the duration asked, which a replacement may not change.
	// question_keys holds the keys a repeated ask matched to an open
	// question, against the version they matched.
	`
ALTER TABLE questions ADD COLUMN version INTEGER NOT NULL DEFAULT 1 CHECK (version >= 1);
ALTER TABLE questions ADD COLUMN group_id TEXT NOT NULL DEFAULT '';
ALTER TABLE questions ADD COLUMN group_name TEXT NOT NULL DEFAULT '';
ALTER TABLE questions ADD COLUMN answer_kind TEXT NOT NULL DEFAULT ''
	CHECK (answer_kind IN ('', 'option', 'words', 'default'))
	CHECK (answer_kind <> 'default' OR (answered_by = '' AND answered_through = '' AND answered_device = '' AND state = 'defaulted'))
	CHECK (answer_kind NOT IN ('option', 'words') OR answered_by <> '')
	CHECK (state <> 'defaulted' OR answer_kind IN ('', 'default'));
ALTER TABLE questions ADD COLUMN answer_option TEXT NOT NULL DEFAULT '';
ALTER TABLE questions ADD COLUMN answer_words TEXT NOT NULL DEFAULT '';
ALTER TABLE questions ADD COLUMN answer_version INTEGER NOT NULL DEFAULT 0;
ALTER TABLE questions ADD COLUMN answer_key TEXT NOT NULL DEFAULT '';
ALTER TABLE questions ADD COLUMN deadline_minutes INTEGER NOT NULL DEFAULT 0;
CREATE TABLE question_versions (
	question_id TEXT NOT NULL REFERENCES questions(id) ON DELETE CASCADE,
	version INTEGER NOT NULL CHECK (version >= 1),
	run_id TEXT NOT NULL,
	idempotency_key TEXT NOT NULL,
	options TEXT NOT NULL,
	asker_pick TEXT NOT NULL DEFAULT '',
	asker_reason TEXT NOT NULL DEFAULT '',
	created_at INTEGER NOT NULL,
	PRIMARY KEY (question_id, version),
	UNIQUE (run_id, idempotency_key)
);
INSERT INTO question_versions (question_id, version, run_id, idempotency_key, options, asker_pick, asker_reason, created_at)
	SELECT id, 1, run_id, idempotency_key, options, asker_pick, asker_reason, created_at FROM questions;
CREATE TABLE question_keys (
	run_id TEXT NOT NULL,
	idempotency_key TEXT NOT NULL,
	question_id TEXT NOT NULL,
	version INTEGER NOT NULL,
	PRIMARY KEY (run_id, idempotency_key),
	FOREIGN KEY (question_id, version) REFERENCES question_versions(question_id, version) ON DELETE CASCADE
);
`,
	// v167: a person's request for new pictures for one version of a
	// question (store/question_pictures_request.go). One request per
	// version: pictures_requested_version names the version asked for,
	// so a replacement, which raises version, shows none.
	`
ALTER TABLE questions ADD COLUMN pictures_requested_version INTEGER NOT NULL DEFAULT 0
	CHECK (pictures_requested_version >= 0 AND pictures_requested_version <= version);
ALTER TABLE questions ADD COLUMN pictures_requested_at INTEGER
	CHECK ((pictures_requested_at IS NULL) = (pictures_requested_version = 0));
ALTER TABLE questions ADD COLUMN pictures_requested_by TEXT NOT NULL DEFAULT ''
	CHECK ((pictures_requested_by = '') = (pictures_requested_version = 0));
ALTER TABLE questions ADD COLUMN pictures_requested_by_name TEXT NOT NULL DEFAULT '';
ALTER TABLE questions ADD COLUMN pictures_requested_key TEXT NOT NULL DEFAULT '';
`,
	// v168: the asking session's checkout as the server last saw it when an
	// option with pictures was chosen, '' when it had not seen it recently,
	// when it saw it, and whether a verified picture of that option showed
	// another checkout (store/questions.go).
	`
ALTER TABLE questions ADD COLUMN answer_checkout TEXT NOT NULL DEFAULT '';
ALTER TABLE questions ADD COLUMN answer_checkout_dirty INTEGER NOT NULL DEFAULT 0
	CHECK (answer_checkout_dirty IN (0, 1))
	CHECK (answer_checkout_dirty = 0 OR answer_checkout <> '');
ALTER TABLE questions ADD COLUMN answer_out_of_date INTEGER NOT NULL DEFAULT 0
	CHECK (answer_out_of_date IN (0, 1))
	CHECK (answer_out_of_date = 0 OR (answer_kind = 'option' AND answer_checkout <> ''));
ALTER TABLE questions ADD COLUMN answer_checkout_observed_at INTEGER
	CHECK ((answer_checkout_observed_at IS NULL) = (answer_checkout = ''));
`,
	// v169: Team requests, read receipts and personal participation settings.
	// A recipient may be absent. Removing a member clears both directions.
	`
CREATE TABLE peer_request (
	id                TEXT PRIMARY KEY,
	workspace_id      TEXT NOT NULL REFERENCES workspaces(id) ON DELETE CASCADE,
	from_member       TEXT NOT NULL REFERENCES members(id) ON DELETE CASCADE,
	to_member         TEXT NOT NULL CHECK (to_member <> from_member),
	origin            TEXT NOT NULL CHECK (origin <> ''),
	approval          TEXT NOT NULL DEFAULT '',
	card_id           TEXT NOT NULL DEFAULT '',
	kind              TEXT NOT NULL CHECK (kind IN ('working_on','owner_of','status','may_i','decision','preference','why','prefers','doing','hold','ask_person','fyi')),
	effective_kind    TEXT NOT NULL CHECK (effective_kind IN (kind, 'ask_person')),
	subject           TEXT NOT NULL CHECK (json_type(subject) = 'object' AND length(CAST(subject AS BLOB)) <= 1024),
	topic_tag         TEXT NOT NULL CHECK (length(topic_tag) BETWEEN 1 AND 64 AND topic_tag NOT GLOB '*[^a-z0-9-]*'),
	note              TEXT NOT NULL DEFAULT '' CHECK (length(CAST(note AS BLOB)) <= 280 AND (note = '' OR kind IN ('ask_person','fyi','why','prefers','doing'))),
	idempotency_key   TEXT NOT NULL CHECK (length(CAST(idempotency_key AS BLOB)) BETWEEN 1 AND 256),
	payload_hash      BLOB NOT NULL CHECK (length(payload_hash) = 32),
	state             TEXT NOT NULL CHECK (state IN ('pending','answered','unavailable','passed_to_person','person_answered','declined','expired')),
	answered_by       TEXT NOT NULL DEFAULT '' CHECK (answered_by IN ('','server','responder','person')),
	created_at        INTEGER NOT NULL,
	expires_at        INTEGER,
	closed_at         INTEGER,
	reuse_of          TEXT REFERENCES peer_request(id) ON DELETE CASCADE,
	recipient_visible INTEGER NOT NULL DEFAULT 0 CHECK (recipient_visible IN (0,1)),
	revoked           INTEGER NOT NULL DEFAULT 0 CHECK (revoked IN (0,1)),
	delivery_stopped  INTEGER NOT NULL DEFAULT 0 CHECK (delivery_stopped IN (0,1)),
	UNIQUE (from_member, idempotency_key),
	CHECK ((state IN ('pending','passed_to_person')) = (closed_at IS NULL)),
	CHECK ((closed_at IS NULL) = (expires_at IS NOT NULL)),
	CHECK (expires_at > created_at),
	CHECK ((state = 'answered') = (answered_by IN ('server','responder'))),
	CHECK ((state = 'person_answered') = (answered_by = 'person')),
	CHECK (reuse_of IS NULL OR (state = 'answered' AND reuse_of <> id))
);
CREATE INDEX peer_request_sender ON peer_request(from_member, created_at);
CREATE INDEX peer_request_origin ON peer_request(from_member, origin);
CREATE INDEX peer_request_pair ON peer_request(from_member, to_member, topic_tag, created_at);
CREATE INDEX peer_request_payload ON peer_request(from_member, payload_hash, created_at);
CREATE INDEX peer_request_reuse ON peer_request(reuse_of) WHERE reuse_of IS NOT NULL;
CREATE INDEX peer_request_recipient ON peer_request(to_member, created_at);
CREATE INDEX peer_request_workspace ON peer_request(workspace_id);
CREATE INDEX peer_request_due ON peer_request(expires_at) WHERE expires_at IS NOT NULL;
CREATE INDEX peer_request_age ON peer_request(created_at);

CREATE TABLE peer_answer (
	request_id  TEXT PRIMARY KEY REFERENCES peer_request(id) ON DELETE CASCADE,
	answer_kind TEXT NOT NULL,
	facts       TEXT NOT NULL CHECK (json_type(facts) = 'object' AND length(CAST(facts AS BLOB)) <= 4096),
	cites       TEXT NOT NULL CHECK (json_type(cites) = 'array' AND json_array_length(cites) <= 5),
	observed_at INTEGER NOT NULL
);

CREATE TABLE peer_read (
	request_id TEXT NOT NULL REFERENCES peer_request(id) ON DELETE CASCADE,
	seq        INTEGER NOT NULL,
	method     TEXT NOT NULL,
	target     TEXT NOT NULL,
	version    TEXT NOT NULL,
	as_member  TEXT NOT NULL,
	at         INTEGER NOT NULL,
	PRIMARY KEY (request_id, seq)
);
CREATE INDEX peer_read_source ON peer_read(method, target, version);

CREATE TABLE peer_hold (
	id           TEXT PRIMARY KEY,
	request_id   TEXT NOT NULL UNIQUE REFERENCES peer_request(id) ON DELETE CASCADE,
	owner_member TEXT NOT NULL,
	asker_member TEXT NOT NULL CHECK (asker_member <> owner_member),
	workspace_id TEXT NOT NULL,
	target       TEXT NOT NULL CHECK (json_type(target) = 'object'),
	created_at   INTEGER NOT NULL,
	until        INTEGER NOT NULL CHECK (until > created_at AND until - created_at <= 86400000000000),
	state        TEXT NOT NULL CHECK (state IN ('active','lifted','expired')),
	lifted_by    TEXT NOT NULL DEFAULT '' CHECK ((state = 'lifted') = (lifted_by <> ''))
);
CREATE TRIGGER peer_revoke AFTER UPDATE OF revoked ON peer_request WHEN NEW.revoked = 1 AND OLD.revoked = 0
BEGIN
	DELETE FROM peer_answer WHERE request_id = NEW.id;
	UPDATE peer_request SET revoked = 1 WHERE reuse_of = NEW.id;
END;

CREATE TRIGGER peer_remove AFTER DELETE ON members
BEGIN
	DELETE FROM peer_request WHERE to_member = OLD.id;
END;
CREATE VIEW peer_scope AS
	SELECT id AS request_id, workspace_id FROM peer_request
	UNION ALL
	SELECT r.request_id, x.workspace_id FROM peer_read r JOIN run_repos x ON x.run_id = r.target
	WHERE r.method IN ('run.list','run.get','workspace.timeline');
CREATE TRIGGER peer_leave AFTER DELETE ON workspace_grants
WHEN NOT EXISTS (SELECT 1 FROM workspaces WHERE id=OLD.workspace_id AND owner_member_id=OLD.member_id)
	AND NOT EXISTS (SELECT 1 FROM members WHERE id=OLD.member_id AND role='super_admin')
BEGIN
	UPDATE peer_request SET revoked = 1 WHERE OLD.member_id IN (from_member, to_member)
		AND id IN (SELECT request_id FROM peer_scope WHERE workspace_id=OLD.workspace_id);
END;
CREATE TRIGGER peer_role AFTER UPDATE OF role,pending,merged_into ON members
WHEN NEW.role = 'viewer' OR NEW.pending OR NEW.merged_into <> '' OR (OLD.role = 'super_admin' AND NEW.role <> OLD.role)
BEGIN
	UPDATE peer_request SET revoked = 1 WHERE OLD.id IN (from_member, to_member)
		AND (NEW.role = 'viewer' OR NEW.pending OR NEW.merged_into <> '' OR EXISTS (
			SELECT 1 FROM peer_scope s WHERE s.request_id = peer_request.id
			AND NOT EXISTS (SELECT 1 FROM workspaces WHERE id = s.workspace_id AND owner_member_id = NEW.id)
			AND NOT EXISTS (SELECT 1 FROM workspace_grants WHERE workspace_id = s.workspace_id AND member_id = NEW.id)
		));
END;

CREATE TABLE peer_member_policy (
	member_id TEXT NOT NULL REFERENCES members(id) ON DELETE CASCADE,
	workspace_id TEXT NOT NULL REFERENCES workspaces(id) ON DELETE CASCADE,
	enrolled_at INTEGER NOT NULL,
	mode TEXT NOT NULL CHECK (mode IN ('automatic','ask','off')),
	responder INTEGER NOT NULL CHECK (responder = 0 OR (responder = 1 AND mode = 'automatic')),
	revision INTEGER NOT NULL CHECK (revision > 0),
	PRIMARY KEY (member_id, workspace_id)
);
CREATE INDEX peer_member_workspace ON peer_member_policy(workspace_id);
CREATE TABLE peer_workspace_policy (
	workspace_id TEXT PRIMARY KEY REFERENCES workspaces(id) ON DELETE CASCADE,
	enabled INTEGER NOT NULL CHECK (enabled IN (0,1)),
	revision INTEGER NOT NULL CHECK (revision > 0)
);
CREATE TABLE peer_mute (
	recipient TEXT NOT NULL REFERENCES members(id) ON DELETE CASCADE,
	asker TEXT NOT NULL REFERENCES members(id) ON DELETE CASCADE CHECK (recipient <> asker),
	muted INTEGER NOT NULL CHECK (muted IN (0,1)),
	revision INTEGER NOT NULL CHECK (revision > 0),
	PRIMARY KEY (recipient, asker)
);
CREATE INDEX peer_mute_asker ON peer_mute(asker);
`,
	`
CREATE TABLE connections (
	id TEXT PRIMARY KEY,
	generation INTEGER NOT NULL CHECK (generation > 0),
	label TEXT NOT NULL,
	transport TEXT NOT NULL CHECK (transport IN ('http','stdio')),
	endpoint TEXT NOT NULL,
	runner_ref TEXT NOT NULL,
	auth_kind TEXT NOT NULL CHECK (auth_kind IN ('oauth','bearer','none')),
	oauth_mode TEXT NOT NULL,
	oauth_digest TEXT NOT NULL,
	disabled INTEGER NOT NULL,
	updated_at INTEGER NOT NULL
);

CREATE TABLE connection_members (
	connection_id TEXT NOT NULL REFERENCES connections(id) ON DELETE CASCADE,
	member_id TEXT NOT NULL REFERENCES members(id) ON DELETE CASCADE,
	generation INTEGER NOT NULL,
	epoch TEXT NOT NULL,
	state TEXT NOT NULL CHECK (state IN ('active','needs_signin')),
	list_revision INTEGER NOT NULL DEFAULT 0,
	listed_at INTEGER,
	PRIMARY KEY (connection_id, member_id)
);
CREATE INDEX connection_members_member ON connection_members(member_id);

CREATE TABLE connection_tools (
	connection_id TEXT NOT NULL,
	member_id TEXT NOT NULL,
	name TEXT NOT NULL,
	pin TEXT NOT NULL,
	tool_revision INTEGER NOT NULL,
	PRIMARY KEY (connection_id, member_id, name),
	FOREIGN KEY (connection_id, member_id) REFERENCES connection_members ON DELETE CASCADE
);

CREATE TABLE connection_reviews (
	connection_id TEXT NOT NULL REFERENCES connections(id) ON DELETE CASCADE,
	name TEXT NOT NULL,
	pin TEXT NOT NULL,
	generation INTEGER NOT NULL,
	review_revision INTEGER NOT NULL CHECK (review_revision > 0),
	class TEXT NOT NULL CHECK (class IN ('read','write')),
	reviewed_by TEXT NOT NULL,
	reviewed_at INTEGER NOT NULL,
	PRIMARY KEY (connection_id, name, pin)
);

CREATE TABLE connection_review_requests (
	id TEXT PRIMARY KEY,
	connection_id TEXT NOT NULL,
	member_id TEXT NOT NULL,
	generation INTEGER NOT NULL,
	epoch TEXT NOT NULL,
	name TEXT NOT NULL,
	tool_revision INTEGER NOT NULL,
	pin TEXT NOT NULL,
	descriptor BLOB NOT NULL CHECK (length(descriptor) BETWEEN 1 AND 1048576),
	expires_at INTEGER NOT NULL,
	UNIQUE (connection_id, member_id, name),
	FOREIGN KEY (connection_id, member_id, name) REFERENCES connection_tools ON DELETE CASCADE
);
CREATE INDEX connection_requests_expiry ON connection_review_requests(expires_at);
`,
	// v171: the member's assistant conversation called a read behind
	// assistant-access, which keeps a connector from asking in it whether
	// the option is on or not (store/assistant.go); a reset clears it.
	`
ALTER TABLE assistant_sessions ADD COLUMN outside_read INTEGER NOT NULL DEFAULT 0;
`,
	// v172: a carried session's sandboxes and whether each was confined,
	// the lifts of a tree's merge floor, the branches the server forwarded,
	// what the git endpoint and socket refused, the requests a carried
	// session raises to its person (store/carry.go), and what GitHub
	// Actions may write in each repository (store/carry_ci.go).
	`
CREATE TABLE carry_sandboxes (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	run_id TEXT NOT NULL,
	sandbox TEXT NOT NULL,
	confined INTEGER NOT NULL CHECK (confined IN (0, 1)),
	reason TEXT NOT NULL DEFAULT '',
	started_at INTEGER NOT NULL
);
CREATE INDEX idx_carry_sandboxes_newest ON carry_sandboxes(run_id, started_at);
CREATE TABLE carry_lifts (
	member_id TEXT NOT NULL,
	root_run_id TEXT NOT NULL,
	lifted_at INTEGER NOT NULL,
	lifted_by TEXT NOT NULL,
	lifted_device TEXT NOT NULL,
	undone_at INTEGER,
	undone_by TEXT,
	undone_device TEXT,
	PRIMARY KEY (member_id, root_run_id, lifted_at)
);
CREATE TABLE carry_forwards (
	run_id TEXT NOT NULL,
	workspace_id TEXT NOT NULL,
	branch TEXT NOT NULL,
	repository TEXT NOT NULL,
	head TEXT NOT NULL,
	forwarded_at INTEGER NOT NULL,
	PRIMARY KEY (run_id, workspace_id, branch)
);
CREATE TABLE carry_refusals (
	id TEXT PRIMARY KEY,
	run_id TEXT NOT NULL,
	tree_root TEXT NOT NULL,
	workspace_id TEXT NOT NULL,
	kind TEXT NOT NULL CHECK (kind IN ('ref', 'tag', 'delete', 'push_option', 'rewrite', 'stale',
		'workflow', 'default_branch', 'foreign_branch', 'forge_refused', 'forge_unreachable',
		'no_login', 'mail', 'memory', 'method')),
	ref TEXT NOT NULL DEFAULT '',
	old TEXT NOT NULL DEFAULT '',
	new TEXT NOT NULL DEFAULT '',
	message TEXT NOT NULL,
	at INTEGER NOT NULL
);
CREATE INDEX idx_carry_refusals_tree ON carry_refusals(tree_root, at);
CREATE TABLE carry_requests (
	id TEXT PRIMARY KEY,
	run_id TEXT NOT NULL,
	workspace_id TEXT NOT NULL,
	kind TEXT NOT NULL CHECK (kind IN ('force_push', 'merge', 'github_login', 'publish', 'protected')),
	ref TEXT NOT NULL DEFAULT '',
	old TEXT NOT NULL DEFAULT '',
	new TEXT NOT NULL DEFAULT '',
	pr_number INTEGER NOT NULL DEFAULT 0,
	repository TEXT NOT NULL DEFAULT '',
	head TEXT NOT NULL DEFAULT '',
	base TEXT NOT NULL DEFAULT '',
	login TEXT NOT NULL DEFAULT '',
	merge_method TEXT NOT NULL DEFAULT '',
	state TEXT NOT NULL CHECK (state IN ('waiting', 'allowed', 'denied', 'withdrawn', 'done', 'failed')),
	created_at INTEGER NOT NULL,
	decided_at INTEGER,
	decided_by TEXT,
	decided_device TEXT,
	result TEXT NOT NULL DEFAULT ''
);
CREATE INDEX idx_carry_requests_run ON carry_requests(run_id, state);
CREATE TABLE carry_repo_ci (
	repository TEXT PRIMARY KEY,
	workflow_default TEXT NOT NULL CHECK (workflow_default IN ('read', 'write', 'unknown')),
	explicit_write INTEGER NOT NULL,
	unparsed INTEGER NOT NULL,
	base_commit TEXT NOT NULL,
	read_by TEXT NOT NULL,
	read_at INTEGER NOT NULL,
	error TEXT NOT NULL DEFAULT '',
	stated TEXT NOT NULL DEFAULT '' CHECK (stated IN ('', 'read', 'write')),
	stated_by TEXT NOT NULL DEFAULT '',
	stated_at INTEGER
);
`,
	// v173: each member's Assistant memory
	// (store/assistant_memory.go). Creates only; member_preferences stays
	// the source of truth until -assistant-memory syncs it in.
	`
CREATE TABLE assistant_memory (
	rowid           INTEGER PRIMARY KEY,
	id              TEXT NOT NULL UNIQUE,
	member_id       TEXT NOT NULL REFERENCES members(id) ON DELETE CASCADE,
	kind            TEXT NOT NULL CHECK (kind IN ('rule','decision','lesson','procedure','context','promise','private')),
	slug            TEXT NOT NULL CHECK (length(slug) BETWEEN 1 AND 48 AND slug NOT GLOB '*[^a-z0-9-]*'
	                                    AND slug NOT GLOB '-*' AND slug NOT GLOB '*-'),
	rule_id         TEXT UNIQUE CHECK (rule_id IS NULL OR kind = 'rule'),
	workspace_id    TEXT,
	share           TEXT NOT NULL DEFAULT 'mine' CHECK (share IN ('private','mine','shareable')),
	state           TEXT NOT NULL CHECK (state IN ('active','superseded','retired','quarantined')),
	written_by      TEXT NOT NULL CHECK (written_by IN ('person','assistant','server')),
	source_kind     TEXT NOT NULL CHECK (source_kind IN ('message','question','card','grant','session','lookup','setup','import','settings','wake')),
	source_ref      TEXT NOT NULL DEFAULT '',
	pref_origin     TEXT NOT NULL DEFAULT '',
	person_only     INTEGER NOT NULL DEFAULT 0 CHECK (person_only IN (0,1)),
	trust           TEXT NOT NULL CHECK (trust IN ('person','server','own','team','outside')),
	confirmed       INTEGER NOT NULL CHECK (confirmed IN (0,1)),
	touched_private INTEGER NOT NULL DEFAULT 0 CHECK (touched_private IN (0,1)),
	kept_at         INTEGER,
	said_at         INTEGER,
	reason          TEXT NOT NULL DEFAULT '' CHECK (length(CAST(reason AS BLOB)) <= 500),
	reason_by       TEXT NOT NULL DEFAULT '' CHECK (reason_by IN ('','person','assistant')),
	until_at        INTEGER,
	until_event     TEXT CHECK (until_event IS NULL OR until_event GLOB 'session_ended:*' OR until_event GLOB 'session_merged:*'),
	supersedes      TEXT NOT NULL DEFAULT '',
	superseded_by   TEXT NOT NULL DEFAULT '',
	version         INTEGER NOT NULL CHECK (version >= 1),
	body            TEXT NOT NULL CHECK (length(CAST(body AS BLOB)) BETWEEN 1 AND 8192),
	erase_on_edit   INTEGER NOT NULL DEFAULT 0 CHECK (erase_on_edit IN (0,1)),
	use_count       INTEGER NOT NULL DEFAULT 0,
	last_used_at    INTEGER,
	created_at      INTEGER NOT NULL,
	updated_at      INTEGER NOT NULL,
	CHECK ((kind = 'private') = (share = 'private')),
	CHECK (share <> 'shareable' OR (touched_private = 0 AND state = 'active' AND workspace_id IS NOT NULL AND person_only = 0)),
	CHECK (state <> 'quarantined' OR trust IN ('team','outside')),
	CHECK (trust NOT IN ('team','outside') OR state <> 'active' OR kept_at IS NOT NULL),
	CHECK (kind <> 'rule' OR trust = 'person'),
	CHECK (kind <> 'decision' OR written_by = 'server'),
	CHECK (until_at IS NULL OR until_event IS NULL),
	CHECK (reason = '' OR reason_by <> '')
);
CREATE UNIQUE INDEX idx_assistant_memory_active ON assistant_memory(member_id, kind, slug) WHERE state = 'active';
CREATE UNIQUE INDEX idx_assistant_memory_quarantined ON assistant_memory(member_id, kind, slug) WHERE state = 'quarantined';
CREATE UNIQUE INDEX idx_assistant_memory_pref_origin ON assistant_memory(pref_origin) WHERE pref_origin <> '' AND state <> 'superseded';
CREATE INDEX idx_assistant_memory_member ON assistant_memory(member_id, state, kind, updated_at);
CREATE INDEX idx_assistant_memory_until ON assistant_memory(until_at) WHERE until_at IS NOT NULL AND state = 'active';
CREATE INDEX idx_assistant_memory_event ON assistant_memory(member_id) WHERE until_event IS NOT NULL AND state = 'active';

CREATE TABLE assistant_memory_versions (
	entry_id        TEXT NOT NULL REFERENCES assistant_memory(id) ON DELETE CASCADE,
	version         INTEGER NOT NULL,
	change          TEXT NOT NULL CHECK (change IN ('create','edit','retire','restore','keep','share','unshare','supersede','expire','off','on')),
	body            TEXT NOT NULL,
	reason          TEXT NOT NULL DEFAULT '',
	reason_by       TEXT NOT NULL DEFAULT '',
	state           TEXT NOT NULL,
	share           TEXT NOT NULL,
	written_by      TEXT NOT NULL,
	source_kind     TEXT NOT NULL,
	source_ref      TEXT NOT NULL DEFAULT '',
	trust           TEXT NOT NULL,
	touched_private INTEGER NOT NULL DEFAULT 0,
	workspace_id    TEXT,
	until_at        INTEGER,
	until_event     TEXT,
	changed_by      TEXT NOT NULL CHECK (changed_by IN ('person','assistant','server')),
	device          TEXT NOT NULL DEFAULT '',
	created_at      INTEGER NOT NULL,
	PRIMARY KEY (entry_id, version)
);
CREATE INDEX idx_assistant_memory_versions_age ON assistant_memory_versions(created_at);

CREATE VIRTUAL TABLE assistant_memory_fts USING fts5(slug, body, tokenize = 'porter unicode61');
INSERT INTO assistant_memory_fts (assistant_memory_fts, rank) VALUES ('secure-delete', 1);
CREATE TRIGGER assistant_memory_fts_insert AFTER INSERT ON assistant_memory BEGIN
	INSERT INTO assistant_memory_fts (rowid, slug, body) VALUES (new.rowid, replace(new.slug, '-', ' '), new.body);
END;
CREATE TRIGGER assistant_memory_fts_update AFTER UPDATE OF slug, body ON assistant_memory BEGIN
	DELETE FROM assistant_memory_fts WHERE rowid = old.rowid;
	INSERT INTO assistant_memory_fts (rowid, slug, body) VALUES (new.rowid, replace(new.slug, '-', ' '), new.body);
END;
CREATE TRIGGER assistant_memory_fts_delete AFTER DELETE ON assistant_memory BEGIN
	DELETE FROM assistant_memory_fts WHERE rowid = old.rowid;
END;

CREATE TABLE assistant_memory_purges (
	entry_id   TEXT PRIMARY KEY,
	member_id  TEXT NOT NULL REFERENCES members(id) ON DELETE CASCADE,
	kind       TEXT NOT NULL,
	rule_id    TEXT NOT NULL DEFAULT '',
	why        TEXT NOT NULL CHECK (why IN ('forget','drop','replay')),
	versions   INTEGER NOT NULL,
	device     TEXT NOT NULL DEFAULT '',
	purged_at  INTEGER NOT NULL
);

ALTER TABLE assistant_settings ADD COLUMN memory_history INTEGER NOT NULL DEFAULT 0;
ALTER TABLE assistant_sessions ADD COLUMN private_read_session TEXT NOT NULL DEFAULT '';
ALTER TABLE assistant_sessions ADD COLUMN memory_read_session TEXT NOT NULL DEFAULT '';
`,
	// v174: a member's rules (store/member_rules.go) and what happened to
	// each, holding no words so a Forget clears words from member_rules
	// alone. workspace_id and work_id have no foreign key: a deleted
	// workspace's rule keeps its scope, unreached. Times are Unix
	// nanoseconds.
	`
CREATE TABLE member_rules (
	id               TEXT PRIMARY KEY,
	member_id        TEXT NOT NULL REFERENCES members(id) ON DELETE CASCADE,
	workspace_id     TEXT,
	work_id          TEXT,
	entry_id         TEXT UNIQUE,
	words            TEXT NOT NULL CHECK (length(words) <= 500),
	source           TEXT NOT NULL CHECK (source IN ('message', 'setup', 'settings', 'import')),
	source_ref       TEXT NOT NULL DEFAULT '',
	said_at          INTEGER NOT NULL,
	reason           TEXT NOT NULL DEFAULT '' CHECK (length(reason) <= 300),
	reason_by        TEXT NOT NULL DEFAULT '' CHECK (reason_by IN ('', 'person', 'assistant')),
	until_at         INTEGER,
	until_event      TEXT CHECK (until_event IS NULL OR until_event GLOB 'session_ended:*' OR until_event GLOB 'session_merged:*'),
	direction        TEXT NOT NULL CHECK (direction IN ('narrow', 'widen')),
	enforcement      TEXT NOT NULL CHECK (enforcement IN ('enforced', 'judged')),
	predicate        TEXT CHECK (predicate IS NULL OR json_valid(predicate)),
	state            TEXT NOT NULL CHECK (state IN ('active', 'superseded', 'retired', 'off')),
	ended_reason     TEXT NOT NULL DEFAULT '' CHECK (ended_reason IN ('', 'edit', 'off', 'undo', 'lapsed', 'lifted', 'forgotten')),
	held             INTEGER NOT NULL DEFAULT 0 CHECK (held IN (0, 1)),
	left_out         INTEGER NOT NULL DEFAULT 0 CHECK (left_out IN (0, 1)),
	supersedes       TEXT REFERENCES member_rules(id),
	from_preference  INTEGER NOT NULL DEFAULT 0 CHECK (from_preference IN (0, 1)),
	keeps_history    INTEGER NOT NULL DEFAULT 1 CHECK (keeps_history IN (0, 1)),
	grant_id         TEXT,
	grant_version    INTEGER,
	confirmed_via    TEXT NOT NULL DEFAULT '',
	confirmed_device TEXT NOT NULL DEFAULT '',
	applied_count    INTEGER NOT NULL DEFAULT 0 CHECK (applied_count >= 0),
	last_applied_at  INTEGER,
	reviewed_at      INTEGER,
	created_at       INTEGER NOT NULL,
	changed_at       INTEGER NOT NULL,
	CHECK (direction = 'narrow' OR enforcement = 'enforced'),
	CHECK ((enforcement = 'enforced') = (predicate IS NOT NULL)),
	CHECK (until_at IS NULL OR until_event IS NULL),
	CHECK (direction = 'narrow' OR grant_id IS NOT NULL),
	CHECK ((grant_id IS NULL) = (grant_version IS NULL)),
	CHECK (held = 0 OR (direction = 'narrow' AND enforcement = 'enforced' AND words = '' AND reason = '' AND entry_id IS NULL)),
	CHECK (held = 1 OR ended_reason = 'forgotten' OR (words <> '' AND entry_id IS NOT NULL)),
	CHECK (CASE state WHEN 'active' THEN ended_reason = '' WHEN 'superseded' THEN ended_reason = 'edit'
		WHEN 'off' THEN ended_reason = 'off' ELSE ended_reason IN ('undo', 'lapsed', 'lifted', 'forgotten') END),
	FOREIGN KEY (grant_id, grant_version) REFERENCES delegate_grant_versions(grant_id, version) ON DELETE CASCADE
);
CREATE INDEX member_rules_gate ON member_rules(member_id, state, enforcement);
CREATE INDEX member_rules_supersedes ON member_rules(supersedes);

CREATE TABLE member_rule_events (
	id        INTEGER PRIMARY KEY,
	rule_id   TEXT NOT NULL REFERENCES member_rules(id) ON DELETE CASCADE,
	member_id TEXT NOT NULL REFERENCES members(id) ON DELETE CASCADE,
	kind      TEXT NOT NULL CHECK (kind IN ('saved', 'edited', 'off', 'on', 'undone', 'lapsed', 'held', 'lifted', 'dismissed')),
	at        INTEGER NOT NULL,
	via       TEXT NOT NULL,
	device    TEXT NOT NULL DEFAULT ''
);
CREATE INDEX member_rule_events_rule ON member_rule_events(rule_id, id);
`,
	// v175: the screens the Assistant asked to show its member
	// (store/present.go). A refused row keeps its refusal for its key.
	`
CREATE TABLE present_requests (
	id              TEXT PRIMARY KEY,
	member_id       TEXT NOT NULL REFERENCES members(id) ON DELETE CASCADE,
	workspace_id    TEXT NOT NULL REFERENCES workspaces(id) ON DELETE CASCADE,
	kind            TEXT NOT NULL CHECK (kind IN ('recommend', 'decide', 'order', 'rule', 'open')),
	idempotency_key TEXT NOT NULL CHECK (length(idempotency_key) BETWEEN 1 AND 128),
	payload_hash    TEXT NOT NULL,
	subject         TEXT NOT NULL,
	reason          TEXT NOT NULL,
	body            TEXT NOT NULL,
	state           TEXT NOT NULL CHECK (state IN ('shown', 'parked', 'refused', 'withdrawn', 'closed')),
	refusal         TEXT NOT NULL DEFAULT '',
	refusal_limit   TEXT NOT NULL DEFAULT '',
	question_id     TEXT,
	origin          TEXT NOT NULL CHECK (origin IN ('conversation', 'wake')),
	context_level   TEXT NOT NULL CHECK (context_level IN ('person', 'server', 'own', 'team', 'outside')),
	item_seq        INTEGER,
	created_at      INTEGER NOT NULL,
	closed_at       INTEGER,
	UNIQUE (member_id, idempotency_key),
	CHECK ((state = 'refused') = (refusal <> ''))
);
CREATE INDEX idx_present_requests_hour ON present_requests(member_id, created_at);
`,
	// v176: the refusal of a checkout's objects that stopped the diff of
	// one of a session's repositories, kept while the checkout is, and
	// when its owner was told of it and last pushed; since is NULL while
	// the diff is current. A kept checkout's row says when its owner was
	// told (store/checkout_refusals.go); one kept before this version is
	// told already, so only checkouts kept after the upgrade are pushed.
	// Times are nanoseconds.
	`
CREATE TABLE run_checkout_refusals (
	run_id    TEXT NOT NULL REFERENCES runs(id) ON DELETE CASCADE,
	repo_key  TEXT NOT NULL,
	since     INTEGER,
	error     TEXT NOT NULL DEFAULT '',
	reported  TEXT NOT NULL DEFAULT '',
	told_at   INTEGER,
	pushed_at INTEGER,
	PRIMARY KEY (run_id, repo_key)
);
ALTER TABLE run_publish_refusals ADD COLUMN told_at INTEGER;
UPDATE run_publish_refusals SET told_at = updated_at WHERE outcome = 'checkout-kept';
`,
	// v177: the assistant cards a push joined to a summary or queued for
	// the digest are recorded too, with own 0: a restarted server neither
	// tells of them again nor withdraws a notification they never had.
	`
ALTER TABLE push_cards ADD COLUMN own INTEGER NOT NULL DEFAULT 1 CHECK (own IN (0, 1));
`,
	// v178: a rule request the person dismissed before saving it is kept
	// as dismissed, without its words or reason (store/present.go).
	`
CREATE TABLE present_requests_v178 (
	id              TEXT PRIMARY KEY,
	member_id       TEXT NOT NULL REFERENCES members(id) ON DELETE CASCADE,
	workspace_id    TEXT NOT NULL REFERENCES workspaces(id) ON DELETE CASCADE,
	kind            TEXT NOT NULL CHECK (kind IN ('recommend', 'decide', 'order', 'rule', 'open')),
	idempotency_key TEXT NOT NULL CHECK (length(idempotency_key) BETWEEN 1 AND 128),
	payload_hash    TEXT NOT NULL,
	subject         TEXT NOT NULL,
	reason          TEXT NOT NULL,
	body            TEXT NOT NULL,
	state           TEXT NOT NULL CHECK (state IN ('shown', 'parked', 'refused', 'withdrawn', 'closed', 'dismissed')),
	refusal         TEXT NOT NULL DEFAULT '',
	refusal_limit   TEXT NOT NULL DEFAULT '',
	question_id     TEXT,
	origin          TEXT NOT NULL CHECK (origin IN ('conversation', 'wake')),
	context_level   TEXT NOT NULL CHECK (context_level IN ('person', 'server', 'own', 'team', 'outside')),
	item_seq        INTEGER,
	created_at      INTEGER NOT NULL,
	closed_at       INTEGER,
	UNIQUE (member_id, idempotency_key),
	CHECK ((state = 'refused') = (refusal <> ''))
);
INSERT INTO present_requests_v178 SELECT id, member_id, workspace_id, kind, idempotency_key, payload_hash, subject, reason, body,
	state, refusal, refusal_limit, question_id, origin, context_level, item_seq, created_at, closed_at FROM present_requests;
DROP TABLE present_requests;
ALTER TABLE present_requests_v178 RENAME TO present_requests;
CREATE INDEX idx_present_requests_hour ON present_requests(member_id, created_at);
`,
	// v179: the seq floor no new Assistant item log of a member starts
	// below (store/assistant.go).
	`
ALTER TABLE assistant_sessions ADD COLUMN last_seq INTEGER NOT NULL DEFAULT 0;
`,
	// v180: what a member's Assistant did without a card, one row per
	// counted thing so a repeat counts once (store/assistant_budget.go),
	// and the notices a member was sent about it, at most one per topic a
	// day.
	`
CREATE TABLE assistant_budget_charges (
	member_id TEXT NOT NULL REFERENCES members(id) ON DELETE CASCADE,
	kind TEXT NOT NULL,
	ref TEXT NOT NULL,
	tree_root TEXT NOT NULL DEFAULT '',
	at INTEGER NOT NULL,
	PRIMARY KEY (member_id, kind, ref)
);
CREATE INDEX idx_assistant_budget_charges_window ON assistant_budget_charges(member_id, kind, at);
CREATE TABLE assistant_wake_notices (
	member_id TEXT NOT NULL REFERENCES members(id) ON DELETE CASCADE,
	topic TEXT NOT NULL,
	sent_at INTEGER NOT NULL,
	PRIMARY KEY (member_id, topic)
);
`,
	// v181: each member event's session tree and the context level its
	// text brings ('' for one recorded with wakes off); when a member first
	// sent their Assistant a prompt, which enrols them for wakes, set now
	// for a member with a sent prompt or a card already; and why a
	// member's wakes are held (store/assistant_wake.go).
	`
ALTER TABLE member_events ADD COLUMN tree_root TEXT NOT NULL DEFAULT '';
ALTER TABLE member_events ADD COLUMN level TEXT NOT NULL DEFAULT ''
	CHECK (level IN ('', 'person', 'server', 'own', 'team', 'outside'));
ALTER TABLE assistant_sessions ADD COLUMN first_prompt_at INTEGER;
INSERT INTO assistant_sessions (member_id, agent, harness_session_id, first_prompt_at, updated_at)
	SELECT m.id, '', '', unixepoch() * 1000000000, unixepoch() FROM members m
	WHERE EXISTS (SELECT 1 FROM assistant_prompt_keys k WHERE k.member_id = m.id)
		OR EXISTS (SELECT 1 FROM assistant_queue q WHERE q.member_id = m.id AND q.sent = 1)
		OR EXISTS (SELECT 1 FROM assistant_cards c WHERE c.member_id = m.id)
	ON CONFLICT (member_id) DO UPDATE SET first_prompt_at = excluded.first_prompt_at;
CREATE TABLE assistant_wake_holds (
	member_id TEXT PRIMARY KEY REFERENCES members(id) ON DELETE CASCADE,
	reason TEXT NOT NULL CHECK (reason IN ('signed_out', 'unsupported', 'usage_limit')),
	agent TEXT NOT NULL,
	error TEXT NOT NULL,
	since INTEGER NOT NULL,
	until INTEGER
);
`,
	// v182: a member's wake batches are kept per session tree and context
	// level, and a batch of events returned for a retry waits for
	// not_before. assistant_wakes is the one record of each wake turn,
	// keyed by its batch (store/assistant_wake.go): sent_at is set once its
	// prompt was sent, and only then may it be running, done or stopped. A
	// member event's missed_at is when it first went to the member without a
	// pick, to the inbox or over budget, and stays when it is settled later.
	`
ALTER TABLE member_events ADD COLUMN missed_at INTEGER;
UPDATE member_events SET missed_at = COALESCE(handled_at, created_at) WHERE state IN ('inbox', 'over_budget');
CREATE TRIGGER member_events_missed_on_insert AFTER INSERT ON member_events
WHEN NEW.state IN ('inbox', 'over_budget')
BEGIN
	UPDATE member_events SET missed_at = COALESCE(NEW.handled_at, NEW.created_at) WHERE id = NEW.id;
END;
CREATE TRIGGER member_events_missed_on_move AFTER UPDATE OF state ON member_events
WHEN NEW.state IN ('inbox', 'over_budget') AND NEW.missed_at IS NULL
BEGIN
	UPDATE member_events SET missed_at = COALESCE(NEW.handled_at, NEW.created_at) WHERE id = NEW.id;
END;
DROP INDEX idx_wake_batches_open;
ALTER TABLE wake_batches ADD COLUMN tree_root TEXT NOT NULL DEFAULT '';
ALTER TABLE wake_batches ADD COLUMN level TEXT NOT NULL DEFAULT ''
	CHECK (level IN ('', 'person', 'server', 'own', 'team', 'outside'));
ALTER TABLE wake_batches ADD COLUMN not_before INTEGER;
CREATE UNIQUE INDEX idx_wake_batches_open ON wake_batches(member_id, tree_root, level) WHERE state = 'open';
CREATE INDEX idx_wake_batches_closed ON wake_batches(closed_at) WHERE state = 'closed';
CREATE TABLE assistant_wakes (
	batch_id TEXT PRIMARY KEY REFERENCES wake_batches(id) ON DELETE CASCADE,
	member_id TEXT NOT NULL REFERENCES members(id) ON DELETE CASCADE,
	state TEXT NOT NULL CHECK (state IN ('claimed', 'starting', 'running', 'done', 'failed',
		'cancelled', 'interrupted', 'over_budget', 'stopped', 'skipped')),
	agent TEXT NOT NULL DEFAULT '',
	exec_identity TEXT NOT NULL DEFAULT '',
	claimed_at INTEGER NOT NULL,
	started_at INTEGER,
	sent_at INTEGER,
	ended_at INTEGER,
	ended TEXT NOT NULL DEFAULT '',
	end_reason TEXT NOT NULL DEFAULT '',
	error TEXT NOT NULL DEFAULT '',
	reply TEXT NOT NULL DEFAULT '',
	in_row INTEGER NOT NULL DEFAULT 0,
	stopped_calls INTEGER NOT NULL DEFAULT 0,
	tool_calls INTEGER NOT NULL DEFAULT 0,
	prompt_bytes INTEGER NOT NULL DEFAULT 0,
	tried TEXT NOT NULL DEFAULT '[]',
	cards TEXT NOT NULL DEFAULT '[]',
	seen_at INTEGER,
	attempt INTEGER NOT NULL DEFAULT 0,
	claim_seq INTEGER NOT NULL DEFAULT 0,
	stop_state TEXT NOT NULL DEFAULT '' CHECK (stop_state IN ('', 'cancelled', 'stopped')),
	stop_reason TEXT NOT NULL DEFAULT '',
	CHECK ((state IN ('running', 'done', 'stopped')) = (sent_at IS NOT NULL) OR state IN ('cancelled', 'interrupted', 'failed'))
);
CREATE INDEX idx_assistant_wakes_member ON assistant_wakes(member_id, claimed_at);
CREATE UNIQUE INDEX idx_assistant_wakes_live ON assistant_wakes(member_id) WHERE state IN ('starting', 'running');
CREATE TABLE assistant_wake_pushes (
	batch_id TEXT NOT NULL REFERENCES assistant_wakes(batch_id) ON DELETE CASCADE,
	topic TEXT NOT NULL,
	used INTEGER NOT NULL DEFAULT 0,
	noticed_at INTEGER,
	PRIMARY KEY (batch_id, topic)
);
CREATE TABLE assistant_wake_revokes (
	member_id TEXT PRIMARY KEY REFERENCES members(id) ON DELETE CASCADE,
	seq INTEGER NOT NULL,
	workspace TEXT NOT NULL
);
`,
	// v183: where the text an Assistant context holds came from
	// (store/context_level.go). A context is a conversation at one
	// generation or one wake turn; level and read_level only drop (5
	// person, 4 server, 3 own, 2 team, 1 outside), and read_level drops
	// only for tool results and agent tool calls. trees are the own trees
	// read, kept while level is own. A drop is the first input that brought
	// a level down to a value. A tree mark is another member's control of,
	// or words into, a session tree, a session's earlier owner, or a tree
	// from before marks were kept; it is never removed.
	`
CREATE TABLE assistant_contexts (
	id TEXT PRIMARY KEY,
	member_id TEXT NOT NULL REFERENCES members(id) ON DELETE CASCADE,
	kind TEXT NOT NULL CHECK (kind IN ('conversation', 'wake')),
	generation INTEGER,
	wake_id TEXT,
	level INTEGER NOT NULL CHECK (level BETWEEN 1 AND 5),
	read_level INTEGER NOT NULL CHECK (read_level BETWEEN 1 AND 5),
	trees TEXT NOT NULL DEFAULT '[]',
	several INTEGER NOT NULL DEFAULT 0 CHECK (several IN (0, 1)),
	created_at INTEGER NOT NULL,
	ended_at INTEGER,
	CHECK ((kind = 'conversation') = (generation IS NOT NULL)),
	CHECK ((kind = 'wake') = (wake_id IS NOT NULL)),
	CHECK (level = 3 OR (trees = '[]' AND several = 0)),
	UNIQUE (member_id, generation),
	UNIQUE (wake_id)
);
CREATE INDEX idx_assistant_contexts_open ON assistant_contexts(member_id) WHERE ended_at IS NULL;
CREATE TABLE assistant_context_drops (
	context_id TEXT NOT NULL REFERENCES assistant_contexts(id) ON DELETE CASCADE,
	kind TEXT NOT NULL CHECK (kind IN ('level', 'read')),
	level INTEGER NOT NULL CHECK (level BETWEEN 1 AND 4),
	method TEXT NOT NULL,
	ref TEXT NOT NULL,
	at INTEGER NOT NULL,
	PRIMARY KEY (context_id, kind, level)
);
CREATE TABLE context_tree_marks (
	root_run_id TEXT NOT NULL,
	kind TEXT NOT NULL CHECK (kind IN ('control', 'message', 'owner', 'upgrade')),
	member_id TEXT NOT NULL,
	at INTEGER NOT NULL,
	PRIMARY KEY (root_run_id, kind, member_id)
);
INSERT OR IGNORE INTO context_tree_marks (root_run_id, kind, member_id, at)
	SELECT COALESCE(c.root_run_id, r.id), 'upgrade', r.member_id, unixepoch() * 1000000000
	FROM runs r LEFT JOIN run_children c ON c.run_id = r.id WHERE r.spare = 0;
CREATE TRIGGER context_tree_mark_owner AFTER UPDATE OF member_id ON runs
	WHEN OLD.member_id <> NEW.member_id BEGIN
	INSERT OR IGNORE INTO context_tree_marks (root_run_id, kind, member_id, at)
		VALUES (COALESCE((SELECT root_run_id FROM run_children WHERE run_id = NEW.id), NEW.id), 'owner', OLD.member_id,
			unixepoch() * 1000000000);
END;
`,
	// v184: what the Assistant did in wake turns (store/shadow.go). One
	// pick row per item a wake handled, whose hidden draw is written once
	// and never updated; one call row per call a wake made on it; dry-run
	// verdicts per call, authority level and condition version. Agreement
	// is same or different only for a person's answer, never a standing
	// choice, at the version picked from, on an item not revealed before.
	// A call is written only from a wake context of its member, on an item
	// that is the member's in the same transaction; on an item that closed
	// meanwhile it is revealed with that close there. A call keeps the
	// item version it was made at, and a park the need it answers. A
	// permission request's close is logged for its member, so a call
	// recorded after it is revealed too.
	`
CREATE TABLE assistant_picks (
	member_id TEXT NOT NULL REFERENCES members(id) ON DELETE CASCADE,
	item_key TEXT NOT NULL,
	workspace_id TEXT NOT NULL,
	run_id TEXT NOT NULL DEFAULT '',
	tree_id TEXT NOT NULL DEFAULT '',
	item_version INTEGER NOT NULL DEFAULT 0,
	hidden INTEGER NOT NULL CHECK (hidden IN (0, 1)),
	pick TEXT NOT NULL DEFAULT '',
	reason TEXT NOT NULL DEFAULT '',
	call_id TEXT NOT NULL,
	revealed_at INTEGER,
	closed_as TEXT NOT NULL DEFAULT '' CHECK (closed_as IN ('', 'answered', 'answered_late', 'answered_by_standing', 'overruled',
		'defaulted', 'dismissed', 'withdrawn', 'superseded', 'cancelled', 'approved', 'declined', 'expired')),
	answer TEXT NOT NULL DEFAULT '',
	answer_actor TEXT NOT NULL DEFAULT '',
	answer_voucher TEXT NOT NULL DEFAULT '',
	answer_version INTEGER NOT NULL DEFAULT 0,
	seen INTEGER NOT NULL DEFAULT 0 CHECK (seen IN (0, 1)),
	agreement TEXT NOT NULL DEFAULT '' CHECK (agreement IN ('', 'same', 'different', 'none')),
	created_at INTEGER NOT NULL,
	updated_at INTEGER NOT NULL,
	PRIMARY KEY (member_id, item_key),
	CHECK ((revealed_at IS NULL) = (closed_as = '')),
	CHECK ((revealed_at IS NULL) = (agreement = '')),
	CHECK (item_key NOT LIKE 'call:%' OR hidden = 0),
	CHECK (agreement NOT IN ('same', 'different') OR (answer_actor = 'person' AND answer_voucher NOT LIKE 'always:%'
		AND answer_version = item_version AND seen = 0 AND item_key NOT LIKE 'call:%'
		AND closed_as IN ('answered', 'answered_late')))
);
CREATE INDEX idx_assistant_picks_open ON assistant_picks(member_id) WHERE revealed_at IS NULL;
CREATE INDEX idx_assistant_picks_agreement ON assistant_picks(member_id, hidden, agreement, updated_at);
CREATE INDEX idx_assistant_picks_updated ON assistant_picks(member_id, updated_at, item_key);
CREATE TABLE shadow_calls (
	id TEXT PRIMARY KEY,
	member_id TEXT NOT NULL,
	item_key TEXT NOT NULL,
	item_version INTEGER NOT NULL,
	need TEXT NOT NULL DEFAULT '',
	wake_id TEXT NOT NULL,
	context_id TEXT NOT NULL,
	context_level TEXT NOT NULL CHECK (context_level IN ('person', 'server', 'own', 'team', 'outside')),
	context_trees TEXT NOT NULL DEFAULT '[]',
	level_verdict TEXT NOT NULL CHECK (level_verdict IN ('none', 'card')),
	method TEXT NOT NULL,
	params TEXT NOT NULL CHECK (length(CAST(params AS BLOB)) <= 16384),
	door TEXT NOT NULL CHECK (door IN ('pass', 'park', 'refuse', 'recorded')),
	card_id TEXT NOT NULL DEFAULT '',
	pick TEXT NOT NULL DEFAULT '',
	reason TEXT NOT NULL DEFAULT '',
	evidence TEXT NOT NULL DEFAULT '[]',
	evidence_dropped INTEGER NOT NULL DEFAULT 0,
	cites TEXT NOT NULL DEFAULT '[]',
	cites_dropped INTEGER NOT NULL DEFAULT 0,
	loaded TEXT NOT NULL DEFAULT '[]',
	facts TEXT NOT NULL,
	facts_version INTEGER NOT NULL,
	created_at INTEGER NOT NULL,
	CHECK ((door = 'park') = (need <> '')),
	FOREIGN KEY (member_id, item_key) REFERENCES assistant_picks(member_id, item_key) ON DELETE CASCADE
);
CREATE INDEX idx_shadow_calls_member ON shadow_calls(member_id, created_at);
CREATE INDEX idx_shadow_calls_wake ON shadow_calls(member_id, wake_id);
CREATE TABLE shadow_verdicts (
	call_id TEXT NOT NULL REFERENCES shadow_calls(id) ON DELETE CASCADE,
	authority_level INTEGER NOT NULL CHECK (authority_level IN (1, 2, 3)),
	condition TEXT NOT NULL,
	condition_version INTEGER NOT NULL CHECK (condition_version >= 1),
	verdict TEXT NOT NULL CHECK (verdict IN ('pass', 'card', 'park', 'refuse', 'unknown')),
	reason TEXT NOT NULL,
	floor_refused INTEGER NOT NULL DEFAULT 0 CHECK (floor_refused IN (0, 1)),
	evaluated_at INTEGER NOT NULL,
	CHECK (floor_refused = 0 OR verdict <> 'pass'),
	PRIMARY KEY (call_id, authority_level, condition, condition_version)
);
CREATE TABLE shadow_item_closes (
	member_id TEXT NOT NULL REFERENCES members(id) ON DELETE CASCADE,
	item_key TEXT NOT NULL,
	closed_as TEXT NOT NULL,
	answer TEXT NOT NULL,
	answer_actor TEXT NOT NULL,
	answer_voucher TEXT NOT NULL,
	answer_version INTEGER NOT NULL,
	closed_at INTEGER NOT NULL,
	PRIMARY KEY (member_id, item_key)
);
`,
	// v185: an audit entry written before its call ran, whose outcome is
	// recorded after it (store/audit.go FinishAudit); 1 until then.
	`
ALTER TABLE audit ADD COLUMN pending INTEGER NOT NULL DEFAULT 0 CHECK (pending IN (0, 1));
`,
	// v186: when the member last saw their brief (store/assistant_brief.go),
	// unix seconds; 0 when never.
	`
ALTER TABLE assistant_settings ADD COLUMN brief_seen_at INTEGER NOT NULL DEFAULT 0;
`,
	// v187: the hold turning the Assistant off writes
	// (store/assistant_hold.go): held_since in unix seconds, NULL when
	// nothing is held; hold_generation is raised by every hold write. Every
	// member stored off starts held.
	`
ALTER TABLE assistant_settings ADD COLUMN held_since INTEGER;
ALTER TABLE assistant_settings ADD COLUMN hold_generation INTEGER NOT NULL DEFAULT 0;
UPDATE assistant_settings SET held_since = unixepoch(), hold_generation = 1 WHERE assistant_off = 1;
`,
	// v188: the assistant-sandbox and assistant-wake options the server
	// last started with (store/context_level.go), so a start that changes
	// either lowers every open Assistant context.
	`
CREATE TABLE assistant_context_options (
	id      INTEGER PRIMARY KEY CHECK (id = 1),
	sandbox INTEGER NOT NULL CHECK (sandbox IN (0, 1)),
	wake    INTEGER NOT NULL CHECK (wake IN (0, 1))
);
`,
	// v189: what kind of input first brought an Assistant context to its
	// level (store/context_level.go): '' a read, 'error' a call's error
	// reply.
	`
ALTER TABLE assistant_contexts ADD COLUMN level_cause TEXT NOT NULL DEFAULT '' CHECK (level_cause IN ('', 'error'));
`,
	// v190: on a person-trust entry that is not a rule, a reason stays
	// only when the member wrote it, in every stored version too; a rule
	// keeps the reason the member saved it with.
	`
UPDATE assistant_memory SET reason = '', reason_by = ''
	WHERE kind <> 'rule' AND trust = 'person' AND reason_by <> 'person' AND (reason <> '' OR reason_by <> '');
UPDATE assistant_memory_versions SET reason = '', reason_by = ''
	WHERE trust = 'person' AND reason_by <> 'person' AND (reason <> '' OR reason_by <> '')
	AND entry_id IN (SELECT id FROM assistant_memory WHERE kind <> 'rule');
`,
	// v191: the status_seq at which a run entered its current status, or
	// its current reason while it needs attention (store/runs.go); a report
	// recorded at a lower sequence number is moved past. 0 until the run's
	// next status change, on rows from before it too, which moves no report
	// past. A report not yet settled whose session changed status after it
	// was recorded is settled here as a reading of the session settles it.
	`
ALTER TABLE runs ADD COLUMN status_changed_seq INTEGER NOT NULL DEFAULT 0;
UPDATE member_events AS e SET state = 'handled', handled_at = unixepoch() * 1000000000, batch_id = NULL
	WHERE state IN ('open', 'inbox', 'woken', 'over_budget') AND substr(need_key, 1, 7) = 'report:'
	AND EXISTS (SELECT 1 FROM visible_runs sr WHERE sr.id = e.run_id AND sr.status_changed_at > e.created_at);
`,
	// v192: keep the checkout branch separate from the workspace backup.
	`
ALTER TABLE runs ADD COLUMN working_branch TEXT NOT NULL DEFAULT '';
ALTER TABLE runs ADD COLUMN start_pr TEXT NOT NULL DEFAULT '';
ALTER TABLE run_repos ADD COLUMN working_branch TEXT NOT NULL DEFAULT '';
ALTER TABLE launch_intents ADD COLUMN working_branch TEXT NOT NULL DEFAULT '';
ALTER TABLE launch_intents ADD COLUMN start_pr TEXT NOT NULL DEFAULT '';
`,
	// v193: when the member asked again for an ended daily card, 0 before;
	// set with the prompt that asks, so a card is asked again once, and
	// the card that prompt asks again for.
	`
ALTER TABLE assistant_cards ADD COLUMN asked_again_at INTEGER NOT NULL DEFAULT 0;
ALTER TABLE assistant_queue ADD COLUMN ask_again TEXT NOT NULL DEFAULT '';
`,
	// v194: the level a member saved for their Assistant and every change
	// to it (store/assistant_level.go), the level and rule that wrote a
	// grant or ceiling version, and the Pauses of a workspace's or the
	// server's Assistants (store/delegate_scope.go), and the classes each
	// widening rule lifts (store/member_rule_widen.go).
	`
CREATE TABLE assistant_levels (
	member_id      TEXT PRIMARY KEY REFERENCES members(id) ON DELETE CASCADE,
	level          TEXT NOT NULL CHECK (level IN ('ask_everything', 'answer_routine', 'keep_moving', 'carry')),
	accepted_steps TEXT NOT NULL DEFAULT '[]',
	version        INTEGER NOT NULL CHECK (version >= 1),
	updated_at     INTEGER NOT NULL
);
CREATE TABLE assistant_level_changes (
	member_id  TEXT NOT NULL REFERENCES members(id) ON DELETE CASCADE,
	version    INTEGER NOT NULL,
	from_level TEXT NOT NULL CHECK (from_level IN ('', 'ask_everything', 'answer_routine', 'keep_moving', 'carry')),
	to_level   TEXT NOT NULL CHECK (to_level IN ('ask_everything', 'answer_routine', 'keep_moving', 'carry')),
	words      TEXT NOT NULL CHECK (length(words) <= 500),
	source_ref TEXT NOT NULL,
	via        TEXT NOT NULL,
	device     TEXT NOT NULL DEFAULT '',
	at         INTEGER NOT NULL,
	PRIMARY KEY (member_id, version)
);
ALTER TABLE delegate_grant_versions ADD COLUMN level TEXT NOT NULL DEFAULT ''
	CHECK (level IN ('', 'ask_everything', 'answer_routine', 'keep_moving', 'carry'));
ALTER TABLE delegate_grant_versions ADD COLUMN level_version INTEGER NOT NULL DEFAULT 0;
ALTER TABLE delegate_grant_versions ADD COLUMN rule_id TEXT NOT NULL DEFAULT '';
ALTER TABLE delegate_ceilings ADD COLUMN level TEXT NOT NULL DEFAULT ''
	CHECK (level IN ('', 'ask_everything', 'answer_routine', 'keep_moving', 'carry'));
CREATE TABLE delegate_scope_pauses (
	scope        TEXT PRIMARY KEY,
	workspace_id TEXT REFERENCES workspaces(id) ON DELETE CASCADE,
	paused_at    INTEGER NOT NULL,
	paused_by    TEXT NOT NULL,
	via          TEXT NOT NULL,
	device       TEXT NOT NULL DEFAULT '',
	CHECK ((scope = 'server' AND workspace_id IS NULL) OR (workspace_id IS NOT NULL AND scope = 'workspace:' || workspace_id))
);
CREATE TABLE member_rule_widenings (
	rule_id TEXT PRIMARY KEY REFERENCES member_rules(id) ON DELETE CASCADE,
	classes TEXT NOT NULL CHECK (json_valid(classes) AND json_array_length(classes) > 0)
);
`,
	// v195: each member's setup answers and how they were saved
	// (store/assistant_setup.go).
	`
CREATE TABLE assistant_setup (
	member_id TEXT PRIMARY KEY REFERENCES members(id) ON DELETE CASCADE,
	version INTEGER NOT NULL CHECK (version >= 1),
	form_version INTEGER NOT NULL CHECK (form_version >= 1),
	path TEXT NOT NULL CHECK (path IN ('new', 'existing')),
	outcome TEXT NOT NULL CHECK (outcome IN ('shown', 'defaults', 'answered', 'card_shown', 'kept')),
	merge TEXT NOT NULL DEFAULT 'unasked' CHECK (merge IN ('unasked', 'ask', 'yes')),
	chips TEXT NOT NULL DEFAULT '[]',
	rule_ids TEXT NOT NULL DEFAULT '{}',
	wording TEXT NOT NULL CHECK (length(wording) <= 8192),
	wording_digest TEXT NOT NULL,
	offers INTEGER NOT NULL DEFAULT 0,
	via TEXT NOT NULL,
	device TEXT NOT NULL DEFAULT '',
	taken_at INTEGER,
	shown_at INTEGER NOT NULL,
	answered_at INTEGER,
	changed_at INTEGER NOT NULL,
	CHECK ((outcome IN ('card_shown', 'kept')) = (taken_at IS NULL)),
	CHECK (outcome <> 'answered' OR answered_at IS NOT NULL)
);
`,
	// v196: a carried session's owner may be asked to start it as an
	// ordinary session; the pushes of that request are counted, the
	// first one a device took is timed, and a start it let through that
	// failed keeps its error.
	`
CREATE TABLE carry_requests_v196 (
	id TEXT PRIMARY KEY,
	run_id TEXT NOT NULL,
	workspace_id TEXT NOT NULL,
	kind TEXT NOT NULL CHECK (kind IN ('force_push', 'merge', 'github_login', 'publish', 'protected', 'unconfined_start')),
	ref TEXT NOT NULL DEFAULT '',
	old TEXT NOT NULL DEFAULT '',
	new TEXT NOT NULL DEFAULT '',
	pr_number INTEGER NOT NULL DEFAULT 0,
	repository TEXT NOT NULL DEFAULT '',
	head TEXT NOT NULL DEFAULT '',
	base TEXT NOT NULL DEFAULT '',
	login TEXT NOT NULL DEFAULT '',
	merge_method TEXT NOT NULL DEFAULT '',
	state TEXT NOT NULL CHECK (state IN ('waiting', 'allowed', 'denied', 'withdrawn', 'done', 'failed')),
	created_at INTEGER NOT NULL,
	decided_at INTEGER,
	decided_by TEXT,
	decided_device TEXT,
	result TEXT NOT NULL DEFAULT '',
	pushes INTEGER NOT NULL DEFAULT 0,
	first_pushed_at INTEGER,
	failed TEXT NOT NULL DEFAULT ''
);
INSERT INTO carry_requests_v196 (id, run_id, workspace_id, kind, ref, old, new, pr_number, repository, head, base, login,
	merge_method, state, created_at, decided_at, decided_by, decided_device, result) SELECT id, run_id, workspace_id, kind, ref, old, new, pr_number, repository, head, base, login,
	merge_method, state, created_at, decided_at, decided_by, decided_device, result FROM carry_requests;
DROP TABLE carry_requests;
ALTER TABLE carry_requests_v196 RENAME TO carry_requests;
CREATE INDEX idx_carry_requests_run ON carry_requests(run_id, state);
`,
	// v197: the session trees a member carries, the needs whose push waits
	// for what the Assistant may answer, the proposals to carry more,
	// the tree owner each session that wrote while carried wrote for, and
	// when a start of a session was first held for its owner, and why it
	// was last held.
	`
CREATE TABLE carried_trees (
	member_id TEXT NOT NULL REFERENCES members(id) ON DELETE CASCADE,
	root_run_id TEXT NOT NULL,
	workspace_id TEXT NOT NULL,
	state TEXT NOT NULL CHECK (state IN ('carried', 'ask_first', 'taken_over')),
	source TEXT NOT NULL CHECK (source IN ('launch', 'adopt', 'person', 'proposal')),
	set_by TEXT NOT NULL,
	set_device TEXT NOT NULL DEFAULT '',
	set_at INTEGER NOT NULL,
	grant_id TEXT,
	grant_version INTEGER,
	version INTEGER NOT NULL CHECK (version >= 1),
	PRIMARY KEY (member_id, root_run_id),
	CHECK ((grant_id IS NULL) = (grant_version IS NULL)),
	CHECK (source = 'launch' OR set_device <> '')
);
CREATE INDEX idx_carried_trees_root ON carried_trees(root_run_id);
CREATE TABLE carry_holds (
	member_id TEXT NOT NULL REFERENCES members(id) ON DELETE CASCADE,
	need_key TEXT NOT NULL,
	run_id TEXT NOT NULL,
	tree_root TEXT NOT NULL,
	item_version INTEGER NOT NULL DEFAULT 0,
	arose_at INTEGER NOT NULL,
	claim_by INTEGER NOT NULL,
	cap_at INTEGER NOT NULL,
	until_at INTEGER NOT NULL,
	state TEXT NOT NULL CHECK (state IN ('holding', 'released', 'closed')),
	released_at INTEGER,
	released_why TEXT NOT NULL DEFAULT '',
	released_error TEXT NOT NULL DEFAULT '',
	pushed_at INTEGER,
	PRIMARY KEY (member_id, need_key),
	CHECK ((state = 'released') = (released_at IS NOT NULL)),
	CHECK (until_at <= cap_at AND claim_by <= cap_at)
);
CREATE INDEX idx_carry_holds_due ON carry_holds(until_at) WHERE state = 'holding';
CREATE TABLE carry_proposals (
	id TEXT PRIMARY KEY,
	member_id TEXT NOT NULL REFERENCES members(id) ON DELETE CASCADE,
	key TEXT NOT NULL,
	effect TEXT NOT NULL CHECK (effect IN ('carry_tree', 'rule_off')),
	effect_ref TEXT NOT NULL,
	beside_key TEXT NOT NULL,
	streak INTEGER NOT NULL CHECK (streak >= 5),
	state TEXT NOT NULL CHECK (state IN ('shown', 'accepted', 'kept_asking', 'withdrawn')),
	created_at INTEGER NOT NULL,
	answered_at INTEGER,
	answered_device TEXT NOT NULL DEFAULT '',
	version INTEGER NOT NULL DEFAULT 1
);
CREATE INDEX idx_carry_proposals_member ON carry_proposals(member_id, created_at);
CREATE UNIQUE INDEX idx_carry_proposals_open ON carry_proposals(member_id, key) WHERE state = 'shown';
ALTER TABLE runs ADD COLUMN carried_writer TEXT;
ALTER TABLE runs ADD COLUMN held_for_owner_at INTEGER;
ALTER TABLE runs ADD COLUMN held_reason TEXT NOT NULL DEFAULT '';
`,
	// v198: the run a message relays a notice about, whose tree decides
	// which agents read it; a watch's relay written before takes its
	// watched run, or for a pull request the first run that recorded it.
	// And the carried writer of a deleted parent session, kept for the
	// task and purpose it gave its subsessions.
	`ALTER TABLE run_messages ADD COLUMN source_run TEXT;
ALTER TABLE run_children ADD COLUMN parent_writer TEXT;
UPDATE run_messages SET source_run = (
	SELECT COALESCE(w.run_id, (SELECT p.run_id FROM run_pull_requests p
		WHERE lower(p.repo) = lower(w.repo) AND p.number = w.pr_number ORDER BY p.rowid LIMIT 1))
	FROM watches w WHERE w.id = run_messages.correlation_id)
WHERE source_run IS NULL AND from_run = to_run AND idempotency_key LIKE 'relay:%';`,
	// v199: when a member first saved their setup with its defaults, its
	// answers or their settings kept; no later save moves or clears it.
	// Whether a waiting launch was asked for by its member in person. The
	// existing branch a session was started to continue, as its launch gave
	// it; for a session started before, its checkout branch where a person
	// gave its branch at launch (a continued branch or a pull request is
	// always such a launch), which may be one its agent switched to since.
	`ALTER TABLE assistant_setup ADD COLUMN set_up_at INTEGER;
ALTER TABLE launch_intents ADD COLUMN in_person INTEGER NOT NULL DEFAULT 0;
ALTER TABLE runs ADD COLUMN continued_branch TEXT NOT NULL DEFAULT '';
UPDATE runs SET continued_branch = working_branch
	WHERE working_branch <> '' AND (start_pr <> '' OR branch_source = 'launch');`,
	// v200: quiet marks mail that starts no turn in its recipient. A limit
	// episode is a session's time at one limit of one kind: limit_value is
	// bytes of memory or thousandths of a vCPU, count how often the session
	// hit it, notice_id the one message that told its agent.
	`
ALTER TABLE run_messages ADD COLUMN quiet INTEGER NOT NULL DEFAULT 0;
CREATE TABLE limit_episodes (
	run_id       TEXT NOT NULL REFERENCES runs(id) ON DELETE CASCADE,
	workspace_id TEXT NOT NULL REFERENCES workspaces(id) ON DELETE CASCADE,
	kind         TEXT NOT NULL CHECK (kind IN ('memory', 'cpu')),
	limit_value  INTEGER NOT NULL,
	count        INTEGER NOT NULL,
	first_at     INTEGER NOT NULL,
	last_at      INTEGER NOT NULL,
	notice_id    TEXT NOT NULL DEFAULT '',
	PRIMARY KEY (run_id, kind, limit_value)
) WITHOUT ROWID;
`,
	// v201: verified session recovery points.
	`
CREATE TABLE state_points (
	run_id TEXT NOT NULL REFERENCES runs(id) ON DELETE CASCADE,
	generation INTEGER NOT NULL,
	captured_at INTEGER NOT NULL,
	manifest BLOB NOT NULL CHECK(length(manifest) = 32),
	point BLOB NOT NULL,
	PRIMARY KEY (run_id, generation, captured_at)
);
`,
	// v202: sessions the server's operator holds (store/run_holds.go).
	`
CREATE TABLE run_holds (
	run_id   TEXT PRIMARY KEY REFERENCES runs(id) ON DELETE CASCADE,
	source   TEXT NOT NULL CHECK (source IN ('provider', 'detector')),
	reason   TEXT NOT NULL,
	held_at  INTEGER NOT NULL,
	froze    INTEGER NOT NULL,
	revision INTEGER NOT NULL
);
`,
	// v203: the settings of sessions awake at once (store/awake_settings.go).
	// 0 in a column keeps what the server does without the setting.
	`
CREATE TABLE awake_settings (
	id                   INTEGER PRIMARY KEY CHECK (id = 1),
	max_awake_sessions   INTEGER NOT NULL DEFAULT 0 CHECK (max_awake_sessions >= 0),
	max_waiting_starts   INTEGER NOT NULL DEFAULT 0 CHECK (max_waiting_starts >= 0),
	start_wait_seconds   INTEGER NOT NULL DEFAULT 0 CHECK (start_wait_seconds >= 0),
	cpu_floor_millis     INTEGER NOT NULL DEFAULT 0 CHECK (cpu_floor_millis >= 0),
	host_reserve_millis  INTEGER NOT NULL DEFAULT 0 CHECK (host_reserve_millis >= 0),
	session_slice_weight INTEGER NOT NULL DEFAULT 0 CHECK (session_slice_weight = 0 OR session_slice_weight BETWEEN 1 AND 10000),
	max_spares           INTEGER NOT NULL DEFAULT 0 CHECK (max_spares >= 0),
	start_brakes         INTEGER NOT NULL DEFAULT 0 CHECK (start_brakes IN (0, 1)),
	slice_weight_before  INTEGER NOT NULL DEFAULT 0 CHECK (slice_weight_before >= 0)
);
`,
	// v204: one controller records one team's usage. Session deletion
	// must not rewrite the record or the totals it contributed to.
	`
CREATE TABLE usage_v1 (
	id INTEGER PRIMARY KEY,
	record BLOB NOT NULL,
	digest BLOB NOT NULL
);
CREATE TABLE usage_awake (
	run TEXT PRIMARY KEY,
	member TEXT NOT NULL
);
CREATE TABLE usage_daily (
	day INTEGER PRIMARY KEY,
	through INTEGER NOT NULL,
	awake INTEGER NOT NULL,
	peak INTEGER NOT NULL,
	session_ns INTEGER NOT NULL,
	builders INTEGER NOT NULL,
	controller_bytes INTEGER,
	session_bytes INTEGER,
	disk_partial INTEGER NOT NULL DEFAULT 0
);
`,
	// v205: parked checkout images.
	`
CREATE TABLE parked_checkouts (
	run_id TEXT NOT NULL REFERENCES runs(id) ON DELETE CASCADE,
	checkout TEXT NOT NULL,
	manifest BLOB NOT NULL CHECK(length(manifest) = 32),
	park BLOB NOT NULL,
	selected INTEGER NOT NULL DEFAULT 0,
	PRIMARY KEY (run_id, checkout, manifest)
);
CREATE UNIQUE INDEX selected_park ON parked_checkouts(run_id, checkout) WHERE selected = 1;
`,
	// v206: helpers that run beside their session in its VM
	// (store/helper_slots.go). A removed helper gives its place back.
	`
CREATE TABLE helper_slots (
	run_id       TEXT PRIMARY KEY REFERENCES runs(id) ON DELETE CASCADE,
	host_run_id  TEXT NOT NULL REFERENCES runs(id) ON DELETE CASCADE,
	generation   INTEGER NOT NULL,
	incarnation  TEXT NOT NULL,
	state        TEXT NOT NULL CHECK (state IN ('starting', 'placed', 'ending', 'removed')),
	place        INTEGER CHECK (place >= 0),
	head         TEXT NOT NULL DEFAULT '',
	kept_ref     TEXT NOT NULL DEFAULT '',
	left_behind  INTEGER NOT NULL DEFAULT 0,
	created_at   INTEGER NOT NULL,
	updated_at   INTEGER NOT NULL,
	CHECK ((state = 'removed') = (place IS NULL)),
	CHECK (run_id <> host_run_id)
);
CREATE UNIQUE INDEX helper_slots_place ON helper_slots (host_run_id, place) WHERE place IS NOT NULL;
`,
	// v207: the receipts of a stopped sandbox's captured work, one set per
	// session (store/captures_linux.go).
	`
CREATE TABLE captured_work (
	run_id     TEXT NOT NULL REFERENCES runs(id) ON DELETE CASCADE,
	checkout   TEXT NOT NULL,
	kind       TEXT NOT NULL CHECK (kind IN ('tree', 'carry', 'state')),
	generation INTEGER NOT NULL,
	wake       INTEGER NOT NULL CHECK (wake > 0),
	manifest   BLOB NOT NULL CHECK (length(manifest) = 32),
	receipt    BLOB NOT NULL,
	released   INTEGER NOT NULL DEFAULT 0 CHECK (released IN (0, 1)),
	PRIMARY KEY (run_id, checkout, kind)
) WITHOUT ROWID;
`,
	// v208: membership revisions. An identity's revision is replaced in
	// the statement that binds it, moves it to another member, or changes
	// its member's role, approval or merge state, so it commits or rolls
	// back with that write. A merge also replaces the revisions the
	// surviving member already had. ADD COLUMN takes no random default: the
	// insert trigger fills new rows and the UPDATE fills existing ones.
	`
ALTER TABLE member_identities ADD COLUMN revision TEXT NOT NULL DEFAULT '';
UPDATE member_identities SET revision = lower(hex(randomblob(16)));
CREATE TRIGGER membership_revision_bind AFTER INSERT ON member_identities
BEGIN
	UPDATE member_identities SET revision = lower(hex(randomblob(16)))
		WHERE provider = NEW.provider AND subject = NEW.subject;
END;
CREATE TRIGGER membership_revision_rebind AFTER UPDATE OF provider, subject, member_id ON member_identities
WHEN NEW.provider <> OLD.provider OR NEW.subject <> OLD.subject OR NEW.member_id <> OLD.member_id
BEGIN
	UPDATE member_identities SET revision = lower(hex(randomblob(16)))
		WHERE provider = NEW.provider AND subject = NEW.subject;
END;
CREATE TRIGGER membership_revision_member AFTER UPDATE OF role, pending, merged_into ON members
WHEN NEW.role <> OLD.role OR NEW.pending <> OLD.pending OR NEW.merged_into <> OLD.merged_into
BEGIN
	UPDATE member_identities SET revision = lower(hex(randomblob(16)))
		WHERE member_id = NEW.id OR (NEW.merged_into <> OLD.merged_into AND member_id = NEW.merged_into);
END;
`,
	// v209: a member's color per theme. color reads on both themes and is
	// the light theme's; color_dark is the dark theme's; color_chosen marks
	// a color the member picked, held on both. migrateMemberColors fills
	// them in.
	`
ALTER TABLE members ADD COLUMN color_dark TEXT NOT NULL DEFAULT '';
ALTER TABLE members ADD COLUMN color_chosen INTEGER NOT NULL DEFAULT 0 CHECK (color_chosen IN (0, 1));
`,
	// v210: GitHub pictures. member_pictures keeps each member's, with the
	// hues their drawn colors come from; owner_pictures each repository
	// owner's, the icon of every workspace whose icon_owner names it.
	// members.picture is the short form of the member's picture hash, ''
	// without one. Times are Unix nanoseconds, 0 for never.
	`
CREATE TABLE member_pictures (
	member_id    TEXT PRIMARY KEY REFERENCES members(id) ON DELETE CASCADE,
	github_id    INTEGER NOT NULL,
	sha256       TEXT NOT NULL,
	content_type TEXT NOT NULL,
	bytes        BLOB,
	etag         TEXT NOT NULL,
	hues         TEXT NOT NULL,
	fetched_at   INTEGER NOT NULL,
	checked_at   INTEGER NOT NULL,
	last_error   TEXT NOT NULL
);
CREATE TABLE owner_pictures (
	owner        TEXT PRIMARY KEY,
	github_id    INTEGER NOT NULL,
	sha256       TEXT NOT NULL,
	content_type TEXT NOT NULL,
	bytes        BLOB,
	etag         TEXT NOT NULL,
	fetched_at   INTEGER NOT NULL,
	checked_at   INTEGER NOT NULL,
	last_error   TEXT NOT NULL
);
ALTER TABLE members ADD COLUMN picture TEXT NOT NULL DEFAULT '';
ALTER TABLE workspaces ADD COLUMN icon_owner TEXT NOT NULL DEFAULT '';
`,
	// v211: whether sessions keep choosing a login at its plan limit, to
	// spend its account's usage credits.
	`ALTER TABLE agent_logins ADD COLUMN usage_credits INTEGER NOT NULL DEFAULT 0 CHECK (usage_credits IN (0, 1));`,
	// v212: each time a session's VM was made again on another machine
	// because the one it was on was lost (store/run_handover_linux.go): the
	// placement it left, the one it took and the state point it was
	// restored from. Times are nanoseconds.
	`
CREATE TABLE run_handovers (
	run_id           TEXT NOT NULL REFERENCES runs(id) ON DELETE CASCADE,
	from_machine     TEXT NOT NULL CHECK (from_machine != ''),
	from_generation  INTEGER NOT NULL CHECK (from_generation > 0),
	to_machine       TEXT NOT NULL CHECK (to_machine != '' AND to_machine != from_machine),
	to_generation    INTEGER NOT NULL CHECK (to_generation > from_generation),
	point_generation INTEGER NOT NULL CHECK (point_generation > 0 AND point_generation <= from_generation),
	point_wake       INTEGER NOT NULL CHECK (point_wake > 0),
	point_at         INTEGER NOT NULL,
	point_manifest   BLOB NOT NULL CHECK (length(point_manifest) = 32),
	lost_at          INTEGER NOT NULL,
	handed_at        INTEGER NOT NULL,
	PRIMARY KEY (run_id, from_generation)
);
`,
	// v213: the used percent at which sessions stop choosing a login; 100 is
	// no limit but its plan's.
	`ALTER TABLE agent_logins ADD COLUMN usage_limit INTEGER NOT NULL DEFAULT 100 CHECK (usage_limit BETWEEN 5 AND 100);`,
	// v214: a subsession's kept checkout is its open parent's to settle.
	// parent_told_at, in nanoseconds, is when that parent was told of it.
	`ALTER TABLE run_publish_refusals ADD COLUMN parent_told_at INTEGER;`,
	// v215: the sessions whose VM is made on workers the server does not
	// choose (store/worker_placement_linux.go). Such a session's
	// runs.machine is never '': it is its worker's name while one holds
	// its VM and 'workers:none' while none does, so nothing takes the
	// session for one of this server. worker_calls is the calls the
	// server makes on such a VM after its first boot, numbered from 4. A
	// machine that joins takes no ID such a session's machine holds, so a
	// worker's name never reads as a joined machine. made is the newest
	// generation a worker answered that it made, 0 while none did: only
	// such a session's checkout is made anew. worker_returns is the one
	// release the session's next VM is made from: the operation its
	// worker confirmed, kept with the unplace itself until the next
	// confirmed release takes its place. Times are nanoseconds.
	`
CREATE TABLE worker_placements (
	run_id     TEXT PRIMARY KEY REFERENCES runs(id) ON DELETE CASCADE,
	state      TEXT NOT NULL CHECK (state IN ('unplaced', 'placing', 'placed', 'releasing')),
	cause      TEXT NOT NULL DEFAULT '',
	made       INTEGER NOT NULL DEFAULT 0 CHECK (made >= 0),
	changed_at INTEGER NOT NULL
);
CREATE TABLE worker_returns (
	run_id           TEXT PRIMARY KEY REFERENCES runs(id) ON DELETE CASCADE,
	generation       INTEGER NOT NULL CHECK (generation > 0),
	worker           TEXT NOT NULL CHECK (worker != ''),
	operation_id     TEXT NOT NULL CHECK (operation_id != ''),
	operation_digest BLOB NOT NULL CHECK (length(operation_digest) = 32),
	wake             INTEGER NOT NULL CHECK (wake > 0),
	released_at      INTEGER NOT NULL
);
CREATE TABLE worker_calls (
	id          TEXT PRIMARY KEY,
	run_id      TEXT NOT NULL REFERENCES runs(id) ON DELETE CASCADE,
	generation  INTEGER NOT NULL CHECK (generation > 0),
	seq         INTEGER NOT NULL CHECK (seq > 3),
	op          TEXT NOT NULL CHECK (op != ''),
	state       TEXT NOT NULL,
	error       TEXT NOT NULL DEFAULT '',
	sent_at     INTEGER NOT NULL,
	answered_at INTEGER,
	UNIQUE (run_id, generation, seq)
);
CREATE TRIGGER hosts_not_a_worker BEFORE INSERT ON hosts
WHEN new.id = 'workers:none' OR EXISTS (
	SELECT 1 FROM worker_placements p JOIN visible_runs r ON r.id = p.run_id WHERE r.machine = new.id)
BEGIN
	SELECT RAISE(ABORT, 'a session on workers holds that machine name');
END;
`,
	// v216: the members a room message mentions (store/mentions.go). start
	// and length count UTF-16 code units of its body. seen_at, in
	// nanoseconds, is when the member saw it.
	`
CREATE TABLE room_mentions (
	message_id TEXT NOT NULL REFERENCES room_messages(id) ON DELETE CASCADE,
	member_id  TEXT NOT NULL REFERENCES members(id) ON DELETE CASCADE,
	start      INTEGER NOT NULL CHECK (start >= 0),
	length     INTEGER NOT NULL CHECK (length > 0),
	seen_at    INTEGER,
	PRIMARY KEY (message_id, start)
);
CREATE INDEX idx_room_mentions_unseen ON room_mentions(member_id) WHERE seen_at IS NULL;
`,
	// v217: the message a mention was made in. It stays when another message
	// takes the mention over, so the member's devices know it as the same.
	`
ALTER TABLE room_mentions ADD COLUMN first_message_id TEXT NOT NULL DEFAULT '';
UPDATE room_mentions SET first_message_id = message_id;
`,
	// v218: one original claim per server, retained across membership changes.
	`
CREATE TABLE first_owner_claim (
	id INTEGER PRIMARY KEY CHECK (id = 1),
	server_id TEXT NOT NULL,
	team TEXT NOT NULL,
	statement_id TEXT NOT NULL,
	provisioning_sha256 TEXT NOT NULL,
	member_id TEXT NOT NULL,
	provider TEXT NOT NULL,
	subject TEXT NOT NULL,
	revision TEXT NOT NULL,
	claimed_at INTEGER NOT NULL
);
`,
	// v219: runs.timer_fired is 1 once a time the session waited on came, until
	// a report or a person's prompt answers it, and runs.timer_resets how
	// many reports in a row answered one by only setting another. A state
	// report's timer is 'only' when it waits on nothing but times, 'early'
	// when it set one and none had fired, 'stopped' when its own was not set
	// and 'check-back' when the server
	// set one for it. drop_waits is 1 on a report that
	// ends the conditions its session waits on.
	`
ALTER TABLE runs ADD COLUMN timer_fired INTEGER NOT NULL DEFAULT 0 CHECK (timer_fired IN (0, 1));
ALTER TABLE runs ADD COLUMN timer_resets INTEGER NOT NULL DEFAULT 0 CHECK (timer_resets >= 0);
ALTER TABLE coord_state_reports ADD COLUMN timer TEXT NOT NULL DEFAULT '' CHECK (timer IN ('', 'only', 'early', 'stopped', 'check-back'));
ALTER TABLE coord_state_reports ADD COLUMN drop_waits INTEGER NOT NULL DEFAULT 0 CHECK (drop_waits IN (0, 1));
ALTER TABLE coord_reports ADD COLUMN drop_waits INTEGER NOT NULL DEFAULT 0 CHECK (drop_waits IN (0, 1));
`,
	// v220: how many turns in a row the model provider refused, when they
	// stopped the session's wakes, in nanoseconds, and the conversation they
	// were refused in, which a resume of the ended session takes up.
	`ALTER TABLE runs ADD COLUMN refused_turns INTEGER NOT NULL DEFAULT 0;
ALTER TABLE runs ADD COLUMN refused_since INTEGER;
ALTER TABLE runs ADD COLUMN refused_conversation TEXT NOT NULL DEFAULT '';`,
	// v221: revoke account grants and discard routing preferences. Keep
	// session, home and segment identities for revocation and attribution.
	`
DROP TABLE account_shares;
ALTER TABLE members DROP COLUMN share_new_logins;
ALTER TABLE agent_logins DROP COLUMN shared;
ALTER TABLE agent_logins DROP COLUMN usage_credits;
ALTER TABLE agent_logins DROP COLUMN usage_limit;
DELETE FROM agent_logins AS d WHERE d.id = 'default' AND d.automatic = 1 AND NOT EXISTS (
	SELECT 1 FROM agent_logins a WHERE a.member_id = d.member_id AND a.agent = d.agent AND a.id <> d.id);
ALTER TABLE runs DROP COLUMN fallback_disabled;
ALTER TABLE runs DROP COLUMN fallback_order;
ALTER TABLE run_children DROP COLUMN fallback_disabled;
ALTER TABLE run_children DROP COLUMN fallback_order;
INSERT OR REPLACE INTO launch_defaults (member_id, agent, agents, permission, source, updated_at)
	SELECT member_id, agent, agents, permission, source, updated_at FROM launch_defaults
	WHERE account_member_id <> '' OR fallback_policy <> '' OR fallback_order <> '[]';
ALTER TABLE launch_defaults DROP COLUMN account_member_id;
ALTER TABLE launch_defaults DROP COLUMN fallback_policy;
ALTER TABLE launch_defaults DROP COLUMN fallback_order;
UPDATE child_settings SET off = (
	SELECT json_group_array(json(value) ORDER BY key) FROM json_each(child_settings.off)
	WHERE COALESCE(json_extract(value, '$.account_member_id'), '') IN ('', child_settings.member_id))
WHERE off <> '[]';
`,
	// v222: the joined machine each session was given to when it was
	// launched (store/run_machines.go). A session with no row is this
	// server's, for ever: every session made before this is one. Only such
	// a choice lets runs.machine be a joined machine's ID. A machine takes
	// sessions of every workspace and member but those whose host_workspaces
	// or host_members row says refused. Times are nanoseconds.
	`
CREATE TABLE run_machines (
	run_id    TEXT PRIMARY KEY REFERENCES runs(id) ON DELETE CASCADE,
	machine   TEXT NOT NULL REFERENCES hosts(id),
	chosen_at INTEGER NOT NULL
);
CREATE INDEX idx_run_machines_machine ON run_machines(machine);
ALTER TABLE host_members ADD COLUMN refused INTEGER NOT NULL DEFAULT 0 CHECK (refused IN (0, 1));
-- Earlier versions deleted the row on withdrawal. A recorded change
-- without a surviving allowance is the only evidence of that choice.
INSERT INTO host_members (host_id, member_id, created_at, refused)
SELECT a.target, a.member_id, MAX(a.ts), 1 FROM audit a
JOIN hosts h ON h.id = a.target AND h.removed_at IS NULL
JOIN members m ON m.id = a.member_id
WHERE a.method = 'host.member.set' AND a.security = 1
GROUP BY a.target, a.member_id
ON CONFLICT (host_id, member_id) DO NOTHING;
ALTER TABLE host_workspaces ADD COLUMN refused INTEGER NOT NULL DEFAULT 0 CHECK (refused IN (0, 1));
INSERT INTO host_workspaces (host_id, workspace_id, allowed_by, created_at, refused)
SELECT a.target, a.workspace_id, a.member_id, a.ts, 1 FROM audit a
JOIN hosts h ON h.id = a.target AND h.removed_at IS NULL
JOIN workspaces w ON w.id = a.workspace_id
WHERE a.method = 'host.workspace.set' AND a.security = 1 AND a.workspace_id != ''
ORDER BY a.seq DESC
ON CONFLICT (host_id, workspace_id) DO NOTHING;
`,
	// v223: the recovery points a kept save of a checkout goes with, which
	// no later point replaces (KeepStatePoints).
	`
ALTER TABLE state_points ADD COLUMN kept INTEGER NOT NULL DEFAULT 0 CHECK (kept IN (0, 1));
`,
	// v224: the move of a session to this server from a joined machine that
	// was removed (store/run_transfers_linux.go). changed_at is nanoseconds. And the
	// agent's conversation as each checkout was parked, NULL where unknown.
	`
CREATE TABLE run_transfers (
	run_id     TEXT PRIMARY KEY REFERENCES runs(id) ON DELETE CASCADE,
	machine    TEXT NOT NULL REFERENCES hosts(id),
	generation INTEGER NOT NULL,
	work       TEXT NOT NULL,
	actor      TEXT NOT NULL,
	stage      TEXT NOT NULL CHECK (stage IN ('leaving', 'publishing', 'restoring', 'done')),
	changed_at INTEGER NOT NULL
) WITHOUT ROWID;
ALTER TABLE parked_checkouts ADD COLUMN conversation TEXT;
`,
	// v225: a Chat selection in a side question follows the session's read rules.
	`ALTER TABLE side_questions ADD COLUMN selection TEXT NOT NULL DEFAULT '';`,
	// v226: the New session choice applies to future launches only. Keep
	// its time even on reset so a waiting launch cannot undo a later pick.
	`
ALTER TABLE members ADD COLUMN launch_prompts TEXT NOT NULL DEFAULT '' CHECK (launch_prompts IN ('', 'ask', 'allow'));
ALTER TABLE members ADD COLUMN launch_prompts_at INTEGER NOT NULL DEFAULT 0;
`,
	// v227: each connector's warning follows its current refresh deadline.
	// A sign-out keeps only what its member sees, for up to 30 days.
	`
ALTER TABLE connectors ADD COLUMN notice_push INTEGER NOT NULL DEFAULT 0;
ALTER TABLE connectors ADD COLUMN notice_sink INTEGER NOT NULL DEFAULT 0;
CREATE INDEX idx_connectors_expiry ON connectors(refresh_expires_at);
CREATE TABLE connector_signouts (
	id            TEXT PRIMARY KEY,
	member_id     TEXT NOT NULL REFERENCES members(id) ON DELETE CASCADE,
	client_name   TEXT NOT NULL,
	redirect_host TEXT NOT NULL,
	signed_out_at INTEGER NOT NULL,
	reason        TEXT NOT NULL CHECK (reason IN ('expired', 'reused', '')),
	notice_push   INTEGER NOT NULL DEFAULT 0,
	notice_sink   INTEGER NOT NULL DEFAULT 0
);
CREATE INDEX idx_connector_signouts_member ON connector_signouts(member_id);
`,
	// v228: temporary tool approvals. Times are absolute UTC nanoseconds.
	`
CREATE TABLE allow_for_now_policy (
	id INTEGER PRIMARY KEY CHECK (id = 1),
	denied INTEGER NOT NULL CHECK (denied IN (0,1)),
	revision TEXT NOT NULL
);
INSERT INTO allow_for_now_policy VALUES (1, 0, lower(hex(randomblob(16))));
CREATE TABLE member_allow_for_now (
	member_id TEXT PRIMARY KEY REFERENCES members(id) ON DELETE CASCADE,
	set_at INTEGER NOT NULL,
	expires_at INTEGER NOT NULL,
	client TEXT NOT NULL CHECK (client IN ('dashboard','cli','connector')),
	revision TEXT NOT NULL
);
`,
	// v229: a member can exclude a login at its plan limit, even when
	// their default login has no row in agent_logins.
	`
CREATE TABLE agent_login_limit_opt_outs (
	member_id TEXT NOT NULL REFERENCES members(id) ON DELETE CASCADE,
	agent     TEXT NOT NULL,
	login_id  TEXT NOT NULL,
	PRIMARY KEY (member_id, agent, login_id)
) WITHOUT ROWID;
`,
	// v230: record a restart before the sandbox stops. Consent applies to
	// the current card and VM generation. The usage clock, like usage_awake,
	// survives removal of the session so its last interval can be closed.
	`
CREATE TABLE run_size_ops (
	id             TEXT PRIMARY KEY,
	run_id         TEXT NOT NULL REFERENCES runs(id) ON DELETE CASCADE,
	workspace_id   TEXT NOT NULL REFERENCES workspaces(id) ON DELETE CASCADE,
	vm_generation  INTEGER NOT NULL,
	from_size      TEXT NOT NULL,
	from_memory    INTEGER NOT NULL,
	to_size        TEXT NOT NULL,
	to_memory      INTEGER NOT NULL,
	by_agent       INTEGER NOT NULL,
	asked_by       TEXT NOT NULL DEFAULT '',
	reason         TEXT NOT NULL DEFAULT '',
	state          TEXT NOT NULL CHECK (state IN ('pending', 'stopping', 'starting', 'reverting', 'done', 'undone', 'dropped')),
	detail         TEXT NOT NULL DEFAULT '',
	card           TEXT NOT NULL DEFAULT '',
	asked_at       INTEGER,
	ask_rev        INTEGER NOT NULL DEFAULT 0,
	deferred_until INTEGER,
	told_at        INTEGER,
	created_at     INTEGER NOT NULL,
	updated_at     INTEGER NOT NULL,
	ended_at       INTEGER,
	released_at    INTEGER,
	return_memory  INTEGER NOT NULL DEFAULT 0,
	return_owed    INTEGER NOT NULL DEFAULT 0,
	line_owed      INTEGER NOT NULL DEFAULT 0
);
CREATE UNIQUE INDEX idx_run_size_ops_open ON run_size_ops(run_id) WHERE ended_at IS NULL;
CREATE INDEX idx_run_size_ops_run ON run_size_ops(run_id, created_at);
CREATE TABLE run_size_consents (
	op_id     TEXT NOT NULL REFERENCES run_size_ops(id) ON DELETE CASCADE,
	member_id TEXT NOT NULL REFERENCES members(id) ON DELETE CASCADE,
	allow     INTEGER NOT NULL,
	at        INTEGER NOT NULL,
	PRIMARY KEY (op_id, member_id)
) WITHOUT ROWID;
CREATE TABLE usage_size (
	run      TEXT PRIMARY KEY,
	size     TEXT NOT NULL,
	since    INTEGER NOT NULL,
	observed INTEGER NOT NULL
);
`,
	// v231: the frozen checkout and the decision for a worker's stopped VM.
	`
CREATE TABLE worker_captures (
	run_id     TEXT PRIMARY KEY REFERENCES worker_placements(run_id) ON DELETE CASCADE,
	generation INTEGER NOT NULL CHECK (generation > 0),
	capture    BLOB NOT NULL
);
`,
	// v232: nothing changes here. Recovery points can name compressed objects
	// (internal/artifact), which an older server takes for lost, so it must
	// not open this database.
	`SELECT 1;`,
	// v233: a template can carry a permission tier; empty is Default, which
	// every launch from a template had before.
	`ALTER TABLE templates ADD COLUMN permission TEXT NOT NULL DEFAULT '';`,
	// v234: web request triggers (store/triggers.go). run_id is reserved
	// before its session exists and outlives it, so it references nothing.
	`
CREATE TABLE triggers (
	id              TEXT PRIMARY KEY,
	template_id     TEXT NOT NULL REFERENCES templates(id) ON DELETE CASCADE,
	provider        TEXT NOT NULL,
	member_id       TEXT NOT NULL REFERENCES members(id),
	hourly_limit    INTEGER NOT NULL CHECK (hourly_limit > 0),
	created_at      INTEGER NOT NULL,
	last_request_at INTEGER,
	UNIQUE (template_id, provider)
);
CREATE TABLE trigger_requests (
	id         TEXT PRIMARY KEY,
	trigger_id TEXT NOT NULL REFERENCES triggers(id) ON DELETE CASCADE,
	group_key  TEXT NOT NULL,
	title      TEXT NOT NULL,
	link       TEXT NOT NULL,
	details    TEXT NOT NULL,
	state      TEXT NOT NULL CHECK (state IN ('queued', 'launched', 'limited', 'withdrawn', 'failed')),
	error      TEXT NOT NULL,
	run_id     TEXT NOT NULL,
	seen       INTEGER NOT NULL,
	resolved   INTEGER NOT NULL CHECK (resolved IN (0, 1)),
	started_at INTEGER,
	woken_at   INTEGER,
	created_at INTEGER NOT NULL,
	last_at    INTEGER NOT NULL
);
CREATE INDEX idx_trigger_requests_trigger ON trigger_requests(trigger_id, created_at);
CREATE INDEX idx_trigger_requests_queued ON trigger_requests(created_at) WHERE state = 'queued';
`,
}

// existingDatabaseMigrations run after their version's migration, in the
// same transaction, only on a database this migrator did not create (see
// newDatabaseMarker): what a server that predates the change keeps, which
// a new one must not get.
var existingDatabaseMigrations = map[int]string{
	113: `INSERT INTO server_update_state (id, release_channel) VALUES (1, 'beta')
	ON CONFLICT (id) DO UPDATE SET release_channel = 'beta';`,
}

// newDatabaseMarker is set in the transaction of migration 1, so a database
// this migrator created carries it however early a run is interrupted. A
// database with applied versions and no marker is a server that existed
// before it, including one a build without the marker left interrupted at
// the version before a migration in existingDatabaseMigrations: that
// cannot be told from a real one and gets the pre-channel setting, the
// safe side.
const newDatabaseMarker = `PRAGMA user_version = 1`

// foreignKeysOffMigrations are the versions that drop a table other tables
// reference with ON DELETE CASCADE. See applyMigration.
var foreignKeysOffMigrations = map[int]bool{45: true, 47: true, 49: true, 99: true}

// SchemaVersion is the schema version this build migrates a database to.
// A release manifest records it as store_schema.
func SchemaVersion() int { return len(migrations) }

// migrate brings the schema to the current version. It is idempotent:
// already-applied versions (tracked in schema_migrations) are skipped, so
// it is safe on fresh and existing databases alike, and safe under
// concurrent Open calls on the same file (each version's DDL runs at most
// once; see applyMigration). SQLITE_BUSY is retried because initial
// database creation (the journal-mode switch to WAL) takes exclusive locks
// that the busy handler does not always cover. The wait is bounded by
// progress, not by a fixed total: an opener keeps waiting while the
// committed version advances, however many migrations a fresh database has
// to run under load, and gives up after five seconds without any. The
// version is read before the first attempt because one attempt can block
// for the whole busy_timeout; what the writer committed meanwhile is
// progress, not a stall. A lock nobody advances behind therefore fails
// after busy_timeout plus the stall, not the stall alone.
func migrate(db *sql.DB) error {
	const stall = 5 * time.Second
	last, _ := committedVersion(db)
	progress := time.Now()
	for {
		err := migrateOnce(db)
		if err == nil || !isBusy(err) {
			return err
		}
		if current, ok := committedVersion(db); ok && current > last {
			last, progress = current, time.Now()
		}
		if time.Since(progress) > stall {
			return err
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// committedVersion reads the latest applied migration, reporting false
// while the table does not exist yet or the database is busy.
func committedVersion(db *sql.DB) (int, bool) {
	var current int
	if err := db.QueryRow(`SELECT COALESCE(MAX(version), 0) FROM schema_migrations`).Scan(&current); err != nil {
		return 0, false
	}
	return current, true
}

// isBusy reports whether err is SQLITE_BUSY or one of its extended codes.
func isBusy(err error) bool {
	var se *sqlite.Error
	return errors.As(err, &se) && se.Code()&0xff == sqlite3.SQLITE_BUSY
}

type newerSchemaError struct {
	current   int
	supported int
}

func (e *newerSchemaError) Error() string {
	return fmt.Sprintf("store: database schema version %d is newer than this binary supports (%d)",
		e.current, e.supported)
}

func migrateOnce(db *sql.DB) error {
	return migrateTo(db, len(migrations))
}

func migrateTo(db *sql.DB, target int) error {
	if _, err := db.Exec(`CREATE TABLE IF NOT EXISTS schema_migrations (
		version    INTEGER PRIMARY KEY,
		applied_at INTEGER NOT NULL
	)`); err != nil {
		return fmt.Errorf("store: create schema_migrations: %w", err)
	}

	var current int
	if err := db.QueryRow(
		`SELECT COALESCE(MAX(version), 0) FROM schema_migrations`,
	).Scan(&current); err != nil {
		return fmt.Errorf("store: read schema version: %w", err)
	}
	var born int
	if err := db.QueryRow(`PRAGMA user_version`).Scan(&born); err != nil {
		return fmt.Errorf("store: read database birth marker: %w", err)
	}
	existing := current > 0 && born == 0
	for current < target {
		var err error
		current, err = applyMigration(db, current+1, existing)
		if err != nil {
			return err
		}
	}
	if current > len(migrations) {
		return &newerSchemaError{current: current, supported: len(migrations)}
	}
	return nil
}

// applyMigration runs one migration in a transaction whose first statement
// claims the version row (acquiring the write lock before any DDL). When a
// concurrent opener already applied this version, it returns the latest
// committed version so the caller skips the completed work.
//
// A version in foreignKeysOffMigrations runs on one pinned connection with
// foreign keys off, because SQLite ignores that pragma inside a
// transaction and DROP TABLE would otherwise fire ON DELETE CASCADE into
// every referencing table. PRAGMA foreign_key_check must come back empty
// before it commits.
func applyMigration(db *sql.DB, version int, existing bool) (int, error) {
	ctx := context.Background()
	conn, err := db.Conn(ctx)
	if err != nil {
		return 0, fmt.Errorf("store: begin migration %d: %w", version, err)
	}
	defer conn.Close() //nolint:errcheck // returns the connection to the pool
	fkOff := foreignKeysOffMigrations[version]
	if fkOff {
		if _, err = conn.ExecContext(ctx, `PRAGMA foreign_keys = OFF`); err != nil {
			return 0, fmt.Errorf("store: migration %d: disable foreign keys: %w", version, err)
		}
		defer func() {
			if _, restoreErr := conn.ExecContext(ctx, `PRAGMA foreign_keys = ON`); restoreErr != nil {
				// Never hand a connection without foreign keys back to the pool.
				_ = conn.Raw(func(any) error { return driver.ErrBadConn })
			}
		}()
	}
	tx, err := conn.BeginTx(ctx, nil)
	if err != nil {
		if isBusy(err) {
			// The writer may have finished this version before taking another lock.
			var current int
			readErr := conn.QueryRowContext(ctx,
				`SELECT COALESCE(MAX(version), 0) FROM schema_migrations`,
			).Scan(&current)
			if readErr != nil {
				return 0, fmt.Errorf("store: begin migration %d: %w", version, errors.Join(err, readErr))
			}
			if current >= version {
				return current, nil
			}
		}
		return 0, fmt.Errorf("store: begin migration %d: %w", version, err)
	}
	defer tx.Rollback() //nolint:errcheck // no-op after Commit

	res, err := tx.Exec(
		`INSERT INTO schema_migrations (version, applied_at) VALUES (?, unixepoch())
		 ON CONFLICT (version) DO NOTHING`,
		version,
	)
	if err != nil {
		return 0, fmt.Errorf("store: record migration %d: %w", version, err)
	}
	claimed, err := res.RowsAffected()
	if err != nil {
		return 0, fmt.Errorf("store: record migration %d: %w", version, err)
	}
	if claimed == 0 {
		var current int
		if err := tx.QueryRow(
			`SELECT COALESCE(MAX(version), 0) FROM schema_migrations`,
		).Scan(&current); err != nil {
			return 0, fmt.Errorf("store: read schema version: %w", err)
		}
		return current, nil
	}
	var questionsOff, questionsAlreadyOn []namedWorkspace
	if version == questionsOnMigration {
		off, offErr := workspacesWithQuestions(tx, false)
		if offErr != nil {
			return 0, fmt.Errorf("store: migration %d: %w", version, offErr)
		}
		on, onErr := workspacesWithQuestions(tx, true)
		if onErr != nil {
			return 0, fmt.Errorf("store: migration %d: %w", version, onErr)
		}
		questionsOff, questionsAlreadyOn = off, on
	}
	if _, err := tx.Exec(migrations[version-1]); err != nil {
		return 0, fmt.Errorf("store: apply migration %d: %w", version, err)
	}
	var questionsTurnedOn []namedWorkspace
	if version == questionsOnMigration {
		on, onErr := workspacesWithQuestions(tx, true)
		if onErr != nil {
			return 0, fmt.Errorf("store: migration %d: %w", version, onErr)
		}
		questionsTurnedOn = intersectWorkspaces(questionsOff, on)
	}
	if version == memberColorsMigration {
		if err := migrateMemberColors(ctx, tx); err != nil {
			return 0, fmt.Errorf("store: migration %d: %w", version, err)
		}
	}
	if version == 1 {
		if _, err := tx.Exec(newDatabaseMarker); err != nil {
			return 0, fmt.Errorf("store: mark new database: %w", err)
		}
	}
	if extra := existingDatabaseMigrations[version]; existing && extra != "" {
		if _, err := tx.Exec(extra); err != nil {
			return 0, fmt.Errorf("store: apply migration %d to an existing database: %w", version, err)
		}
	}
	if fkOff {
		if err := checkForeignKeys(tx); err != nil {
			return 0, fmt.Errorf("store: migration %d: %w", version, err)
		}
	}
	if err := tx.Commit(); err != nil {
		return 0, fmt.Errorf("store: commit migration %d: %w", version, err)
	}
	if version == questionsOnMigration && len(questionsOff)+len(questionsAlreadyOn) > 0 {
		reportQuestionsTurnedOn(questionsTurnedOn)
	}
	return version, nil
}

// questionsOnMigration is the migration that turns questions on in every
// workspace where no person set it.
const questionsOnMigration = 138

// questionsOnListed is the most workspaces reportQuestionsTurnedOn names
// one per line; above it, the count line alone.
const questionsOnListed = 20

type namedWorkspace struct{ id, name string }

func workspacesWithQuestions(tx *sql.Tx, on bool) ([]namedWorkspace, error) {
	rows, err := tx.Query(`SELECT id, name FROM workspaces WHERE questions = ? ORDER BY name, id`, on)
	if err != nil {
		return nil, fmt.Errorf("read workspaces' questions: %w", err)
	}
	defer rows.Close() //nolint:errcheck // read-only iteration
	var out []namedWorkspace
	for rows.Next() {
		var w namedWorkspace
		if err := rows.Scan(&w.id, &w.name); err != nil {
			return nil, fmt.Errorf("read workspaces' questions: %w", err)
		}
		out = append(out, w)
	}
	return out, rows.Err()
}

func intersectWorkspaces(before, after []namedWorkspace) []namedWorkspace {
	was := make(map[string]bool, len(before))
	for _, w := range before {
		was[w.id] = true
	}
	var both []namedWorkspace
	for _, w := range after {
		if was[w.id] {
			both = append(both, w)
		}
	}
	return both
}

func reportQuestionsTurnedOn(turned []namedWorkspace) {
	slog.Info(fmt.Sprintf("store: migration %d turned questions on in %d workspaces where no person had set it", questionsOnMigration, len(turned)))
	if len(turned) > questionsOnListed {
		return
	}
	for _, w := range turned {
		slog.Info(fmt.Sprintf("store: questions turned on in workspace %q (%s)", w.name, w.id))
	}
}

func checkForeignKeys(tx *sql.Tx) error {
	rows, err := tx.Query(`PRAGMA foreign_key_check`)
	if err != nil {
		return fmt.Errorf("foreign key check: %w", err)
	}
	defer rows.Close() //nolint:errcheck // read-only iteration
	if rows.Next() {
		var (
			table, parent string
			rowid         sql.NullInt64
			fk            int
		)
		if err := rows.Scan(&table, &rowid, &parent, &fk); err != nil {
			return fmt.Errorf("foreign key check: %w", err)
		}
		return fmt.Errorf("foreign key check: %s row %d references a missing %s row", table, rowid.Int64, parent)
	}
	return rows.Err()
}
