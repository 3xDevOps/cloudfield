package fleetsession

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/hostcall"
	"github.com/cloudfield-ai/cloudfield/internal/runtime"
	"github.com/cloudfield-ai/cloudfield/internal/runtime/vm"
	"github.com/cloudfield-ai/cloudfield/internal/teamkey"
	"github.com/cloudfield-ai/cloudfield/internal/workersample"
	workerv1 "github.com/cloudfield-ai/cloudfield/wire/worker/v1"
)

func TestSampleInventory(t *testing.T) {
	h := newLot(t, true)
	if teams := h.s.SampleTeams(); !slices.Equal(teams, []teamkey.Key{teamA, teamB}) {
		t.Fatalf("empty teams = %v", teams)
	}
	h.s.DenyListPending(true)
	if teams := h.s.SampleTeams(); len(teams) != 0 {
		t.Fatalf("pending deny list allowed %v", teams)
	}
	h.s.DenyListPending(false)

	ctx, link := h.on(teamA, firstOfA)
	other, _ := h.on(teamB, onlyOfB)
	if reply := h.create(ctx, h.stated(teamA, firstOfA, nil), createCall("op-create", 2)); reply.GetStatus() != hostcall.StatusDone {
		t.Fatal(reply)
	}
	if reply := h.create(other, h.stated(teamB, onlyOfB, nil), createCall("op-create", 2)); reply.GetStatus() != hostcall.StatusDone {
		t.Fatal(reply)
	}
	var lists, reads int
	var during func()
	var readErr error
	disk, memory := uint64(42), uint64(10)
	inventory := h.service.SampleInventory(func(context.Context) ([]vm.SessionMeter, error) {
		lists++
		return []vm.SessionMeter{
			{VM: vm.VM{Key: teamB + "-run-1"}, Read: func(context.Context) (vm.SessionUsage, error) {
				return vm.SessionUsage{DiskBytes: &disk}, nil
			}},
			{VM: vm.VM{Key: teamA + "-run-1", Paused: true}, Read: func(context.Context) (vm.SessionUsage, error) {
				reads++
				if during != nil {
					during()
				}
				return vm.SessionUsage{MemoryBytes: &memory}, readErr
			}},
		}, nil
	})
	vms, err := inventory.Sessions(t.Context())
	if err != nil || len(vms) != 2 || lists != 1 || reads != 0 {
		t.Fatalf("inventory = %+v, %v, lists %d reads %d", vms, err, lists, reads)
	}
	a, b := vms[0], vms[1]
	if a.Team != teamA || b.Team != teamB || a.State != workersample.Paused || b.State != workersample.Stopped ||
		a.Generation != 1 || a.ID == b.ID || workerv1.CheckID(a.ID) != nil || workerv1.CheckID(b.ID) != nil {
		t.Fatalf("sessions = %+v", vms)
	}
	if use, err := a.ReadUsage(t.Context()); err != nil || use != (workersample.Usage{MemoryBytes: &memory}) {
		t.Fatalf("paused = %+v, %v", use, err)
	}
	if use, err := b.ReadUsage(t.Context()); err != nil || use != (workersample.Usage{DiskBytes: &disk}) {
		t.Fatalf("stopped = %+v, %v", use, err)
	}
	readErr = errors.New("disk unavailable")
	if use, err := a.ReadUsage(t.Context()); !errors.Is(err, readErr) || use != (workersample.Usage{MemoryBytes: &memory}) {
		t.Fatalf("partial = %+v, %v", use, err)
	}
	during = func() {
		if err := h.s.worker.Destroy(link, "run-1", 1); err != nil {
			t.Fatal(err)
		}
	}
	for range 2 {
		if use, err := a.ReadUsage(t.Context()); !errors.Is(err, workersample.ErrStale) || use != (workersample.Usage{}) {
			t.Fatalf("removed = %+v, %v", use, err)
		}
	}
	if reads != 3 || lists != 1 {
		t.Fatalf("lists %d reads %d", lists, reads)
	}
	if _, err := inventory.Sessions(t.Context()); err == nil {
		t.Fatal("the machine lost a VM record but the inventory succeeded")
	}
}

func TestSampleInventoryRecovery(t *testing.T) {
	h := newLot(t, true)
	ctx, _ := h.on(teamA, firstOfA)
	if reply := h.create(ctx, h.stated(teamA, firstOfA, nil), createCall("op-create", 2)); reply.GetStatus() != hostcall.StatusDone {
		t.Fatal(reply)
	}
	h.restart()
	path := filepath.Join(h.dir, "teams", teamA, "host", "generations.json")
	replace := func() {
		if err := os.WriteFile(path, []byte(`{"run-1":2}`), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	reads := 0
	inventory := h.service.SampleInventory(func(context.Context) ([]vm.SessionMeter, error) {
		return []vm.SessionMeter{{
			VM: vm.VM{Key: teamA + "-run-1", UnitActive: true},
			Read: func(context.Context) (vm.SessionUsage, error) {
				reads++
				if reads == 1 {
					return vm.SessionUsage{}, runtime.ErrNotFound
				}
				replace()
				return vm.SessionUsage{CPUUsec: new(uint64)}, nil
			},
		}}, nil
	})
	vms, err := inventory.Sessions(t.Context())
	if err != nil || len(vms) != 1 || vms[0].State != workersample.Awake {
		t.Fatalf("inventory = %+v, %v", vms, err)
	}
	journal := filepath.Join(filepath.Dir(path), "quarantines.json")
	if err := os.WriteFile(journal, []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	if use, err := vms[0].ReadUsage(t.Context()); err == nil || errors.Is(err, workersample.ErrStale) || use != (workersample.Usage{}) || reads != 0 {
		t.Fatalf("unreadable journal = %+v, %v, reads = %d", use, err, reads)
	}
	if err := os.Remove(journal); err != nil {
		t.Fatal(err)
	}
	for range 3 {
		if use, err := vms[0].ReadUsage(t.Context()); !errors.Is(err, workersample.ErrStale) || use != (workersample.Usage{}) {
			t.Fatalf("replacement = %+v, %v", use, err)
		}
	}
	if reads != 2 {
		t.Fatalf("read a different generation after recovery, reads = %d", reads)
	}
}

func TestSampleInventorySkipsUnmadeVM(t *testing.T) {
	h := newLot(t, true)
	h.recordBeforeCreate()
	inventory := h.service.SampleInventory(func(context.Context) ([]vm.SessionMeter, error) { return nil, nil })
	if vms, err := inventory.Sessions(t.Context()); err != nil || len(vms) != 0 {
		t.Fatalf("inventory before create = %+v, %v", vms, err)
	}
}
