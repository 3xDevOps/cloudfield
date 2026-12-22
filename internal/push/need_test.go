package push

import (
	"strings"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/protocol"
	"github.com/3xDevOps/cloudfield/internal/store"
)

func TestNeedOf(t *testing.T) {
	t.Parallel()
	parked := func(activity domain.RunActivity, reason string, edit ...func(*domain.Run)) *domain.Run {
		run := &domain.Run{Mode: domain.LaunchTUI, Status: domain.RunNeedsAttention, Activity: activity, Reason: reason}
		for _, e := range edit {
			e(run)
		}
		return run
	}
	enhanced := func(r *domain.Run) { r.Mode, r.ACP = domain.LaunchACP, true }
	background := func(r *domain.Run) { r.Mode = domain.LaunchHeadless }
	unseen := func(r *domain.Run) { r.OutcomeUnseen = true }
	child := func(r *domain.Run) { r.ParentRunID = "run-parent" }
	review := func(state domain.RunReview) func(*domain.Run) { return func(r *domain.Run) { r.Review = state } }
	question := []domain.RunInputRequest{{ID: "q1", SessionID: "s1", Kind: "question"}}
	permission := []domain.RunInputRequest{{ID: "q1", SessionID: "s1", Kind: "question"}, {ID: "p1", SessionID: "s1", Kind: "permission"}}
	waiting, needsYou := domain.ActivityWaiting, domain.ActivityNeedsYou
	failedStatus := func(r *domain.Run) { r.Status = domain.RunFailed }
	unopened := func(r *domain.Run) { r.FinishUnopened = true }
	archived := func(r *domain.Run) { at := time.Now(); r.ArchivedAt = &at }
	carriedOnly := domain.CarriedOnlyReasonPrefix + " It cannot right now: a repository uses Git LFS. Fix that, or start a new session."
	carriedChild := domain.CarriedParentReasonPrefix + " and it cannot right now: a repository uses Git LFS. Fix that, or start a new session."

	const terminalFailed = "Cloudfield could not handle this session's terminal: title not handled"

	for _, tc := range []struct {
		name   string
		run    *domain.Run
		inputs []domain.RunInputRequest
		paused bool
		want   string
	}{
		{name: "working", run: &domain.Run{Mode: domain.LaunchTUI, Status: domain.RunRunning, Activity: domain.ActivityWorking}},
		{name: "permission before question", run: parked(needsYou, "turn ended without a report", enhanced), inputs: permission, want: "Permission requested"},
		{name: "terminal permission", run: &domain.Run{Mode: domain.LaunchTUI, Status: domain.RunRunning, Activity: needsYou}, inputs: permission, want: "Permission: answer in the terminal"},
		{name: "enhanced question while working", run: &domain.Run{Mode: domain.LaunchACP, ACP: true, Status: domain.RunRunning, Activity: needsYou}, inputs: question, want: "Question from the agent"},
		{name: "terminal question", run: parked(needsYou, "turn ended without a report"), inputs: question, want: "Question: answer in the terminal"},
		{name: "background question", run: parked(waiting, "turn ended without a report", background), inputs: question},
		{name: "background turn failed", run: parked(domain.ActivityFailed, "enhanced turn failed: overloaded", background, unseen), want: "Turn failed: overloaded"},
		{name: "waiting", run: parked(waiting, "turn ended without a report")},
		{name: "legacy idle", run: parked(domain.ActivityIdle, "agent idle")},
		{name: "agent not running", run: parked(waiting, "agent not running: the agent exited with code 1"), want: "Agent not running: the agent exited with code 1"},
		{name: "a summary that reads like a stopped agent", run: parked(domain.ActivityWaitingCI, "agent not running: retrying on CI", enhanced)},
		{name: "a summary that reads like a stall", run: parked(domain.ActivityAnswered, "Stalled: the merge queue. Interrupt the turn, or wait for it.", enhanced)},
		{name: "a summary that reads like a stopped VM", run: parked(domain.ActivityWaitingAgents, "VM stopped: waiting on the rebuild", enhanced)},
		{name: "a summary that reads like a failed start", run: parked(domain.ActivityWaitingTools, "sandbox did not start: retrying", enhanced)},
		{name: "sandbox did not start", run: parked(needsYou, "sandbox did not start: fake runtime: no room to start"), want: "Sandbox did not start: fake runtime: no room to start"},
		{name: "terminal failed", run: parked(needsYou, terminalFailed), want: terminalFailed},
		{name: "terminal failed with a permission open", run: parked(needsYou, terminalFailed), inputs: permission, want: terminalFailed},
		{name: "terminal failed with a question open", run: parked(needsYou, terminalFailed), inputs: question, want: terminalFailed},
		{name: "enhanced turn ended", run: parked(waiting, "turn ended without a report", enhanced)},
		{name: "stalled", run: parked(waiting, "stalled: no output for 10m0s", enhanced)},
		{name: "stale wait", run: parked(waiting, "no update for 30m", enhanced)},
		{name: "turn interrupted", run: parked(needsYou, "turn interrupted", enhanced), want: "Turn interrupted, send a message to continue"},
		{name: "turn stopped short", run: parked(needsYou, "turn ended: max_tokens", enhanced), want: "Turn ended (max_tokens), send a message to continue"},
		{name: "a reason that holds the old in-band warning", run: parked(needsYou, "turn interrupted; Codex dismissed questions that could not be recorded for you to see: no space left on device", enhanced),
			want: "Waiting for your reply"},
		{name: "turn cancelled", run: parked(waiting, "turn cancelled", enhanced)},
		{name: "turn failed", run: parked(domain.ActivityFailed, "enhanced turn failed: overloaded", enhanced, unseen), want: "Turn failed: overloaded"},
		{name: "agent failed", run: parked(domain.ActivityFailed, "agent failed", unseen), want: "Agent failed"},
		{name: "failure seen", run: parked(domain.ActivityFailed, "agent failed")},
		{name: "usage limit", run: parked(needsYou, "Usage limit reached on Ada's account; no fallback has usage left"), want: "Usage limit reached on Ada's account; no fallback has usage left"},
		{name: "carried session cannot start", run: parked(needsYou, domain.SandboxNotStartedReasonPrefix+carriedOnly), want: "Sandbox did not start: " + carriedOnly},
		{name: "carried subsession refused at wake", run: parked(needsYou, domain.SandboxNotStartedReasonPrefix+carriedChild), want: "Sandbox did not start: " + carriedChild},
		{name: "carried subsession refused at launch", run: parked(domain.ActivityFailed, "provisioning: "+carriedChild, failedStatus, unopened), want: carriedChild},
		{name: "carried subsession refused at launch, opened", run: parked(domain.ActivityFailed, "provisioning: "+carriedChild, failedStatus)},
		{name: "carried subsession refused at launch, archived", run: parked(domain.ActivityFailed, "provisioning: "+carriedChild, failedStatus, unopened, archived)},
		{name: "other launch failure", run: parked(domain.ActivityFailed, "provisioning: create checkout: exit status 128", failedStatus, unseen), want: "Failed, review the result"},
		{name: "paused", run: parked(needsYou, "blocked: need the staging API key"), paused: true},
		{name: "reported waiting", run: parked(domain.ActivityWaitingAgents, "waiting on 3 workers", enhanced)},
		{name: "waiting for CI", run: parked(domain.ActivityWaitingCI, "CI on PR 12", enhanced)},
		{name: "a message behind a turn, stored by an earlier release", run: parked(needsYou, "wait broken: a message has waited since 2026-11-29 03:12 UTC behind a turn that shows no progress: interrupt the turn, or wait for it", enhanced), want: "Stalled: a message has waited since 2026-11-29 03:12 UTC behind a turn that shows no progress: interrupt the turn, or wait for it"},
		{name: "a message behind a turn", run: parked(needsYou, "Stalled: a message has waited since 2026-11-29 03:12 UTC behind a turn that shows no progress. Interrupt the turn, or wait for it.", enhanced), want: "Stalled: a message has waited since 2026-11-29 03:12 UTC behind a turn that shows no progress. Interrupt the turn, or wait for it."},
		{name: "ready and not queued", run: parked(needsYou, "wait broken: a pull request this session waits on can merge and is not queued: merge or queue it", enhanced), want: "Stalled: a pull request this session waits on can merge and is not queued: merge or queue it"},
		{name: "wait broken", run: parked(needsYou, "wait broken: pr:o/r#12:checks resolved, but the agent was not woken", enhanced), want: "Wait broken, send a message to continue: pr:o/r#12:checks resolved, but the agent was not woken"},
		{name: "waiting for a process", run: parked(domain.ActivityWaitingTools, "release build", enhanced)},
		{name: "answered", run: parked(domain.ActivityAnswered, "explained the retry policy", enhanced)},
		{name: "waiting on a tool", run: &domain.Run{Mode: domain.LaunchACP, ACP: true, Status: domain.RunRunning, Activity: domain.ActivityWaitingTools}},
		{name: "blocked", run: parked(needsYou, "blocked: need the staging API key", background), want: "Blocked: need the staging API key"},
		{name: "needs input", run: parked(needsYou, "needs input: which region?", enhanced), want: "which region?"},
		{name: "enhanced failure", run: parked(domain.ActivityDisconnected, "enhanced session failed: not logged in", background), want: "Enhanced could not start: not logged in"},
		{name: "conversation not restored", run: parked(domain.ActivityDisconnected, "enhanced session failed: open the agent conversation: restore conversation c1: Session not found", enhanced), want: "Conversation not restored: restore conversation c1: Session not found"},
		{name: "adapter exited", run: parked(domain.ActivityDisconnected, "enhanced session ended: exit code 1", enhanced), want: "Agent disconnected: exit code 1"},
		{name: "reported success", run: parked(domain.ActivityFinished, "agent reported success", unseen, review(domain.ReviewReady)), want: "Finished: review the result"},
		{name: "reported success seen, still to review", run: parked(domain.ActivityFinished, "agent reported success", review(domain.ReviewReady)), want: "Finished: review the result"},
		{name: "reported success for later", run: parked(domain.ActivityFinished, "agent reported success", unseen, review(domain.ReviewLater))},
		{name: "subsession success", run: parked(domain.ActivityFinished, "agent reported success", unseen, review(domain.ReviewReady), child)},
		{name: "subsession failure", run: parked(domain.ActivityFailed, "agent reported failure", enhanced, unseen, child)},
		{name: "subsession ended failed", run: &domain.Run{Mode: domain.LaunchTUI, Status: domain.RunFailed, OutcomeUnseen: true, ParentRunID: "run-parent"}},
		{name: "subsession completed", run: &domain.Run{Mode: domain.LaunchHeadless, Status: domain.RunCompleted, OutcomeUnseen: true, Review: domain.ReviewReady, ParentRunID: "run-parent"}},
		{name: "subsession question", run: parked(needsYou, "turn ended without a report", enhanced, child), inputs: question, want: "Question from the agent"},
		{name: "subsession blocked", run: parked(needsYou, "blocked: need the staging API key", child), want: "Blocked: need the staging API key"},
		{name: "detached subsession failure", run: parked(domain.ActivityFailed, "agent reported failure", enhanced, unseen, child, func(r *domain.Run) { r.Detached = true }), want: "Agent reported failure, review the result"},
		{name: "reported success paused", run: parked(domain.ActivityFinished, "agent reported success", review(domain.ReviewReady)), paused: true},
		{name: "reported success disconnected", run: parked(domain.ActivityDisconnected, "enhanced session ended: exit code 1", review(domain.ReviewReady)), want: "Agent disconnected: exit code 1"},
		{name: "reported failure", run: parked(domain.ActivityFailed, "agent reported failure", enhanced, unseen), want: "Agent reported failure, review the result"},
		{name: "finished before reviews", run: parked(domain.ActivityFinished, "agent reported success", unseen)},
		{name: "background success", run: &domain.Run{Mode: domain.LaunchHeadless, Status: domain.RunCompleted, OutcomeUnseen: true, Review: domain.ReviewReady}, want: "Finished: review the result"},
		{name: "background success accepted", run: &domain.Run{Mode: domain.LaunchHeadless, Status: domain.RunCompleted, OutcomeUnseen: true, Review: domain.ReviewAccepted}},
		{name: "finished without a report", run: &domain.Run{Mode: domain.LaunchHeadless, Status: domain.RunCompleted, OutcomeUnseen: true}},
		{name: "failed", run: &domain.Run{Mode: domain.LaunchTUI, Status: domain.RunFailed, OutcomeUnseen: true}, want: "Failed, review the result"},
		{name: "finished and seen", run: &domain.Run{Mode: domain.LaunchTUI, Status: domain.RunCompleted}},
		{name: "closed by a member", run: &domain.Run{Mode: domain.LaunchTUI, Status: domain.RunAbandoned}},
	} {
		got := needOf(tc.run, tc.inputs, tc.paused)
		switch {
		case got == nil && tc.want != "":
			t.Errorf("%s: no need, want %q", tc.name, tc.want)
		case got != nil && got.body != tc.want:
			t.Errorf("%s: body = %q, want %q", tc.name, got.body, tc.want)
		}
	}
}

