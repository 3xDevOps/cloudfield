package scheduler

import (
	"cmp"
	"context"
	"errors"
	"log/slog"
	"os"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/acphost"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/guest"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/runtime"
	"github.com/cloudfield-ai/cloudfield/internal/store"
	"github.com/cloudfield-ai/cloudfield/internal/store/storetest"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// helperReports has child report success: the store holds the report and
// its message to parent, which with handed the parent's inbox returned,
// and the scheduler has published the report's commit. It returns when
// the report was made.
func (e *testEnv) helperReports(t *testing.T, parent, child *domain.Run, key string, handed bool) time.Time {
	t.Helper()
	return e.helperReported(t, parent, child, key, handed, 0)
}

// helperReported is helperReports for a report made ago before now.
func (e *testEnv) helperReported(t *testing.T, parent, child *domain.Run, key string, handed bool, ago time.Duration) time.Time {
	t.Helper()
	ctx := t.Context()
	// A turn that ended with no report is asked for one: the report is
	// made once the scheduler has taken the turn of that reminder as ended.
	e.sched.mu.Lock()
	entry := e.sched.runs[child.ID]
	e.sched.mu.Unlock()
	waitFor(t, "the subsession's agent to be idle", func() bool { return !e.sched.agentAtWork(entry) })
	at := time.Now().UTC().Add(-ago)
	before := len(e.helperPublished())
	r := &store.CoordReport{WorkspaceID: e.ws.ID, RunID: child.ID, Outcome: store.CoordOutcomeSuccess, Summary: "done", IdempotencyKey: key, CreatedAt: at}
	if err := e.db.AppendCoordReport(ctx, r); err != nil {
		t.Fatal(err)
	}
	mail := &store.RunMessage{WorkspaceID: e.ws.ID, FromRun: child.ID, ToRun: parent.ID, Body: "done", CorrelationID: r.ID, IdempotencyKey: "mail-" + key}
	if err := e.db.AppendRunMessage(ctx, mail, 16); err != nil {
		t.Fatal(err)
	}
	if err := e.sched.FinishReported(ctx, child.ID, r.ID, domain.RunCompleted, at); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "the report's publish", func() bool { return len(e.helperPublished()) == before+1 })
	if handed {
		// The inbox returns an earlier batch again until it is acknowledged.
		_, token, _, err := e.db.DeliverRunMessages(ctx, parent.ID, "", 16)
		if err == nil {
			_, _, _, err = e.db.DeliverRunMessages(ctx, parent.ID, token, 16)
		}
		if err != nil {
			t.Fatal(err)
		}
		if delivery, err := e.db.ReportDelivery(ctx, child.ID, parent.ID); err != nil || delivery.HandedAt.IsZero() {
			t.Fatalf("delivery of report %s = %+v, %v; want handed over", key, delivery, err)
		}
	}
	return at
}

// keptTrees holds, by subsession, why the cleanup's last look left its
// tree: what the scheduler's debug line said.
type keptTrees struct {
	slog.Handler
	mu  sync.Mutex
	why map[string]string
}

func (k *keptTrees) Enabled(context.Context, slog.Level) bool { return true }

func (k *keptTrees) Handle(ctx context.Context, r slog.Record) error {
	if r.Message == helperKeptLog {
		var run string
		var why []string
		r.Attrs(func(a slog.Attr) bool {
			if a.Key == "run" {
				run = a.Value.String()
			} else {
				why = append(why, a.Key+"="+a.Value.String())
			}
			return true
		})
		k.mu.Lock()
		k.why[run] = strings.Join(why, " ")
		k.mu.Unlock()
	}
	if !k.Handler.Enabled(ctx, r.Level) {
		return nil
	}
	return k.Handler.Handle(ctx, r)
}

// keptLog reads the scheduler's log for every test of the package from
// its first use on: the tests that look for a cleanup run side by side.
// It writes the lines on itself, as a handler around the default one would
// be handed its own output again.
var keptLog = sync.OnceValue(func() *keptTrees {
	k := &keptTrees{Handler: slog.NewTextHandler(os.Stderr, nil), why: map[string]string{}}
	slog.SetDefault(slog.New(k))
	return k
})

// cleaned runs the cleanup's look at now and reports whether it removed
// child's tree: it waits for a cleanup that started to stop. A look starts
// no cleanup while another operation holds the lifecycle lock of the
// session or of the subsession, as the publish of a report does until the
// workspace's repository has its commit, so it waits for those first. It
// logs why a look left the tree.
func (e *testEnv) cleaned(t *testing.T, child domain.RunID, now time.Time) bool {
	t.Helper()
	entry := e.looked(t, child, now)
	// The look holds the lifecycle lock from before it returns until its
	// cleanup stops.
	entry.lifecycleMu.Lock()
	entry.lifecycleMu.Unlock() //nolint:staticcheck // SA2001: waits for the cleanup
	slot := e.slot(t, child)
	if slot.State != store.HelperRemoved {
		kept := keptLog()
		kept.mu.Lock()
		t.Logf("the look at %s left the tree of %s in state %s: %s", now.Format(time.RFC3339), child, slot.State, cmp.Or(kept.why[string(child)], "no debug line"))
		kept.mu.Unlock()
	}
	return slot.State == store.HelperRemoved
}

