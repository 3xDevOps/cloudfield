package coord

import (
	"context"
	"errors"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/store"
)

func wakes(domain.RunID) bool { return true }

// Until Config.PictureQuestions is on, an ask or a report question with
// pictures, a group or a replacement is refused, as nothing could answer it.
func TestPictureQuestionsAreNotAvailableYet(t *testing.T) {
	h := newHarness(t, 1, withQuestions(wakes), func(c *Config) { c.Evidence = &coordReportEvidenceCapture{id: "ev_pictures"} })
	h.questionsOn(true)
	ctx := context.Background()
	h.start()
	run := h.run(0)
	if _, err := h.svc.Provision(ctx, run, nil); err != nil {
		t.Fatal(err)
	}
	pictures := pictureAsk("k1", "ar2")
	pictures.Group = nil
	group := askOwnerParams("k2", "Merge #12?")
	group.Group = &protocol.QuestionGroup{ID: "release"}
	replaces := askOwnerParams("k3", "Merge #12?")
	replaces.Replaces = "q-1"
	for name, p := range map[string]protocol.CoordAskParams{"pictures": pictures, "group": group, "replaces": replaces} {
		if _, perr := h.svc.Ask(ctx, run, p); perr == nil || perr.Code != protocol.CodeInvalidParams || perr.Message != "coord.ask: "+picturesNotYet {
			t.Errorf("ask with %s = %v, want %q", name, perr, picturesNotYet)
		}
	}
	err := h.dial(t, run).Call(protocol.MethodCoordReport, protocol.CoordReportParams{Outcome: protocol.CoordOutcomeSuccess,
		Summary: "Shipped #12", IdempotencyKey: "r1", Questions: []protocol.CoordQuestion{{Text: "Merge #12?", CoordQuestionChoice: pictures.CoordQuestionChoice}}}, nil)
	if err == nil || !strings.Contains(err.Error(), "question 1: "+picturesNotYet) {
		t.Fatalf("report with a picture question = %v, want %q", err, picturesNotYet)
	}
}

// A retry of an answer is the store's to replay before any mail is sized:
// the longest late answer that fit is replayed, not refused as too long
// once the question is no longer defaulted, and an answer to a replaced
// version is version_changed whatever its size.
func TestAnswerRetryIsResolvedBeforeItsMailIsSized(t *testing.T) {
	h := newHarness(t, 1, withQuestions(wakes), withPictureQuestions, withPackets)
	h.questionsOn(true)
	ctx := context.Background()
	h.start()
	run := h.run(0)
	h.retain(run, "pk1", "ar1", "ar2", "ar9")
	asked, perr := h.svc.Ask(ctx, run, askOwnerParams("k1", "Ship?"))
	if perr != nil {
		t.Fatal(perr)
	}
	h.advance(protocol.CoordMinQuestionDeadline*time.Minute + time.Second)
	for deadline := time.Now().Add(5 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		if q, err := h.db.QuestionByID(ctx, asked.QuestionID); err == nil && q.State == protocol.QuestionDefaulted {
			break
		} else if time.Now().After(deadline) {
			t.Fatalf("question = %+v, %v; want defaulted", q, err)
		}
	}
	answer := store.QuestionAnswer{ID: asked.QuestionID, Text: strings.Repeat("x", protocol.CoordMaxBodyBytes), By: h.runs[0].MemberID, ByName: "Ada", Key: "a1"}
	_, err := h.svc.AnswerQuestion(ctx, answer)
	most := regexp.MustCompile(`at most (\d+) bytes`).FindStringSubmatch(errString(err))
	if !errors.Is(err, store.ErrAnswerTooLong) || most == nil {
		t.Fatalf("over-long late answer = %v", err)
	}
	n, _ := strconv.Atoi(most[1])
	answer.Text = strings.Repeat("x", n)
	if q, lateErr := h.svc.AnswerQuestion(ctx, answer); lateErr != nil || q.State != protocol.QuestionAnsweredLate {
		t.Fatalf("late answer of %d bytes = %+v, %v", n, q, lateErr)
	}
	if _, err = h.svc.AnswerQuestion(ctx, answer); !errors.Is(err, store.ErrAnswerReplayed) {
		t.Fatalf("its retry = %v, want ErrAnswerReplayed", err)
	}

	pictured, perr := h.svc.Ask(ctx, run, pictureAsk("k2", "ar2"))
	if perr != nil {
		t.Fatal(perr)
	}
	next := pictureAsk("k3", "ar9")
	next.Replaces = pictured.QuestionID
	if _, perr = h.svc.Ask(ctx, run, next); perr != nil {
		t.Fatal(perr)
	}
	stale := store.QuestionAnswer{ID: pictured.QuestionID, Text: strings.Repeat("x", protocol.CoordMaxBodyBytes), Version: 1, By: h.runs[0].MemberID, ByName: "Ada"}
	if _, err = h.svc.AnswerQuestion(ctx, stale); !errors.Is(err, store.ErrQuestionChanged) {
		t.Fatalf("long answer to version 1 = %v, want ErrQuestionChanged", err)
	}
}

