package fleetsession

import (
	"context"
	"crypto/ed25519"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/cloudfield-ai/cloudfield/internal/hostcall"
	"github.com/cloudfield-ai/cloudfield/internal/hostproto/hostpb"
	"github.com/cloudfield-ai/cloudfield/internal/workercheck"
)

// call makes one call on the service and fails the test unless it is
// answered.
func (h *house) call(ctx context.Context, id, run string, generation, seq int64, op string) *hostpb.CallReply {
	h.t.Helper()
	reply, err := h.service.Call(ctx, &hostpb.CallRequest{OpId: id, RunId: run, Generation: generation, Seq: seq, Op: op})
	if err != nil {
		h.t.Fatalf("the call %s, %s of %s: %v", id, op, run, err)
	}
	if reply.GetOpId() != id {
		h.t.Errorf("the call %s was answered as %q", id, reply.GetOpId())
	}
	return reply
}

// did is the calls that reached the machine's VMs.
func (h *house) did() []string {
	_, calls := h.engine.reached()
	return calls
}

// A controller pauses, resumes and stops its own VM at the
// generation the checks and the machine record. Two teams do so with one
// session ID, one generation, the same call IDs and the same sequence,
// each on its own VM.
func TestAControllerChangesItsOwnVM(t *testing.T) {
	h := newHouse(t)
	first, _ := h.on(teamA, firstOfA)
	other, _ := h.on(teamB, onlyOfB)

	var want []string
	for _, c := range []struct {
		team string
		ctx  context.Context
	}{{teamA, first}, {teamB, other}} {
		for i, op := range []string{"pause", "resume", "stop"} {
			reply := h.call(c.ctx, "op-"+op, "run-1", 2, int64(i+1), op)
			if reply.GetStatus() != hostcall.StatusDone || reply.GetRepeat() || reply.GetError() != "" {
				t.Errorf("%s of team %s's own VM: %v", op, c.team, reply)
			}
			if st := reply.GetState(); st.GetRunId() != "run-1" || st.GetGeneration() != 2 || st.GetSeq() != int64(i+1) {
				t.Errorf("%s of team %s's own VM gives the VM %v", op, c.team, st)
			}
			want = append(want, op+" "+c.team+"-run-1")
		}
	}
	if got := h.did(); !slices.Equal(got, want) {
		t.Errorf("the machine's VMs were asked %v, want %v", got, want)
	}

	// While the checks are handed a deny list, no call is taken.
	h.s.mu.Lock()
	h.s.denyOwed, h.s.denyTaking = true, true
	h.s.mu.Unlock()
	if reply, err := h.service.Call(first, &hostpb.CallRequest{OpId: "op-5", RunId: "run-1", Generation: 2, Seq: 5, Op: "pause"}); status.Code(err) != codes.PermissionDenied {
		t.Errorf("a call while the checks are handed a deny list: %v, %v", reply, err)
	}
	if got := h.did(); !slices.Equal(got, want) {
		t.Errorf("a call while the checks are handed a deny list reached the machine's VMs: %v", got)
	}
}

