package class

import (
	"fmt"

	"github.com/cloudfield-ai/cloudfield/internal/carry/reason"
)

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
	case a.Kind != AnswerQuestion && a.Kind != AnswerPermission:
		return false, Reason{Code: reason.FactsUnreadable, Detail: fmt.Sprintf("answer kind %q", a.Kind)}
	case v.Kind() != Carried:
		return false, v.First()
	case !c.Carried:
		return false, Reason{Code: reason.NotCarried}
	case !c.Confined && (a.Kind != AnswerQuestion || q.Default == "" || a.Option != q.Default):
		return false, Reason{Code: reason.FallbackDefault}
	}
	return true, Reason{}
}

// Offer is one option an item offers, with the verdict of answering with it.
type Offer struct {
	Option  string
	Verdict Verdict
}

// Answerable reports whether any option the item offers could be given
// alone.
func Answerable(c CarryFacts, q QuestionFacts, kind string, offered []Offer) bool {
	for _, o := range offered {
		if ok, _ := Alone(o.Verdict, c, q, AnswerFacts{Kind: kind, Option: o.Option}); ok {
			return true
		}
	}
	return false
}
