package scheduler

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	acp "github.com/coder/acp-go-sdk"

	"github.com/3xDevOps/cloudfield/internal/acphost/acpmock"
	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/runtime"
)

// agentsIn counts the agents started in VM cid.
func agentsIn(rt *spareRuntime, cid runtime.ID) int {
	n := 0
	for _, exec := range rt.all() {
		if exec.identity.ContainerID == cid {
			n++
		}
	}
	return n
}

// A server restart keeps a ready spare as it waits: its VM stays halted,
// nothing is published about it and its agent hears nothing. The member's
// next launch of its kind claims it from the next server, which attaches to
// the agent the last one started and initialized, starts none, and opens
// that agent's first conversation as a cold launch opens its own.
func TestARestartKeepsAReadySpareAndTheNextLaunchClaimsIt(t *testing.T) {
	t.Parallel()
	e, rt := newSpareEnv(t)
	first := e.launchClaude(t, "say pong", domain.LaunchOptions{})
	waitItems(t, e.sched, first.ID, "the first task's turn", turnEnded("end_turn", 1))
	spare := e.waitSpare(t)
	cid := e.cid(t, spare)
	agents := agentsIn(rt, cid)
	agent := e.agentOf(t, rt.all(), spare)
	sub := e.subscribe(t)
	e.sched = e.restartACP(t)
	withCoordination(t, e)
	if !rt.Halted(t.Context(), cid) || rt.halts.unhalts.Load() != 0 {
		t.Fatalf("the restart left the spare's VM halted %v after %d unhalts, want it halted and never run", rt.Halted(t.Context(), cid), rt.halts.unhalts.Load())
	}
	if waiting := agent.heard(t); len(waiting) != 1 || !strings.HasPrefix(waiting[0], acp.AgentMethodInitialize+" ") {
		t.Fatalf("the kept spare's agent heard %q, want the last server's initialize alone", waiting)
	}
	if kept := e.spare(); kept != spare {
		t.Fatalf("the next server keeps spare %q, want %s", kept, spare)
	}
	for len(sub.Events()) > 0 {
		if ev := <-sub.Events(); ev.RunID == spare {
			t.Fatalf("the restart published %+v about the spare", ev)
		}
	}
	claimed := e.launchClaude(t, "say pong", domain.LaunchOptions{})
	if claimed.ID != spare || e.cid(t, spare) != cid {
		t.Fatalf("the launch after the restart made %s in VM %s, want the spare %s in VM %s", claimed.ID, e.cid(t, claimed.ID), spare, cid)
	}
	waitItems(t, e.sched, spare, "the claimed task's turn", turnEnded("end_turn", 1))
	if want, got := e.agentOf(t, rt.all(), first.ID).heard(t, first.ID), agent.heard(t, spare); !slices.Equal(got, want) {
		t.Fatalf("the kept spare's agent heard\n%s\nand the cold launch's\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	if rt.Halted(t.Context(), cid) || rt.halts.unhalts.Load() != 1 || agentsIn(rt, cid) != agents {
		t.Fatalf("the claimed session's VM is halted %v after %d unhalts and %d agents started in it, want it running with the spare's agent",
			rt.Halted(t.Context(), cid), rt.halts.unhalts.Load(), agentsIn(rt, cid)-agents)
	}
	waitFor(t, "the member's session adopted", func() bool { return e.sched.acp.session(first.ID) != nil })
}

// A launch that claims a spare the last server left attaches to its agent
// before it returns, and still returns before that agent has the task,
// which it gets once. A spare whose agent cannot be attached to as it
// waited is missed while it is nobody's session: the launch starts cold,
// and its task goes once, to the agent it starts.
func TestAClaimAfterARestartGivesItsTaskOnceBehindTheLaunch(t *testing.T) {
	for name, tc := range map[string]struct {
		// down runs while no server does, and up once the next one has.
		down, up func(t *testing.T, e *testEnv, spare domain.RunID, cid runtime.ID)
		reason   string
	}{
		"its agent is attached to": {},
		"its sandbox cannot be attached to": {reason: "attach to its sandbox", up: func(_ *testing.T, e *testEnv, _ domain.RunID, cid runtime.ID) {
			var refuse func(context.Context, runtime.ID) (runtime.Attachment, error)
			refuse = func(ctx context.Context, id runtime.ID) (runtime.Attachment, error) {
				if id == cid {
					return nil, errors.New("fake runtime: attach failed")
				}
				e.rt.mu.Lock()
				e.rt.attachHook = nil
				e.rt.mu.Unlock()
				att, err := e.rt.Attach(ctx, id)
				e.rt.mu.Lock()
				e.rt.attachHook = refuse
				e.rt.mu.Unlock()
				return att, err
			}
			e.rt.mu.Lock()
			e.rt.attachHook = refuse
			e.rt.mu.Unlock()
		}},
		"its agent's keeper refuses the next server": {reason: "reattach to its agent", down: func(t *testing.T, e *testEnv, spare domain.RunID, _ runtime.ID) {
			sc, err := e.sched.readSidecar(spare)
			if err != nil {
				t.Fatal(err)
			}
			keeper := *sc.AgentKeeper
			keeper.Token = "another"
			sc.AgentKeeper = &keeper
			if err = e.sched.writeSidecar(sc); err != nil {
				t.Fatal(err)
			}
		}},
	} {
		t.Run(name, func(t *testing.T) {
			logs := captureLog(t)
			e, rt := newSpareEnv(t)
			e.opened(t, e.launchClaude(t, "say pong", domain.LaunchOptions{}).ID)
			spare := e.waitSpare(t)
			cid := e.cid(t, spare)
			agent := rt.all()[len(rt.all())-1]
			agents := agentsIn(rt, cid)
			e.sched = e.restartAfter(t, func() {
				if tc.down != nil {
					tc.down(t, e, spare, cid)
				}
			})
			if kept := e.spare(); kept != spare {
				t.Fatalf("the next server keeps spare %q, want %s", kept, spare)
			}
			if tc.up != nil {
				tc.up(t, e, spare, cid)
			}
			began := time.Now()
			launched := e.launchClaude(t, acpmock.PromptWait, domain.LaunchOptions{})
			took := time.Since(began)
			if tc.reason != "" {
				if launched.ID == spare {
					t.Fatalf("the launch claimed spare %s, whose agent it could not attach to", spare)
				}
				if lines := logs.of("scheduler: launch missed the spare session", spare); len(lines) != 1 || !strings.Contains(lines[0], tc.reason) {
					t.Fatalf("the launch logged %q about missing the spare, want one line with %q", lines, tc.reason)
				}
				vm := e.cid(t, launched.ID)
				waitFor(t, "the task at the agent the launch started", func() bool {
					return slices.ContainsFunc(rt.all(), func(exec *acpExec) bool {
						return exec.identity.ContainerID == vm && slices.Equal(sentPrompts(t, exec), []string{acpmock.PromptWait})
					})
				})
				if got, opened := sentPrompts(t, agent), agent.wire.conversations(); len(got) != 0 || opened != 0 || agentsIn(rt, cid) != agents {
					t.Fatalf("the missed spare's agent was prompted %q in %d conversations and %d agents started in its VM, want nothing",
						got, opened, agentsIn(rt, cid)-agents)
				}
				return
			}
			if launched.ID != spare || took >= 1500*time.Millisecond {
				t.Fatalf("the launch made %s after %s, want the spare %s before its agent's 1.5 s to take the task ran out", launched.ID, took, spare)
			}
			e.opened(t, spare)
			row, err := e.db.GetRun(t.Context(), spare)
			if err != nil || row.HarnessSessionID == "" {
				t.Fatalf("claimed row = %+v, %v; want its agent session recorded once the task was sent", row, err)
			}
			if got, opened := sentPrompts(t, agent), agent.wire.conversations(); !slices.Equal(got, []string{acpmock.PromptWait}) || opened != 1 || agentsIn(rt, cid) != agents {
				t.Fatalf("the spare's agent was prompted %q in %d conversations and %d agents started in its VM, want the task once in one conversation at the agent the last server started",
					got, opened, agentsIn(rt, cid)-agents)
			}
		})
	}
}

// A lead's spare is kept as that lead's: its next subsession is reserved
// under the spare's session ID and claims it from the next server.
func TestARestartKeepsALeadsSpareForItsNextSubsession(t *testing.T) {
	t.Parallel()
	e, _ := newSpareEnv(t)
	parent, spare := leadWithSpare(t, e)
	vm := e.cid(t, spare)
	e.sched = e.restartACP(t)
	e.reserve(t, parent, spare)
	second, err := e.subsession(t, parent, "second", spare, testBaseCommit)
	if err != nil {
		t.Fatal(err)
	}
	if second.ID != spare || e.cid(t, spare) != vm {
		t.Fatalf("the subsession is %s in VM %s, want its spare %s in VM %s", second.ID, e.cid(t, spare), spare, vm)
	}
}

// A spare on an account shared with its member is kept while the share
// stands. What removes a spare from a running server removes one the last
// server left: nobody claims it, and its VM and row are gone.
func TestARestartRemovesASpareItMayNotKeep(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		down func(t *testing.T, e *testEnv, grace *domain.Member, spare domain.RunID)
		kept bool
	}{
		"nothing changed while no server ran": {kept: true, down: func(*testing.T, *testEnv, *domain.Member, domain.RunID) {}},
		"the share of its account was revoked while no server ran": {down: func(t *testing.T, e *testEnv, grace *domain.Member, _ domain.RunID) {
			if _, err := e.db.RevokeAccountShare(t.Context(), grace.ID, e.member.ID); err != nil {
				t.Fatal(err)
			}
		}},
		"its guest speaks another protocol than the next server": {down: func(t *testing.T, e *testEnv, _ *domain.Member, spare domain.RunID) {
			sc, err := e.sched.readSidecar(spare)
			if err != nil {
				t.Fatal(err)
			}
			sc.Spare.Guest++
			if err = e.sched.writeSidecar(sc); err != nil {
				t.Fatal(err)
			}
		}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			e, rt := newSpareEnv(t)
			grace, _ := spareOnGrace(t, e)
			spare := e.spare()
			cid := e.cid(t, spare)
			e.sched = e.restartAfter(t, func() { tc.down(t, e, grace, spare) })
			if kept := e.spare(); tc.kept {
				if kept != spare || !rt.Halted(t.Context(), cid) {
					t.Fatalf("the next server keeps spare %q, halted %v; want %s as it waited", kept, rt.Halted(t.Context(), cid), spare)
				}
				return
			} else if kept != "" {
				t.Fatalf("the next server keeps spare %s, want none", kept)
			}
			e.waitNoSpares(t)
			if _, err := rt.get(cid); !errors.Is(err, runtime.ErrNotFound) {
				t.Fatalf("the spare's VM: %v, want it gone", err)
			}
			e.nothingPublished(t, spare)
		})
	}
}