// looked runs the cleanup's look at now, once nothing a look waits a poll
// for holds child, and returns child's record: a cleanup that started
// holds its lifecycle lock until it stops.
func (e *testEnv) looked(t *testing.T, child domain.RunID, now time.Time) *supervised {
	t.Helper()
	kept := keptLog()
	e.sched.mu.Lock()
	entry := e.sched.runs[child]
	var host *supervised
	if entry != nil && entry.helper != nil {
		host = e.sched.runs[entry.helper.host]
	}
	e.sched.mu.Unlock()
	if entry == nil || host == nil {
		t.Fatalf("subsession %s is no longer open beside its session", child)
	}
	// The look leaves a subsession whose agent is at work, as it reads
	// until the scheduler has taken its turn as ended.
	waitFor(t, "the subsession's agent to be idle", func() bool { return !e.sched.agentAtWork(entry) })
	host.lifecycleMu.Lock()
	host.lifecycleMu.Unlock() //nolint:staticcheck // SA2001: waits for the operation
	entry.lifecycleMu.Lock()
	entry.lifecycleMu.Unlock() //nolint:staticcheck // SA2001: waits for the operation
	kept.mu.Lock()
	delete(kept.why, string(child))
	kept.mu.Unlock()
	e.sched.cleanHelpers(t.Context(), now)
	return entry
}

// A subsession beside its session keeps its tree for 15 minutes after its
// parent's agent was handed its report. Then its work is published, its
// tree removed and its place given back, and it stays open with no
// sandbox while its session runs on.
func TestASubsessionsTreeIsRemovedOnceItsReportWasRead(t *testing.T) {
	t.Parallel()
	e, _, vms, parent, child := withHelper(t)
	vms.guest.mu.Lock()
	vms.guest.parked = guest.Parked{Head: "0a1b2c3"}
	vms.guest.mu.Unlock()
	// The report is 20 minutes old when the parent's inbox returns it: the
	// 15 minutes count from then.
	e.helperReported(t, parent, child, "first", true, 20*time.Minute)
	before := len(vms.guest.made())
	if row, err := e.db.GetRun(t.Context(), child.ID); err != nil || row.HarnessSessionID == "" {
		t.Fatalf("the subsession records the conversation %q before the cleanup, %v; want one", row.HarnessSessionID, err)
	}

	if e.cleaned(t, child.ID, time.Now().UTC().Add(14*time.Minute)) || len(vms.guest.made()) != before {
		t.Fatalf("a look 14 minutes after the report was handed over: guest calls %v, want none", vms.guest.made()[before:])
	}
	if !e.cleaned(t, child.ID, time.Now().UTC().Add(16*time.Minute)) {
		t.Fatalf("slot after the time = %+v, want removed", e.slot(t, child.ID))
	}
	tree := string(child.ID)
	want := []string{"quiesce", "park " + tree, "thaw", "quiesce", "park " + tree, "copy", "remove"}
	if got := vms.guest.made()[before:]; !slices.Equal(got, want) {
		t.Fatalf("guest calls of the cleanup = %v, want %v", got, want)
	}
	published := tree + " from " + string(parent.ID) + " at 0a1b2c3"
	if got := e.helperPublished(); !slices.Equal(got, []string{published, published, published}) {
		t.Fatalf("published = %v, want the report's, the check's and the removal's", got)
	}
	got, err := e.db.GetRun(t.Context(), child.ID)
	if err != nil || got.Status.Terminal() || got.SandboxReleasedAt == nil {
		t.Fatalf("subsession after the cleanup = %+v, %v; want open with no sandbox", got, err)
	}
	// The agent kept its conversation in the helper's home, which went
	// with the helper.
	if got.HarnessSessionID != "" {
		t.Fatalf("the subsession records the conversation %q after the cleanup, want none", got.HarnessSessionID)
	}
	if state := e.sched.Sandbox(child.ID); state.State != protocol.SandboxNone {
		t.Fatalf("sandbox of the subsession = %+v, want none", state)
	}
	// The removal is a release of a run with no sandbox of its own: it
	// keeps no captured work.
	if _, captured, err := e.db.ReleasedTree(t.Context(), child.ID); err != nil || captured {
		t.Fatalf("release receipt of the subsession = %v, %v; want none", captured, err)
	}
	e.sched.mu.Lock()
	host, entry := e.sched.runs[parent.ID], e.sched.runs[child.ID]
	shares, open, own := host.sharesVMLocked(), host.status.Live() && !host.endingLocked(), entry.helper == nil && entry.end == nil
	e.sched.mu.Unlock()
	if shares || !open || !own {
		t.Fatalf("after the cleanup: session shares its VM %v, runs on %v, subsession a session of its own with no end %v", shares, open, own)
	}
}

