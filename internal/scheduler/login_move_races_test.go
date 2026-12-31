package scheduler

import (
	"context"
	"errors"
	"os"
	goruntime "runtime"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/store"

	"github.com/cloudfield-ai/cloudfield/internal/acphost/acpmock"
	"github.com/cloudfield-ai/cloudfield/internal/agentstatus"
	"github.com/cloudfield-ai/cloudfield/internal/ctxlock"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/runtime"
	acp "github.com/coder/acp-go-sdk"
)

func (e *personalLoginEnv) report(t *testing.T, run domain.RunID, report agentstatus.Report) {
	t.Helper()
	if err := e.sched.ReportAgentState(t.Context(), run, report); err != nil {
		t.Fatal(err)
	}
}

// launchOwn launches Ada's TUI session on her default login and reports its conversation.
func (e *personalLoginEnv) launchOwn(t *testing.T) *domain.Run {
	t.Helper()
	run, err := e.sched.Launch(t.Context(), e.ws.ID, e.member.ID, e.member.ID, "fix it", "claude", domain.LaunchTUI)
	if err != nil {
		t.Fatal(err)
	}
	e.waitStoreStatus(t, run.ID, domain.RunRunning)
	e.report(t, run.ID, agentstatus.Report{State: agentstatus.Working, SessionID: "sess-1"})
	return run
}

func (e *personalLoginEnv) moveGap(run domain.RunID, mu *ctxlock.Mutex, gap func()) *atomic.Bool {
	old := e.rt.byName(string(run)).id
	var ran atomic.Bool
	e.rt.mu.Lock()
	e.rt.destroyHook = func(id runtime.ID) {
		if id != old || ran.Swap(true) {
			return
		}
		mu.Lock()
		defer mu.Unlock()
		gap()
	}
	e.rt.mu.Unlock()
	return &ran
}

// Removing Ada's second login while a move has chosen it and not recorded
// it is refused: the move's marker lists the session, and the move then
// lands on the login it chose.
func TestRemovingALoginAMoveChoseIsRefused(t *testing.T) {
	t.Parallel()
	e, _, notes, usage, second := newLoginMoveEnv(t, func(cfg *Config) { delete(cfg.Harnesses, "claude") })
	mu := &ctxlock.Mutex{}
	e.sched.UseSubscriptionServices(SubscriptionServices{Usage: usage, AuthorizationMu: mu, Note: notes.post})
	startScheduler(t, e.sched)
	<-e.sched.RecoveryReady()
	run := e.launchOwn(t)
	var inUse map[domain.RunID]domain.MemberID
	var inUseErr error
	ran := e.moveGap(run.ID, mu, func() { inUse, inUseErr = e.sched.LoginInUse(t.Context(), second, "claude") })
	if err := e.sched.SwitchSubscription(t.Context(), run.ID, e.member.ID, second, admitNow); err != nil {
		t.Fatal(err)
	}
	if !ran.Load() || inUseErr != nil || inUse[run.ID] != e.member.ID {
		t.Fatalf("in the gap LoginInUse = %v, %v; want the moving session, which refuses the removal", inUse, inUseErr)
	}
}
func (e *accountEnv) owe(t *testing.T, run domain.RunID, continuation string) (*supervised, *accountSwap) {
	t.Helper()
	swap := &accountSwap{From: e.member.ID, To: e.member.ID, Continuation: continuation}
	e.sched.mu.Lock()
	defer e.sched.mu.Unlock()
	entry := e.sched.runs[run]
	entry.accountSwap = swap
	if err := e.sched.writeSidecar(entry.sidecar()); err != nil {
		t.Fatal(err)
	}
	return entry, swap
}

func (e *accountEnv) marker(entry *supervised) (swap *accountSwap, sending bool) {
	e.sched.mu.Lock()
	defer e.sched.mu.Unlock()
	if entry.accountSwap != nil {
		sending = entry.accountSwap.Sending
	}
	return entry.accountSwap, sending
}

// A send for one move neither marks nor clears the marker of the move that
// replaced it, and sends nothing.
func TestAContinuationIsSentOnlyForItsOwnMove(t *testing.T) {
	t.Parallel()
	e, rt, _ := newSubscriptionEnv(t, enhancedClaude)
	run, err := e.sched.Launch(t.Context(), e.ws.ID, e.member.ID, e.member.ID, "", "claude", domain.LaunchACP)
	if err != nil {
		t.Fatal(err)
	}
	waitFor(t, "session", func() bool { return e.sched.acp.session(run.ID) != nil })
	entry, later := e.owe(t, run.ID, "the later move's continuation")
	e.sched.acp.sendContinuation(entry, &accountSwap{From: e.member.ID, To: e.member.ID, Continuation: "the earlier move's continuation"})
	if got, sending := e.marker(entry); got != later || sending {
		t.Fatalf("marker %+v, sending %v; want the later move's, still owed", got, sending)
	}
	if prompts := sentPrompts(t, rt.all()[0]); len(prompts) != 0 {
		t.Fatalf("prompts %q; want none", prompts)
	}
}

