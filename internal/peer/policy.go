package peer

import (
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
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