func errString(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}

// coord.question follows the workspace's questions setting, as Needs you
// and history do.
func TestQuestionReadFollowsTheQuestionsSetting(t *testing.T) {
	h := newHarness(t, 1, withQuestions(wakes))
	h.questionsOn(true)
	ctx := context.Background()
	run := h.run(0)
	asked, perr := h.svc.Ask(ctx, run, askOwnerParams("k1", "Ship?"))
	if perr != nil {
		t.Fatal(perr)
	}
	read := protocol.CoordQuestionParams{QuestionID: asked.QuestionID, Version: 1}
	if _, perr = h.svc.QuestionRecord(ctx, run, read); perr != nil {
		t.Fatal(perr)
	}
	h.questionsOn(false)
	if _, perr = h.svc.QuestionRecord(ctx, run, read); perr == nil || perr.Code != protocol.CodeUnavailable {
		t.Fatalf("read with questions off = %v, want unavailable", perr)
	}
}

// A report question with pictures and no default is replaced like any
// other: the replacement names no default either.
func TestReportQuestionWithoutADefaultIsReplaced(t *testing.T) {
	h := newHarness(t, 1, withQuestions(wakes), withPictureQuestions, withPackets,
		func(c *Config) { c.Evidence = &coordReportEvidenceCapture{id: "ev_replace"} })
	h.questionsOn(true)
	ctx := context.Background()
	h.start()
	run := h.run(0)
	h.retain(run, "pk1", "ar1", "ar2", "ar9")
	if _, err := h.svc.Provision(ctx, run, nil); err != nil {
		t.Fatal(err)
	}
	choice := pictureAsk("unused", "ar2").CoordQuestionChoice
	choice.Default, choice.DeadlineMinutes = "", 0
	var done protocol.CoordReportResult
	if err := h.dial(t, run).Call(protocol.MethodCoordReport, protocol.CoordReportParams{Outcome: protocol.CoordOutcomeSuccess,
		Summary: "Shipped #12", IdempotencyKey: "r1", Questions: []protocol.CoordQuestion{{Text: "Merge #12?", CoordQuestionChoice: choice}}}, &done); err != nil {
		t.Fatal(err)
	}
	next := protocol.CoordAskParams{To: protocol.CoordAskOwner, Body: "Merge #12?", IdempotencyKey: "k2", Replaces: done.QuestionIDs[0], CoordQuestionChoice: choice}
	next.Options[1].Pictures = []protocol.QuestionPicture{{PacketID: "pk1", ArtifactID: "ar9", Viewport: protocol.PictureViewportPhone, Caption: "Merged", Alt: "Merged"}}
	if replaced, perr := h.svc.Ask(ctx, run, next); perr != nil || replaced.Version != 2 {
		t.Fatalf("replacement = %+v, %v; want version 2", replaced, perr)
	}
}
