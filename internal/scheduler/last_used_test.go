package scheduler

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/acphost/acpmock"
	"github.com/cloudfield-ai/cloudfield/internal/control"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/harness"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
)

// usedAt sets run's last use, as the row holds it too, to at.
func usedAt(s *Scheduler, run domain.RunID, at time.Time) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.runs[run].lastUsed, s.runs[run].lastUsedSaved = at, at
}

func lastUsedOf(s *Scheduler, run domain.RunID) time.Time {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.runs[run].lastUsed
}

// quietTerminal launches a Standard session whose agent is between turns
// and whose last use was days ago.
func quietTerminal(t *testing.T) (*testEnv, domain.RunID, time.Time) {
	t.Helper()
	e := newTestEnv(t, func(cfg *Config) { cfg.Control = control.New(control.Config{}) })
	run, _ := e.launchFake(t, "task")
	e.sched.mu.Lock()
	e.sched.runs[run.ID].activity = domain.ActivityAnswered
	e.sched.mu.Unlock()
	old := time.Now().UTC().Add(-3 * 24 * time.Hour)
	usedAt(e.sched, run.ID, old)
	return e, run.ID, old
}

func browserCall(t *testing.T, e *testEnv, run domain.RunID, p control.Principal) {
	t.Helper()
	browserCallIn(t.Context(), t, e, run, p)
}

func browserCallIn(ctx context.Context, t *testing.T, e *testEnv, run domain.RunID, p control.Principal) {
	t.Helper()
	browserMethodIn(ctx, t, e, run, p, protocol.MethodDevBrowserOpen)
}

func browserMethodIn(ctx context.Context, t *testing.T, e *testEnv, run domain.RunID, p control.Principal, method string) {
	t.Helper()
	raw, err := json.Marshal(protocol.DevBrowserOpenParams{DevRunParams: protocol.DevRunParams{RunID: string(run)}})
	if err != nil {
		t.Fatal(err)
	}
	_, _ = e.sched.CallDevelopment(ctx, run, p, method, raw, func() error { return nil })
}

