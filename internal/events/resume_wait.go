package events

// TypeRunResumeWaiting reports that a person's Resume of a run waits for
// an awake session, or waits no more.
const TypeRunResumeWaiting Type = "run.resume.waiting"

type RunResumeWaitingPayload struct {
	Waiting bool `json:"waiting"`
}

func (RunResumeWaitingPayload) EventType() Type { return TypeRunResumeWaiting }

func init() { registerPayload[RunResumeWaitingPayload](TypeRunResumeWaiting) }
