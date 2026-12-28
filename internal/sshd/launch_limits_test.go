package sshd

import (
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
)

func newLimitsEnv(t *testing.T) waitEnv {
	e := newTestEnv(t, func(c *Config) { c.RunLimits = domain.RunLimits{CPUs: 8, MemoryBytes: 8 << 30, Pids: 4096} })
	e.runs.admitInto = e.store
	return waitEnv{e, t}
}

func (e waitEnv) lastLimits() domain.RunLimits {
	e.t.Helper()
	e.runs.mu.Lock()
	defer e.runs.mu.Unlock()
	if len(e.runs.launchOptions) == 0 {
		e.t.Fatal("nothing was launched")
	}
	return e.runs.launchOptions[len(e.runs.launchOptions)-1].Limits
}

func (e waitEnv) setServerLimits(cpus float64, memory, pids int64) {
	e.t.Helper()
	_, admin := addMember(e.t, e.testEnv, "limits-admin", domain.RoleSuperAdmin, false)
	if _, err := e.db.UpdateServerRunLimits(e.t.Context(), admin.ID, &cpus, &memory, &pids); err != nil {
		e.t.Fatal(err)
	}
}

// A member's launch gets at most the server's session limits, field by
// field, and its receipt says what it asked for and what it was given.
func TestAMembersLaunchIsHeldToTheServersLimits(t *testing.T) {
	e := newLimitsEnv(t)
	// Saved limits win over the automatic ones for the fields they set.
	e.setServerLimits(1.5, 0, 0)

	res, perr := e.launch(e.member.ID, protocol.RunLaunchParams{Task: "more", Limits: &protocol.RunLimits{CPUs: 64, MemoryBytes: 200 << 30, Pids: 1 << 20}})
	if perr != nil {
		t.Fatal(perr)
	}
	want := domain.RunLimits{CPUs: 1.5, MemoryBytes: 8 << 30, Pids: 4096}
	if got := e.lastLimits(); got != want {
		t.Fatalf("a launch that asked for more was given %+v, want the server's %+v", got, want)
	}
	if res.Limits == nil || *res.Limits != (protocol.RunLimits{CPUs: 1.5, MemoryBytes: 8 << 30, Pids: 4096}) ||
		res.LimitsAsked == nil || *res.LimitsAsked != (protocol.RunLimits{CPUs: 64, MemoryBytes: 200 << 30, Pids: 1 << 20}) {
		t.Fatalf("the receipt = given %+v, asked %+v; want the server's limits and what was asked", res.Limits, res.LimitsAsked)
	}

	// Less than the server's stays, an unset field stays unset, and only
	// the field above the limit is lowered.
	res, perr = e.launch(e.member.ID, protocol.RunLaunchParams{Task: "mixed", Limits: &protocol.RunLimits{CPUs: 0.5, Pids: 8192}})
	if perr != nil {
		t.Fatal(perr)
	}
	if got, want := e.lastLimits(), (domain.RunLimits{CPUs: 0.5, Pids: 4096}); got != want {
		t.Fatalf("a launch with one field above the limit was given %+v, want %+v", got, want)
	}
	if res.Limits == nil || *res.Limits != (protocol.RunLimits{CPUs: 0.5, Pids: 4096}) || res.LimitsAsked == nil || res.LimitsAsked.Pids != 8192 {
		t.Fatalf("the receipt = given %+v, asked %+v", res.Limits, res.LimitsAsked)
	}

	res, perr = e.launch(e.member.ID, protocol.RunLaunchParams{Task: "less", Limits: &protocol.RunLimits{CPUs: 1, MemoryBytes: 1 << 30}})
	if perr != nil {
		t.Fatal(perr)
	}
	if got, want := e.lastLimits(), (domain.RunLimits{CPUs: 1, MemoryBytes: 1 << 30}); got != want {
		t.Fatalf("a launch that asked for less was given %+v, want what it asked, %+v", got, want)
	}
	if res.Limits == nil || *res.Limits != (protocol.RunLimits{CPUs: 1, MemoryBytes: 1 << 30}) || res.LimitsAsked != nil {
		t.Fatalf("the receipt = given %+v, asked %+v; want what was asked and nothing lowered", res.Limits, res.LimitsAsked)
	}
}

func TestASuperAdminsLaunchMayExceedTheServersLimits(t *testing.T) {
	e := newLimitsEnv(t)
	asSuperAdmin(t, e.testEnv)
	asked := protocol.RunLimits{CPUs: 16, MemoryBytes: 32 << 30, Pids: 8192}
	res, perr := e.launch(e.member.ID, protocol.RunLaunchParams{Task: "trial", Limits: &asked})
	if perr != nil {
		t.Fatal(perr)
	}
	if got, want := e.lastLimits(), (domain.RunLimits{CPUs: 16, MemoryBytes: 32 << 30, Pids: 8192}); got != want {
		t.Fatalf("a super admin's launch was given %+v, want what it asked, %+v", got, want)
	}
	if res.Limits == nil || *res.Limits != asked || res.LimitsAsked != nil {
		t.Fatalf("the receipt = given %+v, asked %+v; want what was asked and nothing lowered", res.Limits, res.LimitsAsked)
	}
}