func TestWhatCountsAsUse(t *testing.T) {
	t.Parallel()
	for name, use := range map[string]func(*testing.T, *testEnv, domain.RunID){
		"a person's message": func(t *testing.T, e *testEnv, run domain.RunID) {
			if _, err := e.sched.Inject(t.Context(), run, e.member.ID, domain.AgentPrompt{Text: "carry on"}, false, nil); err != nil {
				t.Fatal(err)
			}
		},
		"typing in the message box": func(_ *testing.T, e *testEnv, run domain.RunID) { e.sched.NoteTyping(run) },
		"input on a terminal": func(t *testing.T, e *testEnv, run domain.RunID) {
			sess := e.pty.session(run)
			sess.mu.Lock()
			sess.typed = time.Now()
			sess.mu.Unlock()
			e.sched.flushLastUsed(t.Context())
		},
		"a Files write": func(t *testing.T, e *testEnv, run domain.RunID) {
			release, err := e.sched.HoldRunAwake(t.Context(), run)
			if err != nil {
				t.Fatal(err)
			}
			release()
		},
		"a person's browser call": func(t *testing.T, e *testEnv, run domain.RunID) {
			browserCall(t, e, run, control.Principal{Kind: control.PrincipalMember, MemberID: e.member.ID})
		},
		"a browser call of a person's Assistant": func(t *testing.T, e *testEnv, run domain.RunID) {
			browserCall(t, e, run, control.Principal{Kind: control.PrincipalAssistant, MemberID: e.member.ID})
		},
		"a browser close of a person's Assistant": func(t *testing.T, e *testEnv, run domain.RunID) {
			browserMethodIn(t.Context(), t, e, run, control.Principal{Kind: control.PrincipalAssistant, MemberID: e.member.ID}, protocol.MethodDevBrowserClose)
		},
		"a capture keep of a person's Assistant": func(t *testing.T, e *testEnv, run domain.RunID) {
			browserMethodIn(t.Context(), t, e, run, control.Principal{Kind: control.PrincipalAssistant, MemberID: e.member.ID}, protocol.MethodDevArtifactRetain)
		},
		"a capture delete of a person's Assistant": func(t *testing.T, e *testEnv, run domain.RunID) {
			browserMethodIn(t.Context(), t, e, run, control.Principal{Kind: control.PrincipalAssistant, MemberID: e.member.ID}, protocol.MethodDevArtifactDelete)
		},
		"a resume": func(t *testing.T, e *testEnv, run domain.RunID) {
			if err := e.sched.Pause(t.Context(), run, e.member.ID); err != nil {
				t.Fatal(err)
			}
			usedAt(e.sched, run, time.Now().UTC().Add(-3*24*time.Hour))
			if err := e.sched.Resume(t.Context(), run, e.member.ID); err != nil {
				t.Fatal(err)
			}
		},
		"the agent's turn": func(t *testing.T, e *testEnv, run domain.RunID) {
			e.sched.mu.Lock()
			e.sched.runs[run].reporter, e.sched.runs[run].activity = harness.ReporterFull, domain.ActivityWorking
			e.sched.mu.Unlock()
			e.sched.flushLastUsed(t.Context())
		},
		"a turn shorter than a pass": func(t *testing.T, e *testEnv, run domain.RunID) {
			e.sched.mu.Lock()
			e.sched.runs[run].lastWorking = time.Now().UTC()
			e.sched.mu.Unlock()
			e.sched.flushLastUsed(t.Context())
		},
		"bytes on a connection": func(_ *testing.T, e *testEnv, run domain.RunID) { e.sched.NoteWork(run) },
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			e, run, _ := quietTerminal(t)
			use(t, e, run)
			if used := lastUsedOf(e.sched, run); time.Since(used) > time.Minute {
				t.Fatalf("after %s the session was last used at %s, want now", name, used)
			}
		})
	}
}

func TestWhatIsNoUse(t *testing.T) {
	t.Parallel()
	for name, act := range map[string]func(*testing.T, *testEnv, domain.RunID){
		"an attach that only wakes the session": func(t *testing.T, e *testEnv, run domain.RunID) {
			if err := e.sched.WakeRun(t.Context(), run, e.member.ID); err != nil {
				t.Fatal(err)
			}
		},
		"a connection that carries nothing": func(t *testing.T, e *testEnv, run domain.RunID) {
			release, err := e.sched.HoldRunConnection(t.Context(), run)
			if err != nil {
				t.Fatal(err)
			}
			release()
		},
		"a pause": func(t *testing.T, e *testEnv, run domain.RunID) {
			if err := e.sched.Pause(t.Context(), run, e.member.ID); err != nil {
				t.Fatal(err)
			}
		},
		"a question nobody answered": func(t *testing.T, e *testEnv, run domain.RunID) {
			e.sched.mu.Lock()
			e.sched.runs[run].pendingInputs = []domain.RunInputRequest{{ID: "q-1", Kind: "question", Title: "Which database?"}}
			e.sched.runs[run].activity = domain.ActivityNeedsYou
			e.sched.mu.Unlock()
			e.sched.flushLastUsed(t.Context())
		},
		"a person's close": func(t *testing.T, e *testEnv, run domain.RunID) {
			browserMethodIn(t.Context(), t, e, run, control.Principal{Kind: control.PrincipalMember, MemberID: e.member.ID}, protocol.MethodDevBrowserClose)
		},
		"the agent's own browser call": func(t *testing.T, e *testEnv, run domain.RunID) {
			browserCall(t, e, run, control.Principal{Kind: control.PrincipalRunAgent, RunID: run})
		},
		"a read of a person's Assistant for a card": func(t *testing.T, e *testEnv, run domain.RunID) {
			browserMethodIn(ForACard(t.Context()), t, e, run, control.Principal{Kind: control.PrincipalAssistant, MemberID: e.member.ID}, protocol.MethodDevBrowserSnapshot)
			e.sched.mu.Lock()
			browsed := e.sched.runs[run].browsedAt
			e.sched.mu.Unlock()
			if !browsed.IsZero() {
				t.Errorf("a card's read kept the browser awake from %s", browsed)
			}
		},
		"output from an agent that reports nothing": func(t *testing.T, e *testEnv, run domain.RunID) {
			// Its terminal's output reads as working.
			e.sched.mu.Lock()
			e.sched.runs[run].activity = domain.ActivityWorking
			e.sched.mu.Unlock()
			e.sched.flushLastUsed(t.Context())
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			e, run, old := quietTerminal(t)
			act(t, e, run)
			if used := lastUsedOf(e.sched, run); !used.Equal(old) {
				t.Fatalf("after %s the session was last used at %s, want %s", name, used, old)
			}
		})
	}
}

