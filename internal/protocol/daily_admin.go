package protocol

import "encoding/json"

// MethodDailyAdminCard reads the card of an administration call the
// Assistant asks for: a template, schedule, team note, workspace or the
// member's own settings. It changes nothing; it refuses what the call's own
// handler would refuse the member.
const MethodDailyAdminCard = "daily.admin.card"

// DailyAdminCardParams names the call whose card is read.
type DailyAdminCardParams struct {
	Method string          `json:"method"`
	Params json.RawMessage `json:"params"`
}

// Kinds of DailyTarget of an administration card that acts on no one
// workspace: the server, for a workspace it adds, and the member, for their
// own settings.
const (
	DailyTargetServer = "server"
	DailyTargetMember = "member"
)
