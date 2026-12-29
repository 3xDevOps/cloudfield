package hostvm

import (
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/hostcall"
	"github.com/cloudfield-ai/cloudfield/internal/hostproto/hostpb"
	"github.com/cloudfield-ai/cloudfield/internal/scheduler"
)

type clock struct{ now time.Time }

func (c *clock) Now() time.Time { return c.now }

func newTestAdmission(m scheduler.MachineStatus) (*admission, *clock) {
	c := &clock{now: time.Unix(1_800_000_000, 0)}
	return newAdmission(func() scheduler.MachineStatus { return m }, c.Now), c
}

func TestAdmitHoldsRoomUntilTheBootEnds(t *testing.T) {
	a, _ := newTestAdmission(roomy)
	var first []byte
	for i, run := range []string{"run-a", "run-b", "run-c", "run-d"} {
		token, _, err := a.admit(run)
		if err != nil {
			t.Fatalf("admit %d: %v", i, err)
		}
		if i == 0 {
			first = token
		}
	}
	_, _, err := a.admit("run-e")
	if err == nil || !strings.Contains(err.Error(), "of memory available; it keeps 4294967296, and 5 starts need 536870912 each") || hostcall.ClassOf(err) != hostcall.ClassMemory {
		t.Fatalf("fifth admit = %v, of class %q", err, hostcall.ClassOf(err))
	}
	if err = a.spend("run-a", first); err != nil {
		t.Fatal(err)
	}
	if _, _, err = a.admit("run-e"); err == nil {
		t.Fatal("a spent reservation gave its room back before the boot")
	}
	a.release("run-a")
	if _, _, err = a.admit("run-e"); err != nil {
		t.Errorf("admit after a boot = %v", err)
	}
}

func TestSpendTakesOnlyAFreshReservationOfItsOwnRun(t *testing.T) {
	a, c := newTestAdmission(roomy)
	token, expires, err := a.admit("run-a")
	if err != nil || !expires.Equal(c.now.Add(reservationTTL)) {
		t.Fatalf("admit = %v, %v", expires, err)
	}
	if err = a.spend("run-b", token); err == nil || !strings.Contains(err.Error(), "no reservation") {
		t.Errorf("spend by another run = %v", err)
	}
	if err = a.spend("run-a", []byte("forged")); err == nil {
		t.Error("a forged token was spent")
	}
	if err = a.spend("run-a", token); err != nil {
		t.Fatal(err)
	}
	if err = a.spend("run-a", token); err == nil || !strings.Contains(err.Error(), "spent by another create") {
		t.Errorf("second spend = %v", err)
	}
	late, _, err := a.admit("run-c")
	if err != nil {
		t.Fatal(err)
	}
	c.now = c.now.Add(reservationTTL + time.Second)
	if err = a.spend("run-c", late); err == nil || !strings.Contains(err.Error(), "expired") {
		t.Errorf("late spend = %v", err)
	}
}

func TestReservationsNobodyFinishesExpire(t *testing.T) {
	a, c := newTestAdmission(roomy)
	spent, _, _ := a.admit("run-a")
	if err := a.spend("run-a", spent); err != nil {
		t.Fatal(err)
	}
	a.created("run-a")
	for _, run := range []string{"run-b", "run-c", "run-d"} {
		if _, _, err := a.admit(run); err != nil {
			t.Fatal(err)
		}
	}
	c.now = c.now.Add(reservationTTL + time.Second)
	// The unspent three are gone; run-a's create may still be booting.
	for _, run := range []string{"run-e", "run-f", "run-g"} {
		if _, _, err := a.admit(run); err != nil {
			t.Fatalf("admit %s after the unspent expired: %v", run, err)
		}
	}
	if _, _, err := a.admit("run-h"); err == nil {
		t.Fatal("a spent reservation's room was given away while its boot may run")
	}
	c.now = c.now.Add(startHold)
	if _, _, err := a.admit("run-h"); err != nil {
		t.Errorf("admit after a start nobody booted = %v", err)
	}
}

