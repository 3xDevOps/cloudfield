package scheduler

import (
	"errors"
	"strings"
	"testing"
	"time"

	acp "github.com/coder/acp-go-sdk"

	"github.com/cloudfield-ai/cloudfield/internal/acphost"
	"github.com/cloudfield-ai/cloudfield/internal/acphost/acpmock"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/runtime"
	"github.com/cloudfield-ai/cloudfield/internal/store"
)

// switchOff turns the workspace's knowledge switch off.
func switchOff(t *testing.T, e *testEnv) {
	t.Helper()
	if err := e.db.SetWorkspaceKnowledge(t.Context(), e.ws.ID, false); err != nil {
		t.Fatal(err)
	}
}

// deliveries are every context delivery of run, oldest first.
func deliveries(t *testing.T, e *testEnv, run domain.RunID) []*store.KnowledgeDelivery {
	t.Helper()
	latest := latestDelivery(t, e, run)
	var all []*store.KnowledgeDelivery
	for id := int64(1); id <= latest.ID; id++ {
		d, err := e.db.GetKnowledgeDelivery(t.Context(), id)
		if errors.Is(err, store.ErrNotFound) {
			continue
		}
		if err != nil {
			t.Fatal(err)
		}
		if d.RunID == run {
			all = append(all, d)
		}
	}
	return all
}

// firstMessageIs reports whether run's newest delivery stands at state,
// for reason.
func firstMessageIs(t *testing.T, e *testEnv, run domain.RunID, state store.KnowledgeFirstMessage, reason string) bool {
	t.Helper()
	d := latestDelivery(t, e, run)
	return d.FirstMessage == state && d.FirstMessageReason == reason
}

// A delivery keeps the member its pack was resolved for: the launcher at
// launch, and the new owner once a handoff before the first message gives
// that message the new owner's pack.
func TestKnowledgeADeliveryKeepsItsMember(t *testing.T) {
	e := newHandoffEnv(t)
	withCoordination(t, e.testEnv)
	e.launch(t)
	if d := latestDelivery(t, e.testEnv, e.run.ID); d.Member != e.member.ID {
		t.Fatalf("the launch's delivery is for %q; want the launcher %q", d.Member, e.member.ID)
	}
	<-handOff(t, e.sched, e.testEnv, e.run.ID, e.to.ID, func() bool { return true })
	e.prompt(t, e.sched, e.run.ID, "hello")
	waitFor(t, "the first message", func() bool { return len(e.prompts(t)) == 1 })
	if d := latestDelivery(t, e.testEnv, e.run.ID); d.Member != e.to.ID {
		t.Fatalf("the first message's delivery is for %q; want the new owner %q", d.Member, e.to.ID)
	}
	waitFor(t, "the new owner's pack given", func() bool {
		return firstMessageIs(t, e.testEnv, e.run.ID, store.KnowledgeFirstMessageGiven, "")
	})
	if launch := deliveries(t, e.testEnv, e.run.ID)[0]; launch.FirstMessage != store.KnowledgeFirstMessageNotGiven {
		t.Fatalf("the launcher's pack is %q (%q); want it not given, replaced", launch.FirstMessage, launch.FirstMessageReason)
	}
}

