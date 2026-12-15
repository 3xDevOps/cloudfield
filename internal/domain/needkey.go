package domain

import "strconv"

// The need keys of a member's events: one identity per need, which every
// path that sees the need derives the same way, so two paths cannot make
// two events of one need (docs/plans/2026-12-04-assistant-liaison.md,
// Durable events and the policy step).

// InputNeed is the need of request, an open permission request or
// question in run's agent.
func InputNeed(run RunID, request string) string {
	return "input:" + string(run) + ":" + request
}

// QuestionNeed is the need of Cloudfield question id.
func QuestionNeed(id string) string { return "question:" + id }

// ReportNeed is the need of the standing run entered at status sequence
// seq: a need of the run itself, or how it finished.
func ReportNeed(run RunID, seq int64) string {
	return "report:" + string(run) + ":" + strconv.FormatInt(seq, 10)
}

// CardFailedNeed is the need of Assistant card id whose call failed.
func CardFailedNeed(id string) string { return "card:" + id + ":failed" }

// StallNeed is the need of run stalled by stall, entered at status
// sequence seq: entering the same stall again is another need.
func StallNeed(run RunID, stall Stall, seq int64) string {
	return "stall:" + string(run) + ":" + string(stall) + ":" + strconv.FormatInt(seq, 10)
}
