package coord

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/store"
)

// closeRecorder keeps each question close it passes on, by question.
type closeRecorder struct {
	store.QuestionStore
	closes map[string]store.QuestionClose
}

func (r closeRecorder) CloseQuestion(ctx context.Context, c store.QuestionClose) (*store.Question, *store.RunMessage, error) {
	r.closes[c.ID] = c
	return r.QuestionStore.CloseQuestion(ctx, c)
}

// An option answer records the asking session's checkout as the server
// read it, and marks the pictures out of date, in coord.question and in
// the mail, only when a live verified picture of that option shows
// another checkout; a parent's mail names the subsession whose checkout it
// was. An unread checkout, an unverified or expired picture and an answer
// in words carry no mark, and a mail gives a revision only for a verified
// picture.
func TestAnAnswerRecordsWhetherItsPicturesWereOutOfDate(t *testing.T) {
	h := newHarness(t, 1, withQuestions(func(domain.RunID) bool { return true }), withPictureQuestions, withPackets)
	h.questionsOn(true)
	ctx := context.Background()
	run := h.run(0)
	dirty := true
	h.retain(run, "pk1", "ar1", "ar2").Captures[1].Dirty = &dirty
	h.retain(run, "old", "ar1").Captures[0].GitHead = "c0"
	recorder := closeRecorder{QuestionStore: h.svc.cfg.Questions, closes: map[string]store.QuestionClose{}}
	h.svc.cfg.Questions = recorder

	cases := []struct {
		name, option, words, checkout string
		checkoutDirty, outOfDate      bool
		olderPicture                  bool
		live                          []string
		line                          string
	}{
		{name: "moved", option: "wait", checkout: "c2", live: []string{"c1"}, outOfDate: true,
			line: "\nThe pictures were out of date: taken at c1, your checkout was at c2 when the server read it, 2 s before the answer."},
		{name: "changed", option: "wait", checkout: "c1", checkoutDirty: true, live: []string{"c1"}, outOfDate: true,
			line: "\nThe pictures were out of date: taken at c1, your checkout was at c1 with uncommitted changes when the server read it, 2 s before the answer."},
		{name: "same", option: "wait", checkout: "c1", live: []string{"c1"}},
		{name: "unknown", option: "wait"},
		{name: "unverified", option: "merge", checkout: "c2"},
		{name: "words", words: "Ship it", checkout: "c2"},
		{name: "older picture expired", option: "wait", checkout: "c1", live: []string{"c1"}, olderPicture: true},
	}
	ids := map[string]string{}
	seenAt := func(checkout string) time.Time {
		if checkout == "" {
			return time.Time{}
		}
		return h.svc.now().Add(-2 * time.Second)
	}
	for _, c := range cases {
		p := pictureAsk(c.name, "ar2")
		if c.olderPicture {
			p.Options[0].Pictures = append(p.Options[0].Pictures,
				protocol.QuestionPicture{PacketID: "old", ArtifactID: "ar1", Viewport: protocol.PictureViewportPhone, Caption: "Before", Alt: "Before"})
		}
		asked, perr := h.svc.Ask(ctx, run, p)
		if perr != nil {
			t.Fatal(perr)
		}
		ids[c.name] = asked.QuestionID
		if c.olderPicture {
			past := h.svc.now().Add(-time.Minute)
			h.svc.cfg.EvidencePackets.(packetBook)["old"].ExpiresAt = &past
		}
		if _, err := h.svc.AnswerQuestion(ctx, store.QuestionAnswer{ID: asked.QuestionID, OptionID: c.option, Text: c.words, Version: 1,
			By: h.runs[0].MemberID, ByName: "Ada", Checkout: c.checkout, CheckoutDirty: c.checkoutDirty, CheckoutObservedAt: seenAt(c.checkout), PictureRevisions: c.live}); err != nil {
			t.Fatalf("%s: answer = %v", c.name, err)
		}
	}
	bodies := inboxBodies(t, h, run)
	for _, c := range cases {
		record, perr := h.svc.QuestionRecord(ctx, run, protocol.CoordQuestionParams{QuestionID: ids[c.name], Version: 1})
		if perr != nil {
			t.Fatal(perr)
		}
		want, wantDirty := c.checkout, c.checkoutDirty
		if c.words != "" {
			want = ""
		}
		if record.Checkout != want || record.CheckoutDirty != wantDirty || record.PicturesOutOfDate != c.outOfDate {
			t.Errorf("%s: recorded checkout %q dirty %v out of date %v; want %q %v %v", c.name,
				record.Checkout, record.CheckoutDirty, record.PicturesOutOfDate, want, wantDirty, c.outOfDate)
		}
		mail := ""
		for _, b := range bodies {
			if strings.Contains(b, ids[c.name]) {
				mail = b
			}
		}
		if mail == "" || c.line != "" && !strings.Contains(mail, c.line) || c.line == "" && strings.Contains(mail, "out of date") {
			t.Errorf("%s: mail %q, want the line %q", c.name, mail, c.line)
		}
		if c.name == "unverified" && strings.Contains(mail, "revision") {
			t.Errorf("unverified picture's mail %q names a revision", mail)
		}
		if c.name == "moved" && !strings.Contains(mail, "revision c1.") {
			t.Errorf("verified picture's mail %q, want its revision", mail)
		}
	}
	parent := recorder.closes[ids["moved"]].ParentReply
	if want := "\nThe pictures were out of date: taken at c1, subsession " + string(run) + "'s checkout was at c2 when the server read it, 2 s before the answer."; parent == nil || !strings.Contains(parent.Body, want) {
		t.Errorf("parent's mail = %+v, want the line %q", parent, want)
	}
}

