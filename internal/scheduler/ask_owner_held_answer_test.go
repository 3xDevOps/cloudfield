package scheduler

import (
	"context"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/coord"
	"github.com/cloudfield-ai/cloudfield/internal/coordtransport"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/overlap"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/store"
)

type noOverlaps struct{}

func (noOverlaps) Overlaps(context.Context) ([]overlap.Entry, error) { return nil, nil }

// heldAnswers holds the answer path: CloseQuestion, which writes both a
// person's answer and a deadline's default, waits for release. The sweep's
// DueQuestions reads ahead of the clock by ahead.
type heldAnswers struct {
	store.QuestionStore
	entered chan struct{}
	release chan struct{}
	ahead   atomic.Int64
}

func (h *heldAnswers) CloseQuestion(ctx context.Context, c store.QuestionClose) (*store.Question, *store.RunMessage, error) {
	select {
	case h.entered <- struct{}{}:
	default:
	}
	<-h.release
	return h.QuestionStore.CloseQuestion(ctx, c)
}

func (h *heldAnswers) DueQuestions(ctx context.Context, now time.Time, limit int) ([]*store.Question, error) {
	return h.QuestionStore.DueQuestions(ctx, now.Add(time.Duration(h.ahead.Load())), limit)
}

// The liaison's "four frozen leads": leads that asked their owner sat
// frozen while answers could not be written. Here an Enhanced lead on the
// mock agent asks its owner through its coordination socket, as
// `cloudfield-internal ask --owner` does, while a person's answer to its
// earlier question is held inside the store's CloseQuestion: each ask must
// return a question id in under a second, the lead's next prompt must run
// to its end with the answer still held, and once the store moves again
// the deadline must take the default and mail it to the lead.
func TestAskOwnerReturnsWhileTheAnswerPathIsHeld(t *testing.T) {
	// Run alone in this process so parallel tests don't consume the one-second budget.
	e, _ := newACPEnv(t, withServerBinary(fakeServerBinary(t, "#!/bin/sh\necho cloudfield\n")))
	ctx := t.Context()
	// Unix socket paths must stay short.
	dir, err := os.MkdirTemp("", "aq-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	answers := &heldAnswers{QuestionStore: e.db, entered: make(chan struct{}, 1), release: make(chan struct{})}
	release := sync.OnceFunc(func() { close(answers.release) })
	svc, err := coord.New(coord.Config{Dir: filepath.Join(dir, "coord"), Store: e.db, Mail: e.db, Bus: e.bus, Peers: noOverlaps{},
		Questions: answers, MailWakes: e.sched.MailWakes, QuestionSweep: 20 * time.Millisecond})
	if err != nil {
		t.Fatal(err)
	}
	if err = svc.Start(ctx); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = svc.Close() })
	// Before Close, which waits for the handlers the hold blocks.
	t.Cleanup(release)
	e.sched.UseCoordination(svc, filepath.Join(dir, "bin"))

	run, err := e.sched.Launch(ctx, e.ws.ID, e.member.ID, e.member.ID, "say pong", "claude", domain.LaunchACP)
	if err != nil {
		t.Fatal(err)
	}
	waitItems(t, e.sched, run.ID, "the task's turn", turnEnded("end_turn", 1))
	conn, err := net.Dial("unix", filepath.Join(dir, "coord", string(run.ID), coordtransport.SocketName))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	client := protocol.NewClient(conn)
	// CloseQuestion is held until release, so every ask runs while it is.
	ask := func(key, body string) protocol.CoordAskResult {
		t.Helper()
		out := make(chan error, 1)
		started := time.Now()
		var asked protocol.CoordAskResult
		go func() {
			out <- client.Call(protocol.MethodCoordAsk, protocol.CoordAskParams{To: protocol.CoordAskOwner, Body: body, IdempotencyKey: key,
				CoordQuestionChoice: protocol.CoordQuestionChoice{
					Options: []protocol.CoordQuestionOption{{ID: "wait", Label: "Wait for the review"}, {ID: "merge", Label: "Merge now"}},
					Default: "wait", DeadlineMinutes: protocol.CoordMinQuestionDeadline,
				}}, &asked)
		}()
		select {
		case callErr := <-out:
			if took := time.Since(started); callErr != nil || took > time.Second || !strings.HasPrefix(asked.QuestionID, "q-") {
				t.Fatalf("ask --owner %s = %+v, %v after %v; want a q- id in under a second", key, asked, callErr, took)
			}
			return asked
		case <-time.After(time.Second):
			t.Fatalf("ask --owner %s did not return within a second", key)
		}
		return protocol.CoordAskResult{}
	}

	first := ask("ask-1", "Merge #12 before its review finishes?")
	answered := make(chan error, 1)
	go func() {
		_, answerErr := svc.AnswerQuestion(context.WithoutCancel(ctx), store.QuestionAnswer{ID: first.QuestionID, OptionID: "merge", By: e.member.ID, ByName: e.member.DisplayName})
		answered <- answerErr
	}()
	select {
	case <-answers.entered:
	case <-time.After(waitTimeout):
		t.Fatal("the person's answer never reached the store")
	}
	second := ask("ask-2", "Tag v1.2 after the merge?")
	if second.QuestionID == first.QuestionID {
		t.Fatalf("second question filed as the first, %s", first.QuestionID)
	}

	if _, err = e.sched.Inject(ctx, run.ID, e.member.ID, domain.AgentPrompt{Text: "second"}, false, nil); err != nil {
		t.Fatal(err)
	}
	waitItems(t, e.sched, run.ID, "the lead's next turn", turnEnded("end_turn", 2))
	select {
	case err = <-answered:
		t.Fatalf("the held answer finished (%v) before the lead's next turn ended; the test shows nothing", err)
	default:
	}

	release()
	if err = <-answered; err != nil {
		t.Fatalf("held answer: %v", err)
	}
	answers.ahead.Store(int64(protocol.CoordMinQuestionDeadline*time.Minute + time.Second))
	waitFor(t, "the deadline to take the default", func() bool {
		q, readErr := e.db.QuestionByID(ctx, second.QuestionID)
		return readErr == nil && q.State == protocol.QuestionDefaulted && q.Answer == "wait"
	})
	mail, err := e.db.ListRunMessages(ctx, store.RunMessageFilter{WorkspaceID: e.ws.ID, CorrelationID: second.QuestionID})
	if err != nil {
		t.Fatal(err)
	}
	want := "Nobody answered your question " + second.QuestionID + ` ("Tag v1.2 after the merge?") by its deadline, so your default stands: Wait for the review (wait).`
	if len(mail.Items) != 1 || mail.Items[0].ToRun != run.ID || mail.Items[0].Kind != store.RunMessageKindReply || mail.Items[0].Body != want {
		t.Fatalf("default mail = %+v; want one reply to %s: %q", mail.Items, run.ID, want)
	}
}