// A report nobody was handed keeps the tree for an hour.
func TestASubsessionsTreeIsRemovedAnHourAfterAReportNobodyRead(t *testing.T) {
	t.Parallel()
	e, _, vms, parent, child := withHelper(t)
	vms.guest.mu.Lock()
	vms.guest.parked = guest.Parked{Head: "0a1b2c3"}
	vms.guest.mu.Unlock()
	at := e.helperReports(t, parent, child, "first", false)
	if e.cleaned(t, child.ID, at.Add(59*time.Minute)) {
		t.Fatal("the tree was removed before the hour")
	}
	if !e.cleaned(t, child.ID, time.Now().UTC().Add(61*time.Minute)) {
		t.Fatalf("slot after the hour = %+v, want removed", e.slot(t, child.ID))
	}
}

// A subsession that was sent a message since its report, or that works
// again, has a new instruction: its tree stays.
func TestASubsessionWithANewInstructionKeepsItsTree(t *testing.T) {
	t.Parallel()
	for _, how := range []string{"mail", "prompt"} {
		t.Run(how, func(t *testing.T) {
			t.Parallel()
			e, _, vms, parent, child := withHelper(t)
			vms.guest.mu.Lock()
			vms.guest.parked = guest.Parked{Head: "0a1b2c3"}
			vms.guest.mu.Unlock()
			e.helperReports(t, parent, child, "first", true)
			if how == "mail" {
				mail := &store.RunMessage{WorkspaceID: e.ws.ID, FromRun: parent.ID, ToRun: child.ID, Body: "one more", IdempotencyKey: "more"}
				if err := e.db.AppendRunMessage(t.Context(), mail, 16); err != nil {
					t.Fatal(err)
				}
			} else {
				if _, err := e.sched.Inject(t.Context(), child.ID, e.member.ID, domain.AgentPrompt{Text: "one more"}, false, nil); err != nil {
					t.Fatal(err)
				}
				waitItems(t, e.sched, child.ID, "the turn after the report", turnEnded("end_turn", 2))
			}
			before := len(vms.guest.made())
			if e.cleaned(t, child.ID, time.Now().UTC().Add(2*time.Hour)) || len(vms.guest.made()) != before {
				t.Fatalf("guest calls after a new instruction = %v, want none", vms.guest.made()[before:])
			}
		})
	}
}

// A cleanup publishes before it records the release, which takes time. A
// subsession whose report its parent's inbox returned meanwhile, that was
// sent a message or that was given a prompt is judged again and keeps its
// tree: no release is recorded and its agent is not stopped.
func TestACleanupLeavesASubsessionUsedWhileItsWorkWasPublished(t *testing.T) {
	t.Parallel()
	for how, want := range map[string]string{
		"read":   "its report is not old enough or a message followed it",
		"mail":   "its report is not old enough or a message followed it",
		"prompt": "it was used while its work was published",
	} {
		t.Run(how, func(t *testing.T) {
			t.Parallel()
			e, _, vms, parent, child := withHelper(t)
			tree := string(child.ID)
			vms.guest.mu.Lock()
			vms.guest.parked = guest.Parked{Head: "0a1b2c3"}
			vms.guest.mu.Unlock()
			// Nobody read the report for an hour.
			e.helperReported(t, parent, child, "first", false, 61*time.Minute)
			entered, letGo := make(chan struct{}), make(chan struct{})
			var once sync.Once
			e.git.mu.Lock()
			e.git.onHelperPublish = func(domain.RunID, domain.RunID) {
				once.Do(func() { close(entered) })
				<-letGo
			}
			e.git.mu.Unlock()
			before := len(vms.guest.made())

			entry := e.looked(t, child.ID, time.Now().UTC().Add(time.Minute))
			select {
			case <-entered:
			case <-time.After(30 * time.Second):
				close(letGo)
				t.Fatal("the look started no cleanup of a report an hour old")
			}
			switch how {
			case "read":
				_, token, _, err := e.db.DeliverRunMessages(t.Context(), parent.ID, "", 16)
				if err == nil {
					_, _, _, err = e.db.DeliverRunMessages(t.Context(), parent.ID, token, 16)
				}
				if err != nil {
					t.Fatal(err)
				}
			case "mail":
				mail := &store.RunMessage{WorkspaceID: e.ws.ID, FromRun: parent.ID, ToRun: child.ID, Body: "one more", IdempotencyKey: "more"}
				if err := e.db.AppendRunMessage(t.Context(), mail, 16); err != nil {
					t.Fatal(err)
				}
			case "prompt":
				if _, err := e.sched.Inject(t.Context(), child.ID, e.member.ID, domain.AgentPrompt{Text: "one more"}, false, nil); err != nil {
					t.Fatal(err)
				}
			}
			close(letGo)
			entry.lifecycleMu.Lock()
			entry.lifecycleMu.Unlock() //nolint:staticcheck // SA2001: waits for the cleanup

			e.sched.mu.Lock()
			left := entry.end == nil && !entry.finalizing && !entry.gone
			e.sched.mu.Unlock()
			if slot := e.slot(t, child.ID); !left || slot.State != store.HelperPlaced {
				t.Fatalf("after the cleanup's publish: subsession as it was %v, slot %+v; want as it was and placed", left, slot)
			}
			if got, want := vms.guest.made()[before:], []string{"quiesce", "park " + tree, "thaw"}; !slices.Equal(got, want) {
				t.Fatalf("guest calls of the cleanup = %v, want %v and no removal", got, want)
			}
			kept := keptLog()
			var why string
			waitFor(t, "the cleanup to log why it kept the tree", func() bool {
				kept.mu.Lock()
				defer kept.mu.Unlock()
				why = kept.why[string(child.ID)]
				return why != ""
			})
			if !strings.Contains(why, want) {
				t.Fatalf("the cleanup said %q, want %q", why, want)
			}
			if how == "prompt" {
				waitItems(t, e.sched, child.ID, "the turn of the prompt", turnEnded("end_turn", 2))
			}
		})
	}
}

