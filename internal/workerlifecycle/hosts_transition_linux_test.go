package workerlifecycle

import (
	"errors"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/hostproto/hostpb"
	"github.com/cloudfield-ai/cloudfield/internal/runtime/vm"
	"github.com/cloudfield-ai/cloudfield/internal/store"
	"github.com/cloudfield-ai/cloudfield/internal/workerplacement"
)

func TestHostsDuringTheFirstCreate(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	f.placer.reservation, f.placer.reserved = selected(1), true
	h := Hosts{Life: f.life}
	ctx := t.Context()
	check := func(worker domain.HostID) {
		t.Helper()
		want := vm.HostRun{Run: string(testRun), Host: worker, Generation: 1}
		host, gen, err := h.Machine(ctx, want.Run)
		if err != nil || host != worker || gen != 1 {
			t.Fatalf("Machine = %q, %d, %v, want %+v", host, gen, err, want)
		}
		runs, err := h.Runs(ctx)
		if err != nil || len(runs) != 1 || runs[0] != want {
			t.Fatalf("Runs = %+v, %v, want [%+v]", runs, err, want)
		}
	}
	reply := f.placer.reply
	f.placer.reply, f.placer.err = nil, errors.New("link ended")
	create := func() error {
		_, err := f.life.Create(ctx, testRun, &hostpb.HostSpec{}, "std", testNow.Add(time.Hour))
		return err
	}
	if err := create(); !errors.Is(err, ErrUnsettled) {
		t.Fatalf("Create = %v, want ErrUnsettled", err)
	}
	f.placer.reservation.Create.State = workerplacement.Sent
	for range 2 {
		check(noWorker)
		list, err := h.List(ctx, noWorker)
		if err != nil || list == nil || len(list.GetVms()) != 0 {
			t.Fatalf("List = %v, %v, want an empty list", list, err)
		}
	}
	f.want(t, store.WorkerPlacement{State: store.WorkerPlacing, Generation: 1})
	f.placer.reply, f.placer.err = reply, nil
	if err := create(); err != nil {
		t.Fatal(err)
	}
	check("worker-a")
	if f.placer.selects != 1 || len(f.staged) != 1 || len(f.unstaged) != 0 {
		t.Fatalf("selections %d, stages %d, discards %d, want 1, 1, 0", f.placer.selects, len(f.staged), len(f.unstaged))
	}
	if len(f.placer.created) != 2 || f.placer.created[0] != f.placer.created[1] {
		t.Fatalf("creates = %+v, want the same request twice", f.placer.created)
	}
}
