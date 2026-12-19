package scheduler

import (
	"context"
	"errors"
	"maps"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/acphost"
	"github.com/3xDevOps/cloudfield/internal/agentstatus"
	"github.com/3xDevOps/cloudfield/internal/disk"
	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/events"
	"github.com/3xDevOps/cloudfield/internal/protocol"
	"github.com/3xDevOps/cloudfield/internal/runtime"
	"github.com/3xDevOps/cloudfield/internal/store"
)

const gib = int64(1 << 30)

// diskSizes is what each session's sandbox takes, as the test sets it,
// read as a Docker server's gauge reads it.
type diskSizes struct {
	mu    sync.Mutex
	sizes map[domain.RunID]runtime.DiskParts
}

func (d *diskSizes) set(run domain.RunID, n int64) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.sizes[run] = runtime.DiskParts{Data: n}
}

func (d *diskSizes) read(context.Context) (map[domain.RunID]runtime.DiskParts, time.Time, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	return maps.Clone(d.sizes), time.Now(), nil
}

// trimRuntime records the build cache trims asked of it.
type trimRuntime struct {
	*fakeRuntime
	mu    sync.Mutex
	trims map[runtime.ID][]int64
}

func (r *trimRuntime) TrimCache(_ context.Context, id runtime.ID, keep int64) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.trims[id] = append(r.trims[id], keep)
	return nil
}

func (r *trimRuntime) trimsOf(id runtime.ID) []int64 {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.trims[id]
}

// noticeCoordinator keeps the notices a session sends its own agent.
type noticeCoordinator struct {
	*fakeCoordinator
	mu      sync.Mutex
	notices map[domain.RunID][]string
}

func (c *noticeCoordinator) NotifyRun(_ context.Context, from, to, _ domain.RunID, body, _, _ string) (bool, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if from == to {
		c.notices[to] = append(c.notices[to], body)
	}
	return true, nil
}

func (c *noticeCoordinator) noticesOf(run domain.RunID) []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.notices[run]
}

// diskEnv is a reporting env whose sandboxes take what sizes holds, under
// a 10 GiB limit.
func diskEnv(t *testing.T) (*testEnv, *diskSizes, *trimRuntime, *noticeCoordinator) {
	t.Helper()
	sizes := &diskSizes{sizes: map[domain.RunID]runtime.DiskParts{}}
	var rt *trimRuntime
	e := newTestEnv(t, func(cfg *Config) {
		cfg.ServerBinary = fakeServerBinary(t, "#!/bin/sh\necho aether\n")
		cfg.RunDiskBytes = 10 * gib
		cfg.SessionDisks = sizes.read
		cfg.captureAnswer = 50 * time.Millisecond
		rt = &trimRuntime{fakeRuntime: cfg.Runtime.(*fakeRuntime), trims: map[runtime.ID][]int64{}}
		cfg.Runtime = rt
	})
	c := &noticeCoordinator{fakeCoordinator: &fakeCoordinator{root: filepath.Join(t.TempDir(), "coord")}, notices: map[domain.RunID][]string{}}
	e.sched.UseCoordination(c, filepath.Join(t.TempDir(), "bin"))
	return e, sizes, rt, c
}

// diskNotes are the timeline notes of run that begin with one of the disk
// guard's notices, up to a note the test publishes last.
func diskNotes(t *testing.T, e *testEnv, sub events.Subscription, run domain.RunID) []string {
	t.Helper()
	const last = "the test's last note"
	e.sched.publishTimeline(t.Context(), e.ws.ID, run, "", events.TimelineNote, last)
	var notes []string
	for {
		msg := waitTimelineEvent(t, sub, run, events.TimelineNote).Payload.(events.TimelinePayload).Message
		if msg == last {
			return notes
		}
		if strings.HasPrefix(msg, "This session's sandbox") {
			notes = append(notes, msg)
		}
	}
}

// releaseAtLimit has run's sandbox measured under the limit, then past it,
// and waits for the release to leave the session with no sandbox.
func releaseAtLimit(t *testing.T, e *testEnv, sizes *diskSizes, run domain.RunID) {
	t.Helper()
	sizes.set(run, 5*gib)
	e.sched.guardVMDisks(t.Context())
	sizes.set(run, 10*gib+1)
	e.sched.guardVMDisks(t.Context())
	e.waitReleased(t, run)
}