// An answer judges the checkout's age, stores it and says it in the mail
// from one answer time: a checkout seen AnswerCheckoutMaxAge before is
// recorded and the mail says 60 s; one seen earlier, or after the answer,
// records nothing, so the mail never says more than 60 s.
func TestAnAnswerJudgesTheCheckoutsAgeOnce(t *testing.T) {
	h := newHarness(t, 1, withQuestions(func(domain.RunID) bool { return true }), withPictureQuestions, withPackets)
	h.questionsOn(true)
	ctx := context.Background()
	run := h.run(0)
	h.retain(run, "pk1", "ar1", "ar2")
	for name, ago := range map[string]time.Duration{
		"at the limit":     store.AnswerCheckoutMaxAge,
		"past the limit":   store.AnswerCheckoutMaxAge + time.Millisecond,
		"after the answer": -time.Second,
	} {
		asked, perr := h.svc.Ask(ctx, run, pictureAsk(name, "ar2"))
		if perr != nil {
			t.Fatal(perr)
		}
		answered, err := h.svc.AnswerQuestion(ctx, store.QuestionAnswer{ID: asked.QuestionID, OptionID: "wait", Version: 1,
			By: h.runs[0].MemberID, ByName: "Ada", Checkout: "c2", CheckoutObservedAt: h.now().Add(-ago), PictureRevisions: []string{"c1"}})
		if err != nil {
			t.Fatalf("%s: answer = %v", name, err)
		}
		recorded := ago >= 0 && ago <= store.AnswerCheckoutMaxAge
		if (answered.AnswerCheckout == "c2") != recorded || answered.AnswerOutOfDate != recorded {
			t.Errorf("%s: answer recorded %q, marked %v; want recorded %v", name, answered.AnswerCheckout, answered.AnswerOutOfDate, recorded)
		}
	}
	for _, body := range inboxBodies(t, h, run) {
		if strings.Contains(body, "out of date") && !strings.Contains(body, "your checkout was at c2 when the server read it, 60 s before the answer.") {
			t.Errorf("mail %q, want 60 s at most", body)
		}
	}
}

// failingPackets fails every packet lookup.
type failingPackets struct{ EvidencePacketLookup }

func (failingPackets) GetRunEvidencePacket(context.Context, domain.WorkspaceID, domain.RunID, string) (*store.EvidencePacket, error) {
	return nil, errors.New("packet store unavailable")
}

// An answer marks its pictures out of date from the revisions its caller
// judged live, and reads no packet itself, so a packet store that fails
// after the question was asked neither refuses nor delays it.
func TestAnAnswerReadsNoPacketToMarkItsPictures(t *testing.T) {
	h := newHarness(t, 1, withQuestions(func(domain.RunID) bool { return true }), withPictureQuestions, withPackets)
	h.questionsOn(true)
	ctx := context.Background()
	run := h.run(0)
	h.retain(run, "pk1", "ar1", "ar2")
	asked, perr := h.svc.Ask(ctx, run, pictureAsk("k1", "ar2"))
	if perr != nil {
		t.Fatal(perr)
	}
	h.svc.cfg.EvidencePackets = failingPackets{h.svc.cfg.EvidencePackets}
	answered, err := h.svc.AnswerQuestion(ctx, store.QuestionAnswer{ID: asked.QuestionID, OptionID: "wait", Version: 1, By: h.runs[0].MemberID, ByName: "Ada",
		Checkout: "c2", CheckoutObservedAt: h.now().Add(-time.Second), PictureRevisions: []string{"c1"}})
	if err != nil || answered.AnswerCheckout != "c2" || !answered.AnswerOutOfDate {
		t.Fatalf("answer with the packet store failing = %+v, %v; want it recorded at c2 and marked", answered, err)
	}
}
