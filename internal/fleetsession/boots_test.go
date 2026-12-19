package fleetsession

import (
	"context"
	"crypto/ed25519"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/hostcall"
	"github.com/3xDevOps/cloudfield/internal/hostproto/hostpb"
	"github.com/3xDevOps/cloudfield/internal/workercheck"
	placementv1 "github.com/3xDevOps/cloudfield/wire/placement/v1"
	"github.com/3xDevOps/cloudfield/wire/signed"
)

// madeHouse is a machine on which the first controller of team A made the
// VM of run-8 at generation 1 under its statement, and the context of that
// controller's link.
func madeHouse(t *testing.T) (*house, context.Context) {
	t.Helper()
	h := newCreateHouse(t)
	ctx, _ := h.on(teamA, firstOfA)
	if reply := h.create(ctx, h.stated(firstOfA, teamA, "run-8", 1, 1, nil), asks("run-8", 1)); reply.GetStatus() != hostcall.StatusDone {
		t.Fatalf("the create: %v", reply)
	}
	return h, ctx
}

// A controller starts the VM its create made, once: the start asked again
// is answered from the record, and a VM that has started is its
// controller's to pause, resume and stop, not to start. Two teams do so
// under one session ID, generation and call IDs, each on its own VM.
func TestAControllerStartsTheVMItsCreateMade(t *testing.T) {
	h := newCreateHouse(t)
	var want []string
	for _, c := range []struct {
		team string
		host ed25519.PrivateKey
	}{{teamA, firstOfA}, {teamB, onlyOfB}} {
		ctx, _ := h.on(c.team, c.host)
		if reply := h.create(ctx, h.stated(c.host, c.team, "run-8", 1, 1, nil), asks("run-8", 1)); reply.GetStatus() != hostcall.StatusDone {
			t.Fatalf("team %s's create: %v", c.team, reply)
		}
		reply := h.call(ctx, "op-boot", "run-8", 1, 3, "boot")
		if reply.GetStatus() != hostcall.StatusDone || reply.GetRepeat() || reply.GetError() != "" {
			t.Fatalf("team %s's start of the VM it made: %v", c.team, reply)
		}
		if st := reply.GetState(); st.GetRunId() != "run-8" || st.GetGeneration() != 1 || !st.GetBooted() {
			t.Errorf("team %s's start of the VM it made gives the VM %v", c.team, st)
		}
		want = append(want, "create "+c.team+"-run-8", "start "+c.team+"-run-8")
		if reply = h.call(ctx, "op-boot", "run-8", 1, 3, "boot"); reply.GetStatus() != hostcall.StatusDone || !reply.GetRepeat() {
			t.Errorf("team %s's start asked again: %v", c.team, reply)
		}
		if reply = h.call(ctx, "op-boot-2", "run-8", 1, 4, "boot"); reply.GetStatus() != hostcall.StatusRefused || reply.GetRepeat() {
			t.Errorf("team %s's start of a VM that has started: %v", c.team, reply)
		}
		if reply = h.call(ctx, "op-stop", "run-8", 1, 5, "stop"); reply.GetStatus() != hostcall.StatusDone {
			t.Errorf("team %s's stop of the VM it started: %v", c.team, reply)
		}
		want = append(want, "stop "+c.team+"-run-8")
		if reply = h.call(ctx, "op-boot-3", "run-8", 1, 6, "boot"); reply.GetStatus() != hostcall.StatusRefused {
			t.Errorf("team %s's start of a VM it stopped: %v", c.team, reply)
		}
	}
	if got := h.did(); !slices.Equal(got, want) {
		t.Errorf("the machine's VMs were asked %v, want %v", got, want)
	}
}

