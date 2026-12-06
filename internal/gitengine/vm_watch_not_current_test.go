package gitengine

import (
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/events"
)

// A VM snapshot without a tree says the diff is not current, once per
// error, instead of publishing a file list as if it were current.
func TestVMSnapshotWithoutATreeSaysTheDiffIsNotCurrent(t *testing.T) {
	bus, err := events.NewInProc(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = bus.Close() })
	e, err := New(Config{ReposDir: t.TempDir(), CheckoutsDir: t.TempDir(), Bus: bus})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = e.Close() })
	e.registry["run1"] = runInfo{workspace: "ws1"}
	sub, err := bus.Subscribe(t.Context(), events.SubscribeOptions{Filter: events.Filter{Types: []events.Type{events.TypeRunDiff}}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = sub.Close() })
	w := &vmWatch{e: e, run: "run1", ctx: t.Context(), lastFiles: []events.FileDiffStat{{Path: "main.go", Additions: 1}}}

	next := func() *events.RunDiffPayload {
		select {
		case ev := <-sub.Events():
			payload, ok := ev.Payload.(events.RunDiffPayload)
			if !ok {
				t.Fatalf("payload %T", ev.Payload)
			}
			return &payload
		case <-time.After(time.Second):
			return nil
		}
	}
	for range 2 {
		if err = w.record([]byte(`{"snapshot_error":"Snapshot history unavailable; current change statistics remain live."}`)); err != nil {
			t.Fatal(err)
		}
	}
	first := next()
	if first == nil || first.NotCurrent == nil || first.NotCurrent.Error != "the session VM could not take a snapshot" || first.Files != nil {
		t.Fatalf("first event = %+v, want only a not-current state", first)
	}
	if err = w.record([]byte(`{"snapshot_error":"` + vmSnapshotTooLarge + `"}`)); err != nil {
		t.Fatal(err)
	}
	second := next()
	if second == nil || second.NotCurrent == nil || !second.NotCurrent.Since.Equal(first.NotCurrent.Since) ||
		second.NotCurrent.Error != "the session VM's files exceed 128 MiB or its free disk headroom" {
		t.Fatalf("after the error changed = %+v, want the new error since %v", second, first.NotCurrent.Since)
	}
	if extra := next(); extra != nil {
		t.Fatalf("unexpected event %+v", extra)
	}
}