func TestTheAgentIsWarnedOnceAtEightyPercent(t *testing.T) {
	logs := captureLog(t)
	e, sizes, rt, c := diskEnv(t)
	sub := e.subscribe(t)
	run := e.idleSession(t)
	cid := e.cid(t, run.ID)

	sizes.set(run.ID, 7*gib)
	e.sched.guardVMDisks(t.Context())
	if got := diskNotes(t, e, sub, run.ID); len(got) != 0 {
		t.Fatalf("notes at 70%% = %q; want none", got)
	}
	sizes.set(run.ID, 8*gib+gib/2)
	e.sched.guardVMDisks(t.Context())
	sizes.set(run.ID, 9*gib)
	e.sched.guardVMDisks(t.Context())
	got := diskNotes(t, e, sub, run.ID)
	if len(got) != 1 || !strings.Contains(got[0], "8.5 GB of its 10.0 GB disk limit") || !strings.Contains(got[0], "data disk with /tmp 8.5 GB") {
		t.Fatalf("notes past 80%% = %q; want one with the size, the limit and the largest part", got)
	}
	waitFor(t, "the agent's notice and the cache trim", func() bool {
		return len(c.noticesOf(run.ID)) == 1 && len(rt.trimsOf(cid)) == 1
	})
	checkActionLog(t, logs, run.ID, "scheduler: disk limit action", "action=notice", "kept=true")
	if told, trims := c.noticesOf(run.ID), rt.trimsOf(cid); told[0] != got[0] || trims[0] != cacheTrimKeep {
		t.Fatalf("agent told %q, trims %v; want the note's text and one trim to %d", told, trims, int64(cacheTrimKeep))
	}
	if d := e.sched.Sandbox(run.ID).Disk; d == nil || d.Bytes != 9*gib || d.LimitBytes != 10*gib || d.Parts.Data != 9*gib {
		t.Fatalf("sandbox disk = %+v; want 9 GiB of 10", d)
	}
	if sc, err := e.sched.readSidecar(run.ID); err != nil || !sc.DiskNoticed {
		t.Fatalf("record %+v, %v; want the notice recorded", sc.DiskNoticed, err)
	}
}

func TestASessionAtItsLimitIsSavedAndReleased(t *testing.T) {
	logs := captureLog(t)
	e, sizes, _, _ := diskEnv(t)
	ctx := t.Context()
	sub := e.subscribe(t)
	run := e.idleSession(t)
	var mu sync.Mutex
	var stateAtStop []string
	e.git.mu.Lock()
	e.git.stopWatchHook = func(stopped domain.RunID) {
		if c := e.rt.byName(string(run.ID)); stopped == run.ID && c != nil {
			mu.Lock()
			stateAtStop = append(stateAtStop, c.currentState())
			mu.Unlock()
		}
	}
	e.git.mu.Unlock()

	releaseAtLimit(t, e, sizes, run.ID)
	checkActionLog(t, logs, run.ID, "scheduler: sandbox release done", "cause=disk_limit", "kept=false")
	row, err := e.db.GetRun(ctx, run.ID)
	commits := e.git.commitsFor(run.ID)
	if err != nil || row.Status != domain.RunNeedsAttention || !strings.HasPrefix(row.Reason, domain.DiskLimitReasonPrefix) || row.Activity != domain.ActivityNeedsYou ||
		e.rt.byName(string(run.ID)) != nil || len(commits) == 0 || !strings.HasPrefix(commits[len(commits)-1], "wip: ") {
		t.Fatalf("row %+v, %v, commits %q; want the session waiting on a person for its disk limit, its sandbox gone and its work committed", row, err, commits)
	}
	mu.Lock()
	frozen := len(stateAtStop) > 0 && stateAtStop[0] == "paused"
	mu.Unlock()
	if !frozen {
		t.Fatalf("sandbox states as the release stopped the session = %q; want it frozen first", stateAtStop)
	}
	if row.Reason != domain.DiskLimitReasonPrefix+"10.0 GB of 10.0 GB" {
		t.Fatalf("reason %q; want the size and the limit", row.Reason)
	}
	if got := e.sched.Sandbox(run.ID); got.ReleasedFor != protocol.ReleasedForDisk || got.Error != "10.0 GB of 10.0 GB" || got.Disk != nil {
		t.Fatalf("sandbox = %+v; want none, released for its disk", got)
	}
	msg := releasedNote(t, sub, run.ID).Payload.(events.TimelinePayload).Message
	if !strings.HasPrefix(msg, "Released this session's sandbox at its disk limit: it held 10.0 GB of 10.0 GB. ") || !strings.Contains(msg, row.Branch) || !strings.HasSuffix(msg, releasedLimitNote) {
		t.Fatalf("release note %q; want the limit, the branch and that only a person starts it", msg)
	}
	if sc, err := e.sched.readSidecar(run.ID); err != nil || sc.ReleasedFor != protocol.ReleasedForDisk {
		t.Fatalf("record %q, %v; want the cause kept across a restart", sc.ReleasedFor, err)
	}
}

// A supervision started for a sandbox that a release at its disk limit has
// since taken away ends without recording an end, so the session stays open.
func TestASupervisionStartedBeforeAReleaseLeavesTheSessionOpen(t *testing.T) {
	t.Parallel()
	e, sizes, _, _ := diskEnv(t)
	run := e.idleSession(t)
	entry := e.entryOf(run.ID)
	e.sched.mu.Lock()
	cid, gen := entry.containerID, entry.sleepGen
	e.sched.wg.Add(1)
	e.sched.mu.Unlock()

	releaseAtLimit(t, e, sizes, run.ID)
	e.sched.superviseWait(entry, cid, gen)

	if got := e.sched.Sandbox(run.ID); got.ReleasedFor != protocol.ReleasedForDisk || got.State != protocol.SandboxNone {
		t.Fatalf("sandbox %+v; want none, released for its disk", got)
	}
	if row, err := e.db.GetRun(t.Context(), run.ID); err != nil || row.Status != domain.RunNeedsAttention || !strings.HasPrefix(row.Reason, domain.DiskLimitReasonPrefix) {
		t.Fatalf("row %+v, %v; want the session open, needing a person for its disk", row, err)
	}
}

