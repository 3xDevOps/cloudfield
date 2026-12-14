package sshd

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/gitengine"
	"github.com/3xDevOps/cloudfield/internal/protocol"
)

// observingGit reads every checkout as seen, or fails with err, after
// delay; reads counts the reads. As gitengine does, it keeps each run's
// last read that finished without an error, in last.
type observingGit struct {
	GitTransport
	seen  gitengine.CheckoutObservation
	err   error
	delay time.Duration
	reads *atomic.Int32
	last  *sync.Map
}

func (g observingGit) ObserveRun(ctx context.Context, run domain.RunID) (gitengine.CheckoutObservation, error) {
	g.reads.Add(1)
	select {
	case <-time.After(g.delay):
	case <-ctx.Done():
		return gitengine.CheckoutObservation{}, ctx.Err()
	}
	if g.err == nil {
		g.last.Store(run, gitengine.ObservedCheckout{CheckoutObservation: g.seen, At: time.Now()})
	}
	return g.seen, g.err
}

func (g observingGit) LastObservation(run domain.RunID) (gitengine.ObservedCheckout, bool) {
	seen, ok := g.last.Load(run)
	if !ok {
		return gitengine.ObservedCheckout{}, false
	}
	return seen.(gitengine.ObservedCheckout), true
}

// observe makes every later read find seen or err, keeping the
// observations earlier reads left.
func (e *testEnv) observe(seen gitengine.CheckoutObservation, err error, delay time.Duration) *atomic.Int32 {
	reads := &atomic.Int32{}
	transport, last := e.srv.cfg.Git, &sync.Map{}
	if o, ok := transport.(observingGit); ok {
		transport, last = o.GitTransport, o.last
	}
	e.srv.cfg.Git = observingGit{GitTransport: transport, seen: seen, err: err, delay: delay, reads: reads, last: last}
	e.srv.revisions = revisionReads{}
	return reads
}

// seenAgo sets the run's last observation to seen, finished ago before
// now, or forgets it when ago is negative, and makes every later read fail.
func (e *testEnv) seenAgo(run domain.RunID, seen gitengine.CheckoutObservation, ago time.Duration) *atomic.Int32 {
	reads := e.observe(gitengine.CheckoutObservation{}, errors.New("no read expected"), 0)
	last := e.srv.cfg.Git.(observingGit).last
	if ago < 0 {
		last.Delete(run)
	} else {
		last.Store(run, gitengine.ObservedCheckout{CheckoutObservation: seen, At: time.Now().Add(-ago)})
	}
	return reads
}