func TestACreateHoldsItsRoomForAsLongAsItRuns(t *testing.T) {
	a, c := newTestAdmission(roomy)
	spent, _, _ := a.admit("run-a")
	if err := a.spend("run-a", spent); err != nil {
		t.Fatal(err)
	}
	c.now = c.now.Add(time.Hour)
	for _, run := range []string{"run-b", "run-c", "run-d"} {
		if _, _, err := a.admit(run); err != nil {
			t.Fatal(err)
		}
	}
	if _, _, err := a.admit("run-e"); err == nil {
		t.Fatal("a create still running gave its room away")
	}
	a.created("run-a")
	c.now = c.now.Add(startHold + time.Second)
	if _, _, err := a.admit("run-e"); err != nil {
		t.Errorf("admit after the made VM's start hold = %v", err)
	}
}

func TestReleaseGivesBackARunsUnspentRoomToo(t *testing.T) {
	a, _ := newTestAdmission(roomy)
	for _, run := range []string{"run-a", "run-b", "run-c", "run-d"} {
		if _, _, err := a.admit(run); err != nil {
			t.Fatal(err)
		}
	}
	a.release("run-a")
	if _, _, err := a.admit("run-e"); err != nil {
		t.Errorf("admit after run-a's destroy = %v", err)
	}
}

func TestAdmitMeasuresUnderItsLock(t *testing.T) {
	var a *admission
	unlocked := false
	a = newAdmission(func() scheduler.MachineStatus {
		if a.mu.TryLock() {
			unlocked = true
			a.mu.Unlock()
		}
		return roomy
	}, time.Now)
	if _, _, err := a.admit("run-a"); err != nil || unlocked {
		t.Errorf("admit = %v; measured without the lock: %v", err, unlocked)
	}
}

func TestAdmitRefusesAMachineItCannotMeasureOrWithNoDisk(t *testing.T) {
	noMemory := roomy
	noMemory.MemoryError = "read /proc/meminfo: permission denied"
	full := roomy
	full.Filesystems = []scheduler.MachineFilesystem{{Name: "Cloudfield data filesystem", TotalBytes: 100 << 30, FreeBytes: 10<<30 + 1, ReserveBytes: 10 << 30}}
	noDisk := roomy
	noDisk.DiskError = "statfs /var/lib/cloudfield: permission denied"
	for _, c := range []struct {
		m     scheduler.MachineStatus
		want  string
		class hostcall.Class
	}{
		{noMemory, "this machine cannot measure its memory: read /proc/meminfo: permission denied", ""},
		{noDisk, "this machine cannot measure its disk: statfs /var/lib/cloudfield: permission denied", ""},
		{full, "this machine's Cloudfield data filesystem has 10737418241 bytes free; it keeps 10737418240, and 1 starts need 1073741824 each", hostcall.ClassDisk},
	} {
		a, _ := newTestAdmission(c.m)
		if _, _, err := a.admit("run-a"); err == nil || err.Error() != c.want || hostcall.ClassOf(err) != c.class {
			t.Errorf("admit = %v of class %q, want %q of class %q", err, hostcall.ClassOf(err), c.want, c.class)
		}
		if _, err := a.reserve(1); err == nil || hostcall.ClassOf(err) != c.class {
			t.Errorf("reserve = %v of class %q, want class %q", err, hostcall.ClassOf(err), c.class)
		}
	}
	// A class is one of the four and comes from no words.
	for _, err := range []error{nil, errors.New("no room: memory"), &hostcall.NoRoom{Class: "figures", Err: errors.New("memory")}} {
		if class := hostcall.ClassOf(err); class != "" {
			t.Errorf("%v has the class %q", err, class)
		}
	}
	if class := hostcall.ClassOf(fmt.Errorf("admit: %w", &hostcall.NoRoom{Class: hostcall.ClassCPU, Err: errors.New("no room")})); class != hostcall.ClassCPU {
		t.Errorf("a wrapped refusal has the class %q", class)
	}
}

func TestACreateWithoutAReservationIsRefused(t *testing.T) {
	f := newFixture(t)
	const run = "run-iiiiiiiiii"
	if r := f.send(&hostpb.CallRequest{RunId: run, Op: "create", Spec: hostSpec(run), Reservation: []byte("forged")}); r.GetStatus() != hostcall.StatusRefused ||
		!strings.Contains(r.GetError(), "no reservation from an admit") {
		t.Errorf("create with a forged reservation = %v", r)
	}
	f.machine.MemoryAvailableBytes = f.machine.MemoryFloorBytes
	if r := f.send(&hostpb.CallRequest{RunId: run, Op: "admit"}); r.GetStatus() != hostcall.StatusRefused || len(r.GetReservation()) != 0 {
		t.Errorf("admit on a full machine = %v", r)
	}
	if got := f.engine.called(); len(got) != 0 || f.egress.has(run) {
		t.Errorf("a refused create reached the engine %v or set an egress list", got)
	}
}

