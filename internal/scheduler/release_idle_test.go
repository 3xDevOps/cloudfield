package scheduler

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/acphost"
	"github.com/cloudfield-ai/cloudfield/internal/agentstatus"
	"github.com/cloudfield-ai/cloudfield/internal/ctxlock"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/events"
	"github.com/cloudfield-ai/cloudfield/internal/evidence"
	"github.com/cloudfield-ai/cloudfield/internal/gitengine"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/runtime"
	"github.com/cloudfield-ai/cloudfield/internal/store"
)

// releaseEnv is a reporting env whose sessions are released after an hour
// without use.
func releaseEnv(t *testing.T) *testEnv {
	t.Helper()
	return newReportingEnv(t, func(cfg *Config) {
		cfg.RunReleaseAfter = time.Hour
		cfg.captureAnswer = 50 * time.Millisecond
	})
}

// idleSession launches a terminal session whose agent reports, and has it
// report that its turn ended.
func (e *testEnv) idleSession(t *testing.T) *domain.Run {
	t.Helper()
	run, _ := e.launchReporting(t)
	if err := e.sched.ReportAgentState(t.Context(), run.ID, agentstatus.Report{State: agentstatus.Idle, Reason: agentstatus.ReasonIdle}); err != nil {
		t.Fatal(err)
	}
	e.waitStoreStatus(t, run.ID, domain.RunNeedsAttention)
	return run
}

// unused makes nobody have used run's session for twice the release time.
func (e *testEnv) unused(run domain.RunID) {
	e.sched.mu.Lock()
	e.sched.runs[run].lastUsed = time.Now().UTC().Add(-2 * e.sched.cfg.RunReleaseAfter)
	e.sched.mu.Unlock()
}

// releasePasses runs the release sweep, as the supervisor loop's passes do,
// until run's release begins: a pass skips a session whose lifecycle lock
// another step still holds.
func (e *testEnv) releasePasses(t *testing.T, run domain.RunID) {
	t.Helper()
	waitFor(t, "the release to begin", func() bool {
		e.sched.releaseIdle(t.Context())
		state := e.sched.Sandbox(run).State
		return state == protocol.SandboxReleasing || state == protocol.SandboxNone
	})
}

// waitReleased waits for run's release to leave its session open with no
// sandbox.
func (e *testEnv) waitReleased(t *testing.T, run domain.RunID) {
	t.Helper()
	waitFor(t, "the release to leave the session with no sandbox", func() bool {
		return e.sched.Sandbox(run).State == protocol.SandboxNone && e.entryOf(run) != nil
	})
}

// releasedNote waits for the timeline note of run's release.
func releasedNote(t *testing.T, sub events.Subscription, run domain.RunID) events.Event {
	t.Helper()
	for {
		ev := waitTimelineEvent(t, sub, run, events.TimelineNote)
		if p := ev.Payload.(events.TimelinePayload); strings.HasPrefix(p.Message, "Released this session's sandbox") {
			if !p.AgentNamed {
				t.Errorf("the note %q names the session's branch and is not tagged AgentNamed", p.Message)
			}
			return ev
		}
	}
}

func TestFreeSandboxReleasesAnOpenSession(t *testing.T) {
	t.Parallel()
	e := releaseEnv(t)
	capture := newSchedulerEvidenceCapture(e.ws.ID)
	e.sched.UseEvidence(capture)
	ctx := t.Context()
	sub := e.subscribe(t)
	run := e.idleSession(t)
	if err := e.sched.Release(ctx, run.ID, e.member.ID); err != nil {
		t.Fatalf("Release: %v", err)
	}
	e.waitReleased(t, run.ID)
	if n := capture.requestCount(); n != 1 || !strings.HasPrefix(capture.lastRequest().IdempotencyKey, "cleanup:"+string(run.ID)+":") {
		t.Fatalf("the release captured %d evidence packets; want one under a cleanup key, which no end of the session shares", n)
	}
	row, err := e.db.GetRun(ctx, run.ID)
	commits := e.git.commitsFor(run.ID)
	if err != nil || row.Status != domain.RunNeedsAttention || row.SandboxReleasedAt == nil || e.rt.byName(string(run.ID)) != nil ||
		len(commits) == 0 || !strings.HasPrefix(commits[len(commits)-1], "wip: ") {
		t.Fatalf("row %+v, %v, sandbox kept %v, commits %q; want the session open, released, its sandbox gone and its work committed",
			row, err, e.rt.byName(string(run.ID)) != nil, commits)
	}
	ev := releasedNote(t, sub, run.ID)
	if msg := ev.Payload.(events.TimelinePayload).Message; ev.ActorID != e.member.ID || !strings.HasPrefix(msg, releasedAskedNote) || !strings.Contains(msg, row.Branch) {
		t.Fatalf("release note %q by %q; want the request by %q and the branch %s", msg, ev.ActorID, e.member.ID, row.Branch)
	}
	if err = e.sched.Release(ctx, run.ID, e.member.ID); err != nil {
		t.Fatalf("Release of a session with no sandbox: %v", err)
	}
	if err = e.sched.Resume(ctx, run.ID, e.member.ID); err != nil {
		t.Fatalf("Resume: %v", err)
	}
	waitAwake(t, e.sched, run.ID)
}