func historyItem(t *testing.T, e *testEnv, id string) protocol.QuestionHistoryItem {
	t.Helper()
	history, perr := questionHistory(t, e, e.member.ID, protocol.QuestionHistoryParams{})
	if perr != nil {
		t.Fatal(perr)
	}
	i := slices.IndexFunc(history.Items, func(it protocol.QuestionHistoryItem) bool { return it.Question.ID == id })
	if i < 0 {
		t.Fatalf("question %s not in history %+v", id, history.Items)
	}
	return history.Items[i]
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

// An option answer reads no checkout and is never refused for one that
// moved: it records the session's checkout as the server last saw it, at
// most answerObservationAge before, and marks the pictures out of date in
// history and the mail only when a verified picture shows another
// checkout. No observation, or an older one, records nothing, and an
// answer in words records nothing.
func TestAnAnswerRecordsTheCheckoutLastSeen(t *testing.T) {
	e, svc := newQuestionEnv(t)
	owner := e.srv.Local(e.member.ID)
	clean := func(head string) gitengine.CheckoutObservation {
		return gitengine.CheckoutObservation{Head: head, Clean: true}
	}
	cases := []struct {
		name     string
		seen     gitengine.CheckoutObservation
		ago      time.Duration
		answer   protocol.QuestionAnswerParams
		checkout string
		mail     string
	}{
		{name: "moved", seen: clean("c2"), ago: 3 * time.Second, answer: protocol.QuestionAnswerParams{OptionID: "merge"},
			checkout: "c2", mail: "The pictures were out of date: taken at c1, your checkout was at c2 when last seen, 3 s before the answer."},
		{name: "dirty", seen: gitengine.CheckoutObservation{Head: "c1"}, ago: time.Second, answer: protocol.QuestionAnswerParams{OptionID: "merge"},
			checkout: "c1", mail: "taken at c1, your checkout was at c1 with uncommitted changes when last seen, 1 s before the answer."},
		{name: "same", seen: clean("c1"), answer: protocol.QuestionAnswerParams{OptionID: "merge"}, checkout: "c1"},
		{name: "inside the age", seen: clean("c2"), ago: answerObservationAge - time.Second, answer: protocol.QuestionAnswerParams{OptionID: "merge"},
			checkout: "c2", mail: "your checkout was at c2 when last seen, 59 s before the answer."},
		{name: "past the age", seen: clean("c2"), ago: answerObservationAge + time.Second, answer: protocol.QuestionAnswerParams{OptionID: "merge"}},
		{name: "never seen", ago: -1, answer: protocol.QuestionAnswerParams{OptionID: "merge"}},
		{name: "words", seen: clean("c2"), answer: protocol.QuestionAnswerParams{Text: "Merge it anyway"}},
	}
	ids := map[string]string{}
	for _, c := range cases {
		id := askPictures(t, e, svc, e.run, c.name, false)
		ids[c.name] = id
		reads := e.seenAgo(e.run.ID, c.seen, c.ago)
		c.answer.QuestionID, c.answer.Version = id, 2
		if _, perr := answerVersioned(t, owner, c.answer); perr != nil || reads.Load() != 0 {
			t.Fatalf("%s: answer = %v after %d reads, want it taken with none", c.name, perr, reads.Load())
		}
		got := historyItem(t, e, id)
		if got.AnswerCheckout != c.checkout || got.PicturesOutOfDate != (c.mail != "") || (got.AnswerCheckoutObservedAt != "") != (c.checkout != "") {
			t.Errorf("%s: history %+v, want checkout %q, marked %v", c.name, got, c.checkout, c.mail != "")
		}
	}
	inbox, perr := svc.Inbox(t.Context(), e.run.ID, protocol.CoordInboxParams{})
	if perr != nil {
		t.Fatal(perr)
	}
	for _, c := range cases {
		id := ids[c.name]
		j := slices.IndexFunc(inbox.Messages, func(m protocol.CoordMessage) bool { return strings.Contains(m.Body, id) })
		if j < 0 || c.mail != "" && !strings.Contains(inbox.Messages[j].Body, c.mail) ||
			c.mail == "" && strings.Contains(inbox.Messages[j].Body, "out of date") {
			t.Errorf("%s: mail %+v, want %q", c.name, inbox.Messages, c.mail)
		}
	}
}

// An option answer on the Assistant's or a connector's authority records
// the checkout last seen as a person's does. An Assistant answer that
// repeats a person's is refused, and its intent failed, so the Assistant
// may answer again.
func TestEveryOptionAnswerRecordsTheCheckout(t *testing.T) {
	e, svc := newQuestionEnv(t)
	connector := e.srv.ConnectorLocal(ConnectorGrant{Member: e.member.ID}, "con-test", "ChatGPT", []string{ConnectorScopeRead, ConnectorScopeWrite, ConnectorScopeControl})
	for name, caller := range map[string]*Local{"Assistant": e.srv.AssistantLocal(e.member.ID), "connector": connector} {
		id := askPictures(t, e, svc, e.run, name, false)
		e.seenAgo(e.run.ID, gitengine.CheckoutObservation{Head: "c2", Clean: true}, time.Second)
		if _, perr := answerVersioned(t, caller, protocol.QuestionAnswerParams{QuestionID: id, OptionID: "merge", Version: 2}); perr != nil {
			t.Fatalf("%s's answer = %v", name, perr)
		}
		if got := historyItem(t, e, id); got.AnswerCheckout != "c2" || !got.PicturesOutOfDate {
			t.Fatalf("%s's answer in history %+v, want checkout c2 and the mark", name, got)
		}
	}

	id := askPictures(t, e, svc, e.run, "replayed", false)
	answer := protocol.QuestionAnswerParams{QuestionID: id, OptionID: "merge", Version: 2, IdempotencyKey: "a1"}
	if _, perr := answerVersioned(t, e.srv.Local(e.member.ID), answer); perr != nil {
		t.Fatal(perr)
	}
	for i := range 2 {
		if _, perr := answerVersioned(t, e.srv.AssistantLocal(e.member.ID), answer); perr == nil || !strings.Contains(perr.Message, "is already answered") {
			t.Fatalf("Assistant repeating the person's answer, try %d = %v, want it refused as already answered", i+1, perr)
		}
	}
}

// What a member who may not answer causes never shapes the recipient's
// record: a refused answer records nothing, their lists read no checkout
// of a session whose questions they may not answer, only a real read
// stores an observation, and reads held busy store nothing, so the answer
// records the last real read or, once that is too old, none.
// An option whose pictures are none of them verified and live records
// nothing.
func TestOthersCannotShapeTheRecordedCheckout(t *testing.T) {
	e, svc := newQuestionEnv(t)
	_, bob := addMember(t, e, "Bob", domain.RoleCollaborator, false)
	owner := e.srv.Local(e.member.ID)

	refused := askPictures(t, e, svc, e.run, "refused", false)
	e.seenAgo(e.run.ID, gitengine.CheckoutObservation{Head: "c2", Clean: true}, time.Second)
	if _, perr := answerVersioned(t, e.srv.Local(bob.ID), protocol.QuestionAnswerParams{QuestionID: refused, OptionID: "merge", Version: 2}); perr == nil || perr.Code != protocol.CodeDenied {
		t.Fatalf("Bob's answer = %v, want a refusal", perr)
	}
	if _, perr := answerVersioned(t, owner, protocol.QuestionAnswerParams{QuestionID: refused, OptionID: "merge", Version: 1}); perr == nil {
		t.Fatal("the owner's answer to a replaced version was taken")
	}
	if q, err := svc.Question(t.Context(), refused); err != nil || q.State != protocol.QuestionOpen || q.AnswerCheckout != "" {
		t.Fatalf("after Bob's answer and one to a replaced version: %+v, %v; want the question open with nothing recorded", q, err)
	}

	reads := e.observe(gitengine.CheckoutObservation{Head: "forged", Clean: true}, nil, 0)
	if _, perr := callJSON(t, e, bob.ID, protocol.MethodAttentionList, protocol.AttentionListParams{WorkspaceID: "ws-made-up"}); perr == nil || reads.Load() != 0 {
		t.Fatalf("Bob's list on a made-up workspace = %v after %d reads, want it refused with none", perr, reads.Load())
	}
	if item := attentionItems(t, e, bob.ID, protocol.AttentionListParams{})[e.run.ID]; item.Question != nil || reads.Load() != 0 {
		t.Fatalf("Bob's list = %+v after %d reads, want no question and no read", item, reads.Load())
	}
	e.observe(gitengine.CheckoutObservation{Head: "c3", Clean: true}, nil, 0)
	if item := attentionItems(t, e, e.member.ID, protocol.AttentionListParams{})[e.run.ID]; item.Question == nil || item.Question.CurrentRevision != "c3" {
		t.Fatalf("the owner's list = %+v, want the session's question at c3", item)
	}
	if _, perr := answerVersioned(t, owner, protocol.QuestionAnswerParams{QuestionID: refused, OptionID: "merge", Version: 2}); perr != nil {
		t.Fatal(perr)
	}
	if got := historyItem(t, e, refused); got.AnswerCheckout != "c3" {
		t.Fatalf("answer after Bob's list recorded %q, want c3, what the read found", got.AnswerCheckout)
	}

	for _, ago := range []time.Duration{time.Second, answerObservationAge + time.Second} {
		id := askPictures(t, e, svc, e.run, "busy "+ago.String(), false)
		e.seenAgo(e.run.ID, gitengine.CheckoutObservation{Head: "c4", Clean: true}, ago)
		busy := e.observe(gitengine.CheckoutObservation{}, gitengine.ErrObserveBusy, 0)
		if attentionItems(t, e, e.member.ID, protocol.AttentionListParams{}); busy.Load() == 0 {
			t.Fatal("the list read no checkout")
		}
		if _, perr := answerVersioned(t, owner, protocol.QuestionAnswerParams{QuestionID: id, OptionID: "merge", Version: 2}); perr != nil {
			t.Fatalf("answer while reads are busy = %v", perr)
		}
		want := "c4"
		if ago > answerObservationAge {
			want = ""
		}
		if got := historyItem(t, e, id); got.AnswerCheckout != want {
			t.Fatalf("answer while reads are busy, last read %v ago: recorded %q, want %q", ago, got.AnswerCheckout, want)
		}
	}

	packet := handlerPacket("unverified", e.run.WorkspaceID, e.run.ID, e.run.MemberID)
	packet.Captures = []protocol.DevArtifact{{ID: "ar1", RunID: string(e.run.ID), ContentType: "image/png", Bytes: 3, Width: 1280, Height: 800, Digest: "sha256:ar1"}}
	if err := e.db.CreateEvidencePacket(t.Context(), packet); err != nil {
		t.Fatal(err)
	}
	unverified := askOwner(t, svc, e.run.ID, "unverified", pictureChoice(packet.ID, "ar1", false))
	verified := retainPictures(t, e, e.run)
	choice := pictureChoice(verified, "ar1", false)
	choice.Options[1].Pictures = append(choice.Options[1].Pictures, pictureChoice(packet.ID, "ar1", false).Options[1].Pictures...)
	lapsed := askOwner(t, svc, e.run.ID, "lapsed", choice)
	if err := e.db.DeleteEvidencePacket(t.Context(), verified); err != nil {
		t.Fatal(err)
	}
	e.seenAgo(e.run.ID, gitengine.CheckoutObservation{Head: "c2", Clean: true}, time.Second)
	for name, id := range map[string]string{"only unverified pictures": unverified, "its verified picture expired": lapsed} {
		if _, perr := answerVersioned(t, owner, protocol.QuestionAnswerParams{QuestionID: id, OptionID: "merge", Version: 1}); perr != nil {
			t.Fatalf("answer with %s = %v", name, perr)
		}
		if got := historyItem(t, e, id); got.AnswerCheckout != "" || got.PicturesOutOfDate {
			t.Fatalf("answer with %s: %+v, want no checkout and no mark", name, got)
		}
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