// A start is taken only from the controller that made the VM, at the
// generation it made, while the checks record its create, the end they
// gave the VM has not come, the order its team was served under stands and
// the machine may start a VM and has room for one. Any other starts
// nothing.
func TestAStartThatIsNotItsCreatesStartsNothing(t *testing.T) {
	as := func(team string, host ed25519.PrivateKey) func(*house) context.Context {
		return func(h *house) context.Context {
			ctx, _ := h.on(team, host)
			return ctx
		}
	}
	over := func(edit func(record *workercheck.VMRecord)) func(*house) {
		return func(h *house) {
			h.reopenOver(func(record *workercheck.VMRecord) {
				if record.Session == "run-8" {
					edit(record)
				}
			})
		}
	}
	for name, c := range map[string]struct {
		before     func(h *house)
		as         func(h *house) context.Context
		run        string
		generation int64
	}{
		"the team's other controller": {as: as(teamA, secondOfA), run: "run-8", generation: 1},
		"another team's controller":   {as: as(teamB, onlyOfB), run: "run-8", generation: 1},
		"another generation":          {run: "run-8", generation: 2},
		"a resident that has started": {run: "run-1", generation: 2},
		"the machine may start no VM": {before: func(h *house) { h.s.LocalReady(false) }, run: "run-8", generation: 1},
		"the machine has no room":     {before: func(h *house) { h.full.Store(true) }, run: "run-8", generation: 1},
		"the machine is draining":     {before: func(h *house) { h.draining.Store(true) }, run: "run-8", generation: 1},
		"its team was withdrawn":      {before: func(h *house) { h.ordered(workercheck.ActionWithdraw) }, run: "run-8", generation: 1},
		"its team was served again":   {before: func(h *house) { h.ordered(workercheck.ActionAssign) }, run: "run-8", generation: 1},
		"the VM's end has come": {before: over(func(record *workercheck.VMRecord) { record.EndsAt = time.Now() }),
			as: as(teamA, firstOfA), run: "run-8", generation: 1},
		"the VM has no end": {before: over(func(record *workercheck.VMRecord) { record.EndsAt = time.Time{} }),
			as: as(teamA, firstOfA), run: "run-8", generation: 1},
		"the checks record another create": {before: over(func(record *workercheck.VMRecord) { record.Grant = "another" }),
			as: as(teamA, firstOfA), run: "run-8", generation: 1},
		"the checks record its team's other controller's create": {before: over(func(record *workercheck.VMRecord) {
			record.Controller = encodeKey(secondOfA.Public().(ed25519.PublicKey))
		}), as: as(teamA, firstOfA), run: "run-8", generation: 1},
	} {
		h, ctx := madeHouse(t)
		if c.before != nil {
			c.before(h)
		}
		if c.as != nil {
			ctx = c.as(h)
		}
		// A link that an order closed takes no call at all.
		reply, err := h.service.Call(ctx, &hostpb.CallRequest{OpId: "op-boot", RunId: c.run, Generation: c.generation, Seq: 3, Op: "boot"})
		if err == nil && (reply.GetStatus() != hostcall.StatusRefused || reply.GetState() != nil) {
			t.Errorf("a start by %s: %v", name, reply)
		}
		if got := h.did(); !slices.Equal(got, []string{"create " + teamA + "-run-8"}) {
			t.Errorf("a start by %s: the machine's VMs were asked %v", name, got)
		}
	}
}

// ordered hands the machine an order for team A after the one its VMs were
// made under.
func (h *house) ordered(action string) {
	h.t.Helper()
	if err := h.order(h.s, teamA, action, 3, 2); err != nil {
		h.t.Fatal(err)
	}
}

// A VM made before the machine's agent stopped is started after it, by a
// new link of the controller that made it, until the end the checks keep
// for it.
func TestAStartAfterTheAgentRestarted(t *testing.T) {
	h, _ := madeHouse(t)
	h.reopen()
	ctx, _ := h.on(teamA, firstOfA)
	if reply := h.call(ctx, "op-boot", "run-8", 1, 3, "boot"); reply.GetStatus() != hostcall.StatusDone || !reply.GetState().GetBooted() {
		t.Errorf("a start after the agent restarted: %v", reply)
	}
	if got := h.did(); !slices.Equal(got, []string{"create " + teamA + "-run-8", "start " + teamA + "-run-8"}) {
		t.Errorf("the machine's VMs were asked %v", got)
	}
}