// A subsession refused at launch waits on its owner as a refused wake does,
// so every level pushes both at once.
func TestCarriedRefusalsArePushedAtOnceAtEveryLevel(t *testing.T) {
	t.Parallel()
	refusal := domain.CarriedParentReasonPrefix + " and it cannot right now: a repository uses Git LFS. Fix that, or start a new session."
	runs := map[string]*domain.Run{
		"refused at wake":   {Mode: domain.LaunchACP, ACP: true, Status: domain.RunNeedsAttention, Activity: domain.ActivityNeedsYou, Reason: domain.SandboxNotStartedReasonPrefix + refusal, ParentRunID: "run-parent"},
		"refused at launch": {Mode: domain.LaunchACP, ACP: true, Status: domain.RunFailed, Activity: domain.ActivityFailed, Reason: "provisioning: " + refusal, ParentRunID: "run-parent", FinishUnopened: true},
	}
	now := time.Date(2026, 12, 15, 12, 0, 0, 0, time.UTC)
	for _, level := range []string{protocol.NotifyBlockers, protocol.NotifyBatched, protocol.NotifyAll} {
		for name, run := range runs {
			n := needOf(run, nil, false)
			if n == nil {
				t.Fatalf("%s: no need", name)
			}
			n.key = "mem-ada|" + n.key
			if got := RouteOf(store.NotifyPrefs{Level: level}, needKind(run, n), now); got != RouteNow {
				t.Errorf("%s at %s = %v, want pushed at once", name, level, got)
			}
		}
	}
}