// A fetch asks whether a subsession runs beside its session while a
// cleanup removes its tree: it is told the subsession is ending until the
// cleanup is done, and from then on that it is not beside its session.
// The answers are the same whichever lock the scheduler reads its record
// under, so the race detector is this test's witness: the release is held
// after its last read of the store, just before it writes the record,
// while the fetch asks on.
func TestAFetchThatCrossesACleanupIsToldTheSubsessionHasNoPlace(t *testing.T) {
	t.Parallel()
	e, _, vms, parent, child := withHelper(t)
	vms.guest.mu.Lock()
	vms.guest.parked = guest.Parked{Head: "0a1b2c3"}
	vms.guest.mu.Unlock()
	e.helperReported(t, parent, child, "first", true, 20*time.Minute)
	// The publish before the removal waits, with the place ending.
	entered, letGo := make(chan struct{}), make(chan struct{})
	var once sync.Once
	e.git.mu.Lock()
	e.git.onHelperPublish = func(domain.RunID, domain.RunID) {
		if slot, err := e.cfg.HelperSlots.GetHelperSlot(context.Background(), child.ID); err == nil && slot.State == store.HelperEnding {
			once.Do(func() { close(entered) })
			<-letGo
		}
	}
	var asked atomic.Int32
	e.git.onDiscard = func(domain.RunID) {
		for from, until := asked.Load(), time.Now().Add(2*time.Second); asked.Load() < from+20 && time.Now().Before(until); {
			time.Sleep(time.Millisecond)
		}
		// Reading the count told this goroutine what the fetch had done:
		// the fetch asks again, unseen from here, before the write.
		time.Sleep(20 * time.Millisecond)
	}
	e.git.mu.Unlock()
	e.looked(t, child.ID, time.Now().UTC().Add(16*time.Minute))
	select {
	case <-entered:
	case <-time.After(30 * time.Second):
		close(letGo)
		t.Fatal("the look started no cleanup of a report handed over 16 minutes before")
	}
	answer := make(chan error, 1)
	go func() {
		for {
			beside, err := e.sched.PublishHelper(t.Context(), child.ID)
			asked.Add(1)
			if !beside || !errors.Is(err, errHelperTaken) {
				if beside {
					err = errors.Join(errors.New("it was answered as one beside its session"), err)
				}
				answer <- err
				return
			}
		}
	}()
	waitFor(t, "the fetch to ask while the cleanup runs", func() bool { return asked.Load() > 100 })
	close(letGo)
	select {
	case err := <-answer:
		if err != nil {
			t.Fatalf("the fetch across the cleanup was answered %v, want that it is not beside its session", err)
		}
	case <-time.After(30 * time.Second):
		t.Fatal("the fetch was not answered that the subsession is not beside its session")
	}
}

