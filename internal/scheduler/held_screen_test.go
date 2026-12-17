package scheduler

import (
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/runtime"
	"github.com/3xDevOps/cloudfield/internal/store"
)

func heldTexts(s *Scheduler, run domain.RunID) []string {
	s.parkedMu.Lock()
	defer s.parkedMu.Unlock()
	var held []string
	if q := s.parked[run]; q != nil {
		for _, p := range q.prompts {
			held = append(held, p.prompt.Text)
		}
	}
	return held
}

// A message held for a resumed terminal agent is typed only once the
// agent's screen takes input: not while it prints, shows a question, is
// paused or switches mode. Until then it stays held, its author can take it
// back, and the agent gets it once the screen takes input.
func TestAHeldMessageWaitsUntilTheAgentsScreenTakesInput(t *testing.T) {
	t.Parallel()
	// Long enough for the condition to be set once Resume returns.
	const settle = 1500 * time.Millisecond
	for name, hold := range map[string]func(e *switchEnv, run domain.RunID, on bool){
		"it prints": func(e *switchEnv, run domain.RunID, on bool) {
			sess := e.pty.session(run)
			sess.mu.Lock()
			sess.printing = on
			sess.mu.Unlock()
		},
		"it asks a question": func(e *switchEnv, run domain.RunID, on bool) {
			e.sched.mu.Lock()
			defer e.sched.mu.Unlock()
			e.sched.runs[run].pendingInputs = nil
			if on {
				e.sched.runs[run].pendingInputs = []domain.RunInputRequest{{ID: "q-1", Kind: "question", Title: "Which database?"}}
			}
		},
		"it is paused": func(e *switchEnv, run domain.RunID, on bool) {
			e.sched.mu.Lock()
			defer e.sched.mu.Unlock()
			e.sched.runs[run].paused = on
		},
		"it switches mode": func(e *switchEnv, run domain.RunID, on bool) {
			e.sched.mu.Lock()
			e.sched.runs[run].switching = ""
			if on {
				e.sched.runs[run].switching = domain.LaunchACP
			}
			e.sched.mu.Unlock()
			if !on {
				e.sched.unpark(run)
			}
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			e, run := bootEnv(t, func(cfg *Config) { cfg.agentSettle = settle })
			room, post := heldRoom(t, e.testEnv, run)
			ids := []string{post("run the tests again"), post("then push"), post("and tag it")}
			if err := e.sched.Resume(t.Context(), run, e.member.ID); err != nil {
				t.Fatalf("Resume: %v", err)
			}
			hold(e, run, true)
			time.Sleep(2 * settle)
			if typed := e.typed(run); len(typed) != 0 {
				t.Fatalf("typed %q while %s; want nothing", typed, name)
			}
			// One held behind a change under way has no cause to take it
			// back from.
			if name != "it switches mode" {
				if _, err := room.TakeBack(t.Context(), e.ws.ID, run, ids[2], e.member.ID); err != nil {
					t.Fatalf("take back the last held message while %s: %v", name, err)
				}
			} else if !e.sched.TakeBackHeld(run, ids[2]) {
				t.Fatal("the last held message is not held while the mode switches")
			}
			if held := heldTexts(e.sched, run); !slices.Equal(held, []string{"run the tests again", "then push"}) {
				t.Fatalf("held while %s: %q; want both left in order", name, held)
			}
			hold(e, run, false)
			waitFor(t, "both messages typed", func() bool { return len(e.typed(run)) == 2 })
			if typed := e.typed(run); !strings.HasPrefix(typed[0], fromCloudfield) || !strings.HasSuffix(typed[0], "\n\nrun the tests again") || typed[1] != "then push" {
				t.Fatalf("typed %q; want the first behind the line about the new sandbox, then the second", typed)
			}
			for _, id := range ids[:2] {
				waitCause(t, e.testEnv, id, "", store.AgentDelivered)
			}
		})
	}
}

// A held message whose agent exits as it is typed may not have reached the
// agent: it reads uncertain, and the message behind it stays held and says
// it waits for the agent.
func TestAHeldMessageTypedAsTheAgentExitsReadsUncertain(t *testing.T) {
	t.Parallel()
	e, run := bootEnv(t)
	_, post := heldRoom(t, e.testEnv, run)
	first, second := post("run the tests again"), post("then push")
	var exited atomic.Bool
	e.rt.mu.Lock()
	supervisor := e.rt.execHandler
	e.rt.execHandler = func(id runtime.ID, argv []string) (int, string, error) {
		if slices.Contains(argv, supervisorStateFile) && exited.Load() {
			return 0, "exited 1\n", nil
		}
		return supervisor(id, argv)
	}
	e.rt.mu.Unlock()
	e.pty.onInject = func(domain.RunID, string) { exited.Store(true) }
	if err := e.sched.Resume(t.Context(), run, e.member.ID); err != nil {
		t.Fatalf("Resume: %v", err)
	}
	waitFor(t, "the first message settled", func() bool {
		m, err := e.db.GetRoomMessage(t.Context(), first)
		return err == nil && m.State == store.RoomMessageUncertain
	})
	waitCause(t, e.testEnv, second, store.CauseAgentNotRunning, store.AgentQueued)
	if typed := e.typed(run); len(typed) != 1 || !strings.HasSuffix(typed[0], "run the tests again") {
		t.Fatalf("typed %q; want the first message alone", typed)
	}
}

// A held message whose write would start too long after the read that saw
// the agent run is not written then: it is read and typed again, once.
func TestAHeldMessageIsWrittenOnlyRightAfterTheAgentIsSeenRunning(t *testing.T) {
	t.Parallel()
	e, run := bootEnv(t)
	var d delivery
	e.send(t, run, "run the tests again", &d)
	var calls atomic.Int64
	e.pty.onInject = func(domain.RunID, string) {
		if calls.Add(1) == 1 {
			time.Sleep(heldWriteWithin + 200*time.Millisecond)
		}
	}
	if err := e.sched.Resume(t.Context(), run, e.member.ID); err != nil {
		t.Fatalf("Resume: %v", err)
	}
	waitFor(t, "the message settled", func() bool { _, ok := d.got("run the tests again"); return ok })
	if err, _ := d.got("run the tests again"); err != nil {
		t.Fatalf("the message ended as %v; want it delivered", err)
	}
	if typed, n := e.typed(run), calls.Load(); len(typed) != 1 || n != 2 {
		t.Fatalf("typed %q in %d attempts; want the late write dropped and the message typed once on the next", typed, n)
	}
}