// A continuation whose prompt the closing session refused before any of it
// reached the agent stays owed.
func TestAContinuationTheAgentNeverGotStaysOwed(t *testing.T) {
	t.Parallel()
	e, _, _ := newSubscriptionEnv(t, enhancedClaude)
	run, err := e.sched.Launch(t.Context(), e.ws.ID, e.member.ID, e.member.ID, "", "claude", domain.LaunchACP)
	if err != nil {
		t.Fatal(err)
	}
	waitFor(t, "session", func() bool { return e.sched.acp.session(run.ID) != nil })
	entry, swap := e.owe(t, run.ID, "Continue the task where you stopped.")
	sess := e.sched.acp.session(run.ID)
	if err = sess.Close(); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "the session gone", func() bool { return e.sched.acp.session(run.ID) == nil })
	// As between finding the session live and sending to it.
	e.sched.acp.mu.Lock()
	e.sched.acp.runs[run.ID].session = sess
	e.sched.acp.mu.Unlock()
	e.sched.acp.sendContinuation(entry, swap)
	sc, err := e.sched.readSidecar(run.ID)
	if got, sending := e.marker(entry); got != swap || sending || err != nil || sc.AccountSwap == nil || sc.AccountSwap.Sending {
		t.Fatalf("marker %+v, sending %v, sidecar %+v, %v; want the continuation still owed", got, sending, sc.AccountSwap, err)
	}
}

// An owed continuation goes to the session once it comes up again in this
// server process; a member's prompt to the conversation first means it is
// not sent late, and the session's log says so.
func TestAnOwedContinuationGoesOnlyToAConversationThatWaited(t *testing.T) {
	t.Parallel()
	const continuation = "Continue the task where you stopped."
	for _, tc := range []string{"the session comes up again", "a member prompts first"} {
		t.Run(tc, func(t *testing.T) {
			t.Parallel()
			e, rt, _ := newSubscriptionEnv(t, enhancedClaude)
			run, err := e.sched.Launch(t.Context(), e.ws.ID, e.member.ID, e.member.ID, "", "claude", domain.LaunchACP)
			if err != nil {
				t.Fatal(err)
			}
			waitFor(t, "session", func() bool { return e.sched.acp.session(run.ID) != nil })
			entry, _ := e.owe(t, run.ID, continuation)
			if tc == "a member prompts first" {
				if _, err = e.sched.Inject(t.Context(), run.ID, e.member.ID, domain.AgentPrompt{Text: "say pong"}, false, nil); err != nil {
					t.Fatal(err)
				}
				waitFor(t, "the notice", func() bool {
					log, readErr := os.ReadFile(e.pty.ItemLogPath(run.ID))
					return readErr == nil && strings.Contains(string(log), "the continuation prompt was not sent because the conversation went on without it")
				})
				time.Sleep(200 * time.Millisecond)
				if got, _ := e.marker(entry); got != nil || !slices.Equal(sentPrompts(t, rt.all()[0]), []string{"say pong"}) {
					t.Fatalf("marker %+v, prompts %q; want the member's prompt alone and the marker dropped", got, sentPrompts(t, rt.all()[0]))
				}
				return
			}
			// Sent to the agent directly, not as a member's prompt.
			_, _ = e.sched.acp.session(run.ID).Prompt(t.Context(), []acp.ContentBlock{acp.TextBlock(acpmock.PromptLoseSession)}, false, nil)
			waitFor(t, "the continuation in the restored session", func() bool {
				execs := rt.all()
				got, _ := e.marker(entry)
				return len(execs) == 2 && slices.Equal(sentPrompts(t, execs[1]), []string{continuation}) && got == nil
			})
		})
	}
}