// No commit can be started in a helper whose environment the VM's record
// does not hold, so a cleanup could leave its files behind: none starts,
// and the look says why.
func TestNoCleanupStartsForAHelperWhoseEnvironmentIsNotKept(t *testing.T) {
	t.Parallel()
	e, _, vms, parent, child := withHelper(t)
	vms.guest.mu.Lock()
	vms.guest.parked = guest.Parked{Head: "0a1b2c3"}
	vms.guest.mu.Unlock()
	e.helperReports(t, parent, child, "first", true)
	e.sched.mu.Lock()
	id := e.sched.runs[child.ID].containerID
	e.sched.mu.Unlock()
	if err := vms.ForgetHelper(id); err != nil {
		t.Fatal(err)
	}
	before := len(vms.guest.made())

	if e.cleaned(t, child.ID, time.Now().UTC().Add(16*time.Minute)) || len(vms.guest.made()) != before {
		t.Fatalf("guest calls for a helper with no kept environment = %v, want none", vms.guest.made()[before:])
	}
	kept := keptLog()
	kept.mu.Lock()
	why := kept.why[string(child.ID)]
	kept.mu.Unlock()
	if !strings.Contains(why, "holds no environment") {
		t.Fatalf("the look said %q, want that the VM's record holds no environment for the helper", why)
	}
}

// A cleanup whose park the guest refuses leaves the subsession as it was,
// running, and is not tried again for an hour.
func TestACleanupThatCannotPublishLeavesTheSubsessionRunning(t *testing.T) {
	t.Parallel()
	e, _, vms, parent, child := withHelper(t)
	tree := string(child.ID)
	vms.guest.mu.Lock()
	vms.guest.parked = guest.Parked{Head: "0a1b2c3"}
	vms.guest.mu.Unlock()
	e.helperReports(t, parent, child, "first", true)
	vms.guest.mu.Lock()
	refuse := true
	vms.guest.fail = func(call string, _ int) error {
		if refuse && call == "park "+tree {
			return status.Error(codes.FailedPrecondition, "park tree: the tree holds 1 commits its branch does not")
		}
		return nil
	}
	vms.guest.mu.Unlock()
	before := len(vms.guest.made())
	due := time.Now().UTC().Add(16 * time.Minute)

	if e.cleaned(t, child.ID, due) {
		t.Fatal("the tree was removed though its park was refused")
	}
	if got, want := vms.guest.made()[before:], []string{"quiesce", "park " + tree, "thaw"}; !slices.Equal(got, want) {
		t.Fatalf("guest calls of the refused cleanup = %v, want %v", got, want)
	}
	e.sched.mu.Lock()
	entry := e.sched.runs[child.ID]
	left := entry.end == nil && !entry.finalizing && !entry.gone
	e.sched.mu.Unlock()
	if slot := e.slot(t, child.ID); !left || slot.State != store.HelperPlaced {
		t.Fatalf("after the refused cleanup: subsession as it was %v, slot %+v; want as it was and placed", left, slot)
	}
	if _, err := e.sched.Inject(t.Context(), child.ID, e.member.ID, domain.AgentPrompt{Text: "still there?"}, false, nil); err != nil {
		t.Fatalf("a prompt after the refused cleanup: %v", err)
	}
	waitItems(t, e.sched, child.ID, "the turn after the refused cleanup", turnEnded("end_turn", 2))

	vms.guest.mu.Lock()
	refuse = false
	vms.guest.mu.Unlock()
	e.helperReports(t, parent, child, "second", true)
	before = len(vms.guest.made())
	if e.cleaned(t, child.ID, due.Add(30*time.Minute)) || len(vms.guest.made()) != before {
		t.Fatalf("a look within the hour: guest calls %v, want none", vms.guest.made()[before:])
	}
	if !e.cleaned(t, child.ID, time.Now().UTC().Add(2*time.Hour)) {
		t.Fatalf("slot after the hour = %+v, want removed", e.slot(t, child.ID))
	}
}

