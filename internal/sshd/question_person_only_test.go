package sshd

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	grants "github.com/3xDevOps/cloudfield/internal/grant"
	"github.com/3xDevOps/cloudfield/internal/protocol"
)

// A question with pictures, in a group, or marked in_person is answered
// only by a person on their own signed-in device: a connector, whatever
// its scopes, and the Assistant, on a card or under a grant, are refused
// with where to answer it, and the question stays open with nothing
// recorded. A plain question still takes their answers, and a person's
// own clients answer every kind.
func TestOnlyAPersonAnswersAQuestionWithPicturesAGroupOrTheInPersonMark(t *testing.T) {
	e, svc := newQuestionEnv(t)
	packet := retainPictures(t, e, e.run)
	plainOptions := []protocol.CoordQuestionOption{{ID: "wait", Label: "Wait"}, {ID: "merge", Label: "Merge"}}
	kinds := []struct {
		name   string
		choice protocol.CoordQuestionChoice
		why    string
	}{
		{"pictures", pictureChoice(packet, "ar1", false), "has pictures"},
		{"group", protocol.CoordQuestionChoice{Default: "wait", Group: &protocol.QuestionGroup{ID: "release"}, Options: plainOptions}, "is part of a group"},
		{"in_person", protocol.CoordQuestionChoice{Default: "wait", InPerson: true, Options: plainOptions}, "is marked for a person"},
		{"plain", protocol.CoordQuestionChoice{Default: "wait", Options: plainOptions}, ""},
	}
	turn := grants.WithVoucher(context.Background(), grants.Voucher{Turn: "entry-1"})
	local := func(l *Local, ctx context.Context) func(raw json.RawMessage) *protocol.Error {
		return func(raw json.RawMessage) *protocol.Error {
			_, perr := l.Call(ctx, protocol.MethodQuestionAnswer, raw)
			return perr
		}
	}
	allScopes := []string{ConnectorScopeRead, ConnectorScopeWrite, ConnectorScopeControl}
	device := controlAs(t, e, e.signer)
	callers := []struct {
		name   string
		person bool
		label  string
		answer func(raw json.RawMessage) *protocol.Error
	}{
		{"connector", false, "ChatGPT connector con-test", local(e.srv.ConnectorLocal(ConnectorGrant{Member: e.member.ID}, "con-test", "ChatGPT", allScopes), context.Background())},
		{"connector signed in at the edge", false, "Claude connector con-edge",
			local(e.srv.ConnectorLocal(ConnectorGrant{Member: e.member.ID, Provider: "github", Subject: "s-1"}, "con-edge", "Claude", allScopes), context.Background())},
		{"Assistant on a card", false, "the Assistant", local(e.srv.AssistantLocal(e.member.ID), turn)},
		{"Assistant under a grant", false, "the Assistant", local(e.srv.AssistantLocal(e.member.ID),
			grants.WithPass(turn, grants.Passed{Origin: "person", GrantID: "grant-1", GrantVersion: 1}))},
		{"server-hosted dashboard", true, "", local(e.srv.Local(e.member.ID), context.Background())},
		{"signed-in device", true, "", func(raw json.RawMessage) *protocol.Error {
			if err := device.Call(protocol.MethodQuestionAnswer, raw, nil); err != nil {
				var perr *protocol.Error
				if pe, ok := err.(*protocol.Error); ok {
					perr = pe
				} else {
					perr = &protocol.Error{Message: err.Error()}
				}
				return perr
			}
			return nil
		}},
	}
	for _, caller := range callers {
		for _, kind := range kinds {
			id := askOwner(t, svc, e.run.ID, caller.name+" "+kind.name, kind.choice)
			raw, _ := json.Marshal(protocol.QuestionAnswerParams{QuestionID: id, OptionID: "merge", Version: 1,
				ShownCheckout: &protocol.ShownCheckout{Revision: "c1"}})
			perr := caller.answer(raw)
			q, err := e.db.QuestionByID(t.Context(), id)
			if err != nil {
				t.Fatal(err)
			}
			if caller.person || kind.why == "" {
				if perr != nil || q.State != protocol.QuestionAnswered {
					t.Errorf("%s answering a %s question = %v, state %s; want it answered", caller.name, kind.name, perr, q.State)
				}
				continue
			}
			want := "question " + id + " " + kind.why + ", so only a person answers it, on their own signed-in device; " + caller.label +
				" cannot answer it. Answer it under Needs you in the Cloudfield dashboard"
			if perr == nil || perr.Code != protocol.CodeDenied || !strings.Contains(perr.Message, want) {
				t.Errorf("%s answering a %s question = %v; want it refused with %q", caller.name, kind.name, perr, want)
			}
			if q.State != protocol.QuestionOpen || q.AnswerKind != "" || q.AnsweredBy != "" || q.AnswerCheckout != "" {
				t.Errorf("%s's refused answer to a %s question left %+v; want it open with nothing recorded", caller.name, kind.name, q)
			}
			if q.State != protocol.QuestionOpen {
				continue
			}
			if _, perr = e.srv.Local(e.member.ID).Call(context.Background(), protocol.MethodQuestionAnswer, raw); perr != nil {
				t.Fatalf("the owner's answer after %s's refusal = %v", caller.name, perr)
			}
		}
	}
}