func TestACreateForASessionWithAVMKeepsItsRoom(t *testing.T) {
	f := newFixture(t)
	const run = "run-p0000000000"
	f.call(run, "create", hostSpec(run))
	if r := f.call(run, "create", hostSpec(run)); r.GetStatus() != hostcall.StatusFailed || !strings.Contains(r.GetError(), "already has a VM") {
		t.Fatalf("second create = %v", r)
	}
	// Held: the VM's start and the second create's unspent admit.
	for _, other := range []string{"run-p0000000001", "run-p0000000002"} {
		if r := f.send(&hostpb.CallRequest{RunId: other, Op: "admit"}); r.GetStatus() != hostcall.StatusDone {
			t.Fatalf("admit %s = %v", other, r)
		}
	}
	if r := f.send(&hostpb.CallRequest{RunId: "run-p0000000003", Op: "admit"}); r.GetStatus() != hostcall.StatusRefused {
		t.Errorf("a refused second create gave the VM's room away: %v", r)
	}
}

func TestTheServiceGivesRoomBackWhenAStartEnds(t *testing.T) {
	for _, end := range []string{"boot", "end", "destroy", "failed create"} {
		t.Run(end, func(t *testing.T) {
			f := newFixture(t)
			runs := []string{"run-n0000000000", "run-n0000000001", "run-n0000000002", "run-n0000000003"}
			first := f.send(&hostpb.CallRequest{RunId: runs[0], Op: "admit"})
			if end != "failed create" {
				f.send(&hostpb.CallRequest{RunId: runs[0], Op: "create", Spec: hostSpec(runs[0]), Reservation: first.GetReservation()})
			}
			for _, run := range runs[1:] {
				if r := f.send(&hostpb.CallRequest{RunId: run, Op: "admit"}); r.GetStatus() != hostcall.StatusDone {
					t.Fatalf("admit %s = %v", run, r)
				}
			}
			if r := f.send(&hostpb.CallRequest{RunId: "run-n0000000004", Op: "admit"}); r.GetStatus() != hostcall.StatusRefused {
				t.Fatalf("a fifth start was admitted while four hold room: %v", r)
			}
			if end == "failed create" {
				f.engine.halfMake = true
				f.send(&hostpb.CallRequest{RunId: runs[0], Op: "create", Spec: hostSpec(runs[0]), Reservation: first.GetReservation()})
			} else {
				f.call(runs[0], end, nil)
			}
			if r := f.send(&hostpb.CallRequest{RunId: "run-n0000000004", Op: "admit"}); r.GetStatus() != hostcall.StatusDone {
				t.Errorf("admit after the start's %s = %v", end, r)
			}
		})
	}
}

// An admit the machine has no room for is answered with the class of the
// line it is past, and one it cannot measure for with none.
func TestARefusedAdmitNamesItsClass(t *testing.T) {
	short := roomy
	short.MemoryAvailableBytes = short.MemoryFloorBytes
	full := roomy
	full.Filesystems = []scheduler.MachineFilesystem{{Name: "Cloudfield data filesystem", TotalBytes: 100 << 30, FreeBytes: 10 << 30, ReserveBytes: 10 << 30}}
	blind := roomy
	blind.MemoryError = "read /proc/meminfo: permission denied"
	for class, m := range map[string]scheduler.MachineStatus{"memory": short, "disk": full, "": blind} {
		f := newFixture(t)
		f.machine = m
		reply := f.call("run-a", "admit", nil)
		if reply.GetStatus() != hostcall.StatusRefused || reply.GetRefusedClass() != class {
			t.Errorf("the admit is answered %v, want a refusal of class %q", reply, class)
		}
	}
	f := newFixture(t)
	if reply := f.call("run-a", "admit", nil); reply.GetStatus() != hostcall.StatusDone || reply.GetRefusedClass() != "" {
		t.Errorf("an admit with room is answered %v", reply)
	}
}