// A session waiting on a person's answer is released, and stays among the
// sessions that need a person.
func TestASessionWaitingOnAPersonIsReleasedAndStaysUnderNeedsYou(t *testing.T) {
	t.Parallel()
	e := releaseEnv(t)
	ctx := t.Context()
	sub := e.subscribe(t)
	run := e.idleSession(t)
	asked := domain.RunInputRequest{SessionID: "a", Kind: "permission", ID: "p1"}
	if err := e.sched.ReportAgentState(ctx, run.ID, agentstatus.Report{InputUpdates: []domain.RunInputUpdate{inputUpdate("open", asked)}}); err != nil {
		t.Fatal(err)
	}
	assertPendingInputs(t, e.sched, run.ID, []domain.RunInputRequest{asked})
	e.unused(run.ID)
	e.releasePasses(t, run.ID)
	e.waitReleased(t, run.ID)
	row, err := e.db.GetRun(ctx, run.ID)
	if want := needsInputReasonPrefix + requestFallback; err != nil || row.Status != domain.RunNeedsAttention || row.Reason != want || row.Activity != domain.ActivityNeedsYou {
		t.Fatalf("row %+v, %v; want it needing a person with %q", row, err, want)
	}
	assertPendingInputs(t, e.sched, run.ID, nil)
	if msg := releasedNote(t, sub, run.ID).Payload.(events.TimelinePayload).Message; !strings.Contains(msg, requestFallback) {
		t.Fatalf("release note %q; want the withdrawn request", msg)
	}
}

// The text of a request a release withdrew is the session's reason, and its
// next sandbox's line says it once.
func TestAWithdrawnQuestionKeepsItsText(t *testing.T) {
	t.Parallel()
	e := newReportingEnv(t, func(cfg *Config) {
		cfg.Runtime = &sudoRuntime{fakeRuntime: cfg.Runtime.(*fakeRuntime)}
		cfg.RunReleaseAfter = time.Hour
	})
	ctx := t.Context()
	run := e.idleSession(t)
	request, waiting := startSudo(t, e, ctx, run.ID, protocol.RunSudoParams{Argv: []string{"apt-get", "install", "jq"}, Dir: "/"})
	e.unused(run.ID)
	e.releasePasses(t, run.ID)
	e.waitReleased(t, run.ID)
	if got := <-waiting; got.err == nil || !strings.Contains(got.err.Error(), "sandbox was released") {
		t.Fatalf("the waiting command = %+v; want it refused for the release", got)
	}
	row, err := e.db.GetRun(ctx, run.ID)
	if err != nil || row.Reason != needsInputReasonPrefix+request.Title {
		t.Fatalf("row %+v, %v; want the reason %q", row, err, needsInputReasonPrefix+request.Title)
	}
	sc, err := e.sched.readSidecar(run.ID)
	if err != nil || sc.Withdrawn != request.Title || e.sched.entryFromSidecar(row, sc).withdrawn != request.Title {
		t.Fatalf("record %q, %v; want it to keep the withdrawn request, across a restart too", sc.Withdrawn, err)
	}
	if line := e.sched.newSandboxLine(row, nil, false); !strings.Contains(line, strconv.Quote(request.Title)+" was withdrawn") {
		t.Fatalf("the new sandbox's line is %q; want the withdrawn request", line)
	}
	if line := e.sched.newSandboxLine(row, nil, false); strings.Contains(line, request.Title) {
		t.Fatalf("a second line is %q; want the request said once", line)
	}
}

// A pause holds nothing, also of a session paused mid-turn: its frozen
// agent does no work.
func TestAPausedSessionIsReleasedAndStaysPaused(t *testing.T) {
	t.Parallel()
	for name, working := range map[string]bool{"between turns": false, "mid-turn": true} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			e := releaseEnv(t)
			ctx := t.Context()
			run := e.idleSession(t)
			if working {
				if err := e.sched.ReportAgentState(ctx, run.ID, agentstatus.Report{State: agentstatus.Working}); err != nil {
					t.Fatal(err)
				}
			}
			if err := e.sched.Pause(ctx, run.ID, e.member.ID); err != nil {
				t.Fatalf("Pause: %v", err)
			}
			e.unused(run.ID)
			old := lastUsedOf(e.sched, run.ID)
			e.sched.mu.Lock()
			e.sched.runs[run.ID].lastWorking = old
			e.sched.mu.Unlock()
			e.sched.flushLastUsed(ctx)
			if used := lastUsedOf(e.sched, run.ID); !used.Equal(old) {
				t.Fatalf("the paused session was last used at %s, want %s", used, old)
			}
			e.releasePasses(t, run.ID)
			e.waitReleased(t, run.ID)
			if sc, err := e.sched.readSidecar(run.ID); err != nil || !sc.PersonPaused || sc.Paused {
				t.Fatalf("record person paused %v, frozen %v, %v; want the person's pause and no frozen sandbox", sc.PersonPaused, sc.Paused, err)
			}
			if err := e.sched.WakeRun(ctx, run.ID, ""); err == nil {
				t.Fatal("mail woke a paused session with no sandbox")
			}
			if got := e.sched.Sandbox(run.ID); got.State != protocol.SandboxNone {
				t.Fatalf("sandbox after mail = %+v; want none", got)
			}
		})
	}
}

