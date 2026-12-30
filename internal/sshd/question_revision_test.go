package sshd

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/control"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/gitengine"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/store"
)

// observingGit reads every checkout as seen, or fails with err, after
// delay; reads counts the reads, and during runs at each read's start.
type observingGit struct {
	GitTransport
	seen   gitengine.CheckoutObservation
	err    error
	delay  time.Duration
	reads  *atomic.Int32
	during func()
}

func (g observingGit) ObserveRun(ctx context.Context, _ domain.RunID) (gitengine.CheckoutObservation, error) {
	g.reads.Add(1)
	if g.during != nil {
		g.during()
	}
	select {
	case <-time.After(g.delay):
	case <-ctx.Done():
		return gitengine.CheckoutObservation{}, ctx.Err()
	}
	return g.seen, g.err
}

// observe makes every later read find seen or err, and the next list read
// again, keeping what earlier lists saw.
func (e *testEnv) observe(seen gitengine.CheckoutObservation, err error, delay time.Duration) *atomic.Int32 {
	reads := &atomic.Int32{}
	transport := e.srv.cfg.Git
	if o, ok := transport.(observingGit); ok {
		transport = o.GitTransport
	}
	e.srv.cfg.Git = observingGit{GitTransport: transport, seen: seen, err: err, delay: delay, reads: reads}
	e.srv.revisions.mu.Lock()
	e.srv.revisions.runs = nil
	e.srv.revisions.mu.Unlock()
	return reads
}

// seenAgo sets what a list last saw of the run to seen, read ago before
// now, or forgets it when ago is negative, and makes every later read fail.
func (e *testEnv) seenAgo(run domain.RunID, seen gitengine.CheckoutObservation, ago time.Duration) *atomic.Int32 {
	reads := e.observe(gitengine.CheckoutObservation{}, errors.New("no read expected"), 0)
	r := &e.srv.revisions
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.seen == nil {
		r.seen = map[domain.RunID][]observedCheckout{}
	}
	if ago < 0 {
		delete(r.seen, run)
	} else {
		r.seen[run] = []observedCheckout{{CheckoutObservation: seen, at: time.Now().Add(-ago)}}
	}
	return reads
}

// lastSeen is the newest reading of run's checkout kept for answers.
func (e *testEnv) lastSeen(run domain.RunID) (observedCheckout, bool) {
	r := &e.srv.revisions
	r.mu.Lock()
	defer r.mu.Unlock()
	kept := r.seen[run]
	if len(kept) == 0 {
		return observedCheckout{}, false
	}
	return kept[len(kept)-1], true
}