// A pack that goes with a taskless session's first message waits for it.
// The message the agent takes gives it; a message refused while a handoff
// holds the session leaves it waiting.
func TestKnowledgeTheFirstMessageGivesItsPack(t *testing.T) {
	e := newHandoffEnv(t)
	withCoordination(t, e.testEnv)
	e.launch(t)
	if !firstMessageIs(t, e.testEnv, e.run.ID, store.KnowledgeFirstMessageWaiting, "") {
		t.Fatalf("the launch's pack is %+v; want it waiting for the first message", latestDelivery(t, e.testEnv, e.run.ID))
	}
	release := e.hold(t)
	if _, err := e.sched.Inject(t.Context(), e.run.ID, e.member.ID, domain.AgentPrompt{Text: "hello"}, false, nil); !errors.Is(err, domain.ErrPromptNotSent) {
		t.Fatalf("a message during the handoff: %v; want it not sent", err)
	}
	release()
	if !firstMessageIs(t, e.testEnv, e.run.ID, store.KnowledgeFirstMessageWaiting, "") {
		t.Fatalf("after a refused message the pack is %+v; want it still waiting", latestDelivery(t, e.testEnv, e.run.ID))
	}
	e.prompt(t, e.sched, e.run.ID, "hello")
	waitFor(t, "the pack given", func() bool { return firstMessageIs(t, e.testEnv, e.run.ID, store.KnowledgeFirstMessageGiven, "") })
}

// A taskless session's first message carries the pack as it stands when
// it is sent: a pack a purge deleted text from is resolved again, and with
// the switch off the message carries what the switch off gives the owner
// then, built when it is sent: no purged note, and none of a previous
// owner's own pins. The held pack is recorded as not given, for its
// reason.
func TestKnowledgeAHeldFirstMessageCarriesThePackAsItStands(t *testing.T) {
	const own = "Ada keeps her own marker here."
	for _, c := range []struct{ name, reason string }{
		{"purge", "withdrawn: a purge deleted its text"},
		{"purge then switch off", "withdrawn: the knowledge switch is off"},
		{"handoff then switch off", "withdrawn: the knowledge switch is off"},
	} {
		t.Run(c.name, func(t *testing.T) {
			e := newHandoffEnv(t)
			withCoordination(t, e.testEnv)
			if _, err := e.mem.Add(t.Context(), e.member.ID, protocol.MemoryAddParams{WorkspaceID: string(e.ws.ID), Kind: "convention", Text: own, Scope: "member", Pin: true}); err != nil {
				t.Fatal(err)
			}
			e.launch(t)
			held := latestDelivery(t, e.testEnv, e.run.ID).ID
			removed := c.name != "handoff then switch off"
			if removed {
				purgePin(t, e.testEnv, e.mem, e.seed)
			} else {
				<-handOff(t, e.sched, e.testEnv, e.run.ID, e.to.ID, func() bool { return true })
			}
			if c.name != "purge" {
				switchOff(t, e.testEnv)
			}
			e.prompt(t, e.sched, e.run.ID, "hello")
			waitFor(t, "the first message", func() bool { return len(e.prompts(t)) == 1 })
			got := e.prompts(t)[0]
			switch {
			case removed && strings.Contains(got, e.seed.pinTitle):
				t.Fatalf("first message %q; want none of the removed note", got)
			case !removed && strings.Contains(got, own):
				t.Fatalf("first message %q; want none of the previous owner's own pins", got)
			case (c.name == "purge") != strings.Contains(got, "<cloudfield-context"):
				t.Fatalf("first message %q; want the pack resolved again only with the switch on", got)
			}
			d, err := e.db.GetKnowledgeDelivery(t.Context(), held)
			if err != nil {
				t.Fatal(err)
			}
			if d.FirstMessage != store.KnowledgeFirstMessageNotGiven || (removed && d.FirstMessageReason != c.reason) {
				t.Fatalf("held delivery %+v; want it not given, %q", d, c.reason)
			}
		})
	}
}

