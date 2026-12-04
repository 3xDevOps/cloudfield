package scheduler

import (
	"errors"
	"strings"
	"testing"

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

// A server restart keeps a ready spare as it waits: its VM stays halted and
// nothing is published about it. The member's next launch of its kind
// claims it from the next server, which attaches to the agent the last one
// started and starts none.
func TestARestartKeepsAReadySpareAndTheNextLaunchClaimsIt(t *testing.T) {
	t.Parallel()
	e, rt := newSpareEnv(t)
	first := e.launchClaude(t, "say pong", domain.LaunchOptions{})
	waitItems(t, e.sched, first.ID, "the first task's turn", turnEnded("end_turn", 1))
	spare := e.waitSpare(t)
	cid := e.cid(t, spare)
	agents := agentsIn(rt, cid)
	sub := e.subscribe(t)
	e.sched = e.restartACP(t)
	if !rt.Halted(t.Context(), cid) || rt.halts.unhalts.Load() != 0 {
		t.Fatalf("the restart left the spare's VM halted %v after %d unhalts, want it halted and never run", rt.Halted(t.Context(), cid), rt.halts.unhalts.Load())
	}
	if kept := e.spare(); kept != spare {
		t.Fatalf("the next server keeps spare %q, want %s", kept, spare)
	}
	for len(sub.Events()) > 0 {
		if ev := <-sub.Events(); ev.RunID == spare {
			t.Fatalf("the restart published %+v about the spare", ev)
		}
	}
	claimed := e.launchClaude(t, "say pong again", domain.LaunchOptions{})
	if claimed.ID != spare || e.cid(t, spare) != cid {
		t.Fatalf("the launch after the restart made %s in VM %s, want the spare %s in VM %s", claimed.ID, e.cid(t, claimed.ID), spare, cid)
	}
	waitItems(t, e.sched, spare, "the claimed task's turn", turnEnded("end_turn", 1))
	if rt.Halted(t.Context(), cid) || rt.halts.unhalts.Load() != 1 || agentsIn(rt, cid) != agents {
		t.Fatalf("the claimed session's VM is halted %v after %d unhalts and %d agents started in it, want it running with the spare's agent",
			rt.Halted(t.Context(), cid), rt.halts.unhalts.Load(), agentsIn(rt, cid)-agents)
	}
	waitFor(t, "the member's session adopted", func() bool { return e.sched.acp.session(first.ID) != nil })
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
