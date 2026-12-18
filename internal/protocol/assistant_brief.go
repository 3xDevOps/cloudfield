package protocol

import "time"

const (
	MethodAssistantBrief     = "assistant.brief"
	MethodAssistantBriefSeen = "assistant.brief.seen"
	AssistantBriefVersion    = 1
)

// The lists a brief's counts open.
const (
	AssistantBriefFinished = "finished"
	AssistantBriefWaiting  = "waiting"
	AssistantBriefAtLimit  = "at_limit"
	AssistantBriefHandled  = "handled"
	AssistantBriefPrepared = "prepared"
)

// AssistantRoute is where a count or an item opens in the dashboard: a
// page, an item on it or a tab of it, a session, or a pull request.
type AssistantRoute struct {
	Page string `json:"page,omitempty"`
	ID   string `json:"id,omitempty"`
	Tab  string `json:"tab,omitempty"`
	Run  string `json:"run,omitempty"`
	// URL is an https pull request link only.
	URL string `json:"url,omitempty"`
}

type AssistantBriefParams struct {
	V int `json:"v"`
}

// AssistantBrief counts what changed for the member since Since and what
// waits for them now.
type AssistantBrief struct {
	V int `json:"v"`
	// Since is when the member last saw the brief, else 24 hours ago.
	Since time.Time `json:"since"`
	// Finished counts the member's own sessions that finished since Since.
	Finished int `json:"finished"`
	// Waiting counts the member's Needs you items now.
	Waiting int `json:"waiting"`
	// AtLimit counts the member's live sessions stopped at a usage limit,
	// and each of their Assistant budgets used up.
	AtLimit  int `json:"at_limit"`
	Handled  int `json:"handled,omitempty"`
	Prepared int `json:"prepared,omitempty"`
	// TeamUpdates counts the member's open FYIs regardless of Since.
	TeamUpdates int `json:"team_updates,omitempty"`
	// Lists maps counts with a route to where they open.
	Lists map[string]AssistantRoute `json:"lists"`
}

type AssistantBriefSeenParams struct {
	V int `json:"v"`
	// At is the Since the client showed; a later stored value is kept.
	At time.Time `json:"at"`
}