// A taskless session launched, or resumed, with the switch off sends its
// first message what the switch off gives the owner when it is sent: none
// of a note removed after the launch or resume, or after a first message
// the agent refused, and none of a previous owner's own pins once a
// handoff moved it.
func TestKnowledgeAFirstMessageWithTheSwitchOffCarriesTheBriefAsItStands(t *testing.T) {
	const marker, own = "RESUME-MARKER-4K1 name the lock", "OWN-MARKER-9Q2 keep my notes"
	for _, opened := range []string{"launched", "resumed", "refused"} {
		for _, name := range []string{"purge", "handoff"} {
			t.Run(opened+", "+name, func(t *testing.T) {
				e := newHandoffEnv(t)
				withCoordination(t, e.testEnv)
				add := func(text, scope string) string {
					res, err := e.mem.Add(t.Context(), e.member.ID, protocol.MemoryAddParams{WorkspaceID: string(e.ws.ID), Kind: "convention", Text: text, Scope: scope, Pin: true})
					if err != nil {
						t.Fatal(err)
					}
					return res.Item.ID
				}
				note := add(marker, "workspace")
				add(own, "member")
				if opened != "resumed" {
					switchOff(t, e.testEnv)
					run, err := e.sched.Launch(t.Context(), e.ws.ID, e.member.ID, e.member.ID, "", "fake", domain.LaunchACP)
					if err != nil {
						t.Fatal(err)
					}
					e.run = run
					waitFor(t, "the agent's session, open", func() bool { return e.sched.acp.session(run.ID) != nil && !e.sched.acp.starting(run.ID) })
				} else {
					e.launch(t)
					if err := e.sched.Pause(t.Context(), e.run.ID, e.member.ID); err != nil {
						t.Fatal(err)
					}
					switchOff(t, e.testEnv)
					if err := e.sched.Resume(t.Context(), e.run.ID, e.member.ID); err != nil {
						t.Fatal(err)
					}
				}
				if opened == "refused" {
					// A first message the agent refused gives its instructions back.
					c, settle := e.sched.acp.claimInstructions(e.run.ID, e.sched.acp.session(e.run.ID), false)
					release, err := e.sched.acp.ownInstructions(t.Context(), e.run.ID, c)
					if err != nil {
						t.Fatal(err)
					}
					release()
					settle(errors.New("refused"))
				}
				if name == "purge" {
					if _, err := e.mem.Remove(t.Context(), e.member.ID, protocol.MemoryRmParams{WorkspaceID: string(e.ws.ID), ID: note}); err != nil {
						t.Fatal(err)
					}
				} else {
					<-handOff(t, e.sched, e.testEnv, e.run.ID, e.to.ID, func() bool { return true })
				}
				e.prompt(t, e.sched, e.run.ID, "hello")
				waitFor(t, "the first message", func() bool { return len(e.prompts(t)) == 1 })
				got := e.prompts(t)[0]
				if !strings.Contains(got, "You are Cloudfield session") || strings.Contains(got, "<cloudfield-context") {
					t.Fatalf("first message %q; want the instructions, without a pack", got)
				}
				if name == "purge" && strings.Contains(got, "RESUME-MARKER-4K1") {
					t.Fatalf("first message %q; want none of the removed note", got)
				}
				if name == "handoff" && (strings.Contains(got, "OWN-MARKER-9Q2") || !strings.Contains(got, "RESUME-MARKER-4K1")) {
					t.Fatalf("first message %q; want the new owner's brief, without the previous owner's own pin", got)
				}
			})
		}
	}
}

