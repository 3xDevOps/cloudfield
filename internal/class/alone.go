package class

import "github.com/3xDevOps/cloudfield/internal/carry/reason"

// Answer kinds.
const (
	AnswerQuestion   = "question"
	AnswerPermission = "permission"
)

// AnswerFacts are the answer that would be given.
type AnswerFacts struct {
	Kind   string // AnswerQuestion | AnswerPermission
	Option string
}

// Alone reports whether the answer may be given without a person as far as
// class, carry and the fallback decide; the level, grant, budget and rules
// decide the rest. When it may not, the reason says why.
func Alone(v Verdict, c CarryFacts, q QuestionFacts, a AnswerFacts) (bool, Reason) {
	switch {
	case v.Kind() != Carried:
		return false, v.First()
	case !c.Carried:
		return false, Reason{Code: reason.NotCarried}
	case !c.Confined && (a.Kind != AnswerQuestion || q.Default == "" || a.Option != q.Default):
		return false, Reason{Code: reason.FallbackDefault}
	}
	return true, Reason{}
}

// Answerable reports whether any answer to the item could be given alone.
func Answerable(v Verdict, c CarryFacts, q QuestionFacts, kind string) bool {
	ok, _ := Alone(v, c, q, AnswerFacts{Kind: kind, Option: q.Default})
	return ok
}
