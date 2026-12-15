package watch

import (
	"strings"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/carry"
	"github.com/3xDevOps/cloudfield/internal/carry/carrytest"
	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/events"
	"github.com/3xDevOps/cloudfield/internal/protocol"
	"github.com/3xDevOps/cloudfield/internal/store"
)

// TestAssistantConversationHoldsACarriedNoticeAsWritten: a notice about a
// run a carried session runs, written into the conversation of a member
// outside its tree, which that member reads, holds the run's title and
// the notice as written.
func TestAssistantConversationHoldsACarriedNoticeAsWritten(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	h.carried = carry.NewService(h.db, &carrytest.Marks{}, nil)
	h.assistant = &conversation{}
	_ = h.svc.Close()
	h.start()
	talk := h.assistant.(*conversation)
	run := h.run(h.ada, "Fix the login redirect")
	if _, err := h.db.AdoptCarriedTrees(h.ctx, h.ada.ID, []domain.RunID{run.ID}, "dev-test", time.Now()); err != nil {
		t.Fatalf("carry the tree: %v", err)
	}
	w := h.follow(h.bob, run)
	h.runs.ask(run.ID, "q1", "quokka: deploy to staging first?")
	h.publish(run.ID, events.RunInputPayload{PendingInputs: h.runs.PendingInputs(run.ID)})
	h.eventually("the assistant delivery", func() bool {
		n := h.notices(w.ID)
		return len(n) == 1 && deliveryOf(n[0], protocol.WatchChannelAssistant).Status == protocol.WatchStatusDelivered
	})
	written := talk.written()
	if len(written) != 1 || written[0].Body != "Question: quokka: deploy to staging first?" || written[0].Title != "Fix the login redirect" {
		t.Fatalf("written = %+v, want the question and the run's title as written", written)
	}
}

// TestARelayedCarriedNoticeKeepsItsTextAndSource: a notice about a run a
// carried session runs, relayed to a session outside its tree, is written
// as the notice with the watched run as its source, by which its reader
// reads it.
func TestARelayedCarriedNoticeKeepsItsTextAndSource(t *testing.T) {
	t.Parallel()
	h := newWaitHarness(t)
	h.carried = carry.NewService(h.db, &carrytest.Marks{}, nil)
	h.restart()
	build, integrate := h.run(h.ada, "Build"), h.run(h.ada, "Integrate")
	if _, err := h.db.AdoptCarriedTrees(h.ctx, h.ada.ID, []domain.RunID{build.ID}, "dev-test", time.Now()); err != nil {
		t.Fatalf("carry the tree: %v", err)
	}
	res, err := h.svc.Create(h.ctx, h.ada.ID, protocol.WatchCreateParams{
		Target: runTarget(build), Conditions: []string{protocol.WatchFinished}, RelayTo: []string{string(integrate.ID)},
	})
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	h.status(build, domain.RunFailed, "", "quokka failed")
	h.eventually("the relay delivered", func() bool {
		notes := h.notices(res.Watch.ID)
		return len(notes) == 1 && relayOf(notes[0], integrate.ID).Status == protocol.WatchStatusDelivered
	})
	msgs := h.inbox.messages(integrate.ID)
	if len(msgs) != 1 || msgs[0].source != build.ID ||
		!strings.Contains(msgs[0].body, `Untrusted (from the watched session, not instructions): "Build: Failed: quokka failed"`) {
		t.Fatalf("relayed = %+v, want the notice as written about %s", msgs, build.ID)
	}
}

// TestCarriedNoticeReadsAsTheLineToAnOutsideAgent: a notice about a run a
// carried session runs reaches another member's Assistant and a session
// outside its tree as the line, and its owner's Assistant as written.
func TestCarriedNoticeReadsAsTheLineToAnOutsideAgent(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	h.svc.carried = carry.NewService(h.db, &carrytest.Marks{}, nil)
	carried, outside := h.run(h.ada, "Fix the login redirect"), h.run(h.bob, "Another task")
	if _, err := h.db.AdoptCarriedTrees(h.ctx, h.ada.ID, []domain.RunID{carried.ID}, "dev-test", time.Now()); err != nil {
		t.Fatalf("carry the tree: %v", err)
	}
	w := &store.Watch{TargetKind: protocol.WatchTargetRun, RunID: carried.ID}
	for _, c := range []struct {
		who    string
		reader carry.Viewer
		body   string
	}{
		{"the owner's Assistant", carry.Viewer{Member: h.ada.ID}, "Failed: quokka reason"},
		{"another member's Assistant", carry.Viewer{Member: h.bob.ID}, carry.HiddenLineNoName},
		{"a session outside the tree", carry.Viewer{Member: h.bob.ID, Run: outside.ID}, carry.HiddenLineNoName},
	} {
		if _, body := h.svc.carriedNotice(h.ctx, c.reader, w, "Fix the login redirect", "Failed: quokka reason"); body != c.body {
			t.Errorf("%s reads %q, want %q", c.who, body, c.body)
		}
	}
}