// A call on another's VM, on nobody's, and on a generation the checks and
// the machine do not both record reaches nothing: no VM, and not the
// record of calls, so the VM's own controller is not put out of step.
func TestACallOnAnothersVMReachesNothing(t *testing.T) {
	h := newHouse(t)
	first, _ := h.on(teamA, firstOfA)
	second, _ := h.on(teamA, secondOfA)
	other, _ := h.on(teamB, onlyOfB)

	for _, c := range []struct {
		name       string
		ctx        context.Context
		session    string
		generation int64
	}{
		{"the team's other controller's VM", second, "run-1", 2},
		{"another team's VM", first, "run-3", 1},
		{"nobody's VM", first, "run-7", 1},
		{"no session ID", first, "RUN 7", 1},
		{"its own VM at an earlier generation", first, "run-1", 1},
		{"its own VM at a later generation", first, "run-1", 3},
		{"its own VM at no generation", first, "run-1", 0},
		{"its own VM at the generation of the checks alone", first, "run-4", 2},
		{"its own VM at the generation of the machine alone", first, "run-4", 3},
	} {
		for _, op := range []string{"stop", ""} {
			reply := h.call(c.ctx, "op-1", c.session, c.generation, 99, op)
			if reply.GetStatus() != hostcall.StatusRefused || reply.GetState() != nil || reply.GetRepeat() {
				t.Errorf("the call %q on %s: %v", op, c.name, reply)
			}
		}
	}
	if got := h.did(); len(got) != 0 {
		t.Fatalf("the refused calls reached the machine's VMs: %v", got)
	}
	// Another's VM and nobody's are refused alike.
	var refusals []string
	for generation, session := range []string{"RUN 7", "run-3", "run-7", "run-7", "run-7", "run-2"} {
		refusals = append(refusals, h.call(first, "op-2", session, int64(generation), 99, "stop").GetError())
	}
	if len(slices.Compact(refusals)) != 1 {
		t.Errorf("another's VM and nobody's are refused apart: %q", refusals)
	}

	// A save is the machine's alone, and a call names its ID: neither
	// reaches a controller's own VM or its record of calls.
	for _, c := range []struct{ id, op string }{{"op-save", "save"}, {"", "stop"}, {"", ""}} {
		reply, err := h.service.Call(first, &hostpb.CallRequest{OpId: c.id, RunId: "run-1", Generation: 2, Seq: 77, Op: c.op})
		if err != nil || reply.GetStatus() != hostcall.StatusRefused || reply.GetState() != nil {
			t.Errorf("the call %q with the ID %q on a controller's own VM: %v, %v", c.op, c.id, reply, err)
		}
	}
	if got := h.did(); len(got) != 0 {
		t.Fatalf("the refused calls reached the machine's VMs: %v", got)
	}

	// Each VM's own controller starts at sequence 1.
	for _, c := range []struct {
		ctx     context.Context
		session string
		gen     int64
	}{{first, "run-1", 2}, {second, "run-2", 5}, {other, "run-3", 1}, {other, "run-1", 2}} {
		if reply := h.call(c.ctx, "op-1", c.session, c.gen, 1, "pause"); reply.GetStatus() != hostcall.StatusDone || reply.GetRepeat() {
			t.Errorf("the first call of %s's own controller after another's refused calls: %v", c.session, reply)
		}
	}
}

// A repeat is answered from the record of the call it repeats: the same
// controller's, on the same session and generation. One call ID from the
// team's other controller, or for another session, is another call, with
// or without its operation.
func TestARepeatIsAnsweredOnlyWithItsOwnCall(t *testing.T) {
	h := newHouse(t)
	first, _ := h.on(teamA, firstOfA)
	second, _ := h.on(teamA, secondOfA)
	other, _ := h.on(teamB, onlyOfB)

	if reply := h.call(first, "op-1", "run-1", 2, 1, "pause"); reply.GetStatus() != hostcall.StatusDone {
		t.Fatalf("pause: %v", reply)
	}
	if reply := h.call(other, "op-1", "run-1", 2, 1, "pause"); reply.GetStatus() != hostcall.StatusDone {
		t.Fatalf("pause: %v", reply)
	}
	want := []string{"pause " + teamA + "-run-1", "pause " + teamB + "-run-1"}

	for _, op := range []string{"pause", ""} {
		reply := h.call(first, "op-1", "run-1", 2, 1, op)
		if reply.GetStatus() != hostcall.StatusDone || !reply.GetRepeat() || reply.GetState().GetRunId() != "run-1" {
			t.Errorf("a controller's repeat with the operation %q: %v", op, reply)
		}
	}

	// The same ID with no operation, where its sender made no such call.
	for _, c := range []struct {
		name       string
		ctx        context.Context
		session    string
		generation int64
	}{
		{"the team's other controller on its own VM", second, "run-2", 5},
		{"a controller on another of its VMs", other, "run-3", 1},
	} {
		reply := h.call(c.ctx, "op-1", c.session, c.generation, 1, "")
		if !hostcall.NeverReceived(reply) || !strings.HasSuffix(reply.GetError(), " op-1") || reply.GetRepeat() || reply.GetState() != nil {
			t.Errorf("the repeat of %s, which made no such call: %v", c.name, reply)
		}
	}
	// The team's other controller names the first's VM: refused as any
	// VM that is not its own.
	if reply := h.call(second, "op-1", "run-1", 2, 1, ""); reply.GetStatus() != hostcall.StatusRefused || reply.GetRepeat() || reply.GetState() != nil || hostcall.NeverReceived(reply) {
		t.Errorf("the repeat of the team's other controller for the first's call: %v", reply)
	}
	if got := h.did(); !slices.Equal(got, want) {
		t.Fatalf("the repeats reached the machine's VMs: %v, want %v", got, want)
	}

	// The same ID as a call of its own runs on the sender's VM.
	for _, c := range []struct {
		name       string
		ctx        context.Context
		team       string
		session    string
		generation int64
	}{
		{"the team's other controller", second, teamA, "run-2", 5},
		{"a controller on another of its VMs", other, teamB, "run-3", 1},
	} {
		reply := h.call(c.ctx, "op-1", c.session, c.generation, 2, "stop")
		if reply.GetStatus() != hostcall.StatusDone || reply.GetRepeat() || reply.GetState().GetRunId() != c.session {
			t.Errorf("the call of %s under a used ID: %v", c.name, reply)
		}
		want = append(want, "stop "+c.team+"-"+c.session)
	}
	if got := h.did(); !slices.Equal(got, want) {
		t.Errorf("the machine's VMs were asked %v, want %v", got, want)
	}
}

