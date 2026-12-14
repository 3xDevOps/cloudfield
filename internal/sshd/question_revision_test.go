package sshd

import (
	"context"
	"errors"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/gitengine"
	"github.com/3xDevOps/cloudfield/internal/protocol"
)

// observingGit reads every checkout as seen, or fails with err, after
// delay; reads counts the reads.
type observingGit struct {
	GitTransport
	seen  gitengine.CheckoutObservation
	err   error
	delay time.Duration
	reads *atomic.Int32
}

func (g observingGit) ObserveRun(ctx context.Context, _ domain.RunID) (gitengine.CheckoutObservation, error) {
	g.reads.Add(1)
	select {
	case <-time.After(g.delay):
	case <-ctx.Done():
		return gitengine.CheckoutObservation{}, ctx.Err()
	}
	return g.seen, g.err
}

func (e *testEnv) observe(seen gitengine.CheckoutObservation, err error, delay time.Duration) *atomic.Int32 {
	reads := &atomic.Int32{}
	transport := e.srv.cfg.Git
	if o, ok := transport.(observingGit); ok {
		transport = o.GitTransport
	}
	e.srv.cfg.Git = observingGit{GitTransport: transport, seen: seen, err: err, delay: delay, reads: reads}
	e.srv.revisions = revisionReads{}
	return reads
}

// Needs you lists the asking session's checkout HEAD while the checkout is
// exactly that commit, and nothing while it is not or cannot be read. A
// read is shared for a few seconds, and a slow one never holds the list
// past its budget: it lists nothing then, and the next list has it.
func TestNeedsYouListsTheCurrentRevision(t *testing.T) {
	e, svc := newQuestionEnv(t)
	id := askPictures(t, e, svc, e.run, "k1", false)
	listed := func() string {
		t.Helper()
		item := attentionItems(t, e, e.member.ID, protocol.AttentionListParams{WorkspaceID: string(e.ws.ID)})[e.run.ID]
		if item.Question == nil || item.Question.ID != id {
			t.Fatalf("Needs you lists %+v, want question %s", item, id)
		}
		return item.Question.CurrentRevision
	}

	reads := e.observe(gitengine.CheckoutObservation{Head: "c2", Clean: true}, nil, 0)
	if got := listed(); got != "c2" {
		t.Fatalf("clean checkout: current revision %q, want c2", got)
	}
	if got := listed(); got != "c2" || reads.Load() != 1 {
		t.Fatalf("second list: current revision %q after %d reads, want c2 from one read", got, reads.Load())
	}
	for name, read := range map[string]struct {
		seen gitengine.CheckoutObservation
		err  error
	}{
		"dirty":      {seen: gitengine.CheckoutObservation{Head: "c2"}},
		"unreadable": {err: errors.New("guest too old")},
	} {
		e.observe(read.seen, read.err, 0)
		if got := listed(); got != "" {
			t.Fatalf("%s checkout: current revision %q, want none", name, got)
		}
	}

	e.observe(gitengine.CheckoutObservation{Head: "c3", Clean: true}, nil, listObserveBudget+500*time.Millisecond)
	start := time.Now()
	if got := listed(); got != "" || time.Since(start) > listObserveBudget+500*time.Millisecond {
		t.Fatalf("slow checkout: current revision %q after %v, want none within the budget", got, time.Since(start))
	}
	time.Sleep(time.Second)
	if got := listed(); got != "c3" {
		t.Fatalf("list after the slow read finished: current revision %q, want c3", got)
	}
}

// An option answer is never refused for a checkout that moved: the server
// reads the checkout afresh, records it with the answer, and marks the
// pictures out of date in history and the mail only when a verified
// picture shows another checkout. An unreadable checkout is recorded as
// unknown and unmarked, and an answer in words reads nothing.
func TestAnAnswerRecordsTheCheckoutItWasGivenAt(t *testing.T) {
	e, svc := newQuestionEnv(t)
	owner := e.srv.Local(e.member.ID)
	cases := []struct {
		name     string
		seen     gitengine.CheckoutObservation
		err      error
		answer   protocol.QuestionAnswerParams
		checkout string
		marked   bool
		reads    int32
	}{
		{name: "moved", seen: gitengine.CheckoutObservation{Head: "c2", Clean: true}, answer: protocol.QuestionAnswerParams{OptionID: "merge"},
			checkout: "c2", marked: true, reads: 1},
		{name: "same", seen: gitengine.CheckoutObservation{Head: "c1", Clean: true}, answer: protocol.QuestionAnswerParams{OptionID: "merge"},
			checkout: "c1", reads: 1},
		{name: "unknown", err: errors.New("guest too old"), answer: protocol.QuestionAnswerParams{OptionID: "merge"}, reads: 1},
		{name: "words", seen: gitengine.CheckoutObservation{Head: "c2", Clean: true}, answer: protocol.QuestionAnswerParams{Text: "Merge it anyway"}},
	}
	ids := map[string]string{}
	for _, c := range cases {
		ids[c.name] = askPictures(t, e, svc, e.run, c.name, false)
		reads := e.observe(c.seen, c.err, 0)
		c.answer.QuestionID, c.answer.Version = ids[c.name], 2
		if _, perr := answerVersioned(t, owner, c.answer); perr != nil || reads.Load() != c.reads {
			t.Fatalf("%s: answer = %v after %d reads, want it taken after %d", c.name, perr, reads.Load(), c.reads)
		}
	}
	history, perr := questionHistory(t, e, e.member.ID, protocol.QuestionHistoryParams{})
	if perr != nil {
		t.Fatal(perr)
	}
	inbox, perr := svc.Inbox(t.Context(), e.run.ID, protocol.CoordInboxParams{})
	if perr != nil {
		t.Fatal(perr)
	}
	for _, c := range cases {
		i := slices.IndexFunc(history.Items, func(it protocol.QuestionHistoryItem) bool { return it.Question.ID == ids[c.name] })
		if i < 0 || history.Items[i].AnswerCheckout != c.checkout || history.Items[i].PicturesOutOfDate != c.marked {
			t.Errorf("%s: history %+v, want checkout %q marked %v", c.name, history.Items, c.checkout, c.marked)
		}
		j := slices.IndexFunc(inbox.Messages, func(m protocol.CoordMessage) bool { return strings.Contains(m.Body, ids[c.name]) })
		line := "The pictures were out of date: taken at c1, your checkout was at c2."
		if j < 0 || strings.Contains(inbox.Messages[j].Body, line) != c.marked {
			t.Errorf("%s: mail %+v, want the out-of-date line %v", c.name, inbox.Messages, c.marked)
		}
	}
}
