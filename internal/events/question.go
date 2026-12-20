package events

// TypeRunQuestion tells readers of Needs you to read it again: a question
// a run asked its owner opened or changed state. It never carries the
// question's text.
const TypeRunQuestion Type = "run.question"

type RunQuestionPayload struct {
	QuestionID string `json:"question_id"`
	State      string `json:"state"`
}

func (RunQuestionPayload) EventType() Type { return TypeRunQuestion }

func init() { registerPayload[RunQuestionPayload](TypeRunQuestion) }
