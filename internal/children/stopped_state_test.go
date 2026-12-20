package children

import (
	"strings"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/protocol"
	"github.com/3xDevOps/cloudfield/internal/store"
)

// noticesFrom is the mail child sent its parent.
func (h *harness) noticesFrom(child string) []string {
	var told []string
	for _, m := range h.mail.sent {
		if m.from == domain.RunID(child) {
			told = append(told, m.body)
		}
	}
	return told
}

// A subsession whose VM was stopped reports nothing until it starts again:
// its parent is told once, with who can start it, and does not wait on it,
// though its success is refused until it ends it. Once a wake starts it,
// its parent waits on it again.
func TestParentIsToldOnceWhenASubsessionsVMWasStopped(t *testing.T) {
	h := newHarness(t)
	parent := h.run(h.ada.ID, domain.LaunchACP, "parent")
	h.runs.newCLI = map[domain.RunID]bool{parent.ID: true}
	child := h.mustStart(parent.ID, protocol.ChildStartParams{Harness: "codex", Purpose: "review", Task: "c"})
	h.settle()
	h.mail.db = h.db
	reason := domain.GuestStoppedReasonPrefix + "Cloudfield could not start a program in it since 2026-12-15 09:00 UTC."
	if _, err := h.db.UpdateRunStatus(h.ctx, domain.RunID(child.RunID), domain.RunNeedsAttention, reason, domain.ActivityNeedsYou, nil, nil); err != nil {
		t.Fatal(err)
	}
	if n, _, err := h.db.UnfinishedChildren(h.ctx, parent.ID, time.Time{}); err != nil || n != 0 {
		t.Fatalf("unfinished subsessions = %d, %v; want none: the subsession will not report", n, err)
	}
	if err := h.svc.ValidateReport(h.ctx, parent.ID, store.CoordOutcomeSuccess); err == nil || strings.Contains(err.Error(), "still working") {
		t.Fatalf("the parent's success beside a subsession whose VM was stopped = %v; want it refused, the subsession open but not working", err)
	}
	h.now = h.now.Add(2 * time.Minute)
	h.settle()
	h.settle()
	told := h.noticesFrom(child.RunID)
	if len(told) != 1 {
		t.Fatalf("notices = %q, want one", told)
	}
	for _, want := range []string{"review", "Cloudfield stopped the VM", "send --to " + child.RunID, "cloudfield resume " + child.RunID, "Its owner Ada, ", reason} {
		if !strings.Contains(told[0], want) {
			t.Fatalf("notice %q lacks %q", told[0], want)
		}
	}

	if _, err := h.db.UpdateRunStatus(h.ctx, domain.RunID(child.RunID), domain.RunRunning, "", domain.ActivityWorking, nil, nil); err != nil {
		t.Fatal(err)
	}
	if n, _, err := h.db.UnfinishedChildren(h.ctx, parent.ID, time.Time{}); err != nil || n != 1 {
		t.Fatalf("unfinished subsessions after the wake = %d, %v; want the working subsession", n, err)
	}
}

// A stop is read from the subsession's state, never from words in a reason:
// a working subsession whose reported summary starts like a stop's reason is
// still unfinished, and its parent is told nothing.
func TestASummaryThatReadsLikeAStopIsNoStop(t *testing.T) {
	for _, prefix := range []string{domain.AgentNotRunningReasonPrefix, domain.SandboxNotStartedReasonPrefix, domain.GuestStoppedReasonPrefix,
		domain.BehindTurnReasonPrefix, domain.WaitBrokenReasonPrefix, domain.DiskLimitReasonPrefix} {
		t.Run(prefix, func(t *testing.T) {
			h := newHarness(t)
			parent := h.run(h.ada.ID, domain.LaunchACP, "parent")
			h.runs.newCLI = map[domain.RunID]bool{parent.ID: true}
			child := h.mustStart(parent.ID, protocol.ChildStartParams{Harness: "codex", Purpose: "review", Task: "c"})
			h.settle()
			h.mail.db = h.db
			summary := prefix + "retrying on CI" + domain.InterruptOrWait
			if _, err := h.db.UpdateRunStatus(h.ctx, domain.RunID(child.RunID), domain.RunNeedsAttention, summary, domain.ActivityWaitingCI, nil, nil); err != nil {
				t.Fatal(err)
			}
			if n, _, err := h.db.UnfinishedChildren(h.ctx, parent.ID, time.Time{}); err != nil || n != 1 {
				t.Fatalf("unfinished subsessions = %d, %v; want the subsession waiting for CI", n, err)
			}
			h.now = h.now.Add(2 * time.Minute)
			h.settle()
			if told := h.noticesFrom(child.RunID); len(told) != 0 {
				t.Fatalf("notices = %q, want none", told)
			}
		})
	}
}

// A stop whose kind changes within one stopped spell tells the parent once
// more, with what starts the subsession now, and once per kind.
func TestAStopOfANewKindIsToldOnceMore(t *testing.T) {
	h := newHarness(t)
	parent := h.run(h.ada.ID, domain.LaunchACP, "parent")
	h.runs.newCLI = map[domain.RunID]bool{parent.ID: true}
	child := h.mustStart(parent.ID, protocol.ChildStartParams{Harness: "codex", Purpose: "review", Task: "c"})
	h.settle()
	h.mail.db = h.db
	set := func(reason string, activity domain.RunActivity) {
		t.Helper()
		if _, err := h.db.UpdateRunStatus(h.ctx, domain.RunID(child.RunID), domain.RunNeedsAttention, reason, activity, nil, nil); err != nil {
			t.Fatal(err)
		}
		h.now = h.now.Add(2 * time.Minute)
		h.settle()
	}
	disconnected := "enhanced session failed: open the agent conversation: no such file or directory"
	set(disconnected, domain.ActivityDisconnected)
	set(domain.GuestStoppedReasonPrefix+"Cloudfield could not start a program in it since 2026-12-15 09:00 UTC.", domain.ActivityNeedsYou)
	set(disconnected, domain.ActivityDisconnected)
	told := h.noticesFrom(child.RunID)
	if len(told) != 2 || !strings.Contains(told[0], "Retry Enhanced") || !strings.Contains(told[1], "Cloudfield stopped the VM") {
		t.Fatalf("notices = %q, want the disconnect, then the stopped VM, once each", told)
	}
}