// A VM the machine did not finish making is not started, and a start the
// machine refused stays refused when asked again: its controller asks
// another.
func TestAStartOfAVMThatWasNotMadeStartsNothing(t *testing.T) {
	h := newCreateHouse(t)
	ctx, _ := h.on(teamA, firstOfA)
	h.engine.mu.Lock()
	h.engine.failing = errors.New("no space left on device")
	h.engine.mu.Unlock()
	if reply := h.create(ctx, h.stated(firstOfA, teamA, "run-8", 1, 1, nil), asks("run-8", 1)); reply.GetStatus() != hostcall.StatusFailed {
		t.Fatalf("a create the machine could not finish: %v", reply)
	}
	h.engine.mu.Lock()
	h.engine.failing = nil
	h.engine.mu.Unlock()
	if reply := h.call(ctx, "op-boot", "run-8", 1, 3, "boot"); reply.GetStatus() != hostcall.StatusRefused {
		t.Errorf("a start of a VM the machine did not finish making: %v", reply)
	}
	if got := h.did(); !slices.Equal(got, []string{"create " + teamA + "-run-8"}) {
		t.Errorf("the machine's VMs were asked %v", got)
	}

	h, ctx = madeHouse(t)
	h.full.Store(true)
	if reply := h.call(ctx, "op-boot", "run-8", 1, 3, "boot"); reply.GetStatus() != hostcall.StatusRefused || reply.GetRepeat() {
		t.Errorf("a start the machine has no room for: %v", reply)
	}
	h.full.Store(false)
	if reply := h.call(ctx, "op-boot", "run-8", 1, 3, "boot"); reply.GetStatus() != hostcall.StatusRefused || !reply.GetRepeat() {
		t.Errorf("a refused start asked again once there is room: %v", reply)
	}
	if reply := h.call(ctx, "op-boot-2", "run-8", 1, 4, "boot"); reply.GetStatus() != hostcall.StatusDone {
		t.Errorf("another start once there is room: %v", reply)
	}
	if got := h.did(); !slices.Equal(got, []string{"create " + teamA + "-run-8", "start " + teamA + "-run-8"}) {
		t.Errorf("the machine's VMs were asked %v", got)
	}
}

// The start of a VM its create made is the one call that starts a VM for
// a controller: no other is taken with it, and on a machine that takes no
// statements nothing is started at all.
func TestNoOtherCallStartsAVM(t *testing.T) {
	h, ctx := madeHouse(t)
	for _, op := range []string{"admit", "create", "restore", "save", "end", "destroy", "hold", "release"} {
		if reply := h.call(ctx, "op-"+op, "run-8", 1, 10, op); reply.GetStatus() != hostcall.StatusRefused {
			t.Errorf("the call %s from a controller: %v", op, reply)
		}
	}
	if got := h.did(); !slices.Equal(got, []string{"create " + teamA + "-run-8"}) {
		t.Errorf("the machine's VMs were asked %v", got)
	}

	off := newHouse(t)
	ctx, _ = off.on(teamA, firstOfA)
	if reply := off.call(ctx, "op-boot", "run-1", 2, 4, "boot"); reply.GetStatus() != hostcall.StatusRefused {
		t.Errorf("a start on a machine that takes no statements: %v", reply)
	}
	if got := off.did(); len(got) != 0 {
		t.Errorf("a start on a machine that takes no statements reached its VMs: %v", got)
	}
}

// A create gives the VM it makes the end the checks keep for it, which is
// its statement's: two teams that make one session ID each get their own.
func TestACreateGivesItsVMTheEndTheChecksKeep(t *testing.T) {
	h := newCreateHouse(t)
	ends := map[string]time.Time{}
	for _, c := range []struct {
		team   string
		host   ed25519.PrivateKey
		sooner time.Duration
	}{{teamA, firstOfA, 0}, {teamB, onlyOfB, time.Minute}} {
		ctx, l := h.on(c.team, c.host)
		var stated time.Time
		statement := h.stated(c.host, c.team, "run-8", 1, 1, func(s *placementv1.Statement) {
			stated = s.EndBy.Add(-c.sooner)
			s.EndBy = signed.At(stated)
		})
		if reply := h.create(ctx, statement, asks("run-8", 1)); reply.GetStatus() != hostcall.StatusDone {
			t.Fatalf("team %s's create: %v", c.team, reply)
		}
		record, ok := h.record(l, "run-8")
		made, err := h.engine.State(ctx, c.team+"-run-8")
		if !ok || err != nil || record.EndsAt.IsZero() || !record.EndsAt.Equal(stated) || !made.EndsAt.Equal(record.EndsAt) {
			t.Errorf("team %s's statement ends %s, the checks' record %s (kept: %t), its VM %s, %v", c.team, stated, record.EndsAt, ok, made.EndsAt, err)
		}
		ends[c.team] = made.EndsAt
	}
	if ends[teamA].Equal(ends[teamB]) {
		t.Errorf("both teams' VMs end %s", ends[teamA])
	}
}

