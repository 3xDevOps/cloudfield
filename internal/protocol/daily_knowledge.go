package protocol

const (
	// MethodDailyKnowledgeRead lists, searches or shows a workspace's team
	// knowledge for the member's Assistant, in a workspace with knowledge
	// switched on.
	MethodDailyKnowledgeRead = "daily.knowledge.read"
	// MethodDailyKnowledgeCard reads the card of a daily.knowledge.propose
	// and the params pinned to what it shows. It changes nothing.
	MethodDailyKnowledgeCard = "daily.knowledge.card"
	// MethodDailyKnowledgePropose proposes a new team rule as the card of
	// the same params showed it: it waits for a person to make it active.
	MethodDailyKnowledgePropose = "daily.knowledge.propose"
)

// Actions of DailyKnowledgeReadParams.
const (
	DailyKnowledgeList   = "list"
	DailyKnowledgeSearch = "search"
	DailyKnowledgeShow   = "show"
)

// DailyKnowledgeReadParams lists the workspace's active items of Type, any
// when empty, newest first; searches them for Words; or shows item ID and
// its versions. Directive, with type rule, keeps only the rules whose
// directive mark equals it.
type DailyKnowledgeReadParams struct {
	Action      string `json:"action"`
	WorkspaceID string `json:"workspace_id"`
	Type        string `json:"type,omitempty"`
	Directive   *bool  `json:"directive,omitempty"`
	Words       string `json:"words,omitempty"`
	ID          string `json:"id,omitempty"`
}

// DailyKnowledgeReadResult is the items a read found; a show's one item
// comes with every version of it, oldest first.
type DailyKnowledgeReadResult struct {
	Items    []KnowledgeItem    `json:"items"`
	Versions []KnowledgeVersion `json:"versions,omitempty"`
}

// DailyKnowledgeCardParams asks for the card of Proposal or, with Facts,
// only the facts its card pins, read as they are now whatever they are.
type DailyKnowledgeCardParams struct {
	Proposal KnowledgeWriteParams `json:"proposal"`
	Facts    bool                 `json:"facts,omitempty"`
}

// DailyKnowledgeCardResult is a proposal's card and the params pinned to
// it: the text as it is saved and the scope filled in.
type DailyKnowledgeCardResult struct {
	Params KnowledgeWriteParams `json:"params"`
	Card   DailyCard            `json:"card"`
}