// The freeze a release puts on the sandbox is not a person's pause, and a
// person's Resume during the release of a session they paused lifts the
// pause for the sandbox that starts afterwards.
func TestAReleaseIsNoPauseAndResumeDuringItLiftsOne(t *testing.T) {
	t.Parallel()
	for name, pause := range map[string]bool{"not paused": false, "paused": true} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			e := releaseEnv(t)
			ctx := t.Context()
			run := e.idleSession(t)
			if pause {
				if err := e.sched.Pause(ctx, run.ID, e.member.ID); err != nil {
					t.Fatalf("Pause: %v", err)
				}
			}
			old := e.rt.byName(string(run.ID))
			e.unused(run.ID)
			saving, release := e.holdCommits()
			release = sync.OnceFunc(release)
			t.Cleanup(release)
			e.releasePasses(t, run.ID)
			<-saving
			if got := e.sched.Paused(run.ID); got != pause {
				t.Fatalf("Paused during the release = %v; want %v", got, pause)
			}
			if _, err := e.sched.Inject(ctx, run.ID, e.member.ID, domain.AgentPrompt{Text: "carry on"}, false, nil); err != nil {
				t.Fatalf("a message during the release: %v", err)
			}
			if err := e.sched.Resume(ctx, run.ID, e.member.ID); !errors.Is(err, errReleasing) {
				t.Fatalf("Resume = %v; want %v", err, errReleasing)
			}
			if e.sched.Paused(run.ID) {
				t.Fatal("the session is paused after Resume")
			}
			row, err := e.db.GetRun(ctx, run.ID)
			if err != nil {
				t.Fatal(err)
			}
			sc, err := e.sched.readSidecar(run.ID)
			if err != nil || e.sched.entryFromSidecar(row, sc).personPaused {
				t.Fatalf("record person paused %v, frozen %v, %v; want a restart to find the session not paused", sc.PersonPaused, sc.Paused, err)
			}
			release()
			waitFor(t, "a new sandbox after the release", func() bool {
				c := e.rt.byName(string(run.ID))
				return c != nil && c != old && e.sched.Sandbox(run.ID).State == protocol.SandboxAwake
			})
			if e.sched.Paused(run.ID) {
				t.Fatal("the session is paused on its new sandbox")
			}
		})
	}
}

func TestAUsageLimitedSessionIsReleased(t *testing.T) {
	t.Parallel()
	e := releaseEnv(t)
	run := e.idleSession(t)
	e.sched.mu.Lock()
	e.sched.runs[run.ID].usageLimit = "You've hit your usage limit"
	e.sched.mu.Unlock()
	e.unused(run.ID)
	e.releasePasses(t, run.ID)
	e.waitReleased(t, run.ID)
}

// A release's boot is a start, so the sweep starts no release at a poll
// where a server update applies, and goes on once none does.
func TestNoReleaseStartsWhileAnUpdateWaits(t *testing.T) {
	t.Parallel()
	e := releaseEnv(t)
	updates := &waitingUpdates{}
	updates.waiting.Store(true)
	e.sched.UseUpdates(updates)
	run := e.idleSession(t)
	e.unused(run.ID)
	e.sched.releaseIdle(t.Context())
	if got := e.sched.Sandbox(run.ID); got.State != protocol.SandboxAwake {
		t.Fatalf("sandbox while an update waits = %+v; want it kept", got)
	}
	updates.waiting.Store(false)
	e.releasePasses(t, run.ID)
	e.waitReleased(t, run.ID)
}