// An Enhanced agent's turn moves the clock while it runs, but not while it
// waits on a person's answer to a permission card. Mail that wakes a
// sleeping session is no use, but the turn it causes is, however short.
func TestAnEnhancedTurnIsUseUnlessItWaitsOnAPerson(t *testing.T) {
	t.Parallel()
	e, _ := newSleepEnv(t)
	ctx := t.Context()
	working := e.launchACP(t, acpmock.PromptWait)
	asking := e.launchACP(t, "say pong")
	mailed := e.launchACP(t, "say pong")
	waitItems(t, e.sched, asking.ID, "the task's turn", turnEnded("end_turn", 1))
	waitItems(t, e.sched, mailed.ID, "the task's turn", turnEnded("end_turn", 1))
	if err := e.sched.WakeEnhanced(ctx, asking.ID, acpmock.PromptAskPermission); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "the permission card", func() bool { return len(e.sched.PendingInputs(asking.ID)) == 1 })
	carded := time.Now()
	waitFor(t, "the turn running", func() bool {
		sess := e.sched.acp.session(working.ID)
		return sess != nil && sess.State().TurnInFlight
	})
	e.sleepRun(t, mailed.ID)
	old := time.Now().UTC().Add(-3 * 24 * time.Hour)
	for _, run := range []domain.RunID{working.ID, asking.ID, mailed.ID} {
		usedAt(e.sched, run, old)
	}
	if err := e.sched.Wake(ctx, mailed.ID, "you have mail"); err != nil {
		t.Fatal(err)
	}
	if used := lastUsedOf(e.sched, mailed.ID); !used.Equal(old) {
		t.Fatalf("mail moved the last use to %s", used)
	}
	waitItems(t, e.sched, mailed.ID, "the mail's turn", turnEnded("end_turn", 2))
	e.sched.mu.Lock()
	entry := e.sched.runs[mailed.ID]
	e.sched.mu.Unlock()
	waitFor(t, "the agent to rest", func() bool { return !e.sched.agentAtWork(entry) })
	// As if the whole turn fell between two passes.
	usedAt(e.sched, mailed.ID, old)
	e.sched.flushLastUsed(ctx)
	if used := lastUsedOf(e.sched, working.ID); time.Since(used) > time.Minute {
		t.Fatalf("a turn in flight left the last use at %s", used)
	}
	if used := lastUsedOf(e.sched, asking.ID); used.After(carded) {
		t.Fatalf("a turn waiting on a permission card since %s moved the last use to %s", carded, used)
	}
	if used := lastUsedOf(e.sched, mailed.ID); time.Since(used) > time.Minute {
		t.Fatalf("the turn the mail caused left the last use at %s", used)
	}
}