// A taskless session's first message that waits behind a turn which took
// no instructions, as an agent's own turn does, carries them as they stand
// when its turn starts: after a purge none of the removed note, after a
// switch-off no pack, and after a handoff nothing of the previous owner's.
func TestKnowledgeAQueuedFirstMessageCarriesTheInstructionsAsTheyStand(t *testing.T) {
	const own = "Ada keeps her own marker here."
	for _, name := range []string{"purge", "switch off", "handoff"} {
		t.Run(name, func(t *testing.T) {
			e := newHandoffEnv(t)
			withCoordination(t, e.testEnv)
			if _, err := e.mem.Add(t.Context(), e.member.ID, protocol.MemoryAddParams{WorkspaceID: string(e.ws.ID), Kind: "convention", Text: own, Scope: "member", Pin: true}); err != nil {
				t.Fatal(err)
			}
			e.launch(t)
			sess := e.sched.acp.session(e.run.ID)
			if _, err := sess.Prompt(t.Context(), []acp.ContentBlock{acp.TextBlock(acpmock.PromptWait)}, false, nil); err != nil {
				t.Fatal(err)
			}
			waitFor(t, "the turn", func() bool { return sess.State().TurnInFlight })
			if outcome, err := e.sched.Inject(t.Context(), e.run.ID, e.member.ID, domain.AgentPrompt{Text: "hello"}, false, nil); err != nil || outcome != acphost.OutcomeQueued {
				t.Fatalf("the first message: %q %v; want it queued behind the turn", outcome, err)
			}
			switch name {
			case "purge":
				purgePin(t, e.testEnv, e.mem, e.seed)
			case "switch off":
				switchOff(t, e.testEnv)
			case "handoff":
				<-handOff(t, e.sched, e.testEnv, e.run.ID, e.to.ID, func() bool { return true })
			}
			if err := sess.Cancel(t.Context()); err != nil {
				t.Fatal(err)
			}
			waitFor(t, "the first message", func() bool { return len(e.prompts(t)) == 2 })
			got := e.prompts(t)[1]
			switch {
			case !strings.HasPrefix(got, "hello\n\nYou are Cloudfield session"):
				t.Fatalf("first message %q; want the message, then the instructions", got)
			case name == "purge" && (strings.Contains(got, e.seed.pinTitle) || !strings.Contains(got, "<cloudfield-context")):
				t.Fatalf("first message %q; want the pack resolved again, without the removed note", got)
			case name == "switch off" && strings.Contains(got, "<cloudfield-context"):
				t.Fatalf("first message %q; want no pack", got)
			case name == "handoff":
				if strings.Contains(got, own) {
					t.Fatalf("first message %q; want none of the previous owner's own pins", got)
				}
				e.newOwners(t, got)
			}
		})
	}
}

// A queued first message steered in while a handoff holds the session
// goes without its instructions and gives them back. Should the agent
// answer that the turn already ended, the turn the message then starts
// sends it without them again: the next message carries them, once.
// The in-process agent answers promptRequired only once its own turn has
// ended, which the session sees at about the same moment, so the test
// drives the message's two sends through the rebuild acphost calls.
func TestKnowledgeAQueuedMessageThatGaveItsInstructionsBackSendsThemOnce(t *testing.T) {
	e := newHandoffEnv(t)
	withCoordination(t, e.testEnv)
	e.launch(t)
	sess := e.sched.acp.session(e.run.ID)
	instructions, settle := e.sched.acp.claimInstructions(e.run.ID, sess, false)
	member := []acp.ContentBlock{acp.TextBlock("hello")}
	rebuild := e.sched.acp.rebuildInstructions(e.run.ID, instructions, settle)
	release := e.hold(t)
	steered, done := rebuild(t.Context(), member)
	done()
	release()
	started, done := rebuild(t.Context(), member)
	done()
	if len(steered) != 1 || len(started) != 1 || !e.owed() {
		t.Fatalf("steer sent %d blocks, the turn %d, instructions owed %v; want the message alone both times and the instructions given back", len(steered), len(started), e.owed())
	}
	e.prompt(t, e.sched, e.run.ID, "next")
	waitFor(t, "the next message", func() bool { return len(e.prompts(t)) == 1 })
	if got := e.prompts(t)[0]; strings.Count(got, "You are Cloudfield session") != 1 {
		t.Fatalf("the next message %q; want the instructions once", got)
	}
}