// A sleep the sweep chose before a release at the disk limit, which runs
// once the release is done, starts no wait on the missing sandbox, so the
// session stays open and the sandbox a Resume builds has its exit recorded.
func TestASleepAfterAReleaseStartsNoWaitOnTheMissingSandbox(t *testing.T) {
	t.Parallel()
	e, sizes, _, _ := diskEnv(t)
	ctx := t.Context()
	run := e.idleSession(t)
	entry := e.entryOf(run.ID)

	releaseAtLimit(t, e, sizes, run.ID)
	// As Docker, which refuses an empty container id.
	e.rt.mu.Lock()
	e.rt.execHandler = func(runtime.ID, []string) (int, string, error) {
		return 0, "", errors.New("invalid container name or ID: value is empty")
	}
	e.rt.mu.Unlock()
	if err := e.sched.sleepLive(ctx, entry); !errors.Is(err, errStayAwake) {
		t.Fatalf("sleep after the release = %v; want %v", err, errStayAwake)
	}
	e.rt.mu.Lock()
	e.rt.execHandler = nil
	e.rt.mu.Unlock()

	e.sched.mu.Lock()
	claimed := entry.waitStarted
	e.sched.mu.Unlock()
	if claimed {
		t.Fatal("the sleep started a wait on the released sandbox")
	}
	if row, err := e.db.GetRun(ctx, run.ID); err != nil || row.Status != domain.RunNeedsAttention || !strings.HasPrefix(row.Reason, domain.DiskLimitReasonPrefix) {
		t.Fatalf("row %+v, %v; want the session open, needing a person for its disk", row, err)
	}
	if err := e.sched.Resume(ctx, run.ID, e.member.ID); err != nil {
		t.Fatalf("Resume: %v", err)
	}
	waitAwake(t, e.sched, run.ID)
	e.rt.byName(string(run.ID)).exitNow(42)
	e.waitStoreStatus(t, run.ID, domain.RunFailed)
}

// A sandbox whose files the gauge could not count is kept at its first
// measure and released at the next, with that reason, while another one
// is still judged on each reading.
func TestASandboxWithTooManyFilesToCountIsReleasedAndTheOthersAreStillJudged(t *testing.T) {
	t.Parallel()
	e, sizes, _, c := diskEnv(t)
	flooded, other := e.idleSession(t), e.idleSession(t)
	sizes.mu.Lock()
	sizes.sizes[flooded.ID] = runtime.DiskParts{Data: gib, Uncounted: true}
	sizes.mu.Unlock()
	sizes.set(other.ID, 5*gib)
	e.sched.guardVMDisks(t.Context())
	if got := e.sched.Sandbox(flooded.ID); got.State != protocol.SandboxAwake {
		t.Fatalf("at its first measure the sandbox is %+v; want it kept", got)
	}

	sizes.set(other.ID, 8*gib+gib/2)
	e.sched.guardVMDisks(t.Context())
	e.waitReleased(t, flooded.ID)
	const reason = "more than 2000000 files and folders under /tmp and the checkouts, or folders nested more than 256 deep, too many to measure"
	row, err := e.db.GetRun(t.Context(), flooded.ID)
	if err != nil || row.Status != domain.RunNeedsAttention || row.Reason != domain.DiskLimitReasonPrefix+reason {
		t.Fatalf("row %+v, %v; want the session waiting on a person with the reason %q", row, err, reason)
	}
	if got := e.sched.Sandbox(flooded.ID); got.ReleasedFor != protocol.ReleasedForDisk || got.Error != reason {
		t.Fatalf("sandbox = %+v; want none, released for its disk with the reason", got)
	}
	waitFor(t, "the other session's notice at 80%", func() bool { return len(c.noticesOf(other.ID)) == 1 })
	if got := e.sched.Sandbox(other.ID); got.State != protocol.SandboxAwake || got.Disk == nil || got.Disk.Bytes != 8*gib+gib/2 {
		t.Fatalf("other sandbox = %+v; want it kept and measured at 8.5 GiB", got)
	}
}

