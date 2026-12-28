package events

import "github.com/cloudfield-ai/cloudfield/internal/domain"

// TypeMemberDevice reports a device registered, revoked or moved by a
// merge. It never carries the approval code.
const TypeMemberDevice Type = "member.device"

// ServerScope is the workspace id of events that belong to no workspace:
// devices are server-wide.
const ServerScope domain.WorkspaceID = "server"

// MemberDevicePayload names, as MemberID, the member the device signs in
// as. It is empty when unknown, and then only super admins are shown the
// event.
type MemberDevicePayload struct {
	DeviceID domain.DeviceID     `json:"device_id"`
	Status   domain.DeviceStatus `json:"status"`
	MemberID domain.MemberID     `json:"member_id,omitempty"`
}

func (MemberDevicePayload) EventType() Type { return TypeMemberDevice }

func (p MemberDevicePayload) NamedMembers() []domain.MemberID { return []domain.MemberID{p.MemberID} }

func init() { registerPayload[MemberDevicePayload](TypeMemberDevice) }