// An open that gives the agent what the switch off gives before the first
// message, as every open does once the switch is off, leaves the pack
// waiting for it not given, with the reason, and that message carries the
// brief.
func TestKnowledgeAPackNotGivenSaysWhy(t *testing.T) {
	brief := func(t *testing.T, e *testEnv, rt *acpRuntime, run domain.RunID) {
		t.Helper()
		e.prompt(t, e.sched, run, "hello")
		var got string
		waitFor(t, "the first message", func() bool {
			execs := rt.all()
			prompts := execs[len(execs)-1].wire.prompts(t)
			if len(prompts) == 0 {
				return false
			}
			got = strings.Join(textOf(prompts[0]), "")
			return true
		})
		if strings.Contains(got, "<cloudfield-context") || !strings.Contains(got, "<team-memory") {
			t.Fatalf("first message %q; want the brief", got)
		}
	}
	t.Run("pause", func(t *testing.T) {
		h := &hookedMemory{}
		e := newSwitchEnv(t, withHookedMemory(t, h))
		seedKnowledge(t, e.testEnv, h.Service, true)
		run := e.launch(t, "", domain.LaunchACP)
		waitFor(t, "the pack waiting", func() bool {
			return e.sched.acp.session(run.ID) != nil && firstMessageIs(t, e.testEnv, run.ID, store.KnowledgeFirstMessageWaiting, "")
		})
		if err := e.sched.Pause(t.Context(), run.ID, e.member.ID); err != nil {
			t.Fatal(err)
		}
		switchOff(t, e.testEnv)
		if err := e.sched.Resume(t.Context(), run.ID, e.member.ID); err != nil {
			t.Fatal(err)
		}
		if !firstMessageIs(t, e.testEnv, run.ID, store.KnowledgeFirstMessageNotGiven, "the session paused before its first message") {
			t.Fatalf("after a pause the pack is %+v; want it not given, paused", latestDelivery(t, e.testEnv, run.ID))
		}
		brief(t, e.testEnv, e.rt, run.ID)
	})
	// With the switch on, the terminal's own pack replaces the one
	// waiting; with it off, the store settles it with the mode.
	for _, on := range []bool{true, false} {
		t.Run(map[bool]string{true: "switch to Standard", false: "switch to Standard with the switch off"}[on], func(t *testing.T) {
			h := &hookedMemory{}
			e := newSwitchEnv(t, withHookedMemory(t, h))
			seedKnowledge(t, e.testEnv, h.Service, true)
			run := e.launch(t, "", domain.LaunchACP)
			waitFor(t, "the pack waiting", func() bool {
				return e.sched.acp.session(run.ID) != nil && !e.sched.acp.starting(run.ID) &&
					firstMessageIs(t, e.testEnv, run.ID, store.KnowledgeFirstMessageWaiting, "")
			})
			launch := latestDelivery(t, e.testEnv, run.ID).ID
			if !on {
				switchOff(t, e.testEnv)
			}
			if err := e.sched.SwitchMode(t.Context(), run.ID, e.member.ID, domain.LaunchTUI, admitNow); err != nil {
				t.Fatal(err)
			}
			want := "the session switched to Standard before its first message"
			if on {
				want = "a newer pack replaced it before the first message"
			}
			if got := deliveries(t, e.testEnv, run.ID)[0]; got.ID != launch || got.FirstMessage != store.KnowledgeFirstMessageNotGiven || got.FirstMessageReason != want {
				t.Fatalf("after a switch to Standard the launch's pack is %+v; want it not given: %s", got, want)
			}
		})
	}
	t.Run("launch failed", func(t *testing.T) {
		h := &hookedMemory{}
		e := newSwitchEnv(t, withHookedMemory(t, h))
		seedKnowledge(t, e.testEnv, h.Service, true)
		e.rt.fixture.RefuseSessions = true
		run := e.launch(t, "", domain.LaunchACP)
		waitFor(t, "the pack not given", func() bool {
			return firstMessageIs(t, e.testEnv, run.ID, store.KnowledgeFirstMessageNotGiven, "the launch failed before its first message")
		})
	})
	t.Run("session ended", func(t *testing.T) {
		h := &hookedMemory{}
		e := newSwitchEnv(t, withHookedMemory(t, h))
		seedKnowledge(t, e.testEnv, h.Service, true)
		run := e.launch(t, "", domain.LaunchACP)
		waitFor(t, "the pack waiting", func() bool {
			return e.sched.acp.session(run.ID) != nil && !e.sched.acp.starting(run.ID) &&
				firstMessageIs(t, e.testEnv, run.ID, store.KnowledgeFirstMessageWaiting, "")
		})
		if err := e.sched.CloseRun(t.Context(), run.ID, e.member.ID, domain.RunAbandoned); err != nil {
			t.Fatal(err)
		}
		if !firstMessageIs(t, e.testEnv, run.ID, store.KnowledgeFirstMessageNotGiven, "the session ended before its first message") {
			t.Fatalf("after the session ended the pack is %+v; want it not given, ended", latestDelivery(t, e.testEnv, run.ID))
		}
	})
	t.Run("paused across a restart", func(t *testing.T) {
		h := &hookedMemory{}
		e := newSwitchEnv(t, withHookedMemory(t, h))
		seedKnowledge(t, e.testEnv, h.Service, true)
		run := e.launch(t, "", domain.LaunchACP)
		waitFor(t, "the pack waiting", func() bool {
			return e.sched.acp.session(run.ID) != nil && !e.sched.acp.starting(run.ID) &&
				firstMessageIs(t, e.testEnv, run.ID, store.KnowledgeFirstMessageWaiting, "")
		})
		if err := e.sched.Pause(t.Context(), run.ID, e.member.ID); err != nil {
			t.Fatal(err)
		}
		s2 := e.restart(t)
		if err := s2.Resume(t.Context(), run.ID, e.member.ID); err != nil {
			t.Fatal(err)
		}
		waitFor(t, "the restored session", func() bool { return s2.acp.session(run.ID) != nil && !s2.acp.starting(run.ID) })
		if !firstMessageIs(t, e.testEnv, run.ID, store.KnowledgeFirstMessageNotGiven, "the session paused before its first message") {
			t.Fatalf("after a pause and a restart the pack is %+v; want it not given, paused", latestDelivery(t, e.testEnv, run.ID))
		}
	})
	t.Run("slept and started from its disk", func(t *testing.T) {
		h := &hookedMemory{}
		e, _, sr := newSaveEnv(t, false, withHookedMemory(t, h), withServerBinary(fakeServerBinary(t, "#!/bin/sh\necho cloudfield\n")))
		withCoordination(t, e)
		seedKnowledge(t, e, h.Service, true)
		run := e.launchACP(t, "").ID
		if !firstMessageIs(t, e, run, store.KnowledgeFirstMessageWaiting, "") {
			t.Fatalf("the launch's pack is %+v; want it waiting for the first message", latestDelivery(t, e, run))
		}
		e.sched.mu.Lock()
		e.sched.runs[run].activity = domain.ActivityAnswered
		e.sched.mu.Unlock()
		e.sleepRun(t, run)
		sr.saveMu.Lock()
		delete(sr.saved, e.cid(t, run))
		sr.saveMu.Unlock()
		e.sched.mu.Lock()
		e.sched.runs[run].asleepSaved = false
		e.sched.mu.Unlock()
		switchOff(t, e)
		e.prompt(t, e.sched, run, "hello")
		if !firstMessageIs(t, e, run, store.KnowledgeFirstMessageNotGiven, "the session slept before its first message") {
			t.Fatalf("after a wake from its disk the pack is %+v; want it not given, slept", latestDelivery(t, e, run))
		}
	})
	t.Run("restart", func(t *testing.T) {
		h := &hookedMemory{}
		e := newSwitchEnv(t, withHookedMemory(t, h))
		seedKnowledge(t, e.testEnv, h.Service, true)
		run := e.launch(t, "", domain.LaunchACP)
		waitFor(t, "the pack waiting", func() bool {
			return e.sched.acp.session(run.ID) != nil && !e.sched.acp.starting(run.ID) &&
				firstMessageIs(t, e.testEnv, run.ID, store.KnowledgeFirstMessageWaiting, "")
		})
		s2 := e.restart(t)
		waitFor(t, "the restored session", func() bool { return s2.acp.session(run.ID) != nil && !s2.acp.starting(run.ID) })
		if !firstMessageIs(t, e.testEnv, run.ID, store.KnowledgeFirstMessageNotGiven, "the session was opened again before its first message") {
			t.Fatalf("after a restart the pack is %+v; want it not given, opened again", latestDelivery(t, e.testEnv, run.ID))
		}
	})
	t.Run("halted VM wake", func(t *testing.T) {
		e, hr, run := haltedWake(t, func(e *testEnv, _ *hookedMemory) { switchOff(t, e) })
		if !firstMessageIs(t, e, run, store.KnowledgeFirstMessageNotGiven, "the session slept before its first message") {
			t.Fatalf("after a wake the pack is %+v; want it not given, slept", latestDelivery(t, e, run))
		}
		brief(t, e, hr.acpRuntime, run)
	})
}