// Nothing the agent works on or waits for, and no change of the sandbox
// under way, is released however long nobody used the session.
func TestATurnInFlightIsNeverReleased(t *testing.T) {
	t.Parallel()
	e := releaseEnv(t)
	run := e.idleSession(t)
	entry := e.entryOf(run.ID)
	for name, hold := range map[string]func(undo bool){
		"a turn": func(undo bool) {
			report := agentstatus.Report{State: agentstatus.Working}
			if undo {
				report = agentstatus.Report{State: agentstatus.Idle, Reason: agentstatus.ReasonIdle}
			}
			if err := e.sched.ReportAgentState(t.Context(), run.ID, report); err != nil {
				t.Fatal(err)
			}
		},
		"queued prompts": func(undo bool) {
			e.sched.acp.mu.Lock()
			e.sched.acp.behind[run.ID] = map[bool][]acphost.Queued{false: {{}}}[undo]
			e.sched.acp.mu.Unlock()
		},
		"background work": func(undo bool) { e.sched.mu.Lock(); entry.betweenTurns = !undo; e.sched.mu.Unlock() },
		"a memory guard's save": func(undo bool) {
			e.sched.mu.Lock()
			entry.memorySaved = map[bool]uint64{false: 1 << 30}[undo]
			e.sched.mu.Unlock()
		},
		"an operation": func(undo bool) { e.sched.mu.Lock(); entry.awake = map[bool]int{false: 1}[undo]; e.sched.mu.Unlock() },
		"a Background session": func(undo bool) {
			e.sched.mu.Lock()
			entry.launchMode = map[bool]domain.LaunchMode{false: domain.LaunchHeadless, true: domain.LaunchTUI}[undo]
			e.sched.mu.Unlock()
		},
	} {
		hold(false)
		e.unused(run.ID)
		e.sched.releaseIdle(t.Context())
		if got := e.sched.Sandbox(run.ID); got.State != protocol.SandboxAwake {
			t.Fatalf("%s: sandbox %+v; want it kept", name, got)
		}
		hold(true)
	}
	e.unused(run.ID)
	e.releasePasses(t, run.ID)
	e.waitReleased(t, run.ID)
}

// A start under way holds a release off, and a person's start during one
// answers at once and gets a new sandbox once the release is done.
func TestAStartRacingAReleaseWaitsForIt(t *testing.T) {
	t.Parallel()
	for name, start := range map[string]func(*testEnv, domain.RunID) error{
		"resume": func(e *testEnv, run domain.RunID) error {
			err := e.sched.Resume(t.Context(), run, e.member.ID)
			if !errors.Is(err, errReleasing) {
				return fmt.Errorf("Resume = %v; want %v", err, errReleasing)
			}
			return nil
		},
		"wake": func(e *testEnv, run domain.RunID) error {
			err := e.sched.WakeRun(t.Context(), run, e.member.ID)
			if !errors.Is(err, errReleasing) {
				return fmt.Errorf("WakeRun = %v; want %v", err, errReleasing)
			}
			return nil
		},
		"message": func(e *testEnv, run domain.RunID) error {
			outcome, err := e.sched.Inject(t.Context(), run, e.member.ID, domain.AgentPrompt{Text: "carry on"}, false, nil)
			if err != nil || outcome != acphost.OutcomeQueued || e.sched.awaits(run) != store.CauseSandbox {
				return fmt.Errorf("Inject = %q, %v, held for %q; want the message held for the new sandbox", outcome, err, e.sched.awaits(run))
			}
			return nil
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			e := releaseEnv(t)
			ctx := t.Context()
			run := e.idleSession(t)
			entry := e.entryOf(run.ID)
			entry.lifecycleMu.Lock()
			e.unused(run.ID)
			e.sched.releaseIdle(ctx)
			entry.lifecycleMu.Unlock()
			if got := e.sched.Sandbox(run.ID); got.State != protocol.SandboxAwake {
				t.Fatalf("sandbox while a start holds the session = %+v; want it kept", got)
			}
			old := e.rt.byName(string(run.ID))
			used := lastUsedOf(e.sched, run.ID)
			sub := e.subscribe(t)
			saving, release := e.holdCommits()
			e.releasePasses(t, run.ID)
			<-saving
			if err := start(e, run.ID); err != nil {
				t.Fatal(err)
			}
			if got := e.sched.Sandbox(run.ID); got.State != protocol.SandboxReleasing {
				t.Fatalf("sandbox during the release = %+v; want it releasing", got)
			}
			if err := e.sched.WakeRun(ctx, run.ID, ""); !errors.Is(err, errReleasing) {
				t.Fatalf("an unattended wake during the release = %v; want %v", err, errReleasing)
			}
			release()
			if msg, want := releasedNote(t, sub, run.ID).Payload.(events.TimelinePayload).Message, fmt.Sprintf(releasedIdleNote, used.UTC().Format("2006-01-02 15:04 MST")); !strings.HasPrefix(msg, want) {
				t.Fatalf("release note %q; want the last use before the release: %q", msg, want)
			}
			waitFor(t, "a new sandbox after the release", func() bool {
				c := e.rt.byName(string(run.ID))
				return c != nil && c != old && e.sched.Sandbox(run.ID).State == protocol.SandboxAwake
			})
		})
	}
}

