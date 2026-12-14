package sshd

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/3xDevOps/cloudfield/internal/protocol"
)

// Needs you shows each picture as the server keeps it and whether its
// packet has expired; nothing is verified and no current revision is
// listed, even for a capture that records a clean HEAD.
func TestNeedsYouShowsPictureExpiry(t *testing.T) {
	e, svc := newQuestionEnv(t)
	id := askPictures(t, e, svc, e.run, "k1", false)
	listed := func() *protocol.AttentionQuestion {
		t.Helper()
		item := attentionItems(t, e, e.member.ID, protocol.AttentionListParams{WorkspaceID: string(e.ws.ID)})[e.run.ID]
		if item.Question == nil || item.Question.ID != id {
			t.Fatalf("Needs you lists %+v, want question %s", item, id)
		}
		return item.Question
	}

	q := listed()
	want := protocol.QuestionPicture{PacketID: retainPictures(t, e, e.run), ArtifactID: "ar2", Viewport: protocol.PictureViewportDesktop,
		Caption: "Merged", Alt: "The pull request merged", Digest: "sha256:ar2", Width: 1280, Height: 800}
	if q.CurrentRevision != "" || q.Options[1].Pictures[0] != want {
		t.Fatalf("listed current revision %q, picture %+v; want none and %+v", q.CurrentRevision, q.Options[1].Pictures[0], want)
	}
	if err := e.db.DeleteEvidencePacket(t.Context(), want.PacketID); err != nil {
		t.Fatal(err)
	}
	if q = listed(); !q.Options[1].Pictures[0].Expired {
		t.Fatalf("picture of a removed packet = %+v, want expired", q.Options[1].Pictures[0])
	}
}

// An option whose pictures expired cannot be picked, through any client;
// words can. The check judges only an answer the question would take, so
// a replay, an answer that lost, a closed question, a missing version or
// another version gets the refusal it would get without pictures.
func TestAnOptionWithOutOfDatePicturesIsRefused(t *testing.T) {
	e, svc := newQuestionEnv(t)
	owner := e.srv.Local(e.member.ID)
	answer := func(p protocol.QuestionAnswerParams) *protocol.Error {
		t.Helper()
		_, perr := answerVersioned(t, owner, p)
		return perr
	}
	refusedFor := func(name string, perr *protocol.Error, reason string) {
		t.Helper()
		if perr == nil || questionRefusal(t, perr).Reason != reason {
			t.Fatalf("%s = %v %s, want reason %q", name, perr, perrData(perr), reason)
		}
	}

	gone := askPictures(t, e, svc, e.run, "k1", false)
	replayed := askPictures(t, e, svc, e.run, "k2", false)
	withdrawn := askPictures(t, e, svc, e.run, "k3", false)
	if perr := answer(protocol.QuestionAnswerParams{QuestionID: replayed, OptionID: "merge", Version: 2, IdempotencyKey: "a1"}); perr != nil {
		t.Fatalf("answer before the packet expired = %v", perr)
	}
	if _, perr := svc.Withdraw(t.Context(), e.run.ID, protocol.CoordWithdrawParams{QuestionID: withdrawn}); perr != nil {
		t.Fatal(perr)
	}
	packet := retainPictures(t, e, e.run)
	if err := e.db.DeleteEvidencePacket(t.Context(), packet); err != nil {
		t.Fatal(err)
	}

	perr := answer(protocol.QuestionAnswerParams{QuestionID: gone, OptionID: "merge", Version: 2})
	if perr == nil || perr.Code != protocol.CodeConflict || !strings.Contains(perr.Message, "picture 1's packet "+packet+" has expired") ||
		questionRefusal(t, perr) != (protocol.QuestionRefusal{Reason: protocol.ErrorReasonPicturesOutOfDate, Version: 2, State: protocol.QuestionOpen}) {
		t.Fatalf("answer picking merge = %v %s, want pictures_out_of_date", perr, perrData(perr))
	}
	assistant := e.srv.AssistantLocal(e.member.ID)
	raw, _ := json.Marshal(protocol.QuestionAnswerParams{QuestionID: gone, OptionID: "merge", Version: 2})
	_, perr = assistant.Call(t.Context(), protocol.MethodQuestionAnswer, raw)
	refusedFor("Assistant's answer picking merge", perr, protocol.ErrorReasonPicturesOutOfDate)
	refusedFor("answer without a version", answer(protocol.QuestionAnswerParams{QuestionID: gone, OptionID: "merge"}), "")
	refusedFor("answer to version 1", answer(protocol.QuestionAnswerParams{QuestionID: gone, OptionID: "merge", Version: 1}), protocol.ErrorReasonVersionChanged)
	if perr = answer(protocol.QuestionAnswerParams{QuestionID: gone, Text: "Ship it", Version: 2}); perr != nil {
		t.Fatalf("answer in words = %v", perr)
	}
	refusedFor("answer that lost to words", answer(protocol.QuestionAnswerParams{QuestionID: gone, OptionID: "merge", Version: 2, IdempotencyKey: "a2"}),
		protocol.ErrorReasonAlreadyAnswered)

	if perr = answer(protocol.QuestionAnswerParams{QuestionID: replayed, OptionID: "merge", Version: 2, IdempotencyKey: "a1"}); perr != nil {
		t.Fatalf("retry of the answer given before the packet expired = %v", perr)
	}
	perr = answer(protocol.QuestionAnswerParams{QuestionID: withdrawn, OptionID: "merge", Version: 2})
	refusedFor("answer to a withdrawn question", perr, "")
	if !strings.Contains(perr.Message, "withdrawn") {
		t.Fatalf("answer to a withdrawn question = %v, want its withdrawal", perr)
	}
}

func perrData(perr *protocol.Error) string {
	if perr == nil {
		return ""
	}
	return string(perr.Data)
}