// The record that a continuation is being sent is made durable, its
// directory entry included, before the send: a state directory that cannot
// be synced leaves the continuation owed and unsent.
func TestAContinuationIsSentOnlyOnceItsRecordIsDurable(t *testing.T) {
	t.Parallel()
	if os.Geteuid() == 0 {
		t.Skip("root opens a directory whatever its mode")
	}
	e, rt, _ := newSubscriptionEnv(t, enhancedClaude)
	run, err := e.sched.Launch(t.Context(), e.ws.ID, e.member.ID, e.member.ID, "", "claude", domain.LaunchACP)
	if err != nil {
		t.Fatal(err)
	}
	waitFor(t, "session", func() bool { return e.sched.acp.session(run.ID) != nil })
	entry, swap := e.owe(t, run.ID, "Continue the task where you stopped.")
	// Files can still be written and renamed in it, but it cannot be opened
	// to be synced.
	if err = os.Chmod(e.cfg.StateDir, 0o300); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(e.cfg.StateDir, 0o700) })
	e.sched.acp.sendContinuation(entry, swap)
	if err = os.Chmod(e.cfg.StateDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if got, sending := e.marker(entry); got != swap || sending || len(sentPrompts(t, rt.all()[0])) != 0 {
		t.Fatalf("marker %+v, sending %v, prompts %q; want the continuation owed and unsent", got, sending, sentPrompts(t, rt.all()[0]))
	}
}

// Mail that wakes the replacement as its conversation is restored, after a
// move or after a restart that found the continuation owed, waits for the
// continuation: the agent is told of the move first and gets the mail after
// that turn, and no notice says the conversation went on without it.
func TestMailWaitsForTheContinuation(t *testing.T) {
	t.Parallel()
	server := withServerBinary(fakeServerBinary(t, "#!/bin/sh\necho cloudfield\n"))
	for _, after := range []string{"move", "restart"} {
		t.Run(after, func(t *testing.T) {
			t.Parallel()
			e, rt, _, _, second := newLoginMoveEnv(t, func(cfg *Config) {
				enhancedClaude(cfg)
				server(cfg)
			})
			coord, binDir := withCoordination(t, e.testEnv)
			// The first prompt carries the session's instructions.
			run, err := e.sched.Launch(t.Context(), e.ws.ID, e.member.ID, e.member.ID, "say pong", "claude", domain.LaunchACP)
			if err != nil {
				t.Fatal(err)
			}
			waitItems(t, e.sched, run.ID, "the task's turn", turnEnded("end_turn", 1))
			// The turn log precedes the idle update. Let that update finish before
			// it can overwrite the move's working state or the restart's marker.
			waitFor(t, "the task's turn applied", func() bool { return slices.Contains(coord.idleWakeRuns(), run.ID) })
			sched, continuation := e.sched, continuedOnSecond
			if after == "restart" {
				if err = e.sched.Close(); err != nil {
					t.Fatal(err)
				}
				sc, scErr := e.sched.readSidecar(run.ID)
				if scErr != nil {
					t.Fatal(scErr)
				}
				continuation = "Continue on the restarted server."
				sc.AccountSwap = &accountSwap{From: e.member.ID, To: e.member.ID, Continuation: continuation, Container: sc.ContainerID}
				if err = e.sched.writeSidecar(sc); err != nil {
					t.Fatal(err)
				}
				cfg := e.cfg
				cfg.PTY = newFakePTY()
				cfg.PTY.(*fakePTY).logDir = e.pty.logDir
				if sched, err = New(cfg); err != nil {
					t.Fatal(err)
				}
				t.Cleanup(func() { _ = sched.Close() })
			}
			before := len(rt.all())
			// Coordination wakes an idle session whenever mail arrives. Idle
			// is read before the marker, which only the move's end clears.
			var early atomic.Bool
			go func() {
				for t.Context().Err() == nil {
					if len(rt.all()) > before && sched.IdleEnhanced(run.ID) {
						sched.mu.Lock()
						swap := sched.runs[run.ID].accountSwap
						early.Store(swap != nil && swap.Continuation != "")
						sched.mu.Unlock()
						_ = sched.WakeEnhanced(context.Background(), run.ID, "unread mail")
						return
					}
					goruntime.Gosched()
				}
			}()
			if after == "restart" {
				sched.UseCoordination(coord, binDir)
				startScheduler(t, sched)
			} else {
				e.switchDuringTurn(t, run.ID, second)
			}
			waitFor(t, "the continuation, then the mail", func() bool {
				execs := rt.all()
				return len(execs) > before && len(sentPrompts(t, execs[len(execs)-1])) == 2
			})
			execs := rt.all()
			log, err := os.ReadFile(e.pty.ItemLogPath(run.ID))
			if got := sentPrompts(t, execs[len(execs)-1]); !slices.Equal(got, []string{continuation, "unread mail"}) || early.Load() || err != nil || strings.Contains(string(log), "went on without it") {
				t.Fatalf("the replacement was prompted %q, idle while owed %v (log read: %v); want the continuation, then the mail, and no skipped continuation", got, early.Load(), err)
			}
		})
	}
}