// The record of calls outlives the machine's agent: a repeat after it
// started again is answered and not run, and still only its own call's.
// A VM made anew under the session's ID answers no call of the one
// before.
func TestARepeatAfterARestartIsAnsweredOnlyWithItsOwnCall(t *testing.T) {
	h := newHouse(t)
	other, _ := h.on(teamB, onlyOfB)
	second, _ := h.on(teamA, secondOfA)
	first, _ := h.on(teamA, firstOfA)
	for _, c := range []struct {
		ctx        context.Context
		session    string
		generation int64
	}{{other, "run-1", 2}, {other, "run-3", 1}, {second, "run-2", 5}, {first, "run-1", 2}} {
		if reply := h.call(c.ctx, "op-"+c.session, c.session, c.generation, 1, "pause"); reply.GetStatus() != hostcall.StatusDone {
			t.Fatalf("pause: %v", reply)
		}
	}
	want := h.did()

	// Team B's run-3 is made anew, and team A's run-1 is now its other
	// controller's.
	h.machineGeneration(teamB, "run-3", 2)
	h.restart(func(record *workercheck.VMRecord) {
		switch {
		case record.Team == teamB && record.Session == "run-3":
			record.Generation = 2
		case record.Team == teamA && record.Session == "run-1":
			record.Controller = encodeKey(secondOfA.Public().(ed25519.PublicKey))
		}
	})
	other, _ = h.on(teamB, onlyOfB)
	second, _ = h.on(teamA, secondOfA)

	for _, op := range []string{"pause", ""} {
		if reply := h.call(other, "op-run-1", "run-1", 2, 1, op); reply.GetStatus() != hostcall.StatusDone || !reply.GetRepeat() {
			t.Errorf("a repeat with the operation %q after the restart: %v", op, reply)
		}
	}
	for _, c := range []struct {
		name       string
		ctx        context.Context
		id         string
		session    string
		generation int64
		seq        int64
	}{
		{"the controller a VM went to, for a call of the one it came from", second, "op-run-1", "run-1", 2, 2},
		{"a controller on a VM that came to it", second, "op-run-2", "run-1", 2, 3},
		{"a controller on another of its VMs", other, "op-run-1", "run-3", 2, 1},
		{"a controller on the VM made anew", other, "op-run-3", "run-3", 2, 2},
	} {
		if reply := h.call(c.ctx, c.id, c.session, c.generation, c.seq, ""); !hostcall.NeverReceived(reply) || reply.GetRepeat() {
			t.Errorf("the repeat of %s after the restart: %v", c.name, reply)
		}
	}
	// The call of the VM before names a generation no record has now.
	if reply := h.call(other, "op-run-3", "run-3", 1, 1, ""); reply.GetStatus() != hostcall.StatusRefused || reply.GetRepeat() || hostcall.NeverReceived(reply) {
		t.Errorf("the repeat of a call on the VM before: %v", reply)
	}
	if reply := h.call(second, "op-run-2", "run-2", 5, 1, ""); reply.GetStatus() != hostcall.StatusDone || !reply.GetRepeat() {
		t.Errorf("the team's other controller's repeat after the restart: %v", reply)
	}
	if got := h.did(); !slices.Equal(got, want) {
		t.Fatalf("the repeats reached the machine's VMs: %v, want %v", got, want)
	}

	// The VM made anew takes its own first call under the used ID.
	if reply := h.call(other, "op-run-3", "run-3", 2, 3, "pause"); reply.GetStatus() != hostcall.StatusDone || reply.GetRepeat() {
		t.Errorf("the first call on the VM made anew: %v", reply)
	}
	if got := h.did(); !slices.Equal(got, append(want, "pause "+teamB+"-run-3")) {
		t.Errorf("the machine's VMs were asked %v", got)
	}
}