func TestMailDoesNotRebuildASessionReleasedForItsDisk(t *testing.T) {
	t.Parallel()
	t.Run("after the release", func(t *testing.T) {
		t.Parallel()
		e, sizes, _, _ := diskEnv(t)
		ctx := t.Context()
		run := e.idleSession(t)
		releaseAtLimit(t, e, sizes, run.ID)
		if e.sched.Wakeable(run.ID) {
			t.Fatal("mail would wake a session released at its disk limit")
		}
		for _, actor := range []domain.MemberID{"", e.member.ID} {
			if err := e.sched.WakeRun(ctx, run.ID, actor); err == nil || !strings.Contains(err.Error(), "removed at its disk limit (10.0 GB of 10.0 GB); only a person's Resume") || strings.Contains(err.Error(), "did not start") {
				t.Fatalf("a wake by %q after the release = %v; want it refused as removed at its disk limit", actor, err)
			}
		}
		if err := e.sched.startingSandbox(t.Context(), run.ID); err == nil || !strings.Contains(err.Error(), "removed at its disk limit") {
			t.Fatalf("a call that cannot wait after the release = %v; want it refused as removed at its disk limit", err)
		}
		if _, err := e.sched.ResolveLiveRun(ctx, run.ID, false); err == nil || !strings.Contains(err.Error(), "removed at its disk limit") {
			t.Fatalf("a shell after the release = %v; want it refused as removed at its disk limit", err)
		}
		if got := e.sched.Sandbox(run.ID); got.State != protocol.SandboxNone {
			t.Fatalf("sandbox after mail = %+v; want none", got)
		}
		if err := e.sched.Resume(ctx, run.ID, e.member.ID); err != nil {
			t.Fatalf("Resume: %v", err)
		}
		waitAwake(t, e.sched, run.ID)
		if got := e.sched.Sandbox(run.ID); got.ReleasedFor != "" || got.Error != "" || got.Disk != nil {
			t.Fatalf("sandbox after Resume = %+v; want a new one with no cause, error or size", got)
		}
	})
	// A message or a member's wake during the release records no new
	// sandbox; a Resume does, and it is built once the release is done.
	t.Run("during the release", func(t *testing.T) {
		t.Parallel()
		e, sizes, _, _ := diskEnv(t)
		ctx := t.Context()
		run := e.idleSession(t)
		old := e.rt.byName(string(run.ID))
		saving, release := e.holdCommits()
		release = sync.OnceFunc(release)
		t.Cleanup(release)
		sizes.set(run.ID, 5*gib)
		e.sched.guardVMDisks(ctx)
		sizes.set(run.ID, 10*gib+1)
		e.sched.guardVMDisks(ctx)
		<-saving
		if got := e.sched.Sandbox(run.ID); got.State != protocol.SandboxReleasing || got.ReleasedFor != protocol.ReleasedForDisk {
			t.Fatalf("sandbox during the release = %+v; want it releasing for its disk", got)
		}
		if outcome, err := e.sched.Inject(ctx, run.ID, e.member.ID, domain.AgentPrompt{Text: "carry on"}, false, nil); err != nil || outcome != acphost.OutcomeQueued {
			t.Fatalf("a message during the release = %q, %v; want it held", outcome, err)
		}
		if err := e.sched.WakeRun(ctx, run.ID, e.member.ID); !errors.Is(err, errReleasing) || strings.Contains(err.Error(), "a new sandbox starts once") {
			t.Fatalf("a member's wake during the release = %v; want %v that promises no new sandbox", err, errReleasing)
		}
		if sc, err := e.sched.readSidecar(run.ID); err != nil || sc.Ending == nil || sc.Ending.StartAfter {
			t.Fatalf("record %+v, %v; want the release with no new sandbox after it", sc.Ending, err)
		}
		if err := e.sched.Resume(ctx, run.ID, e.member.ID); !errors.Is(err, errReleasing) {
			t.Fatalf("Resume during the release = %v; want %v", err, errReleasing)
		}
		release()
		waitFor(t, "the new sandbox the Resume asked for", func() bool {
			c := e.rt.byName(string(run.ID))
			return c != nil && c != old && e.sched.Sandbox(run.ID).State == protocol.SandboxAwake
		})
		if got := e.sched.Sandbox(run.ID); got.ReleasedFor != "" || got.Error != "" {
			t.Fatalf("sandbox after the release = %+v; want a new one with no cause or error", got)
		}
	})
}

// An idle Enhanced session's restored conversation reports the same idle
// state again, which moves nothing, so the Resume that builds its new
// sandbox takes it off Needs you.
func TestAResumeTakesASessionOffItsDiskLimit(t *testing.T) {
	t.Parallel()
	sizes := &diskSizes{sizes: map[domain.RunID]runtime.DiskParts{}}
	e, _ := newACPEnv(t, func(cfg *Config) {
		cfg.RunDiskBytes = 10 * gib
		cfg.SessionDisks = sizes.read
	})
	ctx := t.Context()
	run := e.launchACP(t, "say pong").ID
	waitItems(t, e.sched, run, "the turn", turnEnded("end_turn", 1))
	if err := e.sched.ReportAgentState(ctx, run, agentstatus.Report{State: agentstatus.Idle, Reason: agentstatus.ReasonIdle}); err != nil {
		t.Fatal(err)
	}
	releaseAtLimit(t, e, sizes, run)
	if err := e.sched.Resume(ctx, run, e.member.ID); err != nil {
		t.Fatalf("Resume: %v", err)
	}
	waitAwake(t, e.sched, run)
	if row, err := e.db.GetRun(ctx, run); err != nil || row.Status != domain.RunNeedsAttention || strings.HasPrefix(row.Reason, domain.DiskLimitReasonPrefix) || row.Activity == domain.ActivityNeedsYou {
		t.Fatalf("row after Resume = %+v, %v; want it open as a resumed session, off Needs you", row, err)
	}
}

