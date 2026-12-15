package peer

import (
	"time"

	"github.com/3xDevOps/cloudfield/internal/domain"
)

// Device identifies the signed-in listener and is never decoded from an edit.
type Device struct {
	Member domain.MemberID
	ID     domain.DeviceID
}

type MemberPolicy struct {
	Mode       string
	Responder  bool
	Revision   int64
	EnrolledAt time.Time
}

type WorkspacePolicy struct {
	Enabled  bool
	Revision int64
}

type MutePolicy struct {
	Muted    bool
	Revision int64
}

type Decision struct {
	Kind      string
	Responder bool
}

const PolicySchema = `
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
`
