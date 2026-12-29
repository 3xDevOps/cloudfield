package vm

import (
	"context"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/vmkind"
)

func TestPauseTimingAcrossWake(t *testing.T) {
	h := newHarness(t)
	const key = "run-a"
	ctx := WithWorkerGeneration(t.Context(), 7)
	if _, err := h.engine.create(ctx, key, sessionSpec(key), options{Kind: vmkind.Session}); err != nil {
		t.Fatal(err)
	}
	host := &Host{e: h.engine}
	if err := h.engine.start(ctx, key); err != nil {
		t.Fatal(err)
	}
	before := time.Now()
	if err := host.Pause(ctx, key); err != nil {
		t.Fatal(err)
	}
	rec, err := h.engine.load(key)
	if err != nil {
		t.Fatal(err)
	}
	if rec.PauseTiming == nil {
		t.Fatal("missing pause time")
	}
	original := *rec.PauseTiming
	check := func(generation int64, want bool) {
		t.Helper()
		called := false
		ok, err := host.CheckPause(ctx, key, generation, func(since time.Time) (bool, error) {
			called = true
			if since.Before(before) || since.UnixNano() != original.Since {
				t.Errorf("pause time %v", since)
			}
			if len(h.engine.keyLock(key)) != 1 {
				t.Error("VM lock released during check")
			}
			return true, nil
		})
		if err != nil || ok != want || called != want {
			t.Fatalf("generation %d: check %t, called %t, error %v", generation, ok, called, err)
		}
	}
	check(7, true)
	check(8, false)
	for _, change := range []func(*pauseTiming){
		func(p *pauseTiming) { p.Version++ },
		func(p *pauseTiming) { p.Boots++ },
		func(p *pauseTiming) { p.Wake++ },
		func(p *pauseTiming) { p.Since = 0 },
		func(p *pauseTiming) { p.Since = time.Now().Add(time.Hour).UnixNano() },
	} {
		p := original
		change(&p)
		rec.PauseTiming = &p
		if err := h.engine.store(rec); err != nil {
			t.Fatal(err)
		}
		check(7, false)
	}
	rec.PauseTiming = nil
	if err := h.engine.store(rec); err != nil {
		t.Fatal(err)
	}
	check(7, false)
	rec.PauseTiming = &original
	if err := h.engine.store(rec); err != nil {
		t.Fatal(err)
	}
	vmm := h.units.vmm(key)
	vmm.mu.Lock()
	vmm.refuseResumes = 1
	vmm.mu.Unlock()
	if err := host.Resume(ctx, key); err == nil {
		t.Fatal("expected refused resume")
	}
	check(7, false)
	retry := time.Now()
	if err := host.Pause(ctx, key); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	ok, err := host.CheckPause(ctx, key, 7, func(since time.Time) (bool, error) {
		go func() { done <- host.Resume(ctx, key) }()
		return !since.Before(retry), nil
	})
	if err != nil || !ok {
		t.Fatalf("new pause: %v, %v", ok, err)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	check(7, false)
	rec, err = h.engine.load(key)
	if err != nil {
		t.Fatal(err)
	}
	if rec.PauseTiming != nil || rec.WakeCount <= original.Wake {
		t.Fatal("wake retained pause timing")
	}
}

func TestCheckoutPauseTiming(t *testing.T) {
	h := newHarness(t)
	const key = "run-a"
	h.createWithCheckoutDisk(key)
	rec, err := h.engine.load(key)
	if err != nil {
		t.Fatal(err)
	}
	rec.WorkerGeneration = 7
	if err = h.engine.store(rec); err != nil {
		t.Fatal(err)
	}
	ctx := WithWorkerGeneration(t.Context(), 7)
	host := &Host{e: h.engine}
	g := h.guest(key)
	for _, failure := range []error{nil, context.DeadlineExceeded} {
		g.mu.Lock()
		g.sessionErr = failure
		g.mu.Unlock()
		if err = host.Pause(ctx, key); (err == nil) != (failure == nil) {
			t.Fatalf("pause: %v", err)
		}
		ok, err := host.CheckPause(ctx, key, 7, func(time.Time) (bool, error) { return true, nil })
		if err != nil || ok != (failure == nil) {
			t.Fatalf("check: %t, %v", ok, err)
		}
	}
}
