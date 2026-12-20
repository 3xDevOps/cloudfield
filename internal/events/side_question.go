package events

// TypeRunSideQuestion tells a session's viewers to read its side questions
// again: one was asked, answered or failed. It never carries their text.
const TypeRunSideQuestion Type = "run.side_question"

type RunSideQuestionPayload struct {
	ID    string `json:"id"`
	State string `json:"state"`
}

func (RunSideQuestionPayload) EventType() Type { return TypeRunSideQuestion }

func init() { registerPayload[RunSideQuestionPayload](TypeRunSideQuestion) }