// A connection into the sandbox, a forward or an exec, holds off its sleep
// for as long as it is open, but never its release, and opening or closing
// it is no use; a Files write in flight holds the release off.
func TestASilentForwardDoesNotHoldASandbox(t *testing.T) {
	t.Parallel()
	e, run, old := quietTerminal(t)
	release, err := e.sched.HoldRunConnection(t.Context(), run)
	if err != nil {
		t.Fatal(err)
	}
	e.sched.mu.Lock()
	entry := e.sched.runs[run]
	awake := heldAwakeLocked(entry)
	e.sched.mu.Unlock()
	if awake == "" {
		t.Fatal("an open connection let the session fall asleep")
	}
	if hold := e.sched.releaseHold(entry); hold != "" {
		t.Fatalf("an open connection held the sandbox from its release: %s", hold)
	}
	release()
	e.sched.mu.Lock()
	awakes, conns := entry.awake, entry.conns
	e.sched.mu.Unlock()
	if awakes != 0 || conns != 0 {
		t.Fatalf("after the connection closed: awake %d, connections %d", awakes, conns)
	}
	if used := lastUsedOf(e.sched, run); !used.Equal(old) {
		t.Fatalf("the connection moved the last use to %s", used)
	}
	exec := e.sched.keepAwake(run, e.member.ID, nil).(*awakeExec)
	if hold := e.sched.releaseHold(entry); hold != "" {
		t.Fatalf("an open exec held the sandbox from its release: %s", hold)
	}
	exec.done()
	files, err := e.sched.HoldRunAwake(t.Context(), run)
	if err != nil {
		t.Fatal(err)
	}
	defer files()
	if hold := e.sched.releaseHold(entry); hold == "" {
		t.Fatal("a Files write in flight did not hold the release off")
	}
}

// A sandbox started for a session that had none, here by mail, has its whole
// time from its start, so the next pass does not release it again before
// the agent's turn begins.
func TestANewSandboxStartsItsClock(t *testing.T) {
	t.Parallel()
	e, run := openWithNoSandbox(t)
	usedAt(e.sched, run.ID, time.Now().UTC().Add(-3*24*time.Hour))
	if err := e.sched.WakeRun(t.Context(), run.ID, ""); err != nil {
		t.Fatal(err)
	}
	if used := lastUsedOf(e.sched, run.ID); time.Since(used) > time.Minute {
		t.Fatalf("the new sandbox's session was last used at %s, want now", used)
	}
}

// A forward or sync opened on a session with no sandbox, such as a client
// that reconnects after a release, starts none and is no use.
func TestAConnectionStartsNoSandbox(t *testing.T) {
	t.Parallel()
	e, run := openWithNoSandbox(t)
	old := time.Now().UTC().Add(-3 * 24 * time.Hour)
	usedAt(e.sched, run.ID, old)
	if _, err := e.sched.HoldRunConnection(t.Context(), run.ID); !errors.Is(err, errNoSandbox) {
		t.Fatalf("HoldRunConnection = %v; want %v", err, errNoSandbox)
	}
	if got := e.sched.Sandbox(run.ID); got.State != protocol.SandboxNone {
		t.Fatalf("sandbox after the connection = %+v; want none", got)
	}
	if used := lastUsedOf(e.sched, run.ID); !used.Equal(old) {
		t.Fatalf("the connection moved the last use to %s", used)
	}
}

// The last use is written to the session's row, and a restart reads it back
// and does not move it.
func TestTheLastUsedTimeSurvivesARestart(t *testing.T) {
	t.Parallel()
	e, run, old := quietTerminal(t)
	ctx := t.Context()
	e.sched.mu.Lock()
	e.sched.runs[run].lastUsedSaved = time.Time{}
	e.sched.mu.Unlock()
	e.sched.flushLastUsed(ctx)
	if row, err := e.db.GetRun(ctx, run); err != nil || row.LastUsedAt == nil || !row.LastUsedAt.Equal(old) {
		t.Fatalf("row = %+v, %v; want it last used at %s", row, err, old)
	}
	if err := e.sched.Close(); err != nil {
		t.Fatal(err)
	}
	s2 := e.newScheduler(t, e.rt, newFakePTY())
	if err := s2.recoverRuns(ctx); err != nil {
		t.Fatal(err)
	}
	s2.mu.Lock()
	used, saved := s2.runs[run].lastUsed, s2.runs[run].lastUsedSaved
	s2.mu.Unlock()
	if !used.Equal(old) || !saved.Equal(old) {
		t.Fatalf("after the restart the session was last used at %s, saved %s; want %s", used, saved, old)
	}
}