// The question an agent asked its owner before its sandbox reached the disk
// limit is still open, and still shown under Needs you, once a Resume takes
// the session off its disk limit.
func TestAResumeAfterTheDiskLimitKeepsTheAgentsQuestion(t *testing.T) {
	t.Parallel()
	sizes := &diskSizes{sizes: map[domain.RunID]runtime.DiskParts{}}
	e, _ := newACPEnv(t, func(cfg *Config) {
		cfg.RunDiskBytes = 10 * gib
		cfg.SessionDisks = sizes.read
	})
	ctx := t.Context()
	run := e.launchACP(t, "say pong").ID
	waitItems(t, e.sched, run, "the turn", turnEnded("end_turn", 1))
	if err := e.db.SetWorkspaceQuestions(ctx, e.ws.ID, true, ""); err != nil {
		t.Fatal(err)
	}
	const text = "Which branch should the fix go on?"
	asked := needsInputReasonPrefix + text
	if err := e.sched.ReportNeedsInput(ctx, run, "ask-1", text, time.Now()); err != nil {
		t.Fatal(err)
	}
	q := &store.Question{RunID: run, Source: store.QuestionFromNeedsInput, IdempotencyKey: "needs-input:ask-1", Text: text, Urgency: protocol.QuestionUrgencyBlocking}
	if _, err := e.db.CreateQuestion(ctx, q, 0); err != nil {
		t.Fatal(err)
	}
	shows := func() bool {
		row, err := e.db.GetRun(ctx, run)
		return err == nil && row.Status == domain.RunNeedsAttention && row.Reason == asked && row.Activity == domain.ActivityNeedsYou
	}
	waitFor(t, "the agent's question", shows)

	releaseAtLimit(t, e, sizes, run)
	if err := e.sched.Resume(ctx, run, e.member.ID); err != nil {
		t.Fatalf("Resume: %v", err)
	}
	waitAwake(t, e.sched, run)
	waitFor(t, "the session off its disk limit", func() bool {
		row, err := e.db.GetRun(ctx, run)
		return err == nil && !strings.HasPrefix(row.Reason, domain.DiskLimitReasonPrefix)
	})
	if got, err := e.db.QuestionByID(ctx, q.ID); err != nil || got.State != protocol.QuestionOpen {
		t.Fatalf("question after Resume = %+v, %v; want it open", got, err)
	}
	if row, err := e.db.GetRun(ctx, run); err != nil || !shows() {
		t.Fatalf("row after Resume = status %s, reason %q, activity %s, %v; want %s, reason %q, %s",
			row.Status, row.Reason, row.Activity, err, domain.RunNeedsAttention, asked, domain.ActivityNeedsYou)
	}
}

// A question its owner answered with a message, typed into the terminal
// before the sandbox reached its disk limit or held while it had none, does
// not show again once a Resume takes the session off its disk limit.
func TestAResumeAfterTheDiskLimitDropsAnAnsweredQuestion(t *testing.T) {
	t.Parallel()
	for _, when := range []string{"typed before the release", "held after it"} {
		t.Run(when, func(t *testing.T) {
			t.Parallel()
			e, sizes, _, _ := diskEnv(t)
			ctx := t.Context()
			launched, _ := e.launchReporting(t)
			run := launched.ID
			for _, r := range []agentstatus.Report{{State: agentstatus.Working, SessionID: "sess-1"}, {State: agentstatus.Idle, Reason: agentstatus.ReasonIdle}} {
				if err := e.sched.ReportAgentState(ctx, run, r); err != nil {
					t.Fatal(err)
				}
			}
			e.waitStoreStatus(t, run, domain.RunNeedsAttention)
			const text = "Which branch should the fix go on?"
			asked := needsInputReasonPrefix + text
			if err := e.sched.ReportNeedsInput(ctx, run, "ask-1", text, time.Now()); err != nil {
				t.Fatal(err)
			}
			waitFor(t, "the agent's question", func() bool {
				row, err := e.db.GetRun(ctx, run)
				return err == nil && row.Reason == asked
			})
			answer := func() {
				t.Helper()
				if _, err := e.sched.Inject(ctx, run, e.member.ID, domain.AgentPrompt{Text: "main"}, false, nil); err != nil {
					t.Fatalf("Inject: %v", err)
				}
			}
			if when == "typed before the release" {
				answer()
			}
			releaseAtLimit(t, e, sizes, run)
			if when == "held after it" {
				answer()
			}
			if err := e.sched.Resume(ctx, run, e.member.ID); err != nil {
				t.Fatalf("Resume: %v", err)
			}
			waitFor(t, "the session off its disk limit", func() bool {
				row, err := e.db.GetRun(ctx, run)
				return err == nil && !strings.HasPrefix(row.Reason, domain.DiskLimitReasonPrefix)
			})
			if row, err := e.db.GetRun(ctx, run); err != nil || row.Reason == asked {
				t.Fatalf("row after Resume = %s %q, %v; want the answered question gone", row.Activity, row.Reason, err)
			}
		})
	}
}

