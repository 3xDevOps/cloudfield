package sshd

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/control"
	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/gitengine"
	"github.com/3xDevOps/cloudfield/internal/protocol"
)

// observingGit reads every checkout as seen, or fails with err, after
// delay; reads counts the reads. With held set, each read first sends on
// held and waits for it to be closed.
type observingGit struct {
	GitTransport
	seen  gitengine.CheckoutObservation
	err   error
	delay time.Duration
	reads *atomic.Int32
	held  chan struct{}
}

func (g observingGit) ObserveRun(ctx context.Context, _ domain.RunID) (gitengine.CheckoutObservation, error) {
	g.reads.Add(1)
	if g.held != nil {
		g.held <- struct{}{}
		<-g.held
	}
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

// An answer reads the checkout holding no lock another member's call
// needs, and judges the question again after the read: a question
// withdrawn while its checkout was read takes no answer.
func TestAnAnswerReadsTheCheckoutHoldingNoSharedLock(t *testing.T) {
	e, svc := newQuestionEnv(t)
	e.srv.cfg.Control = control.New(control.Config{})
	owner := e.srv.Local(e.member.ID)
	answerDuringRead := func(id string, during func()) *protocol.Error {
		t.Helper()
		e.observe(gitengine.CheckoutObservation{Head: "c2", Clean: true}, nil, 0)
		held := make(chan struct{})
		o := e.srv.cfg.Git.(observingGit)
		o.held = held
		e.srv.cfg.Git = o
		done := make(chan *protocol.Error, 1)
		go func() {
			raw, _ := json.Marshal(protocol.QuestionAnswerParams{QuestionID: id, OptionID: "merge", Version: 2})
			_, perr := owner.Call(context.Background(), protocol.MethodQuestionAnswer, raw)
			done <- perr
		}()
		<-held
		during()
		close(held)
		return <-done
	}

	_, bob := addMember(t, e, "Bob", domain.RoleCollaborator, false)
	bobRun := &domain.Run{WorkspaceID: e.run.WorkspaceID, MemberID: bob.ID, Task: "task", Harness: "claude", Mode: domain.LaunchTUI, Status: domain.RunRunning}
	if err := e.db.CreateRun(t.Context(), bobRun); err != nil {
		t.Fatal(err)
	}
	bobs := askOwner(t, svc, bobRun.ID, "b1", protocol.CoordQuestionChoice{})
	kept := askPictures(t, e, svc, e.run, "k1", false)
	perr := answerDuringRead(kept, func() {
		answered := make(chan *protocol.Error, 1)
		go func() {
			_, bobErr := answerQuestion(t, e.srv.Local(bob.ID), protocol.QuestionAnswerParams{QuestionID: bobs, OptionID: "merge"})
			answered <- bobErr
		}()
		select {
		case bobErr := <-answered:
			if bobErr != nil {
				t.Errorf("another member's answer during the read = %v", bobErr)
			}
		case <-time.After(time.Second):
			t.Error("another member's answer waits on the checkout read")
		}
		if !e.srv.authorizationMu.TryLock() {
			t.Error("authorizationMu is held while the checkout is read")
		} else {
			e.srv.authorizationMu.Unlock()
		}
		admitted := make(chan error, 1)
		go func() {
			admitted <- e.srv.cfg.Control.AdmitSnapshot(string(e.run.ID), func(control.Snapshot, bool) error { return nil })
		}()
		select {
		case <-admitted:
		case <-time.After(time.Second):
			t.Error("the session's control admission is held while the checkout is read")
		}
	})
	if perr != nil {
		t.Fatalf("answer = %v", perr)
	}

	withdrawn := askPictures(t, e, svc, e.run, "k2", false)
	perr = answerDuringRead(withdrawn, func() {
		if _, werr := svc.Withdraw(t.Context(), e.run.ID, protocol.CoordWithdrawParams{QuestionID: withdrawn}); werr != nil {
			t.Error(werr)
		}
	})
	if perr == nil || !strings.Contains(perr.Message, "withdrawn") {
		t.Fatalf("answer to a question withdrawn during the read = %v, want its withdrawal", perr)
	}
}

// One Needs you list across workspaces waits one budget for all its
// reads, keeps every read that finished when the budget ends, and lists a
// current revision only on questions with pictures.
func TestNeedsYouWaitsOneBudgetForAllWorkspaces(t *testing.T) {
	e, svc := newQuestionEnv(t)
	ctx := t.Context()
	other := &domain.Workspace{Name: "other", BaseBranch: "main"}
	if err := e.db.CreateWorkspace(ctx, other); err != nil {
		t.Fatal(err)
	}
	if err := e.db.SetWorkspaceQuestions(ctx, other.ID, true, ""); err != nil {
		t.Fatal(err)
	}
	newRun := func(ws domain.WorkspaceID) *domain.Run {
		t.Helper()
		r := &domain.Run{WorkspaceID: ws, MemberID: e.member.ID, Task: "task", Harness: "claude", Mode: domain.LaunchTUI, Status: domain.RunRunning}
		if err := e.db.CreateRun(ctx, r); err != nil {
			t.Fatal(err)
		}
		return r
	}
	there := newRun(other.ID)
	pictured := map[string]domain.RunID{
		askPictures(t, e, svc, e.run, "here", false):  e.run.ID,
		askPictures(t, e, svc, there, "there", false): there.ID,
	}
	plain := askOwner(t, svc, e.run.ID, "plain", protocol.CoordQuestionChoice{})
	listed := func() map[string]string {
		t.Helper()
		raw, perr := callJSON(t, e, e.member.ID, protocol.MethodAttentionList, protocol.AttentionListParams{})
		if perr != nil {
			t.Fatal(perr)
		}
		var result protocol.AttentionListResult
		if err := json.Unmarshal(raw, &result); err != nil {
			t.Fatal(err)
		}
		revisions := map[string]string{}
		for _, item := range result.Items {
			if item.Question != nil {
				revisions[item.Question.ID] = item.Question.CurrentRevision
			}
		}
		return revisions
	}
	slow := func(delay time.Duration) {
		o := e.srv.cfg.Git.(observingGit)
		o.delay = delay
		e.srv.cfg.Git = o
	}

	e.observe(gitengine.CheckoutObservation{Head: "c2", Clean: true}, nil, 0)
	slow(listObserveBudget + 700*time.Millisecond)
	start := time.Now()
	revisions := listed()
	if took := time.Since(start); took > listObserveBudget+500*time.Millisecond {
		t.Fatalf("list over two workspaces with slow reads took %v, want one budget of %v", took, listObserveBudget)
	}
	for id := range pictured {
		if _, ok := revisions[id]; !ok || revisions[id] != "" {
			t.Fatalf("slow reads listed %v, want question %s listed with no revision", revisions, id)
		}
	}
	time.Sleep(time.Second)

	third := newRun(e.ws.ID)
	slowQuestion := askPictures(t, e, svc, third, "third", false)
	revisions = listed()
	for id := range pictured {
		if revisions[id] != "c2" {
			t.Fatalf("finished reads while another is slow listed %v, want %s at c2", revisions, id)
		}
	}
	if _, ok := revisions[plain]; !ok {
		t.Fatalf("listed %v, want question %s without pictures listed too", revisions, plain)
	}
	if revisions[slowQuestion] != "" || revisions[plain] != "" {
		t.Fatalf("listed %v, want no revision for the slow read nor for the question without pictures", revisions)
	}
}