// A server restart that runs out of time to reach the agent's keeper
// leaves the pack waiting: the keeper and its agent may still hold the
// first message.
func TestKnowledgeAKeeperNotReachedLeavesThePackWaiting(t *testing.T) {
	t.Parallel()
	h := &hookedMemory{}
	var guest *slowGuest
	e, _, _ := newSaveEnv(t, false, withHookedMemory(t, h), func(cfg *Config) {
		guest = &slowGuest{saveRuntime: cfg.Runtime.(*saveRuntime)}
		cfg.Runtime = guest
		cfg.reattachTimeout = 200 * time.Millisecond
	}, withServerBinary(fakeServerBinary(t, "#!/bin/sh\necho cloudfield\n")))
	withCoordination(t, e)
	seedKnowledge(t, e, h.Service, true)
	run := e.launchACP(t, "").ID
	if !firstMessageIs(t, e, run, store.KnowledgeFirstMessageWaiting, "") {
		t.Fatalf("the launch's pack is %+v; want it waiting for the first message", latestDelivery(t, e, run))
	}
	guest.slow.Store(true)
	s2 := e.restartACP(t)
	waitItems(t, s2, run, "the failed reattach", hasNotice("Enhanced agent failed"))
	if !firstMessageIs(t, e, run, store.KnowledgeFirstMessageWaiting, "") {
		t.Fatalf("after a reattach that ran out of time the pack is %+v; want it still waiting", latestDelivery(t, e, run))
	}
}