// A VM that does not end when the checks say it does is not started: one
// with another end, and one with none.
func TestAStartOfAVMWithAnotherEndStartsNothing(t *testing.T) {
	for name, end := range map[string]func(time.Time) time.Time{
		"another end": func(end time.Time) time.Time { return end.Add(time.Second) },
		"no end":      func(time.Time) time.Time { return time.Time{} },
	} {
		h, ctx := madeHouse(t)
		h.engine.mu.Lock()
		for i := range h.engine.vms {
			if h.engine.vms[i].Key == teamA+"-run-8" {
				h.engine.vms[i].EndsAt = end(h.engine.vms[i].EndsAt)
			}
		}
		h.engine.mu.Unlock()
		if reply := h.call(ctx, "op-boot", "run-8", 1, 3, "boot"); reply.GetStatus() != hostcall.StatusRefused || reply.GetState() != nil {
			t.Errorf("a start of a VM with %s: %v", name, reply)
		}
		if got := h.did(); !slices.Equal(got, []string{"create " + teamA + "-run-8"}) {
			t.Errorf("a start of a VM with %s: the machine's VMs were asked %v", name, got)
		}
	}
}

// A VM whose end has come is not started, though everything else lets it
// start: its controller's link is live, the checks and the machine keep
// the same end for it, it has never started and the machine may start a
// VM. The same VM with an end still to come is started.
func TestAStartAtTheVMsEndStartsNothing(t *testing.T) {
	for name, c := range map[string]struct {
		until  time.Duration
		starts bool
	}{
		"an end that has come": {until: -time.Second},
		"an end still to come": {until: 30 * time.Minute, starts: true},
	} {
		h, _ := madeHouse(t)
		end := time.Now().Add(c.until).UTC()
		h.reopenOver(func(record *workercheck.VMRecord) {
			if record.Team == teamA && record.Session == "run-8" {
				record.EndsAt = end
			}
		})
		ctx, l := h.on(teamA, firstOfA)
		record, ok := h.record(l, "run-8")
		if !ok || record.Generation != 1 || record.EndsAt.IsZero() || !record.EndsAt.Equal(end) {
			t.Fatalf("%s: the checks' record of the VM: %+v, kept %t", name, record, ok)
		}
		h.engine.mu.Lock()
		for i := range h.engine.vms {
			if h.engine.vms[i].Key == teamA+"-run-8" {
				h.engine.vms[i].EndsAt = record.EndsAt
			}
		}
		h.engine.mu.Unlock()
		made, err := h.engine.State(ctx, teamA+"-run-8")
		if err != nil || !made.EndsAt.Equal(record.EndsAt) || made.Booted || made.Boots != 0 || made.Partial {
			t.Fatalf("%s: the machine's VM: %+v, %v", name, made, err)
		}
		if err = h.s.MayStart(l.Team); err != nil {
			t.Fatalf("%s: the machine may start no VM: %v", name, err)
		}
		reply, err := h.service.Call(ctx, &hostpb.CallRequest{OpId: "op-boot", RunId: "run-8", Generation: 1, Seq: 3, Op: "boot"})
		if err != nil {
			t.Fatalf("%s: the start: %v", name, err)
		}
		want := []string{"create " + teamA + "-run-8"}
		if c.starts {
			want = append(want, "start "+teamA+"-run-8")
		}
		if started := reply.GetStatus() == hostcall.StatusDone; started != c.starts || !c.starts && reply.GetStatus() != hostcall.StatusRefused || reply.GetRepeat() {
			t.Errorf("%s: the start: %v", name, reply)
		}
		if got := h.did(); !slices.Equal(got, want) {
			t.Errorf("%s: the machine's VMs were asked %v, want %v", name, got, want)
		}
	}
}
