package reason

import (
	"fmt"
	"strings"
)

// classWords says, for a person, why an item is in its class; %s takes the
// reason's detail, with member ids already turned into names.
var classWords = map[Reason]string{
	Method:          "of what %s does",
	NoRow:           "Cloudfield keeps no class for %s",
	Backfill:        "it was asked before classes were kept",
	FactsUnreadable: "I could not read what it depends on: %s",
	UnknownActor:    "the call came from no client Cloudfield knows",

	InPerson:     "it is marked for you only",
	Pictures:     "it shows pictures",
	Group:        "it is part of a group",
	LaterVersion: "it changed after it was asked",
	NoOptions:    "it needs an answer in words",

	TouchesUsers:        "people outside your team would see the result",
	TouchesIrreversible: "it cannot be undone",
	TouchesSpend:        "it spends money",
	TouchesTeammate:     "it affects a teammate's work",

	TeammateSession:  "it is %s's session",
	TeammateControl:  "%s controls the session",
	TeammateQuestion: "it replies to %s's question",
	NotAdopted:       "you have not adopted this session yet",
	AssistantBring:   "your Assistant brought it: %s",

	LastingPermission:  "it would allow or deny this for good",
	ElevatedPermission: "it changes what the session may do without asking",
	LinkRequest:        "it asks you to open a page",
	FormRequest:        "it asks you to fill in a form",
	ToolDelete:         "it deletes files",
	CarryRequest:       "the carried session asks you to decide it",

	CloseWarning:   "closing it would %s",
	BudgetExceeded: "the workspace is over its budget",

	NotCarried:      "it is not a carried session",
	FallbackDefault: "On this session your Assistant can only pick the session's own default answer.",
	AskFirst:        "this session is set to ask you first",
	TakenOver:       "you took this session over",
}

// closeWords finish "closing it would" for each close-check warning code.
var closeWords = map[string]string{
	"protected":     "close a protected session",
	"pull_request":  "leave its pull request unmerged",
	"unmerged_work": "leave its work unmerged",
	"messages":      "leave recent messages to it unread",
	"awaited":       "stop a session other sessions wait for",
	"subsessions":   "close its subsessions too",
}

// ClassWords says why an item is in its class, ok false for a code that is
// not a class reason.
func ClassWords(r Reason, detail string) (words string, ok bool) {
	w, ok := classWords[r]
	if !ok {
		return "", false
	}
	if r == CloseWarning {
		if words, known := closeWords[detail]; known {
			detail = words
		} else {
			detail = "affect " + detail
		}
	}
	if strings.Contains(w, "%s") {
		return fmt.Sprintf(w, detail), true
	}
	return w, true
}