// A record from before the clock starts it from when its sandbox fell
// asleep or went, or else from the restart; an ended session's has none.
func TestALastUseStartsFromTheRecord(t *testing.T) {
	t.Parallel()
	asleep, released, stored := time.Unix(1000, 0).UTC(), time.Unix(2000, 0).UTC(), time.Unix(3000, 0).UTC()
	for _, tc := range []struct {
		name string
		run  domain.Run
		sc   sidecar
		want time.Time
	}{
		{"stored", domain.Run{Status: domain.RunRunning, LastUsedAt: &stored}, sidecar{AsleepSince: &asleep}, stored},
		{"asleep", domain.Run{Status: domain.RunNeedsAttention}, sidecar{AsleepSince: &asleep}, asleep},
		{"no sandbox", domain.Run{Status: domain.RunNeedsAttention, SandboxReleasedAt: &released}, sidecar{}, released},
		{"ended", domain.Run{Status: domain.RunMerged}, sidecar{AsleepSince: &asleep}, time.Time{}},
	} {
		if got := seedLastUsed(&tc.run, tc.sc); !got.Equal(tc.want) {
			t.Errorf("%s: last use %s, want %s", tc.name, got, tc.want)
		}
	}
	before := time.Now().UTC()
	if got := seedLastUsed(&domain.Run{Status: domain.RunRunning}, sidecar{}); got.Before(before) || time.Since(got) > time.Minute {
		t.Errorf("an awake session starts its last use at %s, want now", got)
	}
}

// A person's change of the session's mode or account is a use.
func TestAModeOrAccountChangeIsUse(t *testing.T) {
	t.Parallel()
	old := time.Now().UTC().Add(-3 * 24 * time.Hour)
	t.Run("mode", func(t *testing.T) {
		t.Parallel()
		e := newSwitchEnv(t)
		run := e.launch(t, "say pong", domain.LaunchACP)
		waitItems(t, e.sched, run.ID, "the task's turn", assistantSaid("pong"))
		usedAt(e.sched, run.ID, old)
		if err := e.sched.SwitchMode(t.Context(), run.ID, e.member.ID, domain.LaunchTUI, admitNow); err != nil {
			t.Fatalf("switch to Standard: %v", err)
		}
		if used := lastUsedOf(e.sched, run.ID); time.Since(used) > time.Minute {
			t.Fatalf("after the switch the session was last used at %s, want now", used)
		}
	})
	t.Run("account", func(t *testing.T) {
		t.Parallel()
		e, _, _, _, second := newLoginMoveEnv(t, enhancedClaude)
		ctx := t.Context()
		run, err := e.sched.LaunchWithOptions(ctx, e.ws.ID, e.member.ID, e.member.ID, "", "claude", domain.LaunchACP, domain.LaunchOptions{})
		if err != nil {
			t.Fatal(err)
		}
		waitFor(t, "the conversation", func() bool {
			row, getErr := e.db.GetRun(ctx, run.ID)
			return getErr == nil && row.HarnessSessionID != ""
		})
		usedAt(e.sched, run.ID, old)
		if err = e.sched.SwitchSubscription(ctx, run.ID, e.member.ID, second, admitNow); err != nil {
			t.Fatalf("switch to another login: %v", err)
		}
		if used := lastUsedOf(e.sched, run.ID); time.Since(used) > time.Minute {
			t.Fatalf("after the switch the session was last used at %s, want now", used)
		}
	})
}
