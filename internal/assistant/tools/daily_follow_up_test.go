package tools

import (
	"github.com/3xDevOps/cloudfield/internal/protocol"
)

func init() {
	run := protocol.DailyTarget{Kind: protocol.DailyTargetRun, ID: "run-1", Label: "Fix login"}
	dailyCases[protocol.MethodRunReview] = dailyCase{params: protocol.RunReviewParams{RunID: "run-1", Action: protocol.RunReviewLater}, caller: &fakeCaller{},
		want: protocol.DailyCard{Title: "Mark Fix login reviewed: later", Target: run, Lines: []protocol.DailyLine{{Label: "Review", Value: "later"}},
			Facts: []protocol.DailyFact{{Name: "owner", Label: "Session owner", Value: "m2"}, {Name: "review", Label: "Review state", Value: ""}}, Confirm: "Mark reviewed"}}
	dailyCases[protocol.MethodQuestionDismiss] = dailyCase{params: protocol.QuestionDismissParams{QuestionID: "q-1"}, caller: &askCaller{question: openQuestion()},
		want: protocol.DailyCard{Title: "Dismiss Fix login's question", Target: protocol.DailyTarget{Kind: protocol.DailyTargetQuestion, ID: "q-1", Label: "Fix login"},
			Lines: []protocol.DailyLine{{Label: "Question", Value: "Merge #12 now?"}}, Facts: []protocol.DailyFact{{Name: "question_state", Label: "Question", Value: protocol.QuestionOpen}},
			Confirm: "Dismiss question"}}
	dailyCases[protocol.MethodRunSideAsk] = dailyCase{params: protocol.RunSideAskParams{RunID: "run-1", Question: "What is left?\nList it.", IdempotencyKey: "k1"}, caller: &fakeCaller{},
		want: protocol.DailyCard{Title: "Ask Fix login a side question", Target: run, Lines: []protocol.DailyLine{{Label: "Account", Value: "Uses the session's account"}},
			Body:  &protocol.DailyBody{Kind: protocol.DailyBodyText, Label: "Question", Text: "What is left?\nList it."},
			Facts: []protocol.DailyFact{{Name: "owner", Label: "Session owner", Value: "m2"}}, Confirm: "Ask"}}
	body := &protocol.DailyBody{Kind: protocol.DailyBodyText, Label: "Message", Text: "Ship it after the review.\nNot before."}
	facts := []protocol.DailyFact{{Name: "message_author", Label: "By", Value: "m1"}, {Name: "message_text", Label: "Message", Value: "d5afbbfeab0412e0"},
		{Name: "message_resolution", Label: "Resolved", Value: "no"}}
	dailyCases[protocol.MethodRunRoomResolve] = dailyCase{params: protocol.RunRoomResolveParams{MessageID: "msg-1", Outcome: protocol.RoomResolutionDone}, caller: &roomCaller{msg: roomMessage("m1", "Ada")},
		want: protocol.DailyCard{Title: "Mark message resolved: done", Target: run,
			Lines: []protocol.DailyLine{{Label: "By", Value: "Ada"}, {Label: "Outcome", Value: "done"}}, Body: body, Facts: facts, Confirm: "Mark resolved"}}
	dailyCases[protocol.MethodRunRoomTakeBack] = dailyCase{params: protocol.RunRoomTakeBackParams{MessageID: "msg-1"}, caller: &roomCaller{msg: roomMessage("m1", "Ada")},
		want: protocol.DailyCard{Title: "Take back your message", Target: run, Body: body, Facts: facts, Confirm: "Take back"}}
}