// A launch that waits for room keeps what it was given when it was
// accepted: lowering the server's limits while it waits does not lower it
// again, and it never gets back what it first asked for.
func TestAWaitingLaunchKeepsTheLimitsItWasAcceptedWith(t *testing.T) {
	e := newLimitsEnv(t)
	e.setRoom(false)
	p := protocol.RunLaunchParams{Task: "wait", IdempotencyKey: "k-1", Wait: true, Limits: &protocol.RunLimits{CPUs: 64, MemoryBytes: 4 << 30}}
	first, perr := e.launch(e.member.ID, p)
	if perr != nil || first.Waiting == nil {
		t.Fatalf("a launch that asks to wait = %+v, %v; want it waiting", first, perr)
	}
	if first.Limits == nil || first.Limits.CPUs != 8 || first.LimitsAsked == nil || first.LimitsAsked.CPUs != 64 {
		t.Fatalf("the waiting receipt = given %+v, asked %+v; want 8 of the 64 CPUs asked", first.Limits, first.LimitsAsked)
	}
	again, perr := e.launch(e.member.ID, p)
	if perr != nil || again.Waiting == nil || again.Waiting.ID != first.Waiting.ID {
		t.Fatalf("the same request again = %+v, %v; want the same waiting launch", again, perr)
	}

	e.setServerLimits(2, 2<<30, 0)
	// The key is the request's as it was sent: the same request is the
	// same launch whatever the server's limits are now, with the receipt
	// of what it was given, and another request under it is refused.
	again, perr = e.launch(e.member.ID, p)
	if perr != nil || again.Waiting == nil || again.Waiting.ID != first.Waiting.ID || again.Limits == nil || again.Limits.CPUs != 8 || again.LimitsAsked == nil || again.LimitsAsked.CPUs != 64 {
		t.Fatalf("the same request after the limits were lowered = %+v, %v; want the same waiting launch, given 8 of 64 CPUs", again, perr)
	}
	other := p
	other.Limits = &protocol.RunLimits{CPUs: 32, MemoryBytes: 4 << 30}
	if _, perr = e.launch(e.member.ID, other); perr == nil || perr.Code != protocol.CodeConflict {
		t.Fatalf("the key with other limits = %v, want a conflict", perr)
	}
	e.setRoom(true)
	e.srv.startWaitingLaunches(t.Context(), e.intent(first.Waiting.ID).CreatedAt.Add(launchRetryEvery))
	if in := e.intent(first.Waiting.ID); in.State != domain.IntentStarted {
		t.Fatalf("once there is room the launch is %s, want started", in.State)
	}
	if got, want := e.lastLimits(), (domain.RunLimits{CPUs: 8, MemoryBytes: 4 << 30}); got != want {
		t.Fatalf("the waiting launch started with %+v, want the %+v it was accepted with", got, want)
	}
	tried := e.launches()
	replay, perr := e.launch(e.member.ID, p)
	if perr != nil || !replay.Replayed || replay.Run.ID != first.Waiting.ID || e.launches() != tried ||
		replay.Limits == nil || *replay.Limits != (protocol.RunLimits{CPUs: 8, MemoryBytes: 4 << 30}) || replay.LimitsAsked == nil || replay.LimitsAsked.CPUs != 64 {
		t.Fatalf("the same request after the start = %+v, %v; want the session, replayed, given 8 of 64 CPUs", replay, perr)
	}
}

// A launch that began to wait on a server that did not yet hold launches
// to its limits is held to them when it starts.
func TestAWaitingLaunchFromBeforeLimitsWereHeldIsHeldWhenItStarts(t *testing.T) {
	e := newLimitsEnv(t)
	e.setRoom(false)
	first, perr := e.launch(e.member.ID, protocol.RunLaunchParams{Task: "wait", IdempotencyKey: "k-1", Wait: true, Limits: &protocol.RunLimits{CPUs: 64}})
	if perr != nil || first.Waiting == nil {
		t.Fatalf("a launch that asks to wait = %+v, %v; want it waiting", first, perr)
	}
	old := *e.intent(first.Waiting.ID)
	old.IdempotencyKey, old.Limits = "k-old", nil
	stored, _, err := e.db.CreateLaunchIntent(t.Context(), &old, domain.DefaultMaxWaitingStarts, maxDailyWaiting)
	if err != nil {
		t.Fatal(err)
	}
	e.setServerLimits(2, 0, 0)
	e.setRoom(true)
	e.srv.startWaitingLaunches(t.Context(), stored.CreatedAt.Add(launchRetryEvery))
	e.runs.mu.Lock()
	defer e.runs.mu.Unlock()
	given := map[domain.RunID]domain.RunLimits{}
	for _, opts := range e.runs.launchOptions {
		given[opts.ReservedRunID] = opts.Limits
	}
	if given[stored.ID] != (domain.RunLimits{CPUs: 2}) || given[domain.RunID(first.Waiting.ID)] != (domain.RunLimits{CPUs: 8}) {
		t.Fatalf("started with %+v; want the unrecorded launch %s held to the server's 2 CPUs and the recorded one kept at 8", given, stored.ID)
	}
}