// A close or a kill during a release is written onto it, and the job ends
// the session.
func TestAnEndDuringAReleaseWritesItsStatus(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		end  func(*testEnv, domain.RunID) error
		want domain.RunStatus
	}{
		"close": {func(e *testEnv, run domain.RunID) error {
			return e.sched.CloseRun(t.Context(), run, e.member.ID, domain.RunMerged)
		}, domain.RunMerged},
		"kill": {func(e *testEnv, run domain.RunID) error {
			return e.sched.Kill(t.Context(), run, e.member.ID)
		}, killedOutcome("")},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			e := releaseEnv(t)
			run := e.idleSession(t)
			saving, release := e.holdCommits()
			e.unused(run.ID)
			e.releasePasses(t, run.ID)
			<-saving
			ended := make(chan error, 1)
			go func() { ended <- tc.end(e, run.ID) }()
			waitFor(t, "the end to be written onto the release", func() bool {
				return e.sched.Sandbox(run.ID).State == protocol.SandboxEnding
			})
			release()
			if err := <-ended; err != nil {
				t.Fatalf("%s during the release: %v", name, err)
			}
			e.waitEnded(t, run.ID)
			if row := e.waitTerminal(t, run.ID); row.Status != tc.want || row.SandboxReleasedAt == nil {
				t.Fatalf("row after the release = %+v; want it %s with no sandbox", row, tc.want)
			}
		})
	}
}

// A close or a kill that lands once a release removed the sandbox, while
// its job still finishes, ends the session after that job.
func TestAnEndAsAReleaseFinishesEndsTheSession(t *testing.T) {
	t.Parallel()
	for name, end := range map[string]func(*testEnv, domain.RunID) error{
		"close": func(e *testEnv, run domain.RunID) error {
			return e.sched.CloseRun(t.Context(), run, e.member.ID, domain.RunMerged)
		},
		"kill": func(e *testEnv, run domain.RunID) error { return e.sched.Kill(t.Context(), run, e.member.ID) },
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			e := releaseEnv(t)
			run := e.idleSession(t)
			entry := e.entryOf(run.ID)
			saving, release := e.holdCommits()
			e.unused(run.ID)
			e.releasePasses(t, run.ID)
			<-saving
			entry.branchMu.Lock()
			release()
			state := func(want func(*supervised) bool) func() bool {
				return func() bool {
					e.sched.mu.Lock()
					defer e.sched.mu.Unlock()
					return want(entry)
				}
			}
			waitFor(t, "the release to remove the sandbox", state(func(s *supervised) bool { return s.gone && s.end == nil && s.endDone != nil }))
			ended := make(chan error, 1)
			go func() { ended <- end(e, run.ID) }()
			waitFor(t, "the end to be recorded", state(func(s *supervised) bool { return s.end != nil }))
			entry.branchMu.Unlock()
			if err := <-ended; err != nil {
				t.Fatalf("%s as the release finished: %v", name, err)
			}
			e.waitEnded(t, run.ID)
			if row := e.waitTerminal(t, run.ID); row.SandboxReleasedAt == nil {
				t.Fatalf("row after the end = %+v; want it ended with no sandbox", row)
			}
		})
	}
}

// A terminal session keeps its record that its agent is not running through
// a release; an Enhanced session's conversation error goes with it.
func TestAReleaseKeepsAgentNotRunning(t *testing.T) {
	t.Parallel()
	const why = "the agent exited"
	t.Run("terminal", func(t *testing.T) {
		t.Parallel()
		e := releaseEnv(t)
		run := e.idleSession(t)
		e.sched.setConversationError(e.entryOf(run.ID), why, true)
		e.unused(run.ID)
		e.releasePasses(t, run.ID)
		e.waitReleased(t, run.ID)
		if sc, err := e.sched.readSidecar(run.ID); err != nil || sc.ConversationError != why || !sc.Resumable {
			t.Fatalf("record %q resumable %v, %v; want the agent still not running", sc.ConversationError, sc.Resumable, err)
		}
	})
	t.Run("enhanced", func(t *testing.T) {
		t.Parallel()
		e, _ := newACPEnv(t, func(cfg *Config) { cfg.RunReleaseAfter = time.Hour })
		run := e.launchACP(t, "say pong")
		waitItems(t, e.sched, run.ID, "the task's turn", turnEnded("end_turn", 1))
		e.waitStoreStatus(t, run.ID, domain.RunNeedsAttention)
		e.sched.setConversationError(e.entryOf(run.ID), why, false)
		e.unused(run.ID)
		e.releasePasses(t, run.ID)
		e.waitReleased(t, run.ID)
		if sc, err := e.sched.readSidecar(run.ID); err != nil || sc.ConversationError != "" {
			t.Fatalf("record %q, %v; want the conversation error gone with the sandbox", sc.ConversationError, err)
		}
	})
}

