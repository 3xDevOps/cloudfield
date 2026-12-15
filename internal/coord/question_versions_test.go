package coord

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/coordhooks"
	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/protocol"
	"github.com/3xDevOps/cloudfield/internal/store"
)

func withPictureQuestions(c *Config) { c.PictureQuestions = true }

func pictureAsk(key, artifact string) protocol.CoordAskParams {
	p := askOwnerParams(key, "Merge #12 before its review finishes?")
	p.Group = &protocol.QuestionGroup{ID: "release", Name: "Release 1.2"}
	p.Options[0].Pictures = []protocol.QuestionPicture{{PacketID: "pk1", ArtifactID: "ar1", Viewport: protocol.PictureViewportDesktop, Caption: "Waiting", Alt: "The pull request waits"}}
	p.Options[1].Pictures = []protocol.QuestionPicture{{PacketID: "pk1", ArtifactID: artifact, Viewport: protocol.PictureViewportPhone, Caption: "Merged", Alt: "The pull request merged",
		Digest: "sha256:from-the-asker", Verified: true}}
	return p
}

func inboxBodies(t *testing.T, h *coordHarness, run domain.RunID) []string {
	t.Helper()
	inbox, perr := h.svc.Inbox(context.Background(), run, protocol.CoordInboxParams{})
	if perr != nil {
		t.Fatal(perr)
	}
	var bodies []string
	for _, m := range inbox.Messages {
		bodies = append(bodies, m.Body)
	}
	return bodies
}

// The asker replaces a question's pictures under its ID: an answer must
// name the version, one to the replaced version is refused, and the mail
// names the version answered and the chosen option's pictures as the
// server keeps them, never as the asker claimed them.
func TestReplacedQuestionAnswerNamesVersionAndPictures(t *testing.T) {
	h := newHarness(t, 1, withQuestions(func(domain.RunID) bool { return true }), withPictureQuestions, withPackets)
	h.questionsOn(true)
	ctx := context.Background()
	run := h.run(0)
	h.retain(run, "pk1", "ar1", "ar2", "ar3", "ar9")
	asked, perr := h.svc.Ask(ctx, run, pictureAsk("k1", "ar2"))
	if perr != nil || asked.Version != 1 {
		t.Fatalf("ask = %+v, %v", asked, perr)
	}
	next := pictureAsk("k2", "ar9")
	next.Replaces = asked.QuestionID
	replaced, perr := h.svc.Ask(ctx, run, next)
	if perr != nil || replaced.QuestionID != asked.QuestionID || replaced.Version != 2 {
		t.Fatalf("replace = %+v, %v; want version 2 of %s", replaced, perr, asked.QuestionID)
	}
	retry := pictureAsk("k1", "ar3")
	if _, perr = h.svc.Ask(ctx, run, retry); perr == nil || perr.Code != protocol.CodeConflict {
		t.Fatalf("retry of the first ask with other pictures = %v, want a key conflict", perr)
	}
	answer := store.QuestionAnswer{ID: asked.QuestionID, OptionID: "merge", By: h.runs[0].MemberID, ByName: "Ada"}
	if _, err := h.svc.AnswerQuestion(ctx, answer); !errors.Is(err, store.ErrQuestionVersionRequired) {
		t.Fatalf("answer naming no version = %v, want ErrQuestionVersionRequired", err)
	}
	answer.Version = 1
	if _, err := h.svc.AnswerQuestion(ctx, answer); !errors.Is(err, store.ErrQuestionChanged) {
		t.Fatalf("answer to version 1 = %v, want ErrQuestionChanged", err)
	}
	answer.Version = 2
	q, err := h.svc.AnswerQuestion(ctx, answer)
	if err != nil || q.AnswerKind != protocol.AnswerKindOption || q.AnswerOption != "merge" || q.AnswerVersion != 2 {
		t.Fatalf("answer to version 2 = %+v, %v", q, err)
	}
	want := asked.QuestionID + ` ("Merge #12 before its review finishes?"), version 2, was answered: Ada chose option merge: "Merge now"` +
		"\nOption merge picture 1: phone, packet pk1, artifact ar9, digest sha256:ar9, revision c1."
	if bodies := inboxBodies(t, h, run); len(bodies) != 1 || !strings.HasSuffix(bodies[0], want) {
		t.Fatalf("mail = %q, want it to end %q", bodies, want)
	}
}

