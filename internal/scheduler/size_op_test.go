package scheduler

import (
	"strings"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/protocol"
	"github.com/3xDevOps/cloudfield/internal/store"
)

var testSizes = []protocol.RunSize{
	{Name: "base", VCPUs: 8, MemoryBytes: 16 << 30},
	{Name: "mem-32", VCPUs: 8, MemoryBytes: 32 << 30},
	{Name: "mem-48", VCPUs: 8, MemoryBytes: 48 << 30},
}

func endedSizeOp(state store.SizeOpState, byAgent bool, at time.Time) *store.SizeOp {
	return &store.SizeOp{FromSize: "base", ToSize: "mem-32", ByAgent: byAgent, State: state, EndedAt: &at}
}

func TestJudgeSize(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 12, 18, 12, 0, 0, 0, time.UTC)
	ask := func(mutate func(*sizeAsk)) sizeAsk {
		a := sizeAsk{now: now, sizes: testSizes, current: "base", want: "mem-32", byAgent: true, agentLine: "mem-32", free: 64 << 30}
		if mutate != nil {
			mutate(&a)
		}
		return a
	}
	for name, tc := range map[string]struct {
		ask     sizeAsk
		outcome string
		detail  string
		until   time.Time
	}{
		"an agent within the admin's line": {ask: ask(nil), outcome: SizeAccepted},
		"the size it has":                  {ask: ask(func(a *sizeAsk) { a.want = "base" }), outcome: SizeAlready},
		"the same ask twice": {ask: ask(func(a *sizeAsk) { a.recent = []*store.SizeOp{{ToSize: "mem-32", State: store.SizeOpPending}} }),
			outcome: SizeAlready, detail: "already accepted"},
		"another ask while one waits": {ask: ask(func(a *sizeAsk) { a.recent = []*store.SizeOp{{ToSize: "mem-48", State: store.SizeOpPending}} }),
			outcome: SizeTooSoon, detail: "mem-48"},
		"a declared run": {ask: ask(func(a *sizeAsk) { a.terminalWait = true }), outcome: SizeRunning},
		"a declared run comes before the admin's line": {ask: ask(func(a *sizeAsk) { a.terminalWait, a.want = true, "mem-48" }),
			outcome: SizeRunning},
		"a subsession runs in the session's VM": {ask: ask(func(a *sizeAsk) { a.sharedVM = true }), outcome: SizeRunning, detail: "a subsession shares this VM; try again after it ends to avoid stopping it"},
		"the setup script runs":                 {ask: ask(func(a *sizeAsk) { a.setupRunning = true }), outcome: SizeSetupRunning},
		"an agent whose conversation would not come back": {ask: ask(func(a *sizeAsk) { a.cannotResume = "this agent has no resume command" }),
			outcome: SizeCannotResume, detail: "no resume command"},
		"a person may resize what cannot resume": {ask: ask(func(a *sizeAsk) { a.byAgent, a.cannotResume = false, "this agent has no resume command" }),
			outcome: SizeAccepted},
		"within ten minutes of the last change": {ask: ask(func(a *sizeAsk) {
			a.recent = []*store.SizeOp{endedSizeOp(store.SizeOpUndone, true, now.Add(-4*time.Minute))}
		}), outcome: SizeTooSoon, until: now.Add(6 * time.Minute)},
		"a step up after a new kill is not too soon": {ask: ask(func(a *sizeAsk) {
			a.recent, a.lastKill = []*store.SizeOp{endedSizeOp(store.SizeOpUndone, true, now.Add(-4*time.Minute))}, now.Add(-time.Minute)
		}), outcome: SizeAccepted},
		"a kill before the last change does not lift the gap": {ask: ask(func(a *sizeAsk) {
			a.recent, a.lastKill = []*store.SizeOp{endedSizeOp(store.SizeOpUndone, true, now.Add(-4*time.Minute))}, now.Add(-5*time.Minute)
		}), outcome: SizeTooSoon, until: now.Add(6 * time.Minute)},
		"a step down after a kill is still too soon": {ask: ask(func(a *sizeAsk) {
			a.current, a.want, a.lastKill = "mem-32", "base", now.Add(-time.Minute)
			a.recent = []*store.SizeOp{endedSizeOp(store.SizeOpDone, true, now.Add(-4*time.Minute))}
		}), outcome: SizeTooSoon, until: now.Add(6 * time.Minute)},
		"a dropped ask starts no gap": {ask: ask(func(a *sizeAsk) {
			a.recent = []*store.SizeOp{endedSizeOp(store.SizeOpDropped, true, now.Add(-time.Minute))}
		}), outcome: SizeAccepted},
		"a person's not now holds an agent's next ask to its deadline": {ask: ask(func(a *sizeAsk) {
			op := endedSizeOp(store.SizeOpDropped, true, now.Add(-time.Minute))
			until := now.Add(29 * time.Minute)
			op.DeferredUntil = &until
			a.recent = []*store.SizeOp{op}
		}), outcome: SizeTooSoon, detail: "did not allow", until: now.Add(29 * time.Minute)},
		"a deadline that passed holds nothing": {ask: ask(func(a *sizeAsk) {
			op := endedSizeOp(store.SizeOpDropped, true, now.Add(-31*time.Minute))
			until := now.Add(-time.Minute)
			op.DeferredUntil = &until
			a.recent = []*store.SizeOp{op}
		}), outcome: SizeAccepted},
		"a person's ask inside the deadline is held too": {ask: ask(func(a *sizeAsk) {
			op := endedSizeOp(store.SizeOpDropped, true, now.Add(-time.Minute))
			until := now.Add(29 * time.Minute)
			op.DeferredUntil = &until
			a.recent, a.byAgent = []*store.SizeOp{op}, false
		}), outcome: SizeTooSoon, detail: "did not allow", until: now.Add(29 * time.Minute)},
		"a person's ask a second before the deadline is held": {ask: ask(func(a *sizeAsk) {
			op := endedSizeOp(store.SizeOpDropped, false, now.Add(-30*time.Minute))
			until := now.Add(time.Second)
			op.DeferredUntil = &until
			a.recent, a.byAgent = []*store.SizeOp{op}, false
		}), outcome: SizeTooSoon, until: now.Add(time.Second)},
		"a person's ask at the deadline is judged afresh": {ask: ask(func(a *sizeAsk) {
			op := endedSizeOp(store.SizeOpDropped, false, now.Add(-30*time.Minute))
			op.DeferredUntil = &now
			a.recent, a.byAgent = []*store.SizeOp{op}, false
		}), outcome: SizeAccepted},
		"a deadline does not count toward an agent's restarts a day": {ask: ask(func(a *sizeAsk) {
			for i := range sizeAgentChangesADay {
				op := endedSizeOp(store.SizeOpDropped, true, now.Add(-time.Duration(i+1)*time.Hour))
				until := op.EndedAt.Add(30 * time.Minute)
				op.DeferredUntil = &until
				a.recent = append(a.recent, op)
			}
		}), outcome: SizeAccepted},
		"above the admin's line with nobody asked": {ask: ask(func(a *sizeAsk) { a.want = "mem-48" }),
			outcome: SizeNotAllowed, detail: "above mem-32"},
		"above the admin's line with a person asked": {ask: ask(func(a *sizeAsk) { a.want, a.asked = "mem-48", 1 }),
			outcome: SizeAccepted},
		"a person above the admin's line": {ask: ask(func(a *sizeAsk) { a.want, a.byAgent = "mem-48", false }), outcome: SizeAccepted},
		"no line set": {ask: ask(func(a *sizeAsk) { a.agentLine = "" }),
			outcome: SizeNotAllowed, detail: "changes no size by itself"},
		"the seventh restart of a day for an agent": {ask: ask(func(a *sizeAsk) {
			for i := range sizeAgentChangesADay {
				a.recent = append(a.recent, endedSizeOp(store.SizeOpDone, true, now.Add(-time.Duration(i+1)*time.Hour)))
			}
		}), outcome: SizeNotAllowed, detail: "6 times a day"},
		"a person's restarts do not count against the agent": {ask: ask(func(a *sizeAsk) {
			for i := range sizeAgentChangesADay {
				a.recent = append(a.recent, endedSizeOp(store.SizeOpDone, false, now.Add(-time.Duration(i+1)*time.Hour)))
			}
		}), outcome: SizeAccepted},
		"no room, a smaller step fits": {ask: ask(func(a *sizeAsk) { a.want, a.byAgent, a.free = "mem-48", false, 20<<30 }),
			outcome: SizeNoRoom, detail: "\nmem-32 fits."},
		"no room at all": {ask: ask(func(a *sizeAsk) { a.free = 1 << 30 }), outcome: SizeNoRoom, detail: "this machine has no room for mem-32 right now.\nA sandbox of mem-32 may hold 16.0 GiB more than one of base.\nNo larger size fits."},
		"a smaller size needs no room": {ask: ask(func(a *sizeAsk) { a.current, a.want, a.free = "mem-32", "base", 0 }),
			outcome: SizeAccepted},
	} {
		got, err := judgeSize(tc.ask)
		if err != nil || got.Outcome != tc.outcome || !strings.Contains(got.Detail, tc.detail) || !got.Until.Equal(tc.until) {
			t.Errorf("%s: judgeSize = %+v, %v; want %s with %q until %v", name, got, err, tc.outcome, tc.detail, tc.until)
		}
	}
	if got, err := judgeSize(ask(func(a *sizeAsk) { a.want = "mem-64" })); err == nil || !strings.Contains(err.Error(), "base, mem-32, mem-48") {
		t.Errorf("a size the server lacks: %+v, %v; want an error listing its sizes", got, err)
	}
}

