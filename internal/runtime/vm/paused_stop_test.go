package vm

import (
	"testing"
	"time"
)

func TestStopOnePause(t *testing.T) {
	h := newTeamHarness(t)
	host := &Host{e: h.engine}
	key := teamA + "-run-a"
	ctx := WithWorkerGeneration(t.Context(), 7)
	h.createStarted(key, sessionSpec(key))
	h.onOwnDisks(key)
	rec := mustLoad(t, h.engine, key)
	rec.WorkerGeneration = 7
	if err := h.engine.store(rec); err != nil {
		t.Fatal(err)
	}
	pause := func() Pause {
		t.Helper()
		if err := host.Pause(ctx, key); err != nil {
			t.Fatal(err)
		}
		p, err := host.ObservePause(ctx, key, 7)
		if err != nil || p.Since().IsZero() {
			t.Fatalf("observe: %v", err)
		}
		return p
	}
	first := pause()
	original := mustLoad(t, h.engine, key)
	gap := *original
	gap.WakeCount = 0
	if err := h.engine.store(&gap); err != nil {
		t.Fatal(err)
	}
	if got, err := host.ObservePause(ctx, key, 7); err != nil || !got.Since().IsZero() {
		t.Fatalf("missing wake: %v", err)
	}
	if err := h.engine.store(original); err != nil {
		t.Fatal(err)
	}
	if ok, err := host.CheckPause(ctx, key, 7, func(time.Time) (bool, error) { return true, nil }); !ok || err != nil {
		t.Fatalf("sample: %t %v", ok, err)
	}
	if ok, err := host.StopPaused(ctx, key, first, func() (func(), error) { return nil, nil }); ok || err != nil {
		t.Fatalf("declined: %t %v", ok, err)
	}
	if err := host.Resume(ctx, key); err != nil {
		t.Fatal(err)
	}
	current := pause()
	never := func() (func(), error) { t.Fatal("unexpected acquire"); return nil, nil }
	for _, change := range []func(*Pause){
		func(p *Pause) { *p = first },
		func(p *Pause) { p.timing.Version++ },
		func(p *Pause) { p.timing.Boots++ },
		func(p *Pause) { p.timing.Since++ },
		func(p *Pause) { p.instance += "x" },
		func(p *Pause) { p.generation++ },
	} {
		p := current
		change(&p)
		if ok, err := host.StopPaused(ctx, key, p, never); ok || err != nil {
			t.Fatalf("changed pause: %t %v", ok, err)
		}
	}
	resumed := make(chan error, 1)
	ok, err := host.StopPaused(ctx, key, current, func() (func(), error) {
		started := make(chan struct{})
		go func() { close(started); resumed <- host.Resume(ctx, key) }()
		<-started
		if len(h.engine.keyLock(key)) != 1 {
			t.Error("unlocked during acquire")
		}
		return func() {
			if !mustLoad(t, h.engine, key).Exited || len(h.engine.keyLock(key)) != 1 {
				t.Error("released before stop")
			}
		}, nil
	})
	if err != nil || !ok {
		t.Fatalf("stop: %t %v", ok, err)
	}
	select {
	case err := <-resumed:
		if err == nil {
			t.Fatal("resumed after stop")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("resume still waiting")
	}
	if ok, _ := host.StopPaused(ctx, key, current, never); ok {
		t.Fatal("stopped twice")
	}
}
