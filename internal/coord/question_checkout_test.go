package coord

import (
	"context"
	"strings"
	"testing"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/protocol"
	"github.com/3xDevOps/cloudfield/internal/store"
)

// An option answer records the asking session's checkout as the server
// read it, and marks the pictures out of date, in coord.question and in
// the mail, only when a verified picture of that option shows another
// checkout. An unread checkout, an unverified picture and an answer in
// words carry no mark.
func TestAnAnswerRecordsWhetherItsPicturesWereOutOfDate(t *testing.T) {
	h := newHarness(t, 1, withQuestions(func(domain.RunID) bool { return true }), withPictureQuestions, withPackets)
	h.questionsOn(true)
	ctx := context.Background()
	run := h.run(0)
	dirty := true
	h.retain(run, "pk1", "ar1", "ar2").Captures[1].Dirty = &dirty

	cases := []struct {
		name, option, words, checkout string
		checkoutDirty, outOfDate      bool
		line                          string
	}{
		{name: "moved", option: "wait", checkout: "c2", outOfDate: true,
			line: "\nThe pictures were out of date: taken at c1, your checkout was at c2."},
		{name: "changed", option: "wait", checkout: "c1", checkoutDirty: true, outOfDate: true,
			line: "\nThe pictures were out of date: taken at c1, your checkout was at c1 with uncommitted changes."},
		{name: "same", option: "wait", checkout: "c1"},
		{name: "unknown", option: "wait"},
		{name: "unverified", option: "merge", checkout: "c2"},
		{name: "words", words: "Ship it", checkout: "c2"},
	}
	ids := map[string]string{}
	for _, c := range cases {
		asked, perr := h.svc.Ask(ctx, run, pictureAsk(c.name, "ar2"))
		if perr != nil {
			t.Fatal(perr)
		}
		ids[c.name] = asked.QuestionID
		if _, err := h.svc.AnswerQuestion(ctx, store.QuestionAnswer{ID: asked.QuestionID, OptionID: c.option, Text: c.words, Version: 1,
			By: h.runs[0].MemberID, ByName: "Ada", Checkout: c.checkout, CheckoutDirty: c.checkoutDirty}); err != nil {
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
	}
}