// Nothing of the helper is removed until the commit its park left is
// published: a publish that fails holds the cleanup, with the helper held
// still, and the next try goes on.
func TestACleanupRemovesNothingBeforeItsParkedCommitIsPublished(t *testing.T) {
	t.Parallel()
	e, _, vms, parent, child := withHelper(t)
	tree := string(child.ID)
	vms.guest.mu.Lock()
	vms.guest.parked = guest.Parked{Head: "0a1b2c3"}
	vms.guest.mu.Unlock()
	e.helperReports(t, parent, child, "first", true)
	// The check before the release publishes; the publish before the
	// removal fails.
	vms.guest.mu.Lock()
	quiesces := 0
	vms.guest.fail = func(call string, _ int) error {
		if call == "quiesce" {
			if quiesces++; quiesces == 2 {
				e.git.mu.Lock()
				e.git.helperPublishErr = errors.New("git: the workspace's repository refused the push")
				e.git.mu.Unlock()
			}
		}
		return nil
	}
	vms.guest.mu.Unlock()
	before := len(vms.guest.made())

	if e.cleaned(t, child.ID, time.Now().UTC().Add(16*time.Minute)) {
		t.Fatal("the tree was removed though its commit was not published")
	}
	if got, want := vms.guest.made()[before:], []string{"quiesce", "park " + tree, "thaw", "quiesce", "park " + tree}; !slices.Equal(got, want) {
		t.Fatalf("guest calls up to the failed publish = %v, want %v", got, want)
	}
	if slot := e.slot(t, child.ID); slot.State != store.HelperEnding || slot.LeftBehind {
		t.Fatalf("slot after the failed publish = %+v, want ending with nothing left behind", slot)
	}
	// The next try publishes the parked commit before it removes anything.
	var publishes atomic.Int32
	var removedFirst atomic.Bool
	e.git.mu.Lock()
	e.git.helperPublishErr = nil
	e.git.onHelperPublish = func(domain.RunID, domain.RunID) {
		publishes.Add(1)
		if slices.Contains(vms.guest.made()[before:], "remove") {
			removedFirst.Store(true)
		}
	}
	e.git.mu.Unlock()
	if end := e.endAgain(t, child.ID); end != nil {
		t.Fatalf("the cleanup's next try left %+v, want it done", end)
	}
	published := tree + " from " + string(parent.ID) + " at 0a1b2c3"
	if got := e.helperPublished(); publishes.Load() != 1 || removedFirst.Load() || !slices.Equal(got, []string{published, published, published}) {
		t.Fatalf("the next try published %d times, after the removal %v; published = %v, want once before the removal, after the report's and the check's", publishes.Load(), removedFirst.Load(), got)
	}
	if slot := e.slot(t, child.ID); slot.State != store.HelperRemoved || slot.LeftBehind {
		t.Fatalf("slot after the next try = %+v, want removed with nothing left behind", slot)
	}
	if made := vms.guest.made()[before:]; slices.Contains(made, "park-discard "+tree) {
		t.Fatalf("guest calls of the cleanup = %v, want no park that leaves work behind", made)
	}
	if got, err := e.db.GetRun(t.Context(), child.ID); err != nil || got.Status.Terminal() {
		t.Fatalf("subsession after the cleanup = %+v, %v; want open", got, err)
	}
}

// cleanedHelper is withHelper, with both sessions Isolated as the rule
// that places a subsession asks, once the subsession reported, its
// parent's agent read the report and the cleanup removed its tree.
func cleanedHelper(t *testing.T) (e *testEnv, rt *acpRuntime, vms *fakeHelperVMs, parent, child *domain.Run) {
	t.Helper()
	vms = &fakeHelperVMs{guest: &fakeHelperGuest{}, mains: map[runtime.ID]runtime.ExecSpec{}}
	e, rt = newACPEnv(t, func(cfg *Config) {
		cfg.Helpers, cfg.PlaceHelpers, cfg.HelperRoom = vms, true, 4
		cfg.HelperSlots = cfg.Store.(storetest.Unscoped).DB
		cfg.Egress = fakeEgress{}
	})
	vms.rt = rt.fakeRuntime
	isolated := domain.LaunchOptions{Permission: domain.PermissionIsolated}
	parent, err := e.sched.LaunchWithOptions(t.Context(), e.ws.ID, e.member.ID, e.member.ID, "lead the work", "fake", domain.LaunchACP, isolated)
	if err != nil {
		t.Fatal(err)
	}
	e.opened(t, parent.ID)
	isolated.HelperHost = parent.ID
	if child, err = e.sched.LaunchWithOptions(t.Context(), e.ws.ID, e.member.ID, e.member.ID, "say pong", "fake", domain.LaunchACP, isolated); err != nil {
		t.Fatal(err)
	}
	e.opened(t, child.ID)
	waitItems(t, e.sched, child.ID, "the subsession's turn", turnEnded("end_turn", 1))
	vms.guest.mu.Lock()
	vms.guest.parked = guest.Parked{Head: "0a1b2c3"}
	vms.guest.mu.Unlock()
	e.helperReports(t, parent, child, "first", true)
	if !e.cleaned(t, child.ID, time.Now().UTC().Add(16*time.Minute)) {
		t.Fatalf("slot after the time = %+v, want removed", e.slot(t, child.ID))
	}
	return e, rt, vms, parent, child
}