// A first message the agent's keeper took before a server restart, with
// the pack, is given: the next server adopts the conversation with that
// prompt in flight, and never records the pack as not given.
func TestKnowledgeAFirstMessageInFlightAcrossARestartIsGiven(t *testing.T) {
	h := &hookedMemory{}
	e := newSwitchEnv(t, withHookedMemory(t, h))
	seedKnowledge(t, e.testEnv, h.Service, true)
	run := e.launch(t, "", domain.LaunchACP)
	waitFor(t, "the pack waiting", func() bool {
		return e.sched.acp.session(run.ID) != nil && !e.sched.acp.starting(run.ID) &&
			firstMessageIs(t, e.testEnv, run.ID, store.KnowledgeFirstMessageWaiting, "")
	})
	// The agent answers nothing for 5 seconds, and the instructions after
	// the command never run.
	go func() {
		_, _ = e.sched.Inject(t.Context(), run.ID, e.member.ID, domain.AgentPrompt{Text: acpmock.PromptRunPrefix + "sleep 5; exit 0"}, false, nil)
	}()
	waitFor(t, "the first message sent", func() bool { return len(e.rt.all()[0].wire.prompts(t)) == 1 })
	if !firstMessageIs(t, e.testEnv, run.ID, store.KnowledgeFirstMessageWaiting, "") {
		t.Fatalf("the pack is %+v before the restart; want it still waiting", latestDelivery(t, e.testEnv, run.ID))
	}
	s2 := e.restart(t)
	waitFor(t, "the adopted session", func() bool { return s2.acp.session(run.ID) != nil && !s2.acp.starting(run.ID) })
	if !firstMessageIs(t, e.testEnv, run.ID, store.KnowledgeFirstMessageGiven, "") {
		t.Fatalf("after the restart the pack is %+v; want it given with the prompt in flight", latestDelivery(t, e.testEnv, run.ID))
	}
}