// An answer in words keeps the words and maps to no option; the asker
// reads the version's options and pictures beside it with coord.question,
// and another session cannot read it.
func TestWordsAnswerKeepsTheOptionsItWasGivenFor(t *testing.T) {
	h := newHarness(t, 2, withQuestions(func(domain.RunID) bool { return true }), withPictureQuestions, withPackets)
	h.questionsOn(true)
	ctx := context.Background()
	h.start()
	run := h.run(0)
	for _, r := range h.runs {
		if _, err := h.svc.Provision(ctx, r.ID, nil); err != nil {
			t.Fatal(err)
		}
	}
	h.retain(run, "pk1", "ar1", "ar2")
	asked, perr := h.svc.Ask(ctx, run, pictureAsk("k1", "ar2"))
	if perr != nil {
		t.Fatal(perr)
	}
	words := "Merge now, the review is only on docs"
	if _, err := h.svc.AnswerQuestion(ctx, store.QuestionAnswer{ID: asked.QuestionID, Text: words, Version: 1, By: h.runs[0].MemberID, ByName: "Ada"}); err != nil {
		t.Fatal(err)
	}
	if bodies := inboxBodies(t, h, run); len(bodies) != 1 || !strings.HasSuffix(bodies[0], "version 1, was answered by Ada in words: "+words) {
		t.Fatalf("mail = %q", bodies)
	}
	var rec protocol.QuestionAnswerRecord
	if err := h.dial(t, run).Call(protocol.MethodCoordQuestion, protocol.CoordQuestionParams{QuestionID: asked.QuestionID, Version: 1}, &rec); err != nil {
		t.Fatal(err)
	}
	if rec.Kind != protocol.AnswerKindWords || rec.Words != words || rec.OptionID != "" || rec.Version != 1 || rec.Current != 1 ||
		len(rec.Options) != 2 || len(rec.Options[1].Pictures) != 1 || rec.Options[1].Pictures[0].ArtifactID != "ar2" ||
		rec.Options[1].Pictures[0].Digest != "sha256:ar2" || rec.AnsweredAt == "" {
		t.Fatalf("record = %+v", rec)
	}
	err := h.dial(t, h.run(1)).Call(protocol.MethodCoordQuestion, protocol.CoordQuestionParams{QuestionID: asked.QuestionID, Version: 1}, &rec)
	var perr2 *protocol.Error
	if !errors.As(err, &perr2) || perr2.Code != protocol.CodeNotFound {
		t.Fatalf("another session's read = %v, want not found", err)
	}
}

// A mail whose pictures would pass the mail limit names the question and
// version to read them with instead.
func TestPicturesPastTheMailLimitBecomeAReference(t *testing.T) {
	h := newHarness(t, 1, withQuestions(func(domain.RunID) bool { return true }), withPictureQuestions, withPackets)
	h.questionsOn(true)
	ctx := context.Background()
	run := h.run(0)
	h.retain(run, "pk1", "ar1", "ar2")
	h.retain(run, strings.Repeat("p", 128), strings.Repeat("a", 128))
	p := pictureAsk("k1", "ar2")
	for i := range 4 {
		p.Options[1].Pictures = append(p.Options[1].Pictures[:i], protocol.QuestionPicture{PacketID: strings.Repeat("p", 128),
			ArtifactID: strings.Repeat("a", 128), Viewport: protocol.PictureViewportDesktop, Caption: "c", Alt: "a"})
	}
	asked, perr := h.svc.Ask(ctx, run, p)
	if perr != nil {
		t.Fatal(perr)
	}
	name := strings.Repeat("Ada ", 850)
	if _, err := h.svc.AnswerQuestion(ctx, store.QuestionAnswer{ID: asked.QuestionID, OptionID: "merge", Version: 1, By: h.runs[0].MemberID, ByName: name}); err != nil {
		t.Fatal(err)
	}
	bodies := inboxBodies(t, h, run)
	want := "\nIts pictures do not fit this mail: read them with `" + coordhooks.OldCLI + " question " + asked.QuestionID + " --version 1`."
	if len(bodies) != 1 || !strings.HasSuffix(bodies[0], want) || len(bodies[0]) > protocol.CoordMaxBodyBytes {
		t.Fatalf("mail = %q, want it to end %q", bodies, want)
	}
}

