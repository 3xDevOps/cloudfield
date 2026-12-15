package protocol

import "encoding/json"

// MethodDailyAdminCard reads the card of a template.save,
// template.delete, schedule.save, schedule.delete or memory.rm call the
// Assistant asks for. It changes nothing; it refuses what the call's own
// handler would refuse the member.
const MethodDailyAdminCard = "daily.admin.card"

// DailyAdminCardParams names the call whose card is read.
type DailyAdminCardParams struct {
	Method string          `json:"method"`
	Params json.RawMessage `json:"params"`
}