// Mail is not handed to the agent a move holds, which the move would stop
// mid-turn.
func TestMailDuringAMoveIsNotDelivered(t *testing.T) {
	t.Parallel()
	e, rt, _, _, second := newLoginMoveEnv(t, enhancedClaude)
	run, err := e.sched.Launch(t.Context(), e.ws.ID, e.member.ID, e.member.ID, "", "claude", domain.LaunchACP)
	if err != nil {
		t.Fatal(err)
	}
	waitFor(t, "session", func() bool { return e.sched.acp.session(run.ID) != nil })
	first := rt.all()[0]
	var wakeErr error
	e.moveGap(run.ID, &ctxlock.Mutex{}, func() {
		wakeErr = e.sched.WakeEnhanced(context.Background(), run.ID, "unread mail")
	})
	e.switchLogin(t, run.ID, second)
	waitFor(t, "the session on the second login", func() bool {
		row, rowErr := e.db.GetRun(t.Context(), run.ID)
		return rowErr == nil && row.Account() == second
	})
	if !errors.Is(wakeErr, errACPBusy) || len(sentPrompts(t, first)) != 0 {
		t.Fatalf("wake during the move: %v; the replaced agent was prompted %q; want it refused", wakeErr, sentPrompts(t, first))
	}
}

// A continuation is not marked as being sent once another move holds the
// session: that move would stop the agent it went to.
func TestNoContinuationIsSentWhileAMoveHoldsTheSession(t *testing.T) {
	t.Parallel()
	e, _, _, _, _ := newLoginMoveEnv(t, enhancedClaude)
	run, err := e.sched.Launch(t.Context(), e.ws.ID, e.member.ID, e.member.ID, "", "claude", domain.LaunchACP)
	if err != nil {
		t.Fatal(err)
	}
	waitFor(t, "session", func() bool { return e.sched.acp.session(run.ID) != nil })
	swap := &accountSwap{From: e.member.ID, To: e.member.ID, Continuation: "Continue."}
	e.sched.mu.Lock()
	entry := e.sched.runs[run.ID]
	entry.accountSwap, entry.moving = swap, true
	e.sched.mu.Unlock()
	if e.sched.acp.markSending(entry, swap) {
		t.Fatal("the continuation was marked as being sent while a move held the session")
	}
	e.sched.mu.Lock()
	entry.accountSwap, entry.moving = nil, false
	e.sched.mu.Unlock()
}

