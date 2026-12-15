package tools

import (
	"github.com/3xDevOps/cloudfield/internal/protocol"
)

func init() {
	run := protocol.DailyTarget{Kind: protocol.DailyTargetRun, ID: "run-1", Label: "Fix login"}
	dailyCases[protocol.MethodRunReview] = dailyCase{params: protocol.RunReviewParams{RunID: "run-1", Action: protocol.RunReviewLater}, caller: &fakeCaller{},
		want: protocol.DailyCard{Title: "Mark Fix login reviewed: later", Target: run, Lines: []protocol.DailyLine{{Label: "Review", Value: "later"}},
			Facts: []protocol.DailyFact{{Name: "review", Label: "Review state", Value: ""}}, Confirm: "Mark reviewed"}}
	dailyCases[protocol.MethodQuestionDismiss] = dailyCase{params: protocol.QuestionDismissParams{QuestionID: "q-1"}, caller: &askCaller{question: openQuestion()},
		want: protocol.DailyCard{Title: "Dismiss Fix login's question", Target: protocol.DailyTarget{Kind: protocol.DailyTargetQuestion, ID: "q-1", Label: "Fix login"},
			Lines: []protocol.DailyLine{{Label: "Question", Value: "Merge #12 now?"}}, Facts: []protocol.DailyFact{{Name: "question_state", Label: "Question", Value: protocol.QuestionOpen}},
			Confirm: "Dismiss question"}}
	dailyCases[protocol.MethodRunSideAsk] = dailyCase{params: protocol.RunSideAskParams{RunID: "run-1", Question: "What is left?\nList it.", IdempotencyKey: "k1"}, caller: &fakeCaller{},
		want: protocol.DailyCard{Title: "Ask Fix login a side question", Target: run, Lines: []protocol.DailyLine{{Label: "Account", Value: "Uses the session's account"}},
			Body:  &protocol.DailyBody{Kind: protocol.DailyBodyText, Label: "Question", Text: "What is left?\nList it."},
			Facts: []protocol.DailyFact{{Name: "owner", Label: "Session owner", Value: "m2"}}, Confirm: "Ask"}}
	dailyCases[protocol.MethodRunRoomResolve] = dailyCase{params: protocol.RunRoomResolveParams{MessageID: "msg-1", Outcome: protocol.RoomResolutionDone}, caller: &fakeCaller{},
		want: protocol.DailyCard{Title: "Mark message resolved: done", Target: protocol.DailyTarget{Label: "message msg-1"},
			Lines: []protocol.DailyLine{{Label: "Message", Value: "msg-1"}, {Label: "Outcome", Value: "done"}}, Facts: []protocol.DailyFact{}, Confirm: "Mark resolved"}}
	dailyCases[protocol.MethodRunRoomTakeBack] = dailyCase{params: protocol.RunRoomTakeBackParams{MessageID: "msg-1"}, caller: &fakeCaller{},
		want: protocol.DailyCard{Title: "Take back your message", Target: protocol.DailyTarget{Label: "message msg-1"},
			Lines: []protocol.DailyLine{{Label: "Message", Value: "msg-1"}}, Facts: []protocol.DailyFact{}, Confirm: "Take back"}}
}
