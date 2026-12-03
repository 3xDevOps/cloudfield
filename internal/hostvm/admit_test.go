package hostvm

import (
	"strings"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/hostcall"
	"github.com/3xDevOps/cloudfield/internal/hostproto/hostpb"
	"github.com/3xDevOps/cloudfield/internal/runtime/vm"
	"github.com/3xDevOps/cloudfield/internal/scheduler"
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
	if err == nil || !strings.Contains(err.Error(), "of memory available; it keeps 4294967296, and 5 starts need 536870912 each") {
		t.Fatalf("fifth admit = %v", err)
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

func TestAdmitRefusesAMachineItCannotMeasureOrWithNoDisk(t *testing.T) {
	noMemory := roomy
	noMemory.MemoryError = "read /proc/meminfo: permission denied"
	full := roomy
	full.Filesystems = []scheduler.MachineFilesystem{{Name: "Cloudfield data filesystem", TotalBytes: 100 << 30, FreeBytes: 10<<30 + 1, ReserveBytes: 10 << 30}}
	for _, c := range []struct {
		m    scheduler.MachineStatus
		want string
	}{
		{noMemory, "this machine cannot measure its memory: read /proc/meminfo: permission denied"},
		{full, "this machine's Cloudfield data filesystem has 10737418241 bytes free; it keeps 10737418240, and 1 starts need 1073741824 each"},
	} {
		a, _ := newTestAdmission(c.m)
		if _, _, err := a.admit("run-a"); err == nil || err.Error() != c.want {
			t.Errorf("admit = %v, want %q", err, c.want)
		}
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
				// A VM already there makes the engine refuse the create.
				f.engine.vms[runs[0]] = &vm.VM{Key: runs[0]}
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