// A question its agent asked mid-turn, shown again after a Resume takes the
// session off its disk limit, is cleared by the owner's answer: the agent's
// next working report clears it and its next idle report does not bring it
// back.
func TestAQuestionShownAfterADiskLimitResumeIsClearedByTheAnswer(t *testing.T) {
	t.Parallel()
	e, sizes, _, _ := diskEnv(t)
	ctx := t.Context()
	run, _ := e.launchReporting(t)
	report := func(r agentstatus.Report) {
		t.Helper()
		if err := e.sched.ReportAgentState(ctx, run.ID, r); err != nil {
			t.Fatalf("report %s: %v", r.State, err)
		}
	}
	report(agentstatus.Report{State: agentstatus.Working, SessionID: "sess-1"})
	const text = "Which branch should the fix go on?"
	asked := needsInputReasonPrefix + text
	if err := e.sched.ReportNeedsInput(ctx, run.ID, "ask-1", text, time.Now()); err != nil {
		t.Fatal(err)
	}
	releaseAtLimit(t, e, sizes, run.ID)
	if err := e.sched.Resume(ctx, run.ID, e.member.ID); err != nil {
		t.Fatalf("Resume: %v", err)
	}
	waitFor(t, "the agent's question after the Resume", func() bool {
		row, err := e.db.GetRun(ctx, run.ID)
		return err == nil && row.Reason == asked
	})
	report(agentstatus.Report{State: agentstatus.Working})
	report(agentstatus.Report{State: agentstatus.Idle, Reason: agentstatus.ReasonIdle})
	if row, err := e.db.GetRun(ctx, run.ID); err != nil || row.Reason == asked {
		t.Fatalf("row after the answer and the next turn = %s %q, %v; want the question cleared", row.Activity, row.Reason, err)
	}
}

func TestCloseDuringADiskReleaseDoesNotLogABackgroundEnd(t *testing.T) {
	logs := captureLog(t)
	e, sizes, _, _ := diskEnv(t)
	ctx := t.Context()
	run := e.idleSession(t)
	saving, release := e.holdCommits()
	release = sync.OnceFunc(release)
	t.Cleanup(release)
	sizes.set(run.ID, 5*gib)
	e.sched.guardVMDisks(ctx)
	sizes.set(run.ID, 10*gib+1)
	e.sched.guardVMDisks(ctx)
	<-saving
	ended := make(chan error, 1)
	go func() { ended <- e.sched.CloseRun(ctx, run.ID, e.member.ID, domain.RunMerged) }()
	waitFor(t, "the close to join the release", func() bool {
		return e.sched.Sandbox(run.ID).State == protocol.SandboxEnding
	})
	release()
	if err := <-ended; err != nil {
		t.Fatal(err)
	}
	e.waitEnded(t, run.ID)
	for _, line := range logs.of("scheduler: disk limit action", run.ID) {
		if strings.Contains(line, " action=end ") {
			t.Fatalf("a person's close logged as a disk guard end: %s", line)
		}
	}
}

// A Background session, which no release leaves open with no sandbox, ends
// at its disk limit with its work saved, and Resume reopens it as a
// Standard session.
func TestABackgroundSessionAtItsDiskLimitEnds(t *testing.T) {
	logs := captureLog(t)
	e, sizes, _, _ := diskEnv(t)
	ctx := t.Context()
	run, err := e.sched.Launch(ctx, e.ws.ID, e.member.ID, e.member.ID, "build it all", "fake", domain.LaunchHeadless)
	if err != nil {
		t.Fatalf("Launch: %v", err)
	}
	sizes.set(run.ID, 5*gib)
	e.sched.guardVMDisks(ctx)
	sizes.set(run.ID, 10*gib+1)
	e.sched.guardVMDisks(ctx)
	ended := e.waitStoreStatus(t, run.ID, domain.RunFailed)
	commits := e.git.commitsFor(run.ID)
	if !strings.HasPrefix(ended.Reason, domain.DiskLimitReasonPrefix) || len(commits) == 0 || !strings.HasPrefix(commits[len(commits)-1], "wip: ") {
		t.Fatalf("ended row %+v, commits %q; want it ended at its disk limit with its work committed", ended, commits)
	}
	waitFor(t, "the ended session's sandbox removed", func() bool { return e.entryOf(run.ID) == nil && e.rt.byName(string(run.ID)) == nil })
	checkActionLog(t, logs, run.ID, "scheduler: disk limit action", "action=end", "kept=false")
	reopened, err := e.sched.ResumeSession(ctx, run.ID, e.member.ID, ResumeOptions{})
	if err != nil || reopened.Mode != domain.LaunchTUI {
		t.Fatalf("ResumeSession = %+v, %v; want it reopened as a Standard session", reopened, err)
	}
	waitAwake(t, e.sched, run.ID)
}

func TestTheGuardLeavesASessionWithAnIntentAlone(t *testing.T) {
	t.Parallel()
	e, sizes, _, _ := diskEnv(t)
	ctx := t.Context()
	starting, releasing := e.idleSession(t), e.idleSession(t)
	for _, run := range []domain.RunID{starting.ID, releasing.ID} {
		sizes.set(run, 5*gib)
	}
	e.sched.guardVMDisks(ctx)

	reached, release := e.holdCommits()
	go func() { _ = e.sched.Release(context.WithoutCancel(ctx), releasing.ID, e.member.ID) }()
	<-reached
	entry := e.entryOf(starting.ID)
	e.sched.mu.Lock()
	entry.starting = &startIntent{Step: protocol.SandboxStepStart}
	e.sched.mu.Unlock()
	for _, run := range []domain.RunID{starting.ID, releasing.ID} {
		sizes.set(run, 20*gib)
	}
	e.sched.guardVMDisks(ctx)
	e.sched.mu.Lock()
	intent, measured := entry.end, entry.disk.parts.Total()
	ending := e.sched.runs[releasing.ID].end
	entry.starting = nil
	e.sched.mu.Unlock()
	release()
	if intent != nil || measured != 5*gib || ending == nil || ending.Disk {
		t.Fatalf("start's end %+v, measure %d, release %+v; want both left as they were", intent, measured, ending)
	}
	e.waitReleased(t, releasing.ID)
	if got := e.sched.Sandbox(releasing.ID).ReleasedFor; got != "" {
		t.Fatalf("a person's release ended as released for %q; want no disk cause", got)
	}
}