// A release a restart cut short goes on from the step it reached and leaves
// the session open.
func TestARestartDuringAReleaseLeavesTheSessionOpen(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		step, published string
		gone, commits   bool
	}{
		"while saving":           {step: protocol.SandboxStepSave, commits: true},
		"after the publish":      {step: protocol.SandboxStepRemove, published: "commit-1"},
		"after the sandbox went": {step: protocol.SandboxStepRemove, published: "commit-1", gone: true},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			e := newTestEnv(t, nil)
			ctx := t.Context()
			run, _ := e.launchFake(t, "release across a restart")
			e.sched.mu.Lock()
			sc := e.sched.runs[run.ID].sidecar()
			e.sched.mu.Unlock()
			if err := e.sched.Close(); err != nil {
				t.Fatal(err)
			}
			sc.Ending = &endIntent{Kind: endKindReleasing, Prefix: "wip: ", Step: tc.step, Published: tc.published}
			if err := e.sched.writeSidecar(sc); err != nil {
				t.Fatal(err)
			}
			if tc.gone {
				if err := e.rt.Destroy(ctx, runtime.ID(sc.ContainerID)); err != nil {
					t.Fatal(err)
				}
			}
			before := e.git.commitCount(run.ID)
			s2 := e.newScheduler(t, e.rt, newFakePTY())
			if err := s2.recoverRuns(ctx); err != nil {
				t.Fatal(err)
			}
			if got := s2.Sandbox(run.ID); got.State != protocol.SandboxReleasing {
				t.Fatalf("sandbox after the restart = %+v; want the release waiting to go on", got)
			}
			s2.drainOne(ctx)
			waitFor(t, "the release to finish", func() bool { return s2.Sandbox(run.ID).State == protocol.SandboxNone })
			if made := e.git.commitCount(run.ID) - before; tc.commits != (made > 0) {
				t.Fatalf("the release made %d commits after the restart; want a commit %v", made, tc.commits)
			}
			row, err := e.db.GetRun(ctx, run.ID)
			if err != nil || !row.Status.Live() || row.SandboxReleasedAt == nil || e.rt.byName(string(run.ID)) != nil {
				t.Fatalf("row %+v, %v, sandbox kept %v; want the session open with no sandbox", row, err, e.rt.byName(string(run.ID)) != nil)
			}
			if left, err := s2.readSidecar(run.ID); err != nil || left.Ending != nil {
				t.Fatalf("record %+v, %v; want it kept with no release", left.Ending, err)
			}
		})
	}
}

// A mark the host sweep left on a sandbox that woke since is dropped, and
// holds no idle release up.
func TestAWakeDropsTheHostSweepsMark(t *testing.T) {
	t.Parallel()
	e := releaseEnv(t)
	woken, idle := e.idleSession(t), e.idleSession(t)
	e.sched.markReleaseDue(e.entryOf(woken.ID), "disk space was low")
	e.unused(idle.ID)
	e.releasePasses(t, idle.ID)
	e.waitReleased(t, idle.ID)
	e.sched.mu.Lock()
	due := e.sched.runs[woken.ID].releaseDue
	e.sched.mu.Unlock()
	if got := e.sched.Sandbox(woken.ID); due != "" || got.State != protocol.SandboxAwake {
		t.Fatalf("the woken session is marked %q with its sandbox %+v; want no mark and its sandbox kept", due, got)
	}
}

// checkoutEvidenceGit retains a session's git state while its fake checkout
// exists and, once it is gone, fails as the git engine does.
type checkoutEvidenceGit struct {
	developmentRetentionGit
	git *fakeGit
}

func (g checkoutEvidenceGit) CaptureEvidence(ctx context.Context, run domain.RunID, key string) (gitengine.EvidenceRevision, error) {
	if _, err := os.Stat(g.git.checkoutPath(run)); err != nil {
		return gitengine.EvidenceRevision{}, fmt.Errorf("%w: %s", gitengine.ErrCheckoutNotFound, run)
	}
	return g.developmentRetentionGit.CaptureEvidence(ctx, run, key)
}

