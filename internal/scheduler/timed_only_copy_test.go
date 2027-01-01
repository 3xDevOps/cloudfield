package scheduler

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/harness"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/store"
)

// finishedAs is finishedAsleep for a session of agent. The state disk its
// sandbox would leave behind is there, and the one of a carried start.
func (e *testEnv) finishedAs(t *testing.T, agent string) domain.RunID {
	t.Helper()
	run := e.finishedAsleep(t, 2*time.Hour)
	if err := e.db.SetRunHarness(t.Context(), run, e.member.ID, agent, "conversation-1", false); err != nil {
		t.Fatal(err)
	}
	e.makeStateDisk(t, run)
	e.makeStateDisk(t, run+carriedScratchSuffix)
	return run
}

const onlyCopyHold = "F4: the only copy of the session's conversation goes with its sandbox"

func (e *testEnv) wantOnlyCopyHeld(t *testing.T, run domain.RunID) {
	t.Helper()
	waitFor(t, "the check to hold the sandbox for its conversation", func() bool {
		e.sched.releaseIdle(t.Context())
		if state := e.sched.Sandbox(run).State; state == protocol.SandboxReleasing || state == protocol.SandboxNone {
			t.Fatalf("the sandbox is %s, want it kept with the only copy of the conversation", state)
		}
		return e.timedHold(run) == onlyCopyHold
	})
	if _, err := os.Stat(filepath.Join(e.sched.vmStateDir(run, true), "disk.img")); err != nil {
		t.Fatalf("the carried state disk: %v", err)
	}
}

// A carried start's home and state disk go with its sandbox, whatever the
// agent keeps for other sessions.
func TestACarriedSessionKeepsItsSandboxAndConversation(t *testing.T) {
	t.Parallel()
	for _, agent := range []string{"codex", "claude"} {
		t.Run(agent, func(t *testing.T) {
			t.Parallel()
			e := timedEnv(t, &proofs{})
			run := e.finishedAs(t, agent)
			e.confine(run, true)
			e.wantOnlyCopyHeld(t, run)
		})
	}
}

// A scoped session writes its conversation through to the member's home
// only where the agent's profile names a conversation directory.
func TestAScopedSessionIsReleasedOnlyWithAKeptConversation(t *testing.T) {
	t.Parallel()
	for agent, held := range map[string]bool{"gemini": true, "codex": false, "pi": false, "opencode": false} {
		t.Run(agent, func(t *testing.T) {
			t.Parallel()
			e := timedEnv(t, &proofs{})
			run := e.finishedAs(t, agent)
			e.sched.mu.Lock()
			e.sched.runs[run].scoped = true
			e.sched.mu.Unlock()
			if held {
				e.wantOnlyCopyHeld(t, run)
				return
			}
			e.releasePasses(t, run)
			e.waitReleased(t, run)
		})
	}
}

// Whatever Capabilities.Reopens says of an agent, a scoped session of a
// profile that names no kept place for its conversation is held.
func TestTheOnlyCopyOfAConversationIsKnownFromItsPlace(t *testing.T) {
	t.Parallel()
	reopens := harness.Capabilities{Reopens: true}
	files := harness.Profile{Capabilities: reopens, Conversations: []string{".agent/sessions"}}
	database := harness.Profile{Capabilities: reopens, VMState: []harness.VMState{{Dir: ".agent/db"}}}
	nowhere := harness.Profile{Capabilities: reopens}
	for _, tc := range []struct {
		name             string
		profile          harness.Profile
		confined, scoped bool
		want             bool
	}{
		{"files", files, false, false, false},
		{"files, scoped", files, false, true, false},
		{"files, carried", files, true, false, true},
		{"database, scoped", database, false, true, false},
		{"database, carried", database, true, true, true},
		{"no place, the whole home", nowhere, false, false, false},
		{"no place, scoped", nowhere, false, true, true},
	} {
		if got := onlyInSandbox(tc.profile, tc.confined, tc.scoped); got != tc.want {
			t.Errorf("%s: the only copy goes with the sandbox: %v, want %v", tc.name, got, tc.want)
		}
	}
}

// A subsession whose parent read its result needs no agent that is known to
// reopen, but a carried one is held all the same: its conversation would
// certainly be deleted.
func TestADeliveredCarriedSubsessionIsHeld(t *testing.T) {
	t.Parallel()
	e, sweep := helperEnv(t, &proofs{})
	parent := e.launchACP(t, "parent")
	entry := e.helperAsleep(t, parent, "carried", domain.ActivityFinished, 5*time.Minute)
	e.reports(t, entry.runID, parent.ID, store.CoordOutcomeSuccess)
	if _, _, _, err := e.db.DeliverRunMessages(t.Context(), parent.ID, "", 16); err != nil {
		t.Fatal(err)
	}
	e.confine(entry.runID, true)
	waitFor(t, "the check to hold the sandbox for its conversation", func() bool {
		if sweep(entry, time.Now().UTC().Add(20*time.Minute)) {
			t.Fatal("the release of a carried subsession started")
		}
		return e.timedHold(entry.runID) == onlyCopyHold
	})
}
