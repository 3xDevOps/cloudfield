package peer

const Schema = `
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
`

// A request may be for a missing recipient. Removal still erases that
// member's exchanges. Revocation keeps the sender's original retry key.
const AccessSchema = `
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
`