// The key is what makes a standing state announce once and a new one
// announce again: opening the run bumps status_seq and keeps the key, a
// later transition into the same state does not.
func TestNeedKeyFollowsTheStandingState(t *testing.T) {
	t.Parallel()
	at := time.Date(2026, 10, 16, 6, 0, 0, 0, time.UTC)
	later := at.Add(time.Minute)
	blocked := &domain.Run{Mode: domain.LaunchTUI, Status: domain.RunNeedsAttention, Activity: domain.ActivityNeedsYou,
		Reason: "blocked: need a key", StatusSeq: 4, StatusChangedAt: &at}
	opened := *blocked
	opened.StatusSeq, opened.FinishUnopened = 5, false
	again := *blocked
	again.StatusSeq, again.StatusChangedAt = 7, &later
	asked := *blocked
	asked.Reason, asked.StatusSeq = "needs input: which key?", 6
	first := []domain.RunInputRequest{{ID: "q1", SessionID: "s1", Kind: "question"}}
	second := []domain.RunInputRequest{{ID: "q2", SessionID: "s1", Kind: "question"}}

	same := needOf(blocked, nil, false).key
	for name, other := range map[string]*need{
		"blocked again after working": needOf(&again, nil, false),
		"a question":                  needOf(&asked, nil, false),
		"a native question":           needOf(blocked, first, false),
	} {
		if other.key == same {
			t.Errorf("%s has the key of the first block, %q", name, same)
		}
	}
	if repeat := needOf(&opened, nil, false).key; repeat != same {
		t.Errorf("opening the block changed its key from %q to %q", same, repeat)
	}
	if needOf(blocked, first, false).key == needOf(blocked, second, false).key {
		t.Error("two different questions share a key")
	}

	finished := *blocked
	finished.Activity, finished.Reason, finished.OutcomeUnseen, finished.Review = domain.ActivityFinished, "agent reported success", true, domain.ReviewReady
	failed := finished
	failed.Activity, failed.Reason, failed.Review = domain.ActivityFailed, "agent reported failure", ""
	for _, tc := range []struct {
		run  *domain.Run
		want string
	}{{blocked, urgencyHigh}, {&failed, urgencyHigh}, {&finished, urgencyNormal}} {
		if got := needOf(tc.run, nil, false).urgency; got != tc.want {
			t.Errorf("%s: urgency = %q, want %q", tc.run.Activity, got, tc.want)
		}
	}
	if key := needOf(&finished, nil, false).key; !strings.HasPrefix(key, "finished:") {
		t.Errorf("a success ready for review has key %q, want a finished: key, never a need's", key)
	}
}