// A message to a subsession whose tree was removed is held, and the
// sender's start gives the subsession a sandbox of its own through the
// ordinary start, with a new conversation: nothing is asked of its
// session's guest, its place stays removed and its session shares its VM
// with nobody.
func TestACleanedSubsessionsNextMessageStartsItInASandboxOfItsOwn(t *testing.T) {
	t.Parallel()
	e, rt, vms, parent, child := cleanedHelper(t)
	before, anew := len(vms.guest.made()), startedAnew(rt)

	outcome, err := e.sched.Inject(t.Context(), child.ID, e.member.ID, domain.AgentPrompt{Text: "one more"}, false, nil)
	if err != nil || outcome != acphost.OutcomeQueued {
		t.Fatalf("a message after the cleanup = %q, %v; want it held for the next sandbox", outcome, err)
	}
	if err = e.sched.WakeRun(t.Context(), child.ID, e.member.ID); err != nil {
		t.Fatalf("the start a message asks for after the cleanup: %v", err)
	}
	waitFor(t, "the subsession's own sandbox", func() bool { return e.rt.byName(string(child.ID)) != nil })
	waitFor(t, "the subsession to have a sandbox again", func() bool { return e.sched.Sandbox(child.ID).State != protocol.SandboxNone })
	waitFor(t, "the agent to start a new conversation", func() bool { return startedAnew(rt) == anew+1 })
	e.sched.mu.Lock()
	host, entry := e.sched.runs[parent.ID], e.sched.runs[child.ID]
	shares, helper := host.sharesVMLocked(), entry.helper != nil
	e.sched.mu.Unlock()
	if shares || helper || len(vms.guest.made()) != before {
		t.Fatalf("after the new start: session shares its VM %v, subsession a helper %v, guest calls %v; want a session of its own and none", shares, helper, vms.guest.made()[before:])
	}
	if slot := e.slot(t, child.ID); slot.State != store.HelperRemoved {
		t.Fatalf("slot after the new start = %+v, want removed", slot)
	}
}

// A cleaned subsession whose session has ended stays open, and its next
// message gives it a sandbox of its own.
func TestACleanedSubsessionWhoseSessionEndedStartsInASandboxOfItsOwn(t *testing.T) {
	t.Parallel()
	e, _, vms, parent, child := cleanedHelper(t)
	if err := e.sched.Kill(t.Context(), parent.ID, e.member.ID); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "the session to end", func() bool {
		got, err := e.db.GetRun(t.Context(), parent.ID)
		return err == nil && got.Status.Terminal()
	})
	if got, err := e.db.GetRun(t.Context(), child.ID); err != nil || got.Status.Terminal() {
		t.Fatalf("subsession after its session ended = %+v, %v; want open", got, err)
	}
	before := len(vms.guest.made())

	if err := e.sched.WakeRun(t.Context(), child.ID, e.member.ID); err != nil {
		t.Fatalf("the start a message asks for after the session ended: %v", err)
	}
	waitFor(t, "the subsession's own sandbox", func() bool { return e.rt.byName(string(child.ID)) != nil })
	waitFor(t, "the subsession to have a sandbox again", func() bool { return e.sched.Sandbox(child.ID).State != protocol.SandboxNone })
	e.sched.mu.Lock()
	helper := e.sched.runs[child.ID].helper != nil
	e.sched.mu.Unlock()
	if helper || len(vms.guest.made()) != before {
		t.Fatalf("after the new start: still a helper %v, guest calls %v; want a session of its own and none", helper, vms.guest.made()[before:])
	}
	if slot := e.slot(t, child.ID); slot.State != store.HelperRemoved {
		t.Fatalf("slot after the new start = %+v, want removed", slot)
	}
}

// A parent's fetch asks the scheduler to publish a subsession beside its
// session. One whose tree was removed has no place: the scheduler answers
// that it is not beside its session and asks the guest for nothing, so the
// fetch reads the branch the cleanup published.
func TestACleanedSubsessionIsNotPublishedFromItsSessionsVM(t *testing.T) {
	t.Parallel()
	e, _, vms, _, child := cleanedHelper(t)
	before, published := len(vms.guest.made()), len(e.helperPublished())
	beside, err := e.sched.PublishHelper(t.Context(), child.ID)
	if beside || err != nil {
		t.Fatalf("publish of a cleaned subsession = beside %v, %v; want not beside", beside, err)
	}
	if got := vms.guest.made()[before:]; len(got) != 0 || len(e.helperPublished()) != published {
		t.Fatalf("guest calls %v and %d publishes, want none", got, len(e.helperPublished())-published)
	}
}

