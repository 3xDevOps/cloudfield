package sshd

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/protocol"
	"github.com/3xDevOps/cloudfield/internal/store"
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

// An option whose pictures expired cannot be picked; words can, and the
// Assistant is refused the question. The check judges only an answer the
// question would take, so a replay, an answer that lost, a closed
// question, a missing version or another version gets the refusal it
// would get without pictures.
func TestAnOptionWithExpiredPicturesIsRefused(t *testing.T) {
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
	unread := askPictures(t, e, svc, e.run, "k4", false)
	packet := retainPictures(t, e, e.run)
	if err := e.db.DeleteEvidencePacket(t.Context(), packet); err != nil {
		t.Fatal(err)
	}

	perr := answer(protocol.QuestionAnswerParams{QuestionID: gone, OptionID: "merge", Version: 2})
	if perr == nil || perr.Code != protocol.CodeConflict || !strings.Contains(perr.Message, "every picture of option merge has expired") ||
		questionRefusal(t, perr) != (protocol.QuestionRefusal{Reason: protocol.ErrorReasonPicturesExpired, Version: 2, State: protocol.QuestionOpen}) {
		t.Fatalf("answer picking merge = %v %s, want pictures_expired", perr, perrData(perr))
	}
	assistant := e.srv.AssistantLocal(e.member.ID)
	raw, _ := json.Marshal(protocol.QuestionAnswerParams{QuestionID: gone, OptionID: "merge", Version: 2})
	_, perr = assistant.Call(t.Context(), protocol.MethodQuestionAnswer, raw)
	if perr == nil || perr.Code != protocol.CodeDenied || !strings.Contains(perr.Message, "so the Assistant cannot answer it") {
		t.Fatalf("Assistant's answer picking merge = %v, want the Assistant refused a question with pictures", perr)
	}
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

	e.run.Status = domain.RunCompleted
	if err := e.db.UpdateRun(t.Context(), e.run); err != nil {
		t.Fatal(err)
	}
	perr = answer(protocol.QuestionAnswerParams{QuestionID: unread, OptionID: "merge", Version: 2})
	refusedFor("answer once nothing would read it", perr, "")
	if !strings.Contains(perr.Message, "no session it reports to is live") {
		t.Fatalf("answer once nothing would read it = %v, want the no-reader refusal", perr)
	}
}

// A picture counts only while its packet is the asking session's own in
// its workspace: one stored naming another session's packet is expired.
// An option is refused only when every one of its pictures has expired.
func TestPictureOfAnotherSessionsPacketIsExpired(t *testing.T) {
	e, _ := newQuestionEnv(t)
	other := &domain.Run{WorkspaceID: e.ws.ID, MemberID: e.member.ID, Task: "other", Harness: "claude", Mode: domain.LaunchTUI, Status: domain.RunRunning}
	if err := e.db.CreateRun(t.Context(), other); err != nil {
		t.Fatal(err)
	}
	packet := handlerPacket("other", e.ws.ID, other.ID, e.member.ID)
	packet.Captures = []protocol.DevArtifact{{ID: "ar1", RunID: string(other.ID), ContentType: "image/png", Bytes: 3, Width: 1280, Height: 800, Digest: "sha256:ar1"}}
	if err := e.db.CreateEvidencePacket(t.Context(), packet); err != nil {
		t.Fatal(err)
	}
	own := retainPictures(t, e, e.run)
	ask := func(key string, pictures ...store.QuestionPicture) string {
		t.Helper()
		q := &store.Question{RunID: e.run.ID, Source: store.QuestionFromAsk, IdempotencyKey: key, Text: "Merge #12? (" + key + ")", Default: "wait",
			Options: []store.QuestionOption{{ID: "wait", Label: "Wait"}, {ID: "merge", Label: "Merge", Pictures: pictures}}}
		if _, err := e.db.CreateQuestion(t.Context(), q, 3); err != nil {
			t.Fatal(err)
		}
		return q.ID
	}
	foreign := store.QuestionPicture{PacketID: packet.ID, ArtifactID: "ar1", Viewport: protocol.PictureViewportDesktop, Caption: "Merged", Alt: "Merged"}
	mixed := ask("mixed", foreign, store.QuestionPicture{PacketID: own, ArtifactID: "ar1", Viewport: protocol.PictureViewportPhone, Caption: "Merged", Alt: "Merged"})
	only := ask("only", foreign)

	owner := e.srv.Local(e.member.ID)
	_, perr := answerVersioned(t, owner, protocol.QuestionAnswerParams{QuestionID: only, OptionID: "merge", Version: 1})
	if questionRefusal(t, perr).Reason != protocol.ErrorReasonPicturesExpired {
		t.Fatalf("answer picking another session's packet = %v, want pictures_expired", perr)
	}
	if _, perr = answerVersioned(t, owner, protocol.QuestionAnswerParams{QuestionID: mixed, OptionID: "merge", Version: 1}); perr != nil {
		t.Fatalf("answer picking an option with one picture left = %v", perr)
	}
}

// endedChild shows ended as an ended attached subsession of parent, whose
// own lookup fails with err.
type endedChild struct {
	store.Store
	ended, parent domain.RunID
	err           error
}

func (f endedChild) GetRun(ctx context.Context, id domain.RunID) (*domain.Run, error) {
	if id == f.parent {
		return nil, f.err
	}
	run, err := f.Store.GetRun(ctx, id)
	if err == nil && id == f.ended {
		ended := *run
		ended.Status, ended.ParentRunID = domain.RunCompleted, f.parent
		return &ended, nil
	}
	return run, err
}

// When the picture check cannot tell whether the question would take the
// answer, it refuses the option with the real error, never skips the check.
func TestPictureCheckFailsClosed(t *testing.T) {
	e, svc := newQuestionEnv(t)
	id := askPictures(t, e, svc, e.run, "k1", false)
	e.srv.cfg.Store = endedChild{Store: e.srv.cfg.Store, ended: e.run.ID, parent: "run-parent", err: errors.New("parent lookup failed")}
	_, perr := answerVersioned(t, e.srv.Local(e.member.ID), protocol.QuestionAnswerParams{QuestionID: id, OptionID: "merge", Version: 2})
	if perr == nil || !strings.Contains(perr.Message, "parent lookup failed") {
		t.Fatalf("answer while the parent cannot be read = %v, want that error", perr)
	}
	if q, err := svc.Question(t.Context(), id); err != nil || q.State != protocol.QuestionOpen {
		t.Fatalf("question = %+v, %v; want still open", q, err)
	}
}

func perrData(perr *protocol.Error) string {
	if perr == nil {
		return ""
	}
	return string(perr.Data)
}
