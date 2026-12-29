package protocol

const (
	// MethodRunSideAsk asks a side question about a session,
	// which it answers from its conversation without adding to it, while it
	// works. It needs Steer and no control lease. It returns the question
	// pending at once; a run.side_question event follows once it is
	// answered or failed.
	MethodRunSideAsk = "run.side.ask"
	// MethodRunSideList lists a session's side questions, the newest
	// SideQuestionListMax, oldest first: RunIDParams. It needs View.
	MethodRunSideList = "run.side.list"

	SideQuestionMaxBytes = 8 << 10
	// SideQuestionAnswerMaxBytes bounds a stored answer, which the CLI in
	// the session's sandbox writes and run.side.list returns.
	SideQuestionAnswerMaxBytes = 128 << 10
	SideQuestionListMax        = 100
)

// RunSideAskParams asks Question once per IdempotencyKey: a repeat returns
// the question stored under it.
type RunSideAskParams struct {
	RunID          string `json:"run_id"`
	Question       string `json:"question"`
	IdempotencyKey string `json:"idempotency_key"`
	// Selection is quoted Chat text, not words the asker wrote.
	Selection string `json:"selection,omitempty"`
	// UseAssistant consents to sending this question and bounded context
	// to the asker's own Assistant instead of the session's agent.
	UseAssistant bool `json:"use_assistant,omitempty"`
	// IncludeActivity consents to sharing Enhanced activity as well as Chat.
	IncludeActivity bool `json:"include_activity,omitempty"`
}

type RunSideAskResult struct {
	SideQuestion SideQuestion `json:"side_question"`
}

type RunSideListResult struct {
	SideQuestions []SideQuestion `json:"side_questions"`
}

// SideQuestion is one side question. State is pending, answered or failed,
// Error the real error of a failed one. CreatedAt and AnsweredAt are RFC
// 3339.
type SideQuestion struct {
	ID            string `json:"id"`
	RunID         string `json:"run_id"`
	AskerMemberID string `json:"asker_member_id"`
	Question      string `json:"question"`
	Answer        string `json:"answer,omitempty"`
	State         string `json:"state"`
	Error         string `json:"error,omitempty"`
	CreatedAt     string `json:"created_at"`
	AnsweredAt    string `json:"answered_at,omitempty"`
}