func TestRecoverSizeOp(t *testing.T) {
	t.Parallel()
	const oldMemory, newMemory = int64(16 << 30), int64(32 << 30)
	for name, tc := range map[string]struct {
		state   store.SizeOpState
		running int64
		next    store.SizeOpState
		step    sizeStep
	}{
		"accepted, nothing stopped":             {store.SizeOpPending, oldMemory, store.SizeOpDropped, sizeStepNone},
		"accepted, sandbox asleep":              {store.SizeOpPending, 0, store.SizeOpDropped, sizeStepNone},
		"stop recorded, sandbox still up":       {store.SizeOpStopping, oldMemory, store.SizeOpDropped, sizeStepNone},
		"stopped, never started":                {store.SizeOpStopping, 0, store.SizeOpStarting, sizeStepStartNew},
		"started at the new size, not recorded": {store.SizeOpStarting, newMemory, store.SizeOpDone, sizeStepNone},
		"crashed while starting":                {store.SizeOpStarting, 0, store.SizeOpReverting, sizeStepStartOld},
		"starting, yet up at the old size":      {store.SizeOpStarting, oldMemory, store.SizeOpUndone, sizeStepNone},
		"reverted, not recorded":                {store.SizeOpReverting, oldMemory, store.SizeOpUndone, sizeStepNone},
		"crashed while reverting":               {store.SizeOpReverting, 0, store.SizeOpUndone, sizeStepNone},
	} {
		op := &store.SizeOp{FromSize: "base", FromMemory: oldMemory, ToSize: "mem-32", ToMemory: newMemory, State: tc.state}
		next, step, detail := recoverSizeOp(op, tc.running)
		if next != tc.next || step != tc.step {
			t.Errorf("%s: recoverSizeOp = %s, step %d; want %s, step %d", name, next, step, tc.next, tc.step)
		}
		if next != store.SizeOpDone && next != store.SizeOpStarting && detail == "" {
			t.Errorf("%s: an operation that did not reach its size says nothing of why", name)
		}
	}
}

// Every operation a restart finds open ends within three restarts, whatever
// state its sandbox is found in, and a start at the new size is never tried
// from a crash during one.
func TestRecoveringASizeOperationEnds(t *testing.T) {
	t.Parallel()
	for _, start := range []store.SizeOpState{store.SizeOpPending, store.SizeOpStopping, store.SizeOpStarting, store.SizeOpReverting} {
		op := &store.SizeOp{FromSize: "base", FromMemory: 16 << 30, ToSize: "mem-32", ToMemory: 32 << 30, State: start}
		startsAtNew := 0
		for crash := 0; !op.State.Ended(); crash++ {
			if crash == 3 {
				t.Fatalf("from %s: still %s after three restarts with the sandbox stopped", start, op.State)
			}
			var step sizeStep
			op.State, step, _ = recoverSizeOp(op, 0)
			if step == sizeStepStartNew {
				startsAtNew++
			}
		}
		if startsAtNew > 1 {
			t.Errorf("from %s: recovery started the sandbox at the new size %d times", start, startsAtNew)
		}
	}
}