// shown is what a Needs you list shows of seen, as an answer carries it.
func shown(seen gitengine.CheckoutObservation) *protocol.ShownCheckout {
	if seen.Head == "" {
		return nil
	}
	return &protocol.ShownCheckout{Revision: seen.Head, Dirty: !seen.Clean}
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

// Needs you lists the asking session's checkout HEAD, and whether it had
// uncommitted changes, from the newest read kept for answers, so a read that fails or is slow leaves the one
// kept before, and nothing is listed while none is kept. A read is shared
// for a few seconds, and a slow one never holds the list past its budget.
func TestNeedsYouListsTheCurrentRevision(t *testing.T) {
	e, svc := newQuestionEnv(t)
	id := askPictures(t, e, svc, e.run, "k1", false)
	type listing struct {
		revision string
		dirty    bool
	}
	listed := func() listing {
		t.Helper()
		q := listedQuestion(t, e, e.member.ID, id)
		if q == nil {
			t.Fatalf("missing optional question %s", id)
		}
		return listing{q.CurrentRevision, q.CurrentDirty}
	}

	reads := e.observe(gitengine.CheckoutObservation{Head: "c2", Clean: true}, nil, 0)
	if got := listed(); got != (listing{"c2", false}) {
		t.Fatalf("clean checkout: listed %+v, want c2", got)
	}
	if got := listed(); got != (listing{"c2", false}) || reads.Load() != 1 {
		t.Fatalf("second list: listed %+v after %d reads, want c2 from one read", got, reads.Load())
	}
	e.observe(gitengine.CheckoutObservation{Head: "c2"}, nil, 0)
	if got := listed(); got != (listing{"c2", true}) {
		t.Fatalf("dirty checkout: listed %+v, want c2 with uncommitted changes", got)
	}
	e.observe(gitengine.CheckoutObservation{}, errors.New("guest too old"), 0)
	if got := listed(); got != (listing{"c2", true}) {
		t.Fatalf("unreadable checkout after a kept read: listed %+v, want the kept c2 with changes", got)
	}
	e.seenAgo(e.run.ID, gitengine.CheckoutObservation{}, -1)
	if got := listed(); got != (listing{}) {
		t.Fatalf("unreadable checkout with nothing kept: listed %+v, want nothing", got)
	}

	e.observe(gitengine.CheckoutObservation{Head: "c3", Clean: true}, nil, listObserveBudget+500*time.Millisecond)
	start := time.Now()
	if got := listed(); got != (listing{}) || time.Since(start) > listObserveBudget+500*time.Millisecond {
		t.Fatalf("slow checkout: listed %+v after %v, want nothing within the budget", got, time.Since(start))
	}
	time.Sleep(time.Second)
	if got := listed(); got != (listing{"c3", false}) {
		t.Fatalf("list after the slow read finished: listed %+v, want c3", got)
	}
}

// An option answer reads no checkout and is never refused for one that
// moved: it records the checkout its list showed when the server kept that
// reading at most store.AnswerCheckoutMaxAge before, and marks the
// pictures out of date in history and the mail only when a verified
// picture shows another checkout. No reading, or an older one, records
// nothing, and an answer in words records nothing.
func TestAnAnswerRecordsTheCheckoutItsListShowed(t *testing.T) {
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
			checkout: "c2", mail: "The pictures were out of date: taken at c1, your checkout was at c2 when the server read it, 3 s before the answer."},
		{name: "dirty", seen: gitengine.CheckoutObservation{Head: "c1"}, ago: time.Second, answer: protocol.QuestionAnswerParams{OptionID: "merge"},
			checkout: "c1", mail: "taken at c1, your checkout was at c1 with uncommitted changes when the server read it, 1 s before the answer."},
		{name: "same", seen: clean("c1"), answer: protocol.QuestionAnswerParams{OptionID: "merge"}, checkout: "c1"},
		{name: "inside the age", seen: clean("c2"), ago: store.AnswerCheckoutMaxAge - time.Second, answer: protocol.QuestionAnswerParams{OptionID: "merge"},
			checkout: "c2", mail: "your checkout was at c2 when the server read it, 59 s before the answer."},
		{name: "past the age", seen: clean("c2"), ago: store.AnswerCheckoutMaxAge + time.Second, answer: protocol.QuestionAnswerParams{OptionID: "merge"}},
		{name: "never seen", ago: -1, answer: protocol.QuestionAnswerParams{OptionID: "merge"}},
		{name: "words", seen: clean("c2"), answer: protocol.QuestionAnswerParams{Text: "Merge it anyway"}},
	}
	ids := map[string]string{}
	for _, c := range cases {
		id := askPictures(t, e, svc, e.run, c.name, false)
		ids[c.name] = id
		reads := e.seenAgo(e.run.ID, c.seen, c.ago)
		c.answer.QuestionID, c.answer.Version, c.answer.ShownCheckout = id, 2, shown(c.seen)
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

// An option answer that carries no shown checkout, such as the CLI's,
// records none and no mark. The Assistant cannot answer a question with
// pictures, nor repeat a person's answer to one, and records nothing; a
// Needs you list it asks for on the member's behalf still reads and keeps
// the checkout.
func TestAnAnswerCarryingNoCheckoutRecordsNone(t *testing.T) {
	e, svc := newQuestionEnv(t)
	id := askPictures(t, e, svc, e.run, "owner", false)
	e.seenAgo(e.run.ID, gitengine.CheckoutObservation{Head: "c2", Clean: true}, time.Second)
	if _, perr := answerVersioned(t, e.srv.Local(e.member.ID), protocol.QuestionAnswerParams{QuestionID: id, OptionID: "merge", Version: 2}); perr != nil {
		t.Fatalf("owner's answer = %v", perr)
	}
	if got := historyItem(t, e, id); got.AnswerCheckout != "" || got.AnswerCheckoutObservedAt != "" || got.PicturesOutOfDate {
		t.Fatalf("owner's answer in history %+v, want no checkout and no mark", got)
	}

	id = askPictures(t, e, svc, e.run, "assistant", false)
	e.seenAgo(e.run.ID, gitengine.CheckoutObservation{Head: "c2", Clean: true}, time.Second)
	if _, perr := answerVersioned(t, e.srv.AssistantLocal(e.member.ID), protocol.QuestionAnswerParams{QuestionID: id, OptionID: "merge", Version: 2}); perr == nil {
		t.Fatal("the Assistant answered a question with pictures")
	}
	if q, err := svc.Question(t.Context(), id); err != nil || q.State != protocol.QuestionOpen || q.AnswerCheckout != "" {
		t.Fatalf("after the Assistant's refused answer: %+v, %v; want the question open with nothing recorded", q, err)
	}

	answer := protocol.QuestionAnswerParams{QuestionID: id, OptionID: "merge", Version: 2, IdempotencyKey: "a1"}
	if _, perr := answerVersioned(t, e.srv.Local(e.member.ID), answer); perr != nil {
		t.Fatal(perr)
	}
	for i := range 2 {
		if _, perr := answerVersioned(t, e.srv.AssistantLocal(e.member.ID), answer); perr == nil {
			t.Fatalf("Assistant repeating the person's answer, try %d, was taken", i+1)
		}
	}

	askPictures(t, e, svc, e.run, "listed", false)
	reads := e.observe(gitengine.CheckoutObservation{Head: "c7", Clean: true}, nil, 0)
	if _, perr := e.srv.AssistantLocal(e.member.ID).Call(t.Context(), protocol.MethodAttentionList, json.RawMessage(`{}`)); perr != nil {
		t.Fatalf("the Assistant's list = %v", perr)
	}
	if got, _ := e.lastSeen(e.run.ID); reads.Load() == 0 || got.Head != "c7" {
		t.Fatalf("after the Assistant's list: %d reads, kept %+v; want c7 kept", reads.Load(), got)
	}
}

// What a member who may not answer causes never shapes the recipient's
// record: a refused answer records nothing, their lists read no checkout
// of a session whose questions they may not answer, only a real read
// stores an observation, and reads held busy store nothing, so the answer
// records the shown read while it is kept or, once that is too old, none.
// An option whose pictures are none of them verified and live records
// nothing.
func TestOthersCannotShapeTheRecordedCheckout(t *testing.T) {
	e, svc := newQuestionEnv(t)
	_, bob := addMember(t, e, "Bob", domain.RoleCollaborator, false)
	owner := e.srv.Local(e.member.ID)

	refused := askPictures(t, e, svc, e.run, "refused", false)
	e.seenAgo(e.run.ID, gitengine.CheckoutObservation{Head: "c2", Clean: true}, time.Second)
	if _, perr := answerVersioned(t, e.srv.Local(bob.ID), protocol.QuestionAnswerParams{QuestionID: refused, OptionID: "merge", Version: 2, ShownCheckout: &protocol.ShownCheckout{Revision: "c2"}}); perr == nil || perr.Code != protocol.CodeDenied {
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
	if list := attentionResult(t, e, bob.ID); len(list.Optional) != 0 || reads.Load() != 0 {
		t.Fatalf("Bob's list = %+v after %d reads, want no question and no read", list, reads.Load())
	}
	e.observe(gitengine.CheckoutObservation{Head: "c3", Clean: true}, nil, 0)
	if q := listedQuestion(t, e, e.member.ID, refused); q == nil || q.CurrentRevision != "c3" {
		t.Fatalf("the owner's list = %+v, want the session's question at c3", q)
	}
	if _, perr := answerVersioned(t, owner, protocol.QuestionAnswerParams{QuestionID: refused, OptionID: "merge", Version: 2, ShownCheckout: &protocol.ShownCheckout{Revision: "c3"}}); perr != nil {
		t.Fatal(perr)
	}
	if got := historyItem(t, e, refused); got.AnswerCheckout != "c3" {
		t.Fatalf("answer after Bob's list recorded %q, want c3, what the read found", got.AnswerCheckout)
	}

	for _, ago := range []time.Duration{time.Second, store.AnswerCheckoutMaxAge + time.Second} {
		id := askPictures(t, e, svc, e.run, "busy "+ago.String(), false)
		e.seenAgo(e.run.ID, gitengine.CheckoutObservation{Head: "c4", Clean: true}, ago)
		busy := e.observe(gitengine.CheckoutObservation{}, gitengine.ErrObserveBusy, 0)
		if attentionItems(t, e, e.member.ID, protocol.AttentionListParams{}); busy.Load() == 0 {
			t.Fatal("the list read no checkout")
		}
		if _, perr := answerVersioned(t, owner, protocol.QuestionAnswerParams{QuestionID: id, OptionID: "merge", Version: 2, ShownCheckout: &protocol.ShownCheckout{Revision: "c4"}}); perr != nil {
			t.Fatalf("answer while reads are busy = %v", perr)
		}
		want := "c4"
		if ago > store.AnswerCheckoutMaxAge {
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
		if _, perr := answerVersioned(t, owner, protocol.QuestionAnswerParams{QuestionID: id, OptionID: "merge", Version: 1, ShownCheckout: &protocol.ShownCheckout{Revision: "c2"}}); perr != nil {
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
		for _, item := range result.Optional {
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

// Only a read that returned to a Needs you list without an error is kept
// for an answer, stamped with when it started: a read made for anything
// else, such as a screenshot, keeps nothing, a read that returns past its
// deadline keeps nothing, an older read never becomes the newest kept,
// and a list forgets what is older than an answer records.
func TestOnlyTheListKeepsWhatAnAnswerRecords(t *testing.T) {
	e, svc := newQuestionEnv(t)
	askPictures(t, e, svc, e.run, "k1", false)
	list := func() {
		t.Helper()
		attentionItems(t, e, e.member.ID, protocol.AttentionListParams{})
	}

	e.observe(gitengine.CheckoutObservation{Head: "c2", Clean: true}, nil, 0)
	before := time.Now()
	list()
	kept, _ := e.lastSeen(e.run.ID)
	if kept.Head != "c2" || !kept.Clean || kept.at.Before(before) || kept.at.After(time.Now()) {
		t.Fatalf("after a list: kept %+v, want c2 read during the list", kept)
	}

	e.observe(gitengine.CheckoutObservation{Head: "c9"}, nil, 0)
	if _, err := e.srv.cfg.Git.(checkoutObserver).ObserveRun(t.Context(), e.run.ID); err != nil {
		t.Fatal(err)
	}
	if got, _ := e.lastSeen(e.run.ID); got != kept {
		t.Fatalf("after a read outside a list: kept %+v, want %+v", got, kept)
	}

	e.observe(gitengine.CheckoutObservation{Head: "c3", Clean: true}, nil, observeTimeout+200*time.Millisecond)
	list()
	e.srv.revisions.mu.Lock()
	slow := e.srv.revisions.runs[e.run.ID]
	e.srv.revisions.mu.Unlock()
	<-slow.done
	if got, _ := e.lastSeen(e.run.ID); got != kept {
		t.Fatalf("after a read past its deadline: kept %+v, want %+v", got, kept)
	}

	older := observedCheckout{CheckoutObservation: gitengine.CheckoutObservation{Head: "c4", Clean: true}, at: kept.at.Add(-time.Second)}
	e.srv.revisions.keep(e.run.ID, older)
	if got, _ := e.lastSeen(e.run.ID); got != kept {
		t.Fatalf("after an older read ended: kept %+v, want %+v", got, kept)
	}

	e.seenAgo(e.run.ID, gitengine.CheckoutObservation{Head: "c5", Clean: true}, store.AnswerCheckoutMaxAge+time.Second)
	e.observe(gitengine.CheckoutObservation{}, gitengine.ErrObserveBusy, 0)
	list()
	if seen, ok := e.lastSeen(e.run.ID); ok {
		t.Fatalf("a list kept %+v, older than an answer records", seen)
	}
}

// A session keeps every read that can start within the window, one per
// revisionFresh, so a dirty read a screen still shows outlives the clean
// reads lists start after it; one more drops the oldest, whatever order
// they end in, and an answer carrying the dropped one records none.
func TestKeptReadsDropTheOldestPastTheCap(t *testing.T) {
	e, svc := newQuestionEnv(t)
	e.seenAgo(e.run.ID, gitengine.CheckoutObservation{}, -1)
	first := time.Now().Add(-store.AnswerCheckoutMaxAge + 2*time.Second)
	read := func(i int) {
		seen := gitengine.CheckoutObservation{Head: fmt.Sprintf("c%d", i), Clean: i > 0}
		e.srv.revisions.keep(e.run.ID, observedCheckout{CheckoutObservation: seen, at: first.Add(time.Duration(i) * revisionFresh)})
	}
	read(1)
	read(0)
	for i := 2; i < 1+int(store.AnswerCheckoutMaxAge/revisionFresh); i++ {
		read(i)
	}
	owner := e.srv.Local(e.member.ID)
	answer := func(name string, carried protocol.ShownCheckout, want string) {
		t.Helper()
		id := askPictures(t, e, svc, e.run, name, false)
		if _, perr := answerVersioned(t, owner, protocol.QuestionAnswerParams{QuestionID: id, OptionID: "merge", Version: 2, ShownCheckout: &carried}); perr != nil {
			t.Fatal(perr)
		}
		if got := historyItem(t, e, id); got.AnswerCheckout != want {
			t.Errorf("%s: answer carrying %+v recorded %q, want %q", name, carried, got.AnswerCheckout, want)
		}
	}
	answer("full window", protocol.ShownCheckout{Revision: "c0", Dirty: true}, "c0")
	read(1 + int(store.AnswerCheckoutMaxAge/revisionFresh))
	answer("past the cap", protocol.ShownCheckout{Revision: "c0", Dirty: true}, "")
	answer("oldest kept", protocol.ShownCheckout{Revision: "c1"}, "c1")
}

// A carried checkout records only a reading the server kept for that
// session within the window, and never refuses the answer: a made-up
// commit, a commit kept for another session, one kept too long ago, one
// kept clean carried as dirty, an empty one, and any after a restart
// forgot the kept reads all record none. Of equal kept readings the
// newest is recorded. A member who may not answer records nothing with
// one. A shown_checkout that is not an object is invalid params.
func TestACarriedCheckoutRecordsOnlyWhatTheServerKept(t *testing.T) {
	e, svc := newQuestionEnv(t)
	_, bob := addMember(t, e, "Bob", domain.RoleCollaborator, false)
	owner := e.srv.Local(e.member.ID)
	keepAt := func(run domain.RunID, seen gitengine.CheckoutObservation, ago time.Duration) time.Time {
		at := time.Now().Add(-ago)
		e.srv.revisions.mu.Lock()
		if e.srv.revisions.seen == nil {
			e.srv.revisions.seen = map[domain.RunID][]observedCheckout{}
		}
		e.srv.revisions.mu.Unlock()
		e.srv.revisions.keep(run, observedCheckout{CheckoutObservation: seen, at: at})
		return at
	}
	c2 := gitengine.CheckoutObservation{Head: "c2", Clean: true}
	for _, c := range []struct {
		name    string
		prepare func()
		carried *protocol.ShownCheckout
	}{
		{name: "made-up commit", prepare: func() { keepAt(e.run.ID, c2, time.Second) }, carried: &protocol.ShownCheckout{Revision: "c-made-up"}},
		{name: "kept for another session", prepare: func() { keepAt("run-other", gitengine.CheckoutObservation{Head: "c8", Clean: true}, time.Second) },
			carried: &protocol.ShownCheckout{Revision: "c8"}},
		{name: "kept too long ago", prepare: func() { keepAt(e.run.ID, c2, store.AnswerCheckoutMaxAge+time.Second) }, carried: &protocol.ShownCheckout{Revision: "c2"}},
		{name: "kept clean, carried dirty", prepare: func() { keepAt(e.run.ID, c2, time.Second) }, carried: &protocol.ShownCheckout{Revision: "c2", Dirty: true}},
		{name: "empty", prepare: func() { keepAt(e.run.ID, c2, time.Second) }, carried: &protocol.ShownCheckout{}},
		{name: "after a restart", prepare: func() {
			keepAt(e.run.ID, c2, time.Second)
			e.srv.revisions.mu.Lock()
			e.srv.revisions.seen = nil
			e.srv.revisions.mu.Unlock()
		}, carried: &protocol.ShownCheckout{Revision: "c2"}},
	} {
		id := askPictures(t, e, svc, e.run, c.name, false)
		e.seenAgo(e.run.ID, gitengine.CheckoutObservation{}, -1)
		c.prepare()
		if _, perr := answerVersioned(t, owner, protocol.QuestionAnswerParams{QuestionID: id, OptionID: "merge", Version: 2, ShownCheckout: c.carried}); perr != nil {
			t.Fatalf("%s: answer = %v, want it taken", c.name, perr)
		}
		if got := historyItem(t, e, id); got.AnswerCheckout != "" || got.AnswerCheckoutObservedAt != "" || got.PicturesOutOfDate {
			t.Errorf("%s: recorded %+v, want no checkout and no mark", c.name, got)
		}
	}

	id := askPictures(t, e, svc, e.run, "newest", false)
	e.seenAgo(e.run.ID, gitengine.CheckoutObservation{}, -1)
	keepAt(e.run.ID, c2, 10*time.Second)
	newest := keepAt(e.run.ID, c2, 2*time.Second)
	keepAt(e.run.ID, gitengine.CheckoutObservation{Head: "c3", Clean: true}, time.Second)
	if _, perr := answerVersioned(t, e.srv.Local(bob.ID), protocol.QuestionAnswerParams{QuestionID: id, OptionID: "merge", Version: 2, ShownCheckout: &protocol.ShownCheckout{Revision: "c2"}}); perr == nil {
		t.Fatal("Bob's answer was taken")
	}
	if q, err := svc.Question(t.Context(), id); err != nil || q.State != protocol.QuestionOpen || q.AnswerCheckout != "" {
		t.Fatalf("after Bob's answer with a carried checkout: %+v, %v; want the question open with nothing recorded", q, err)
	}
	raw := json.RawMessage(`{"question_id":"` + id + `","option_id":"merge","version":2,"shown_checkout":"c2"}`)
	if _, perr := owner.Call(t.Context(), protocol.MethodQuestionAnswer, raw); perr == nil || perr.Code != protocol.CodeInvalidParams {
		t.Fatalf("shown_checkout as a string = %v, want invalid params", perr)
	}
	if _, perr := answerVersioned(t, owner, protocol.QuestionAnswerParams{QuestionID: id, OptionID: "merge", Version: 2, ShownCheckout: &protocol.ShownCheckout{Revision: "c2"}}); perr != nil {
		t.Fatal(perr)
	}
	got := historyItem(t, e, id)
	observed, err := time.Parse(time.RFC3339Nano, got.AnswerCheckoutObservedAt)
	if got.AnswerCheckout != "c2" || err != nil || observed.Sub(newest).Abs() > time.Millisecond {
		t.Fatalf("of two equal kept readings recorded %+v, want c2 read at %v, the newer", got, newest)
	}
}

// The screen and the record agree: for a clean checkout at the pictures'
// commit, one moved to another commit, one with uncommitted changes, one
// moved with uncommitted changes and no reading, what Needs you lists
// (current_revision, current_dirty), carried back as the answer's
// shown_checkout, is what the answer records (answer_checkout, its dirty
// flag, answer_checkout_observed_at as the kept read's start,
// pictures_out_of_date), and the mail warns exactly when the pictures are
// out of date.
func TestTheListAndTheRecordAgree(t *testing.T) {
	e, svc := newQuestionEnv(t)
	owner := e.srv.Local(e.member.ID)
	rows := []struct {
		name     string
		seen     *gitengine.CheckoutObservation
		revision string
		dirty    bool
		marked   bool
		mail     string
	}{
		{name: "clean", seen: &gitengine.CheckoutObservation{Head: "c1", Clean: true}, revision: "c1"},
		{name: "moved", seen: &gitengine.CheckoutObservation{Head: "c2", Clean: true}, revision: "c2", marked: true,
			mail: "taken at c1, your checkout was at c2 when the server read it,"},
		{name: "uncommitted", seen: &gitengine.CheckoutObservation{Head: "c1"}, revision: "c1", dirty: true, marked: true,
			mail: "taken at c1, your checkout was at c1 with uncommitted changes when the server read it,"},
		{name: "moved plus uncommitted", seen: &gitengine.CheckoutObservation{Head: "c2"}, revision: "c2", dirty: true, marked: true,
			mail: "taken at c1, your checkout was at c2 with uncommitted changes when the server read it,"},
		{name: "no reading"},
	}
	ids := map[string]string{}
	for _, row := range rows {
		id := askPictures(t, e, svc, e.run, row.name, false)
		ids[row.name] = id
		e.seenAgo(e.run.ID, gitengine.CheckoutObservation{}, -1)
		if row.seen != nil {
			e.observe(*row.seen, nil, 0)
		}
		listed := listedQuestion(t, e, e.member.ID, id)
		if listed == nil || listed.CurrentRevision != row.revision || listed.CurrentDirty != row.dirty {
			t.Fatalf("%s: listed %+v, want current_revision %q, current_dirty %v", row.name, listed, row.revision, row.dirty)
		}
		carried := shown(gitengine.CheckoutObservation{Head: listed.CurrentRevision, Clean: !listed.CurrentDirty})
		if _, perr := answerVersioned(t, owner, protocol.QuestionAnswerParams{QuestionID: id, OptionID: "merge", Version: 2, ShownCheckout: carried}); perr != nil {
			t.Fatalf("%s: answer = %v", row.name, perr)
		}
		got := historyItem(t, e, id)
		if got.AnswerCheckout != row.revision || got.AnswerCheckoutDirty != row.dirty || got.PicturesOutOfDate != row.marked {
			t.Errorf("%s: carried %+v, recorded checkout %q dirty %v out of date %v; the list showed %q dirty %v and wants the mark %v",
				row.name, carried, got.AnswerCheckout, got.AnswerCheckoutDirty, got.PicturesOutOfDate, row.revision, row.dirty, row.marked)
		}
		kept, ok := e.lastSeen(e.run.ID)
		observed, err := time.Parse(time.RFC3339Nano, got.AnswerCheckoutObservedAt)
		if ok != (row.seen != nil) || ok && (err != nil || observed.Sub(kept.at).Abs() > time.Millisecond) || !ok && got.AnswerCheckoutObservedAt != "" {
			t.Errorf("%s: observed_at %q, want the kept read's start %v (kept %v)", row.name, got.AnswerCheckoutObservedAt, kept.at, ok)
		}
	}
	inbox, perr := svc.Inbox(t.Context(), e.run.ID, protocol.CoordInboxParams{})
	if perr != nil {
		t.Fatal(perr)
	}
	for _, row := range rows {
		j := slices.IndexFunc(inbox.Messages, func(m protocol.CoordMessage) bool { return strings.Contains(m.Body, ids[row.name]) })
		if j < 0 || row.mail != "" && !strings.Contains(inbox.Messages[j].Body, row.mail) ||
			row.mail == "" && strings.Contains(inbox.Messages[j].Body, "out of date") {
			t.Errorf("%s: mail %+v, want %q", row.name, inbox.Messages, row.mail)
		}
	}
}

// A Needs you list shows a question with pictures, and the checkout it
// read, only to the member who answers the session when the read ends.
func TestTheListShowsTheCheckoutOnlyToWhoAnswersAfterTheRead(t *testing.T) {
	for name, change := range map[string]func(e *testEnv, bob domain.MemberID){
		"control taken": func(e *testEnv, bob domain.MemberID) {
			if _, _, err := e.srv.cfg.Control.Acquire(string(e.run.ID), string(bob), "bob-tab", false); err != nil {
				t.Error(err)
			}
		},
		"handed over": func(e *testEnv, bob domain.MemberID) {
			if err := e.db.TransferRun(context.Background(), e.run.ID, bob); err != nil {
				t.Error(err)
			}
		},
	} {
		t.Run(name, func(t *testing.T) {
			e := newTestEnv(t, func(cfg *Config) { cfg.Control = control.New(control.Config{}) })
			svc := questionService(t, e)
			_, bob := addMember(t, e, "Bob", domain.RoleCollaborator, false)
			open := askPictures(t, e, svc, e.run, "open", false)
			late := askPictures(t, e, svc, e.run, "late", false)
			if _, _, err := e.db.CloseQuestion(t.Context(), store.QuestionClose{ID: late, To: protocol.QuestionDefaulted, Kind: "default", Answer: "wait", At: time.Now()}); err != nil {
				t.Fatal(err)
			}
			e.observe(gitengine.CheckoutObservation{Head: "c1", Clean: true}, nil, 0)
			if list := attentionResult(t, e, e.member.ID); !slices.ContainsFunc(list.Optional, func(it protocol.AttentionItem) bool {
				return it.Question != nil && it.Question.ID == open
			}) || len(list.Defaulted) != 1 {
				t.Fatalf("before the change the owner lists %+v, defaulted %+v; want both questions", list.Optional, list.Defaulted)
			}
			reads := e.observe(gitengine.CheckoutObservation{Head: "c2"}, nil, 0)
			o := e.srv.cfg.Git.(observingGit)
			o.during = func() { change(e, bob.ID) }
			e.srv.cfg.Git = o
			list := attentionResult(t, e, e.member.ID)
			if reads.Load() == 0 {
				t.Fatal("the list read no checkout")
			}
			for it := range list.All() {
				if it.Question != nil {
					t.Errorf("the owner lists %+v after Bob came to answer the session during the read, want no question", it.Question)
				}
			}
		})
	}
}

// A handoff to the member in control, under way while that member's list
// reads, never leaves the list judging a run's owner and controller from
// two moments: the member answers the session before and after, so the
// list shows them its question.
func TestTheListKeepsTheRecipientThroughAHandoff(t *testing.T) {
	e := newTestEnv(t, func(cfg *Config) { cfg.Control = control.New(control.Config{}) })
	svc := questionService(t, e)
	_, bob := addMember(t, e, "Bob", domain.RoleCollaborator, false)
	if _, _, err := e.srv.cfg.Control.Acquire(string(e.run.ID), string(bob.ID), "bob-tab", false); err != nil {
		t.Fatal(err)
	}
	asked := askPictures(t, e, svc, e.run, "k1", false)
	paused, release := make(chan struct{}), make(chan struct{})
	e.runs.mu.Lock()
	e.runs.onRevoke = func(domain.RunID) error {
		close(paused)
		<-release
		return nil
	}
	e.runs.mu.Unlock()
	handedOff := make(chan *protocol.Error, 1)
	reads := e.observe(gitengine.CheckoutObservation{Head: "c1", Clean: true}, nil, 0)
	o := e.srv.cfg.Git.(observingGit)
	o.during = func() {
		go func() {
			raw, _ := json.Marshal(protocol.RunHandoffParams{RunID: string(e.run.ID), ToMemberID: string(bob.ID)})
			_, perr := e.srv.Local(e.member.ID).Call(context.Background(), protocol.MethodRunHandoff, raw)
			handedOff <- perr
		}()
		<-paused
		time.AfterFunc(300*time.Millisecond, func() { close(release) })
	}
	e.srv.cfg.Git = o
	list := attentionResult(t, e, bob.ID)
	if perr := <-handedOff; perr != nil {
		t.Fatalf("handoff = %v", perr)
	}
	if reads.Load() == 0 {
		t.Fatal("the list read no checkout")
	}
	if !slices.ContainsFunc(list.Optional, func(it protocol.AttentionItem) bool { return it.Question != nil && it.Question.ID == asked }) {
		t.Fatalf("Bob's list during the handoff to him = %+v, want his question", list.Optional)
	}
}

// goneWorkspaces is a store whose workspaces read as deleted once gone is
// set.
type goneWorkspaces struct {
	store.Store
	gone *atomic.Bool
}

func (s goneWorkspaces) GetWorkspace(ctx context.Context, id domain.WorkspaceID) (*domain.Workspace, error) {
	if s.gone.Load() {
		return nil, store.ErrNotFound
	}
	return s.Store.GetWorkspace(ctx, id)
}

// A workspace deleted while a list reads drops that workspace's questions
// with pictures from the list instead of failing it.
func TestTheListDropsTheQuestionsOfAWorkspaceDeletedDuringTheRead(t *testing.T) {
	e, svc := newQuestionEnv(t)
	pictured := askPictures(t, e, svc, e.run, "pictured", false)
	plain := askOwner(t, svc, e.run.ID, "plain", protocol.CoordQuestionChoice{})
	gone := &atomic.Bool{}
	e.srv.cfg.Store = goneWorkspaces{Store: e.srv.cfg.Store, gone: gone}
	e.observe(gitengine.CheckoutObservation{Head: "c1", Clean: true}, nil, 0)
	o := e.srv.cfg.Git.(observingGit)
	o.during = func() { gone.Store(true) }
	e.srv.cfg.Git = o
	list := attentionResult(t, e, e.member.ID)
	has := func(id string) bool {
		return slices.ContainsFunc(list.Optional, func(it protocol.AttentionItem) bool { return it.Question != nil && it.Question.ID == id })
	}
	if has(pictured) || !has(plain) {
		t.Fatalf("list after its workspace went = %+v, want the plain question only", list.Optional)
	}
}

// A list whose session's control admission is held, as by an agent's
// option change, never holds the server's authorization lock while it
// waits: another session's answer finishes meanwhile, and the list still
// answers, showing the busy session's question with no checkout.
func TestABusySessionDoesNotHoldOtherAnswersBehindAList(t *testing.T) {
	e := newTestEnv(t, func(cfg *Config) { cfg.Control = control.New(control.Config{}) })
	svc := questionService(t, e)
	other := &domain.Run{WorkspaceID: e.ws.ID, MemberID: e.member.ID, Task: "task", Harness: "claude", Mode: domain.LaunchTUI, Status: domain.RunRunning}
	if err := e.db.CreateRun(t.Context(), other); err != nil {
		t.Fatal(err)
	}
	listed := askPictures(t, e, svc, e.run, "busy", false)
	held, release := make(chan struct{}), make(chan struct{})
	admitted := make(chan error, 1)
	e.observe(gitengine.CheckoutObservation{Head: "c1", Clean: true}, nil, 0)
	o := e.srv.cfg.Git.(observingGit)
	o.during = func() {
		go func() {
			admitted <- e.srv.cfg.Control.Admit(string(e.run.ID), func() error {
				close(held)
				<-release
				return nil
			})
		}()
		<-held
	}
	e.srv.cfg.Git = o
	type listing struct {
		result protocol.AttentionListResult
		perr   *protocol.Error
	}
	lists := make(chan listing, 1)
	go func() {
		raw, perr := e.srv.Local(e.member.ID).Call(context.Background(), protocol.MethodAttentionList, json.RawMessage(`{}`))
		l := listing{perr: perr}
		if perr == nil {
			if err := json.Unmarshal(raw, &l.result); err != nil {
				l.perr = &protocol.Error{Message: err.Error()}
			}
		}
		lists <- l
	}()
	<-held
	time.Sleep(200 * time.Millisecond)
	answer := askPictures(t, e, svc, other, "other", false)
	answered := make(chan *protocol.Error, 1)
	go func() {
		raw, _ := json.Marshal(protocol.QuestionAnswerParams{QuestionID: answer, OptionID: "merge", Version: 2})
		_, perr := e.srv.Local(e.member.ID).Call(context.Background(), protocol.MethodQuestionAnswer, raw)
		answered <- perr
	}()
	select {
	case perr := <-answered:
		if perr != nil {
			t.Errorf("the other session's answer = %v", perr)
		}
	case <-time.After(3 * time.Second):
		t.Error("the other session's answer waited behind the list while the busy session's admission was held")
	}
	var l listing
	select {
	case l = <-lists:
	case <-time.After(3 * time.Second):
		t.Error("the list waited for the busy session's admission")
	}
	close(release)
	if err := <-admitted; err != nil || t.Failed() {
		t.FailNow()
	}
	if l.perr != nil {
		t.Fatalf("the list = %v", l.perr)
	}
	i := slices.IndexFunc(l.result.Optional, func(it protocol.AttentionItem) bool { return it.Question != nil && it.Question.ID == listed })
	if i < 0 || l.result.Optional[i].Question.CurrentRevision != "" || l.result.Optional[i].Question.CurrentDirty {
		t.Fatalf("the list = %+v, want the busy session's question with no checkout", l.result.Optional)
	}
}

func TestBusyAnswerReleasesAuthorization(t *testing.T) {
	e := newTestEnv(t, func(cfg *Config) { cfg.Control = control.New(control.Config{}) })
	done := make(chan error, 1)
	err := e.srv.cfg.Control.Admit(string(e.run.ID), func() error {
		ctx, cancel := context.WithTimeout(t.Context(), 250*time.Millisecond)
		defer cancel()
		go func() {
			done <- e.srv.admitRecipient(ctx, e.member.ID, e.run.ID, protocol.MethodQuestionAnswer, func() error {
				return errors.New("answer admitted after cancellation")
			})
		}()
		<-ctx.Done()
		other, stop := context.WithTimeout(t.Context(), time.Second)
		defer stop()
		if err := e.srv.authorizationMu.LockContext(other); err != nil {
			t.Errorf("busy answer held authorization for other sessions: %v", err)
		} else {
			e.srv.authorizationMu.Unlock()
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := <-done; !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("answer waiting for admission = %v, want deadline exceeded", err)
	}
}