// The deadline records the default as no one's answer, at the version
// it took, even when its pictures expired, and its mail names that version
// and the default's pictures.
func TestDefaultRecordsNoPerson(t *testing.T) {
	h := newHarness(t, 1, withQuestions(func(domain.RunID) bool { return true }), withPictureQuestions, withPackets)
	h.questionsOn(true)
	ctx := context.Background()
	h.start()
	run := h.run(0)
	h.retain(run, "pk1", "ar1", "ar2", "ar3", "ar9")
	asked, perr := h.svc.Ask(ctx, run, pictureAsk("k1", "ar2"))
	if perr != nil {
		t.Fatal(perr)
	}
	h.svc.cfg.EvidencePackets.(packetBook)["pk1"].Availability = store.EvidenceExpired
	h.advance(protocol.CoordMinQuestionDeadline*time.Minute + time.Second)
	deadline := time.Now().Add(5 * time.Second)
	var q *store.Question
	for {
		var err error
		if q, err = h.db.QuestionByID(ctx, asked.QuestionID); err != nil {
			t.Fatal(err)
		}
		if q.State == protocol.QuestionDefaulted || time.Now().After(deadline) {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if q.State != protocol.QuestionDefaulted || q.AnswerKind != protocol.AnswerKindDefault || q.AnswerOption != "wait" || q.AnswerVersion != 1 ||
		q.AnsweredBy != "" || q.AnsweredThrough != "" || q.AnsweredDevice != "" {
		t.Fatalf("defaulted question = %+v", q)
	}
	want := `version 1, by its deadline, so your default stands: Wait for the review (wait).` +
		"\nOption wait picture 1: desktop, packet pk1, artifact ar1, digest sha256:ar1, revision c1."
	if bodies := inboxBodies(t, h, run); len(bodies) != 1 || !strings.HasSuffix(bodies[0], want) {
		t.Fatalf("mail = %q, want it to end %q", bodies, want)
	}
}

// Only the session that asked a question replaces its pictures; a peer
// ask cannot carry a replacement.
func TestOnlyTheAskerReplacesAQuestion(t *testing.T) {
	h := newHarness(t, 2, withQuestions(func(domain.RunID) bool { return true }), withPictureQuestions, withPackets)
	h.questionsOn(true)
	ctx := context.Background()
	h.retain(h.run(0), "pk1", "ar1", "ar2")
	h.retain(h.run(1), "pk2", "ar1", "ar9")
	asked, perr := h.svc.Ask(ctx, h.run(0), pictureAsk("k1", "ar2"))
	if perr != nil {
		t.Fatal(perr)
	}
	other := pictureAsk("k2", "ar9")
	other.Options[0].Pictures[0].PacketID, other.Options[1].Pictures[0].PacketID = "pk2", "pk2"
	other.Replaces = asked.QuestionID
	if _, perr = h.svc.Ask(ctx, h.run(1), other); perr == nil || perr.Code != protocol.CodeNotFound {
		t.Fatalf("replacement by another session = %v, want not found", perr)
	}
	peer := protocol.CoordAskParams{ToRunID: string(h.run(0)), Body: "Which chart?", IdempotencyKey: "k3", Replaces: asked.QuestionID}
	if _, perr = h.svc.Ask(ctx, h.run(1), peer); perr == nil || perr.Code != protocol.CodeInvalidParams {
		t.Fatalf("peer ask with replaces = %v, want invalid params", perr)
	}
	if q, err := h.db.QuestionByID(ctx, asked.QuestionID); err != nil || q.Version != 1 || q.Options[1].Pictures[0].ArtifactID != "ar2" {
		t.Fatalf("question = %+v, %v; want version 1 unchanged", q, err)
	}
}