// The operator's hold stands against a controller's own call, and what
// the machine says of a call it refused or could not carry out is not
// passed on.
func TestACallKeepsTheOperatorsHoldAndTheMachinesWords(t *testing.T) {
	h := newHouse(t)
	first, _ := h.on(teamA, firstOfA)
	other, _ := h.on(teamB, onlyOfB)
	h.group.mu.Lock()
	h.group.held = []string{teamA + "-run-1"}
	h.group.mu.Unlock()

	for i, op := range []string{"resume", "pause", "stop"} {
		reply := h.call(first, "op-"+op, "run-1", 2, int64(i+1), op)
		if reply.GetStatus() != hostcall.StatusRefused || reply.GetError() != "this machine refused the call" {
			t.Errorf("%s of a held VM: %v", op, reply)
		}
	}
	if got := h.did(); len(got) != 0 {
		t.Errorf("a held VM was asked %v", got)
	}
	// Another team's VM under the same session ID is not held.
	if reply := h.call(other, "op-resume", "run-1", 2, 1, "resume"); reply.GetStatus() != hostcall.StatusDone {
		t.Errorf("resume of another team's VM while one is held: %v", reply)
	}

	path := h.dir + "/machines/" + teamB + "-run-1/memory"
	h.engine.mu.Lock()
	h.engine.failing = errors.New("open " + path + ": no space left on device")
	h.engine.mu.Unlock()
	reply := h.call(other, "op-stop", "run-1", 2, 2, "stop")
	if reply.GetStatus() != hostcall.StatusFailed || reply.GetError() != "this machine could not carry out the call" {
		t.Errorf("a call the machine could not carry out: %v", reply)
	}
	again := h.call(other, "op-stop", "run-1", 2, 2, "")
	if again.GetStatus() != hostcall.StatusFailed || !again.GetRepeat() {
		t.Errorf("the repeat of a call the machine could not carry out: %v", again)
	}
	// Out of step with the VM's own calls.
	// What a call carries beyond its operation is not written down.
	if _, err := h.service.Call(other, &hostpb.CallRequest{
		OpId: "op-more", RunId: "run-1", Generation: 2, Seq: 3, Op: "pause", HoldReason: "carried-reason", Reservation: []byte("carried-token"),
	}); err != nil {
		t.Fatal(err)
	}
	journal, err := os.ReadFile(filepath.Join(h.dir, "teams", teamB, "host", "journal.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(journal), "carried") || strings.Contains(string(journal), "op-more") || !strings.Contains(string(journal), "pause") {
		t.Errorf("the record of calls holds %s", journal)
	}
	late := h.call(other, "op-late", "run-1", 2, 1, "pause")
	if late.GetStatus() != hostcall.StatusRefused {
		t.Errorf("a call before the VM's last: %v", late)
	}
	for _, r := range []*hostpb.CallReply{reply, again, late} {
		if text := fmt.Sprint(r); strings.Contains(text, h.dir) || strings.Contains(text, teamB) || strings.Contains(text, "space") {
			t.Errorf("the answer carries the machine's words: %v", r)
		}
	}
}

// A machine that cannot read a controller's own VM says so, without its
// reason, and neither carries out nor refuses the call: a call that ran
// before is answered from its record once the machine reads the VM again,
// also after its agent started again, and runs once.
func TestACallOnAVMTheMachineCannotReadIsAnsweredOnceItCan(t *testing.T) {
	h := newHouse(t)
	first, _ := h.on(teamA, firstOfA)
	other, _ := h.on(teamB, onlyOfB)
	if reply := h.call(first, "op-1", "run-1", 2, 1, "pause"); reply.GetStatus() != hostcall.StatusDone {
		t.Fatalf("pause: %v", reply)
	}
	want := []string{"pause " + teamA + "-run-1"}

	key := teamA + "-run-1"
	reads := func(err error) {
		h.engine.mu.Lock()
		defer h.engine.mu.Unlock()
		h.engine.unreadable = map[string]error{key: err}
	}
	failure := fmt.Errorf("vm runtime: %w", &os.PathError{Op: "open", Path: h.dir + "/machines/" + key + "/vm.json", Err: os.ErrPermission})
	unread := func(ctx context.Context, id string, seq int64, op string) {
		t.Helper()
		reply, err := h.service.Call(ctx, &hostpb.CallRequest{OpId: id, RunId: "run-1", Generation: 2, Seq: seq, Op: op})
		if status.Code(err) != codes.Unavailable || reply != nil {
			t.Errorf("the call %s with the operation %q on a VM the machine cannot read: %v, %v", id, op, reply, err)
			return
		}
		for _, told := range []string{h.dir, teamA, "vm.json", "permission"} {
			if strings.Contains(err.Error(), told) {
				t.Errorf("the call %s on a VM the machine cannot read tells of %q: %v", id, told, err)
			}
		}
	}
	// The record of calls keeps an answer without the VM's state, so a
	// repeat carries it only until the machine's agent starts again.
	answered := func(ctx context.Context, state string) {
		t.Helper()
		for _, op := range []string{"", "pause"} {
			reply := h.call(ctx, "op-1", "run-1", 2, 1, op)
			if reply.GetStatus() != hostcall.StatusDone || !reply.GetRepeat() || reply.GetState().GetRunId() != state {
				t.Errorf("the repeat with the operation %q once the machine reads the VM again: %v", op, reply)
			}
		}
		if got := h.did(); !slices.Equal(got, want) {
			t.Fatalf("the machine's VMs were asked %v, want %v", got, want)
		}
	}

	reads(failure)
	unread(first, "op-1", 1, "")
	unread(first, "op-1", 1, "pause")
	unread(first, "op-2", 2, "resume")
	// Another team's VM under the same session ID is read and changed.
	if reply := h.call(other, "op-1", "run-1", 2, 1, "pause"); reply.GetStatus() != hostcall.StatusDone || reply.GetRepeat() {
		t.Errorf("pause of another team's VM while one cannot be read: %v", reply)
	}
	want = append(want, "pause "+teamB+"-run-1")
	if got := h.did(); !slices.Equal(got, want) {
		t.Fatalf("the machine's VMs were asked %v, want %v", got, want)
	}
	reads(nil)
	answered(first, "run-1")

	reads(failure)
	h.restart(func(*workercheck.VMRecord) {})
	first, _ = h.on(teamA, firstOfA)
	unread(first, "op-1", 1, "")
	unread(first, "op-1", 1, "pause")
	if got := h.did(); !slices.Equal(got, want) {
		t.Fatalf("the machine's VMs were asked %v, want %v", got, want)
	}
	reads(nil)
	answered(first, "")

	// The call the machine did not take while it could not read the VM
	// runs as the VM's next.
	if reply := h.call(first, "op-2", "run-1", 2, 2, "resume"); reply.GetStatus() != hostcall.StatusDone || reply.GetRepeat() {
		t.Errorf("the next call once the machine reads the VM again: %v", reply)
	}
	if got := h.did(); !slices.Equal(got, append(want, "resume "+teamA+"-run-1")) {
		t.Errorf("the machine's VMs were asked %v", got)
	}
}
