package children

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/protocol"
)

// A parent discards the kept checkout of its own attached subsession once
// that ended. Any other session's is refused with why: an open subsession's,
// one a handoff detached, one never started, and a session that is not its
// subsession.
func TestAParentDiscardsOnlyItsEndedSubsessionsCheckout(t *testing.T) {
	h := newHarness(t)
	h.enable(h.ada.ID, protocol.ChildSettingsParams{Enabled: on()})
	parent, other := h.run(h.ada.ID, domain.LaunchACP, "parent"), h.run(h.ada.ID, domain.LaunchACP, "other")
	child := domain.RunID(h.mustStart(parent.ID, protocol.ChildStartParams{Harness: "codex", Task: "review"}).RunID)
	call := func(from domain.RunID) error {
		_, err := h.svc.HandleAgent(h.ctx, from, "child.discard", json.RawMessage(`{"run_id":"`+string(child)+`"}`))
		return err
	}
	refused := func(from domain.RunID, want int, words string) {
		t.Helper()
		if err := call(from); code(err) != want || !strings.Contains(err.Error(), words) {
			t.Fatalf("discard from %s = %v, want %d with %q", from, err, want, words)
		}
		if len(h.runs.discarded) != 0 {
			t.Fatalf("a refused discard reached the scheduler: %v", h.runs.discarded)
		}
	}
	refused(parent.ID, protocol.CodeInvalidState, "never started")
	h.settle()
	refused(parent.ID, protocol.CodeInvalidState, "has not ended (running); end it first with aether-internal subsession cancel --run-id "+string(child))
	h.end(child, domain.RunCompleted, "")
	refused(other.ID, protocol.CodeNotFound, "is not a subsession of session "+string(other.ID))

	if err := call(parent.ID); err != nil {
		t.Fatal(err)
	}
	if want := []domain.RunID{parent.ID + " discards " + child}; !slices.Equal(h.runs.discarded, want) {
		t.Fatalf("the scheduler was asked %v, want %v", h.runs.discarded, want)
	}
	h.runs.discarded = nil
	if err := h.db.TransferRun(h.ctx, child, h.bob.ID); err != nil {
		t.Fatal(err)
	}
	refused(parent.ID, protocol.CodeDenied, "is detached from session")
}

// A session that may start subsessions may discard what they leave, and has
// no method that saves it.
func TestAParentCanDiscardButNotKeep(t *testing.T) {
	h := newHarness(t)
	parent := h.run(h.ada.ID, domain.LaunchACP, "parent")
	caps, err := h.svc.Capabilities(h.ctx, parent.ID)
	if err != nil || !slices.Contains(caps, "child.discard") || slices.Contains(caps, "child.keep") {
		t.Fatalf("capabilities = %v, %v; want child.discard and no child.keep", caps, err)
	}
	if _, err = h.svc.HandleAgent(h.ctx, parent.ID, "child.keep", json.RawMessage(`{"run_id":"run-b"}`)); code(err) != protocol.CodeMethodNotFound {
		t.Fatalf("child.keep = %v, want an unknown method", err)
	}
}

// keep has the server keep run's checkout of repository key.
func (h *harness) keep(run, key domain.RunID, reason string) {
	h.t.Helper()
	if err := h.db.SetRunCheckout(h.ctx, run, "/data/checkouts/"+string(run), "cloudfield/"+string(run)); err != nil {
		h.t.Fatal(err)
	}
	if err := h.db.SetPublishRefusal(h.ctx, domain.PublishRefusal{Run: run, Key: key, Workspace: h.ws.ID, Branch: "cloudfield/" + string(key),
		Outcome: domain.PublishCheckoutKept, Failure: reason, UpdatedAt: time.Now()}); err != nil {
		h.t.Fatal(err)
	}
}

// The parent hears once that the server keeps an ended subsession's
// checkout, with each repository's branch and exact reason and how to
// settle it, whether the row is new or stood when the server started. It
// is not told again as the hourly pass words the reason anew, only once a
// resumed subsession's checkout is kept again; and nobody is told of a
// detached subsession's, or by a parent that ended.
func TestAParentIsToldOnceOfAKeptCheckout(t *testing.T) {
	h := newHarness(t)
	h.enable(h.ada.ID, protocol.ChildSettingsParams{Enabled: on()})
	parent, over := h.run(h.ada.ID, domain.LaunchACP, "parent"), h.run(h.ada.ID, domain.LaunchACP, "over")
	start := func(parent domain.RunID, task string) domain.RunID {
		t.Helper()
		return domain.RunID(h.mustStart(parent, protocol.ChildStartParams{Harness: "codex", Task: task}).RunID)
	}
	kept, detached, orphan := start(parent.ID, "review"), start(parent.ID, "detached"), start(over.ID, "orphan")
	h.settle()
	for _, run := range []domain.RunID{kept, detached, orphan, over.ID} {
		h.end(run, domain.RunCompleted, "")
	}
	if err := h.db.TransferRun(h.ctx, detached, h.bob.ID); err != nil {
		t.Fatal(err)
	}
	told := func() (bodies []string) {
		for _, m := range h.mail.sent {
			if strings.Contains(m.body, "keeps the checkout") {
				if m.from != kept || m.to != parent.ID {
					t.Fatalf("a notice of a kept checkout went from %s to %s: %s", m.from, m.to, m.body)
				}
				bodies = append(bodies, m.body)
			}
		}
		return bodies
	}
	const reason = `it holds work a commit cannot carry: linked worktree "wt" has uncommitted files`
	h.keep(kept, kept, reason)
	h.keep(kept, kept+"-docs", "a stash")
	h.keep(detached, detached, reason)
	h.keep(orphan, orphan, reason)

	h.mail.fail = true
	h.settle()
	h.mail.fail = false
	stored := h.mail.stored
	h.settle()
	h.settle()
	bodies := told()
	if len(bodies) != 1 || h.mail.stored != stored+1 {
		t.Fatalf("the parent was told %d times, %d as a notice that starts no sandbox, want once: %q", len(bodies), h.mail.stored-stored, bodies)
	}
	want := "Cloudfield keeps the checkout of your subsession " + string(kept) + " (adversarial review), which ended: it holds work no branch has.\n" +
		"To delete the checkout with that work, which cannot be undone: aether-internal subsession discard --run-id " + string(kept) + "\n" +
		"If the work matters, leave it: Cloudfield keeps the checkout, and asks your session's owner about it once your session ends. They can resume the subsession to save the work.\n" +
		"Branch cloudfield/" + string(kept) + ", size not measured: " + reason + "\n" +
		"Branch cloudfield/" + string(kept) + "-docs, size not measured: a stash"
	if bodies[0] != want {
		t.Errorf("the notice reads\n%s\nwant\n%s", bodies[0], want)
	}

	h.keep(kept, kept, "the check did not finish in time")
	h.settle()
	if again := told(); len(again) != 1 {
		t.Fatalf("a new wording told the parent again: %q", again[1:])
	}
	if err := h.db.DeletePublishRefusal(h.ctx, kept, kept); err != nil {
		t.Fatal(err)
	}
	h.now = h.now.Add(time.Hour)
	h.end(kept, domain.RunCompleted, "")
	h.keep(kept, kept, reason)
	h.settle()
	if again := told(); len(again) != 2 {
		t.Fatalf("a checkout kept again told the parent %d times in all, want 2", len(again))
	} else if !strings.Contains(again[1], "-docs, size not measured: a stash") {
		t.Fatalf("the second notice leaves out the checkout still kept from before:\n%s", again[1])
	}
}
