package protocol

// MethodQuestionPicturesRequest asks the session that asked a question for
// new pictures for the version a person saw, by mail. Only the question's
// recipient may ask, as for question.answer, and never through a
// connector or the Assistant. It never answers or closes the question.
const MethodQuestionPicturesRequest = "question.pictures.request"

// QuestionPicturesRequestParams names the question and the version whose
// pictures are out of date for the person. A retry with the same
// IdempotencyKey returns the first request's result.
type QuestionPicturesRequestParams struct {
	QuestionID     string `json:"question_id"`
	Version        int    `json:"version"`
	IdempotencyKey string `json:"idempotency_key"`
}

// QuestionPicturesRequestResult is PicturesRequested once the request and
// its mail are recorded, or PicturesAlreadyRequested when another request
// for that version came first.
type QuestionPicturesRequestResult struct {
	State string `json:"state"`
}

// Question picture request states.
const (
	PicturesRequested        = "requested"
	PicturesAlreadyRequested = "already_requested"
)

// QuestionPicturesRequested is when, and by whom, new pictures were asked
// for a question's current version. At is RFC 3339.
type QuestionPicturesRequested struct {
	At     string `json:"at"`
	ByName string `json:"by_name"`
}

// The data.reason of a question.pictures.request refusal, beside
// ErrorReasonVersionChanged: the session that asked ended, the question
// is no longer open, the version asked for shows no pictures, the session
// waits on an open needs-input question, or the caller may not ask for it. Data is a QuestionRefusal, except that a
// not_allowed refusal carries only its reason.
const (
	ErrorReasonSessionEnded   = "session_ended"
	ErrorReasonQuestionClosed = "question_closed"
	ErrorReasonNoPictures     = "no_pictures"
	ErrorReasonAnswerFirst    = "answer_first"
	ErrorReasonNotAllowed     = "not_allowed"
)