func TestASandboxOverTheLimitForAKeptDiskIsReleasedOnlyIfItGrows(t *testing.T) {
	t.Parallel()
	e, sizes, _, _ := diskEnv(t)
	sub := e.subscribe(t)
	run := e.idleSession(t)
	sizes.set(run.ID, 12*gib)
	e.sched.guardVMDisks(t.Context())
	sizes.set(run.ID, 12*gib+vmDiskGrowth/2)
	e.sched.guardVMDisks(t.Context())
	if got := e.sched.Sandbox(run.ID); got.State != protocol.SandboxAwake || got.Disk == nil || got.Disk.AllowanceBytes != 12*gib {
		t.Fatalf("sandbox = %+v; want it awake with its start's 12 GiB allowed", got)
	}
	if got := diskNotes(t, e, sub, run.ID); len(got) != 1 || !strings.HasPrefix(got[0], "This session's sandbox started at 12.0 GB, over its 10.0 GB disk limit") {
		t.Fatalf("notes = %q; want one that says it started over the limit", got)
	}
	sizes.set(run.ID, 12*gib+vmDiskGrowth)
	e.sched.guardVMDisks(t.Context())
	e.waitReleased(t, run.ID)
	if got := e.sched.Sandbox(run.ID).ReleasedFor; got != protocol.ReleasedForDisk {
		t.Fatalf("released for %q; want its disk", got)
	}
}

func TestABaseAnotherSessionLetGoDoesNotCountTowardTheLimit(t *testing.T) {
	t.Parallel()
	e, sizes, _, _ := diskEnv(t)
	sub := e.subscribe(t)
	run := e.idleSession(t)
	sizes.set(run.ID, 5*gib)
	e.sched.guardVMDisks(t.Context())
	sizes.mu.Lock()
	sizes.sizes[run.ID] = runtime.DiskParts{Data: 5 * gib, Base: 6 * gib}
	sizes.mu.Unlock()
	e.sched.guardVMDisks(t.Context())
	waitDiskShown(t, sub, run.ID, 6*gib)
	entry := e.entryOf(run.ID)
	e.sched.mu.Lock()
	end, allowance, atSleep := entry.end, entry.diskAllowance, entry.diskAtSleep
	e.sched.mu.Unlock()
	if end != nil || allowance != 0 || atSleep {
		t.Fatalf("end %+v, allowance %d, at sleep %v; want the sandbox kept with no over-limit handling", end, allowance, atSleep)
	}
	if got := diskNotes(t, e, sub, run.ID); len(got) != 0 {
		t.Fatalf("notes = %q; want none", got)
	}
	if d := e.sched.Sandbox(run.ID).Disk; d == nil || d.Bytes != 5*gib || d.Parts.Base != 6*gib {
		t.Fatalf("sandbox disk = %+v; want 5 GiB counted and the base shown apart", d)
	}
	sizes.set(run.ID, 5*gib)
	e.sched.guardVMDisks(t.Context())
	waitDiskShown(t, sub, run.ID, 0)
	if got := diskNotes(t, e, sub, run.ID); len(got) != 0 {
		t.Fatalf("notes after the base went = %q; want none", got)
	}
	if got := e.sched.Sandbox(run.ID); got.State != protocol.SandboxAwake {
		t.Fatalf("sandbox after the base went = %+v; want it kept", got)
	}
}

// waitDiskShown waits for the sleep event that has open clients re-read
// run's sandbox with 5 GiB counted and base as its checkout base.
func waitDiskShown(t *testing.T, sub events.Subscription, run domain.RunID, base int64) {
	t.Helper()
	deadline := time.After(3 * time.Second)
	for {
		select {
		case ev := <-sub.Events():
			if p, isSleep := ev.Payload.(events.RunSleepPayload); isSleep && ev.RunID == run && p.Reread && p.Sandbox != nil && p.Sandbox.Disk != nil &&
				p.Sandbox.Disk.Bytes == 5*gib && p.Sandbox.Disk.Parts.Base == base {
				return
			}
		case <-deadline:
			t.Fatalf("no run.sleep event carried a checkout base of %d bytes", base)
		}
	}
}