// A session closed after its release, with no sandbox, has no checkout to
// capture: its evidence is the packet the release captured before it
// removed the checkout. So is that of a session closed while the release
// removes it.
func TestAReleasedSessionClosedLaterKeepsItsEvidence(t *testing.T) {
	t.Parallel()
	for name, during := range map[string]bool{"after the release": false, "during the checkout removal": true} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			e := releaseEnv(t)
			ctx := t.Context()
			service, err := evidence.New(evidence.Config{
				Store: e.db, Runs: e.db, Git: checkoutEvidenceGit{developmentRetentionGit{workspace: e.ws.ID}, e.git},
				EvidenceDir: t.TempDir(), AuthorizationMu: &ctxlock.Mutex{},
			})
			if err != nil {
				t.Fatal(err)
			}
			e.sched.UseEvidence(service)
			run := e.idleSession(t)
			closeRun := func() error { return e.sched.CloseRun(ctx, run.ID, e.member.ID, domain.RunMerged) }
			removing, hold := make(chan struct{}, 8), make(chan struct{})
			if during {
				e.git.mu.Lock()
				e.git.removeHook = func(domain.RunID) {
					removing <- struct{}{}
					<-hold
				}
				e.git.mu.Unlock()
			}
			e.unused(run.ID)
			e.releasePasses(t, run.ID)
			if during {
				<-removing
				ended := make(chan error, 1)
				go func() { ended <- closeRun() }()
				waitFor(t, "the end to be written onto the release", func() bool {
					return e.sched.Sandbox(run.ID).State == protocol.SandboxEnding
				})
				close(hold)
				if err = <-ended; err != nil {
					t.Fatalf("close during the checkout removal: %v", err)
				}
			} else {
				e.waitReleased(t, run.ID)
				if err = closeRun(); err != nil {
					t.Fatalf("close after the release: %v", err)
				}
			}
			e.waitEnded(t, run.ID)
			row := e.waitTerminal(t, run.ID)
			page, err := e.db.ListEvidencePackets(ctx, e.ws.ID, run.ID, "", 10)
			if err != nil || len(page.Items) == 0 || strings.Contains(row.Reason, evidenceUnavailableReason) {
				t.Fatalf("packets %+v, %v; reason %q; want the release's packet and no %q", page, err, row.Reason, evidenceUnavailableReason)
			}
		})
	}
}

func TestIdleReleaseWhileAnEndRetries(t *testing.T) {
	t.Parallel()
	for _, step := range []string{"status", "removal"} {
		t.Run(step, func(t *testing.T) {
			clock, advance := movableClock()
			var db *failingRunStatusStore
			e := newReportingEnv(t, func(cfg *Config) {
				cfg.Now, cfg.RunReleaseAfter = clock, time.Hour
				db = &failingRunStatusStore{Store: cfg.Store}
				cfg.Store = db
			})
			stuck, idle := e.idleSession(t), e.idleSession(t)
			e.unused(idle.ID)
			if step == "status" {
				db.fail = true
			} else {
				e.rt.mu.Lock()
				e.rt.destroyErr = errors.New("device busy")
				e.rt.mu.Unlock()
			}
			done, err := e.sched.startEnd(e.entryOf(stuck.ID), endIntent{Outcome: domain.RunAbandoned, Cause: causeMember}, nil)
			if err != nil {
				t.Fatal(err)
			}
			select {
			case <-done:
			case <-time.After(waitTimeout):
				t.Fatal("failed end still holds the queue")
			}
			for attempt, delay := range []time.Duration{15 * time.Minute, 30 * time.Minute, time.Hour, 2 * time.Hour, 4 * time.Hour, 6 * time.Hour, 6 * time.Hour} {
				sc, err := e.sched.readSidecar(stuck.ID)
				if err != nil || sc.Ending == nil || !sc.Ending.RetryAt.Equal(clock().Add(delay)) {
					t.Fatalf("after failure %d: end %+v, %v, want retry in %s", attempt+1, sc.Ending, err, delay)
				}
				if attempt == 6 {
					break
				}
				advance(delay)
				e.sched.drainOne(t.Context())
				waitFor(t, "the retry to finish", func() bool {
					e.sched.mu.Lock()
					defer e.sched.mu.Unlock()
					return e.sched.runs[stuck.ID].endDone == nil
				})
			}
			db.fail = false
			e.rt.mu.Lock()
			e.rt.destroyErr = nil
			e.rt.mu.Unlock()
			e.releasePasses(t, idle.ID)
			e.waitReleased(t, idle.ID)
			if e.rt.byName(string(stuck.ID)) == nil {
				t.Fatal("failed end lost its sandbox")
			}
			advance(cleanupRetryMax)
			waitFor(t, "the end to finish after its delay", func() bool {
				e.sched.drainOne(t.Context())
				return e.entryOf(stuck.ID) == nil
			})
			if e.rt.byName(string(stuck.ID)) != nil || e.waitTerminal(t, stuck.ID).Status != domain.RunAbandoned {
				t.Fatal("retry did not finish the requested close")
			}
		})
	}
}

func TestTimedReleaseLogsAParkRecordedDuringProof(t *testing.T) {
	logs := captureLog(t)
	e := releaseEnv(t)
	run := e.idleSession(t)
	s := e.sched
	s.mu.Lock()
	entry := s.runs[run.ID]
	entry.end = &endIntent{
		Kind: endKindReleasing, Step: protocol.SandboxStepRemove,
		Timed: &timedIntent{Rule: timedFinished}, Park: &parkRequest{At: time.Now().UTC()},
	}
	s.mu.Unlock()
	if done, _ := s.releaseDone(t.Context(), entry, run, releaseResult{began: time.Now(), removed: true, saved: true}); !done {
		t.Fatal("release did not complete")
	}
	checkActionLog(t, logs, run.ID, "scheduler: timed release done", "rule=finished", "kept=true")
}

