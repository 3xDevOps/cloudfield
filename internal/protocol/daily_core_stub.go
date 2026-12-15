package protocol

type DailyCard struct {
	Title  string      `json:"title"`
	Target DailyTarget `json:"target"`
	Lines  []DailyLine `json:"lines"`
	Body   *DailyBody  `json:"body,omitempty"`
	Facts  []DailyFact `json:"facts"`
}

type DailyTarget struct {
	Kind  string `json:"kind"`
	ID    string `json:"id"`
	Label string `json:"label"`
}

const (
	DailyTargetRun       = "run"
	DailyTargetWorkspace = "workspace"
	DailyTargetMemory    = "memory"
)

type DailyLine struct {
	Label string `json:"label"`
	Value string `json:"value"`
}

type DailyBody struct {
	Kind  string     `json:"kind"`
	Label string     `json:"label"`
	Text  string     `json:"text,omitempty"`
	Rows  [][]string `json:"rows,omitempty"`
}

const (
	DailyBodyText  = "text"
	DailyBodyDiff  = "diff"
	DailyBodyTable = "table"
)

type DailyFact struct {
	Name  string `json:"name"`
	Label string `json:"label"`
	Value string `json:"value"`
}