func TestTheAllowanceSurvivesARestart(t *testing.T) {
	t.Parallel()
	sizes := &diskSizes{sizes: map[domain.RunID]runtime.DiskParts{}}
	e := newTestEnv(t, func(cfg *Config) {
		cfg.RunDiskBytes = 10 * gib
		cfg.SessionDisks = sizes.read
	})
	ctx := t.Context()
	kept, _ := e.launchFake(t, "a kept checkout")
	grew, _ := e.launchFake(t, "grew while the server was down")
	sizes.set(kept.ID, 12*gib)
	sizes.set(grew.ID, 5*gib)
	e.sched.guardVMDisks(ctx)
	if err := e.sched.Close(); err != nil {
		t.Fatal(err)
	}

	// The kept checkout grew past its allowance while the server was down.
	sizes.set(kept.ID, 12*gib+vmDiskGrowth)
	sizes.set(grew.ID, 11*gib)
	s2 := e.newScheduler(t, e.rt, newFakePTY())
	if err := s2.recoverRuns(ctx); err != nil {
		t.Fatal(err)
	}
	s2.guardVMDisks(ctx)
	for _, run := range []domain.RunID{kept.ID, grew.ID} {
		if got := s2.Sandbox(run); got.State != protocol.SandboxAwake {
			t.Fatalf("sandbox of %s at the first check after a restart = %+v; want it kept", run, got)
		}
	}
	if d := s2.Sandbox(kept.ID).Disk; d == nil || d.AllowanceBytes != 12*gib+vmDiskGrowth {
		t.Fatalf("kept checkout's disk after a restart = %+v; want the size the first check saw as its allowance", d)
	}
	if sc, err := s2.readSidecar(grew.ID); err != nil || !sc.DiskAtSleep {
		t.Fatalf("record %+v, %v; want a sandbox over the limit after a restart released at its next sleep", sc.DiskAtSleep, err)
	}
	if d := s2.Sandbox(grew.ID).Disk; d == nil || d.AllowanceBytes != 0 {
		t.Fatalf("disk of a sandbox released at its next sleep = %+v; want no allowance shown", d)
	}
	sizes.set(grew.ID, 11*gib+vmDiskGrowth)
	sizes.set(kept.ID, 12*gib+2*vmDiskGrowth)
	s2.guardVMDisks(ctx)
	waitFor(t, "the sandboxes that kept growing to be released", func() bool {
		return s2.Sandbox(grew.ID).State == protocol.SandboxNone && s2.Sandbox(kept.ID).State == protocol.SandboxNone
	})
}

// A server restarted with no limit drops the mark an earlier one kept, so
// the sandbox sleeps as any other.
func TestNoLimitDropsAReleaseAtTheNextSleep(t *testing.T) {
	t.Parallel()
	sizes := &diskSizes{sizes: map[domain.RunID]runtime.DiskParts{}}
	e := newTestEnv(t, func(cfg *Config) {
		cfg.RunDiskBytes = -1
		cfg.SessionDisks = sizes.read
	})
	run, _ := e.launchFake(t, "marked by a server that had a limit")
	entry := e.entryOf(run.ID)
	e.sched.mu.Lock()
	entry.diskAtSleep, entry.diskAllowance = true, 12*gib
	e.sched.mu.Unlock()
	sizes.set(run.ID, 12*gib)
	e.sched.guardVMDisks(t.Context())
	e.sched.mu.Lock()
	atSleep, allowance := entry.diskAtSleep, entry.diskAllowance
	e.sched.mu.Unlock()
	if atSleep || allowance != 0 {
		t.Fatalf("at sleep %v, allowance %d with no limit; want neither", atSleep, allowance)
	}
}

func TestTheGuardMeasuresEverySandboxWhileTheHostHasRoom(t *testing.T) {
	t.Parallel()
	var dr *diskRuntime
	e, _ := newACPEnv(t, func(cfg *Config) {
		dr = &diskRuntime{acpRuntime: cfg.Runtime.(*acpRuntime), use: map[runtime.ID]int64{}, held: map[runtime.ID]bool{}}
		cfg.Runtime = dr
		cfg.MinFreeBytes = 10 << 30
		cfg.RunDiskBytes = 10 * gib
		cfg.filesystemCapacity = func(string) (disk.Usage, error) {
			return disk.Usage{TotalBytes: 100 << 30, FreeBytes: 50 << 30}, nil
		}
	})
	sub := e.subscribe(t)
	run := e.launchACP(t, "say pong").ID
	waitItems(t, e.sched, run, "the turn", turnEnded("end_turn", 1))
	dr.mu.Lock()
	dr.use[e.cid(t, run)] = 9 * gib
	dr.mu.Unlock()
	e.sched.guardVMDisks(t.Context())
	if d := e.sched.Sandbox(run).Disk; d == nil || d.Bytes != 9*gib {
		t.Fatalf("sandbox disk with the host at half full = %+v; want the 9 GiB measured", d)
	}
	if got := diskNotes(t, e, sub, run); len(got) != 1 {
		t.Fatalf("notes = %q; want the 80%% notice", got)
	}
}

func TestANewMeasureIsNotASleepChange(t *testing.T) {
	t.Parallel()
	e, sizes, _, _ := diskEnv(t)
	sub := e.subscribe(t)
	run := e.idleSession(t)
	sizes.set(run.ID, 5*gib)
	e.sched.guardVMDisks(t.Context())
	deadline := time.After(3 * time.Second)
	for {
		select {
		case ev := <-sub.Events():
			if p, isSleep := ev.Payload.(events.RunSleepPayload); isSleep && ev.RunID == run.ID && p.Sandbox != nil && p.Sandbox.Disk != nil {
				if !p.Reread {
					t.Fatalf("the event that carries a new measure = %+v; want it marked a reread", p)
				}
				return
			}
		case <-deadline:
			t.Fatal("no run.sleep event carried the sandbox's size")
		}
	}
}