func TestParkedReleaseReportsItsProgress(t *testing.T) {
	t.Parallel()
	e := releaseEnv(t)
	run := e.idleSession(t)
	sub := e.subscribe(t)
	retry := time.Now().UTC().Add(time.Hour)
	const detail = "checkout image conversion failed"
	s := e.sched
	s.mu.Lock()
	entry := s.runs[run.ID]
	entry.end = &endIntent{
		Kind: endKindReleasing, Step: protocol.SandboxStepRemove, Actor: e.member.ID,
		Park: &parkRequest{At: time.Now().UTC()}, RemoveError: detail, RetryAt: retry,
	}
	wait := s.endWaitsLocked(entry)
	s.mu.Unlock()
	if wait == nil || strings.Contains(wait.Error(), detail) {
		t.Errorf("waiting for removal: %v", wait)
	}
	state := s.Sandbox(run.ID)
	if state.State != protocol.SandboxReleasing || state.RetryAt != retry.Format(time.RFC3339) || state.Error == "" || strings.Contains(state.Error, detail) {
		t.Errorf("release progress: %+v", state)
	}
	if done, _ := s.releaseDone(t.Context(), entry, run, releaseResult{began: time.Now(), removed: true, saved: true}); !done {
		t.Fatal("release did not complete")
	}
	msg := releasedNote(t, sub, run.ID).Payload.(events.TimelinePayload).Message
	if want := releasedAskedNote + "The session stays open." + releasedResumeNote; msg != want {
		t.Errorf("release note %q, want %q", msg, want)
	}
}

func TestCapturedReleaseReportsTheSessionStaysOpen(t *testing.T) {
	t.Parallel()
	e := releaseEnv(t)
	run := e.idleSession(t)
	sub := e.subscribe(t)
	s := e.sched
	s.mu.Lock()
	entry := s.runs[run.ID]
	entry.end = &endIntent{
		Kind: endKindReleasing, Step: protocol.SandboxStepRemove, Actor: e.member.ID,
		Captured: &capturedRelease{Wake: 1},
	}
	s.mu.Unlock()
	if done, _ := s.releaseDone(t.Context(), entry, run, releaseResult{began: time.Now(), removed: true, saved: true}); !done {
		t.Fatal("release did not complete")
	}
	msg := releasedNote(t, sub, run.ID).Payload.(events.TimelinePayload).Message
	if want := releasedAskedNote + "The session stays open." + releasedResumeNote; msg != want {
		t.Errorf("release note %q, want %q", msg, want)
	}
}

// A supervision started for a sandbox that a release has since taken away
// ends without recording an end, so the session stays open.
func TestASupervisionStartedBeforeAReleaseLeavesTheSessionOpen(t *testing.T) {
	t.Parallel()
	e := releaseEnv(t)
	run := e.idleSession(t)
	entry := e.entryOf(run.ID)
	e.sched.mu.Lock()
	cid, gen := entry.containerID, entry.sleepGen
	e.sched.wg.Add(1)
	e.sched.mu.Unlock()

	if err := e.sched.Release(t.Context(), run.ID, e.member.ID); err != nil {
		t.Fatalf("Release: %v", err)
	}
	e.waitReleased(t, run.ID)
	e.sched.superviseWait(e.sched.superCtx, entry, cid, gen)

	if row, err := e.db.GetRun(t.Context(), run.ID); err != nil || row.Status != domain.RunNeedsAttention {
		t.Fatalf("row %+v, %v; want the session open", row, err)
	}
}

// A sleep the sweep chose before a release, which runs once the release is
// done, starts no wait on the missing sandbox, so the session stays open and
// the sandbox a Resume builds has its exit recorded.
func TestASleepAfterAReleaseStartsNoWaitOnTheMissingSandbox(t *testing.T) {
	t.Parallel()
	e := releaseEnv(t)
	ctx := t.Context()
	run := e.idleSession(t)
	entry := e.entryOf(run.ID)

	if err := e.sched.Release(ctx, run.ID, e.member.ID); err != nil {
		t.Fatalf("Release: %v", err)
	}
	e.waitReleased(t, run.ID)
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
	if row, err := e.db.GetRun(ctx, run.ID); err != nil || row.Status != domain.RunNeedsAttention {
		t.Fatalf("row %+v, %v; want the session open", row, err)
	}
	if err := e.sched.Resume(ctx, run.ID, e.member.ID); err != nil {
		t.Fatalf("Resume: %v", err)
	}
	waitAwake(t, e.sched, run.ID)
	e.rt.byName(string(run.ID)).exitNow(42)
	e.waitStoreStatus(t, run.ID, domain.RunFailed)
}