// haltedWake launches a taskless Enhanced session whose pack waits for the
// first message, sleeps it halted in memory, runs during, and wakes it.
func haltedWake(t *testing.T, during func(*testEnv, *hookedMemory)) (*testEnv, *haltRuntime, domain.RunID) {
	t.Helper()
	h := &hookedMemory{}
	var hr *haltRuntime
	e, _ := newMemoryEnvWith(t, func(mr *memoryRuntime) runtime.Runtime {
		hr = &haltRuntime{memoryRuntime: mr}
		return hr
	}, withHookedMemory(t, h), withServerBinary(fakeServerBinary(t, "#!/bin/sh\necho cloudfield\n")), func(cfg *Config) {
		cfg.VMSleepAfter, cfg.VMUnloadAfter = time.Nanosecond, time.Hour
	})
	withCoordination(t, e)
	seedKnowledge(t, e, h.Service, true)
	run := e.launchACP(t, "").ID
	cid := e.cid(t, run)
	if !firstMessageIs(t, e, run, store.KnowledgeFirstMessageWaiting, "") {
		t.Fatalf("the launch's pack is %+v; want it waiting for the first message", latestDelivery(t, e, run))
	}
	e.sched.mu.Lock()
	e.sched.runs[run].activity = domain.ActivityAnswered
	e.sched.mu.Unlock()
	e.sleepRun(t, run)
	if !hr.Halted(t.Context(), cid) {
		t.Fatal("the sleeping VM is not halted in memory")
	}
	during(e, h)
	if err := e.sched.Wake(t.Context(), run, "mail"); err != nil && !errors.Is(err, domain.ErrWakeHeld) {
		t.Fatalf("Wake: %v", err)
	}
	if hr.unhalts.Load() != 1 {
		t.Fatalf("the wake ran %d unhalts; want the halted VM run again", hr.unhalts.Load())
	}
	return e, hr, run
}

func TestAdoptionDoesNotGiveAQueuedPack(t *testing.T) {
	h := &hookedMemory{}
	e := newSwitchEnv(t, withHookedMemory(t, h))
	seedKnowledge(t, e.testEnv, h.Service, true)
	run := e.launch(t, "", domain.LaunchACP)
	waitFor(t, "the pack waiting", func() bool {
		return e.sched.acp.session(run.ID) != nil && !e.sched.acp.starting(run.ID) && firstMessageIs(t, e.testEnv, run.ID, store.KnowledgeFirstMessageWaiting, "")
	})
	pack := latestDelivery(t, e.testEnv, run.ID)
	sess := e.sched.acp.session(run.ID)
	if _, err := sess.Prompt(t.Context(), []acp.ContentBlock{acp.TextBlock(acpmock.PromptWait)}, false, nil); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "the turn", func() bool { return sess.State().TurnInFlight })
	if outcome, err := e.sched.Inject(t.Context(), run.ID, e.member.ID, domain.AgentPrompt{Text: "later"}, false, nil); err != nil || outcome != acphost.OutcomeQueued {
		t.Fatalf("queue = %q, %v", outcome, err)
	}
	s := e.restart(t)
	waitFor(t, "the adopted session", func() bool { return s.acp.session(run.ID) != nil && !s.acp.starting(run.ID) })
	got, err := e.db.GetKnowledgeDelivery(t.Context(), pack.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.FirstMessage != store.KnowledgeFirstMessageNotGiven {
		t.Fatalf("queued pack = %q, want not given", got.FirstMessage)
	}
}