func TestRestartAtEachStepOfALoginMove(t *testing.T) {
	t.Parallel()
	for _, step := range []string{"marker written", "old container removed", "row recorded, old container", "new container started", "continuation being sent"} {
		t.Run(step, func(t *testing.T) {
			t.Parallel()
			e, rt, notes, usage, second := newLoginMoveEnv(t, enhancedClaude)
			run, err := e.sched.Launch(t.Context(), e.ws.ID, e.member.ID, e.member.ID, "", "claude", domain.LaunchACP)
			if err != nil {
				t.Fatal(err)
			}
			waitFor(t, "session", func() bool { return e.sched.acp.session(run.ID) != nil })
			const asked = "keep going"
			if _, err = e.sched.Inject(t.Context(), run.ID, e.member.ID, domain.AgentPrompt{Text: asked}, false, nil); err != nil {
				t.Fatal(err)
			}
			moved := step == "new container started" || step == "continuation being sent"
			if moved {
				e.switchLogin(t, run.ID, second)
				waitFor(t, "the move settled", func() bool {
					row, rowErr := e.db.GetRun(t.Context(), run.ID)
					sc, scErr := e.sched.readSidecar(run.ID)
					_, liveErr := e.sched.acp.live(t.Context(), run.ID)
					return rowErr == nil && scErr == nil && liveErr == nil && row.Account() == second && sc.AccountSwap == nil
				})
			}
			if err = e.sched.Close(); err != nil {
				t.Fatal(err)
			}
			sc, err := e.sched.readSidecar(run.ID)
			if err != nil {
				t.Fatal(err)
			}
			swap := &accountSwap{From: e.member.ID, To: e.member.ID, ToLogin: second.Login, Continuation: continuedOnSecond}
			switch step {
			case "marker written":
				sc.UsageLimit = "Usage limit reached"
			case "old container removed":
				sc.ContainerID = ""
			case "row recorded, old container":
				if _, err = e.db.SetRunAccount(t.Context(), run.ID, second, false, store.RunAccountManualReason, time.Now()); err != nil {
					t.Fatal(err)
				}
			case "new container started":
				swap.Container = sc.ContainerID
			case "continuation being sent":
				swap.Container, swap.Sending = sc.ContainerID, true
			}
			sc.AccountSwap = swap
			if err = e.sched.writeSidecar(sc); err != nil {
				t.Fatal(err)
			}
			before := len(rt.all())
			cfg := e.cfg
			cfg.PTY = newFakePTY()
			cfg.PTY.(*fakePTY).logDir = e.pty.logDir
			s2, err := New(cfg)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = s2.Close() })
			s2.UseSubscriptionServices(SubscriptionServices{Usage: usage, AuthorizationMu: &ctxlock.Mutex{}, Note: notes.post})
			startScheduler(t, s2)

			sent := func() (continuations, prompts int) {
				for _, exec := range rt.all()[before:] {
					for _, text := range sentPrompts(t, exec) {
						switch text {
						case continuedOnSecond:
							continuations++
						case asked:
							prompts++
						}
					}
				}
				return continuations, prompts
			}
			switch step {
			case "old container removed", "row recorded, old container":
				e.waitStoreStatus(t, run.ID, domain.RunInterrupted)
				if e.containerCount() != 0 || len(rt.all()) != before {
					t.Fatalf("%d containers and %d new agents after the restart; want none", e.containerCount(), len(rt.all())-before)
				}
				return
			case "marker written":
				row := e.waitSpent(t, run.ID)
				if row.Account() != domain.AccountOf(e.member.ID) {
					t.Fatalf("the limit changed the recorded login: %s", row.Account())
				}
				return
			case "new container started":
				waitFor(t, "the owed continuation", func() bool {
					continuations, _ := sent()
					return continuations == 1
				})
			case "continuation being sent":
				waitFor(t, "the notice", func() bool {
					log, readErr := os.ReadFile(e.pty.ItemLogPath(run.ID))
					return readErr == nil && strings.Contains(string(log), "The session moved to Ada (second); the continuation prompt may not have been delivered.")
				})
			}
			waitFor(t, "the marker cleared", func() bool {
				sc, scErr := s2.readSidecar(run.ID)
				return scErr == nil && sc.AccountSwap == nil
			})
			time.Sleep(200 * time.Millisecond)
			continuations, prompts := sent()
			want := 1
			if step == "continuation being sent" {
				want = 0
			}
			row, err := e.db.GetRun(t.Context(), run.ID)
			c := e.rt.byName(string(run.ID))
			switch {
			case err != nil || row.Status.Terminal() || row.Account() != second:
				t.Fatalf("run = %+v, %v; want it live on the second login", row, err)
			case c == nil || e.containerCount() != 1 || !e.mountsLogin(t, c.spec, second):
				t.Fatalf("%d containers; want one, mounting the second login the row records", e.containerCount())
			case continuations != want || prompts != 0:
				t.Fatalf("after the restart %d continuations and %d user prompts; want %d and none", continuations, prompts, want)
			}
		})
	}
}

func TestAccountReservationRechecksHelperHolds(t *testing.T) {
	t.Parallel()
	e, _, notes, usage, second := newLoginMoveEnv(t, func(cfg *Config) { delete(cfg.Harnesses, "claude") })
	e.sched.UseSubscriptionServices(SubscriptionServices{Usage: usage, AuthorizationMu: &ctxlock.Mutex{}, Note: notes.post})
	startScheduler(t, e.sched)
	<-e.sched.RecoveryReady()
	run := e.launchOwn(t)
	e.sched.mu.Lock()
	entry := e.sched.runs[run.ID]
	// A launch took a place after tryMove checked the VM.
	entry.helperHolds++
	e.sched.mu.Unlock()
	move := accountMove{actor: e.member.ID, target: second}
	_, err := e.sched.chooseMove(t.Context(), entry, e.sched.subscriptionServices(), move, run.ID, run.Account())
	e.sched.mu.Lock()
	e.sched.dropHelperHoldLocked(run.ID)
	reserved := entry.accountSwap != nil
	e.sched.mu.Unlock()
	if err == nil || !strings.Contains(err.Error(), "shares its VM") || reserved {
		t.Fatalf("move with a helper hold: reserved=%v, error=%v", reserved, err)
	}
}