// The first restart onto a server that keeps spares finds spares with no
// record for it. It removes each and logs why.
func TestARestartLogsWhyItRemovesASpare(t *testing.T) {
	logs := captureLog(t)
	e, _ := newSpareEnv(t)
	spareOnGrace(t, e)
	spare := e.spare()
	e.sched = e.restartAfter(t, func() {
		sc, err := e.sched.readSidecar(spare)
		if err != nil {
			t.Fatal(err)
		}
		sc.Spare = nil
		if err = e.sched.writeSidecar(sc); err != nil {
			t.Fatal(err)
		}
	})
	e.waitNoSpares(t)
	lines := logs.of("scheduler: recovery: removed a spare session the last server left", spare)
	if len(lines) != 1 || !strings.Contains(lines[0], "kept no record of it") {
		t.Fatalf("the next server logged %q about removing the spare, want one line with the reason", lines)
	}
}

// A kept spare is removed whether or not its guest answers: the removal
// asks nothing of its agent, which goes with its VM.
func TestAKeptSpareWhoseGuestDoesNotAnswerIsRemoved(t *testing.T) {
	t.Parallel()
	e, rt := newSpareEnv(t)
	e.opened(t, e.launchClaude(t, "say pong", domain.LaunchOptions{}).ID)
	spare := e.waitSpare(t)
	cid := e.cid(t, spare)
	e.sched = e.restartACP(t)
	if kept := e.spare(); kept != spare {
		t.Fatalf("the next server keeps spare %q, want %s", kept, spare)
	}
	e.rt.mu.Lock()
	e.rt.attachHook = func(ctx context.Context, _ runtime.ID) (runtime.Attachment, error) {
		<-ctx.Done()
		return nil, ctx.Err()
	}
	e.rt.mu.Unlock()
	e.sched.DropSpares(t.Context(), e.member.ID, false)
	e.waitNoSpares(t)
	if _, err := rt.get(cid); !errors.Is(err, runtime.ErrNotFound) {
		t.Fatalf("the spare's VM: %v, want it gone", err)
	}
}