// A server that starts takes up a subsession whose tree was removed as an
// open session with no sandbox and no place beside a session: its next
// start gives it a sandbox of its own.
func TestARestartKeepsACleanedSubsessionOpen(t *testing.T) {
	t.Parallel()
	e, _, vms, parent, child := cleanedHelper(t)
	if err := e.sched.Close(); err != nil {
		t.Fatal(err)
	}
	next := e.startNextACP(t)
	waitFor(t, "the subsession to be taken up", func() bool {
		next.mu.Lock()
		defer next.mu.Unlock()
		entry := next.runs[child.ID]
		return entry != nil && entry.gone && entry.helper == nil && next.runs[parent.ID] != nil
	})
	if got, err := e.db.GetRun(t.Context(), child.ID); err != nil || got.Status.Terminal() {
		t.Fatalf("subsession after the restart = %+v, %v; want open", got, err)
	}
	before := len(vms.guest.made())
	if err := next.WakeRun(t.Context(), child.ID, e.member.ID); err != nil {
		t.Fatalf("the start a message asks for after the restart: %v", err)
	}
	waitFor(t, "the subsession's own sandbox", func() bool { return e.rt.byName(string(child.ID)) != nil })
	if slot := e.slot(t, child.ID); slot.State != store.HelperRemoved || len(vms.guest.made()) != before {
		t.Fatalf("after the new start: slot %+v, guest calls %v; want removed and none", slot, vms.guest.made()[before:])
	}
}

// A server that stops while a cleanup waits to publish goes on with it
// when it starts: the tree is removed once its commit is published, and
// the subsession stays open.
func TestARestartGoesOnWithACleanupItsPublishHeld(t *testing.T) {
	t.Parallel()
	e, _, vms, parent, child := withHelper(t)
	tree := string(child.ID)
	vms.guest.mu.Lock()
	vms.guest.parked = guest.Parked{Head: "0a1b2c3"}
	vms.guest.mu.Unlock()
	e.helperReports(t, parent, child, "first", true)
	vms.guest.mu.Lock()
	quiesces := 0
	vms.guest.fail = func(call string, _ int) error {
		if call == "quiesce" {
			if quiesces++; quiesces == 2 {
				e.git.mu.Lock()
				e.git.helperPublishErr = errors.New("git: the workspace's repository refused the push")
				e.git.mu.Unlock()
			}
		}
		return nil
	}
	vms.guest.mu.Unlock()
	if e.cleaned(t, child.ID, time.Now().UTC().Add(16*time.Minute)) {
		t.Fatal("the tree was removed though its commit was not published")
	}
	if err := e.sched.Close(); err != nil {
		t.Fatal(err)
	}
	before := len(vms.guest.made())
	// The next server's try publishes the parked commit before it removes
	// anything.
	var publishes atomic.Int32
	var removedFirst atomic.Bool
	e.git.mu.Lock()
	e.git.helperPublishErr = nil
	e.git.onHelperPublish = func(domain.RunID, domain.RunID) {
		publishes.Add(1)
		if slices.Contains(vms.guest.made()[before:], "remove") {
			removedFirst.Store(true)
		}
	}
	e.git.mu.Unlock()

	next := e.startNextACP(t)
	// The cleanup waits for the time its last try set: it is made due.
	var entry *supervised
	waitFor(t, "the cleanup to be taken up", func() bool {
		next.mu.Lock()
		defer next.mu.Unlock()
		entry = next.runs[child.ID]
		return entry != nil && entry.end != nil && entry.endDone == nil
	})
	next.updateEnd(entry, func(i *endIntent) { i.RetryAt = time.Time{} })
	next.mu.Lock()
	done := next.goEndLocked(entry)
	next.mu.Unlock()
	<-done
	if slot := e.slot(t, child.ID); slot.State != store.HelperRemoved {
		t.Fatalf("slot after the next server's try = %+v, want removed", slot)
	}
	published := tree + " from " + string(parent.ID) + " at 0a1b2c3"
	if got := e.helperPublished(); publishes.Load() == 0 || removedFirst.Load() || got[len(got)-1] != published {
		t.Fatalf("the next server's try published %d times, after the removal %v; published = %v, want the parked commit before the removal", publishes.Load(), removedFirst.Load(), got)
	}
	next.mu.Lock()
	left := next.runs[child.ID] == entry && entry.gone && entry.end == nil && entry.helper == nil
	next.mu.Unlock()
	if !left {
		t.Fatal("the subsession is not left open with no sandbox and no place beside its session")
	}
	if made := vms.guest.made()[before:]; slices.Contains(made, "park-discard "+tree) || !slices.Contains(made, "remove") {
		t.Fatalf("guest calls after the restart = %v, want a removal and no park that leaves work behind", made)
	}
	if slot := e.slot(t, child.ID); slot.LeftBehind {
		t.Fatalf("slot after the cleanup = %+v, want nothing left behind", slot)
	}
	if got, err := e.db.GetRun(t.Context(), child.ID); err != nil || got.Status.Terminal() || got.SandboxReleasedAt == nil {
		t.Fatalf("subsession after the restart = %+v, %v; want open with no sandbox", got, err)
	}
}