// TestAHeldStartIsAsOldAsItsFirstHold: each start of a session held for
// its owner is a need of its own, waiting since the first hold, as the
// session's status time on the wire reads; once the session started, its
// status time is its age again.
func TestAHeldStartIsAsOldAsItsFirstHold(t *testing.T) {
	t.Parallel()
	held := time.Date(2026, 10, 16, 6, 0, 0, 0, time.UTC)
	later := held.Add(10 * time.Minute)
	first := &domain.Run{Mode: domain.LaunchACP, ACP: true, Status: domain.RunNeedsAttention, Activity: domain.ActivityNeedsYou,
		Reason: domain.SandboxNotStartedReasonPrefix + carriedOnlyLFS, StatusChangedAt: &held, HeldForOwnerAt: &held}
	again := *first
	again.StatusChangedAt = &later
	a, b := needOf(first, nil, false), needOf(&again, nil, false)
	if a.key == b.key {
		t.Errorf("both holds have key %q, want one need each", a.key)
	}
	if !a.since.Equal(held) || !b.since.Equal(held) {
		t.Errorf("the holds wait since %s and %s, want the first hold, %s", a.since, b.since, held)
	}
	if got := protocol.RunFromDomain(&again).StatusChangedAt; got == nil || *got != held.Format(time.RFC3339) {
		t.Errorf("status_changed_at = %v, want the first hold, %s", got, held.Format(time.RFC3339))
	}
	started := again
	startedAt := later.Add(time.Minute)
	stopped := startedAt.Add(time.Minute)
	started.StartedAt, started.StatusChangedAt = &startedAt, &stopped
	if since := needOf(&started, nil, false).since; !since.Equal(stopped) {
		t.Errorf("a session started after its hold waits since %s, want its status time, %s", since, stopped)
	}
}

