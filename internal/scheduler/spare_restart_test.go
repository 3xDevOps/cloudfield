package scheduler

import (
	"context"
	"errors"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	acp "github.com/coder/acp-go-sdk"

	"github.com/3xDevOps/cloudfield/internal/acphost/acpmock"
	"github.com/3xDevOps/cloudfield/internal/coordtransport"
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
	// Read under the server that sent the task: a restart drops a title
	// lookup that is still due.
	want := e.agentOf(t, rt.all(), first.ID).settled(t, strings.NewReplacer(string(first.ID), "RUN"))
	sub := e.subscribe(t)
	swept := e.awaitStartupSweep(t)
	e.sched = e.restartACP(t)
	withCoordination(t, e)
	swept()
	if !rt.Halted(t.Context(), cid) || rt.halts.unhalts.Load() != 0 {
		t.Fatalf("the restart left the spare's VM halted %v after %d unhalts, want it halted and never run", rt.Halted(t.Context(), cid), rt.halts.unhalts.Load())
	}
	if waiting := agent.heard(t, strings.NewReplacer()); len(waiting) != 1 || !strings.HasPrefix(waiting[0], acp.AgentMethodInitialize+" ") {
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
	if got := agent.settled(t, strings.NewReplacer(string(spare), "RUN")); !slices.Equal(got, want) {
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
			swept := e.awaitStartupSweep(t)
			e.sched = e.restartAfter(t, func() {
				if tc.down != nil {
					tc.down(t, e, spare, cid)
				}
			})
			if kept := e.spare(); kept != spare {
				t.Fatalf("the next server keeps spare %q, want %s", kept, spare)
			}
			swept()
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

// A restart keeps a member's pool. The spares for subsessions wait for the
// next server under no lead, in the order they were made, and count toward
// the pool's depth, so none is made beside them. The subsession of a lead
// that had started none claims the first from that lead's commit, which the
// claim switches the spare's checkout to, and the pool is filled again.
func TestARestartKeepsThePoolForAnyLeadsSubsession(t *testing.T) {
	t.Parallel()
	e, _ := newSpareEnv(t, withSparePool)
	one := e.launchClaude(t, "lead one", domain.LaunchOptions{})
	e.opened(t, one.ID)
	cold, err := e.subsession(t, one, "cold", "", testBaseCommit)
	if err != nil {
		t.Fatal(err)
	}
	e.opened(t, cold.ID)
	two := e.launchClaude(t, "lead two", domain.LaunchOptions{})
	e.opened(t, two.ID)
	pool := e.subsessionSpares(t)
	made, err := e.sched.cfg.Store.ListSpareRuns(t.Context())
	if err != nil || len(pool) != spareDepth {
		t.Fatalf("the member keeps %d spares for subsessions, %v; want %d", len(pool), err, spareDepth)
	}
	vm := e.cid(t, pool[0])
	swept := e.awaitStartupSweep(t)
	e.sched = e.restartACP(t)
	withCoordination(t, e)
	swept()
	if kept := e.subsessionSpares(t); !slices.Equal(kept, pool) {
		t.Fatalf("the next server keeps %q for subsessions, want the pool %q as it was made", kept, pool)
	}
	// Recovery removes, in the background, the spares the next server does
	// not keep, such as the third of a kind past its burst. Each removal
	// holds the member's cache lock before its row goes, and the claim
	// below needs that lock free.
	kept := e.spares(t)
	slices.Sort(kept)
	var now []domain.RunID
	waitFor(t, "the spares the next server does not keep to go", func() bool {
		rows, listErr := e.sched.cfg.Store.ListSpareRuns(t.Context())
		now = runIDsOf(rows)
		slices.Sort(now)
		return listErr == nil && slices.Equal(now, kept)
	})
	for _, run := range now {
		if !slices.Contains(runIDsOf(made), run) {
			t.Fatalf("the next server has the spare %s, want only those the last one left, %q", run, runIDsOf(made))
		}
	}
	if got := e.reserveFor(t, two, e.child(two, "", "", movedBaseCommit)); got != pool[0] {
		t.Fatalf("reserved %q for the second lead's subsession, want the spare made first, %s", got, pool[0])
	}
	claimed, err := e.subsession(t, two, "claimed", pool[0], movedBaseCommit)
	if err != nil {
		t.Fatal(err)
	}
	if claimed.ID != pool[0] || e.cid(t, pool[0]) != vm || claimed.ParentRunID != two.ID || claimed.BaseCommit != movedBaseCommit || claimed.BaseBranch != two.Branch {
		t.Fatalf("the subsession is %s of %s from %s on %q in VM %s; want the spare %s of %s from %s on the lead's branch %q in VM %s",
			claimed.ID, claimed.ParentRunID, claimed.BaseCommit, claimed.BaseBranch, e.cid(t, pool[0]), pool[0], two.ID, movedBaseCommit, two.Branch, vm)
	}
	e.git.mu.Lock()
	switched := slices.Clone(e.git.switched)
	e.git.mu.Unlock()
	if want := []string{string(pool[0]) + " to " + movedBaseCommit + " on " + two.Branch}; !slices.Equal(switched, want) {
		t.Fatalf("switched %v, want %v", switched, want)
	}
	if env := e.container(t, pool[0]).spec.Env; env[coordtransport.SubsessionEnv] != "1" {
		t.Fatalf("the claimed subsession's sandbox has %s=%q, want 1", coordtransport.SubsessionEnv, env[coordtransport.SubsessionEnv])
	}
	e.opened(t, claimed.ID)
	if after := e.subsessionSpares(t); len(after) != spareDepth || after[0] != pool[1] {
		t.Fatalf("after the claim the member keeps %q for subsessions, want %d with %s in front", after, spareDepth, pool[1])
	}
}

func TestARestartDropsASpareAfterAGuestKernelChange(t *testing.T) {
	logs := captureLog(t)
	kernel := spareTestKernel(t)
	e, rt := newSpareEnv(t, func(cfg *Config) { cfg.VMKernel = kernel })
	first := e.launchClaude(t, "say pong", domain.LaunchOptions{})
	e.opened(t, first.ID)
	spare := e.waitSpare(t)
	cid, live := e.cid(t, spare), e.cid(t, first.ID)
	e.sched = e.restartACP(t)
	if kept := e.spare(); kept != spare || !rt.Halted(t.Context(), cid) {
		t.Fatalf("with the same kernel the server kept %q, want %s still halted", kept, spare)
	}
	e.sched = e.restartAfter(t, func() {
		if err := os.WriteFile(kernel+".new", []byte("new kernel"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.Rename(kernel+".new", kernel); err != nil {
			t.Fatal(err)
		}
	})
	if kept := e.spare(); kept != "" {
		t.Fatalf("the new kernel left spare %s available for a launch", kept)
	}
	e.waitNoSpares(t)
	if _, err := rt.get(cid); !errors.Is(err, runtime.ErrNotFound) {
		t.Fatalf("the spare's VM: %v, want it gone", err)
	}
	if n := rt.halts.unhalts.Load(); n != 0 {
		t.Fatalf("recovery resumed the spare %d times, want it removed while halted", n)
	}
	if got := e.cid(t, first.ID); got != live {
		t.Fatalf("the member's session has VM %s, want its original VM %s", got, live)
	}
	lines := logs.of("scheduler: recovery: removed a spare session the last server left", spare)
	if len(lines) != 1 || !strings.Contains(lines[0], "guest kernel changed") {
		t.Fatalf("the server logged %q, want one removal for the guest kernel change", lines)
	}
}

// A spare on an account shared with its member is kept while the share
// stands. What removes a spare from a running server removes one the last
// server left: nobody claims it, and its VM and row are gone.
func TestARestartRemovesASpareItMayNotKeep(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		down          func(t *testing.T, e *testEnv, grace *domain.Member, spare domain.RunID)
		kept          bool
		removedHalted bool
	}{
		"nothing changed while no server ran": {kept: true, down: func(*testing.T, *testEnv, *domain.Member, domain.RunID) {}},
		"the share of its account was revoked while no server ran": {down: func(t *testing.T, e *testEnv, grace *domain.Member, _ domain.RunID) {
			if _, err := e.db.RevokeAccountShare(t.Context(), grace.ID, e.member.ID); err != nil {
				t.Fatal(err)
			}
		}},
		"a server that kept one spare for each lead made it for a lead": {down: func(t *testing.T, e *testEnv, _ *domain.Member, spare domain.RunID) {
			sc, err := e.sched.readSidecar(spare)
			if err != nil {
				t.Fatal(err)
			}
			sc.Spare.Parent = "run-lead"
			if err = e.sched.writeSidecar(sc); err != nil {
				t.Fatal(err)
			}
		}},
		"the old server recorded no guest kernel": {removedHalted: true, down: func(t *testing.T, e *testEnv, _ *domain.Member, _ domain.RunID) {
			e.cfg.VMKernel = spareTestKernel(t)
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
			if tc.removedHalted && rt.halts.unhalts.Load() != 0 {
				t.Fatal("recovery resumed the spare to remove it")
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
