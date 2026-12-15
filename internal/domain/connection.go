package domain

import "time"

// ConnectionConfig holds the server-wide, non-secret settings approved by a super admin.
type ConnectionConfig struct {
	Label       string `json:"label"`
	Transport   string `json:"transport"`
	Endpoint    string `json:"endpoint,omitempty"`
	RunnerRef   string `json:"runner_ref,omitempty"`
	AuthKind    string `json:"auth_kind"`
	OAuthMode   string `json:"oauth_mode,omitempty"`
	OAuthDigest string `json:"oauth_digest,omitempty"`
	Disabled    bool   `json:"disabled"`
}

type Connection struct {
	ConnectionConfig
	ID         string    `json:"id"`
	Generation int64     `json:"generation"`
	UpdatedAt  time.Time `json:"updated_at"`
}

// ConnectionMember has an empty State and Epoch until the person signs in.
type ConnectionMember struct {
	ConnectionID string    `json:"connection_id"`
	MemberID     MemberID  `json:"member_id"`
	Generation   int64     `json:"generation"`
	Epoch        string    `json:"epoch"`
	State        string    `json:"state"`
	ListRevision int64     `json:"list_revision"`
	ListedAt     time.Time `json:"listed_at,omitzero"`
}

type ConnectionTool struct {
	Name string `json:"name"`
	Pin  string `json:"pin"`
}

// ConnectionTarget binds a call to the current sign-in, tool and review.
// A zero ReviewRevision requires review even though Class defaults to write.
type ConnectionTarget struct {
	MemberID       MemberID `json:"member_id"`
	ConnectionID   string   `json:"connection_id"`
	Generation     int64    `json:"generation"`
	Epoch          string   `json:"epoch"`
	Name           string   `json:"name"`
	ToolRevision   int64    `json:"tool_revision"`
	Pin            string   `json:"pin"`
	ReviewRevision int64    `json:"review_revision"`
	Class          string   `json:"class"`
}

type ConnectionReviewRequest struct {
	ID         string
	Target     ConnectionTarget
	Descriptor []byte
	ExpiresAt  time.Time
}

type ConnectionError struct {
	Reason string `json:"reason"`
	Action string `json:"action"`
}

func (e *ConnectionError) Error() string {
	return "connection " + e.Reason + ": " + e.Action
}