func TestRunTitle(t *testing.T) {
	t.Parallel()
	long := strings.Repeat("word ", 40)
	for name, tc := range map[string]struct {
		run  domain.Run
		want string
	}{
		"title":           {domain.Run{Title: " Fix the login redirect ", Task: "do it"}, "Fix the login redirect"},
		"first line":      {domain.Run{Task: "\n  fix the auth bug\nand add a test"}, "fix the auth bug"},
		"neither":         {domain.Run{}, "Untitled session"},
		"long is clipped": {domain.Run{Task: long}, strings.TrimRight(long[:fallbackTitleRunes], " ") + "…"},
	} {
		if got := RunTitle(&tc.run); got != tc.want {
			t.Errorf("%s: runTitle = %q, want %q", name, got, tc.want)
		}
	}
}

// A session that stopped and waits for its owner to start it again needs
// them at once; only an ended session's unseen failure is a failed result.
func TestAStoppedSessionIsANeedAndAnEndedFailureIsFailed(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		run  *domain.Run
		want string
	}{
		{&domain.Run{Mode: domain.LaunchTUI, Status: domain.RunNeedsAttention, Activity: domain.ActivityWaiting, Reason: "agent not running: the agent exited with code 1"}, KindNeed},
		{&domain.Run{Mode: domain.LaunchTUI, Status: domain.RunNeedsAttention, Activity: domain.ActivityNeedsYou, Reason: "sandbox did not start: fake runtime: no room to start"}, KindNeed},
		{&domain.Run{Mode: domain.LaunchACP, ACP: true, Status: domain.RunNeedsAttention, Activity: domain.ActivityNeedsYou, Reason: "VM stopped: its disk is full"}, KindNeed},
		{&domain.Run{Mode: domain.LaunchTUI, Status: domain.RunFailed, OutcomeUnseen: true}, KindFailed},
	} {
		n := needOf(tc.run, nil, false)
		if n == nil {
			t.Fatalf("%q: no need", tc.run.Reason)
		}
		n.key = "member-1|" + n.key
		if got := needKind(tc.run, n); got != tc.want {
			t.Errorf("%s %q: kind %q, want %q", tc.run.Status, tc.run.Reason, got, tc.want)
		}
	}
}
