//go:build integration

package gitengine

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/events"
)

func TestDiffWatchSaysWhenTheDiffIsNotCurrent(t *testing.T) {
	ctx := t.Context()
	bus, err := events.NewInProc(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = bus.Close() })
	e := newTestEngine(t, bus)
	seedWorkspace(t, e, serveTransport(t, e), "ws1")
	checkout, _, err := e.CreateRunCheckout(ctx, "ws1", "run1", "main", "not current", "")
	if err != nil {
		t.Fatal(err)
	}
	diffs := subscribeTypes(t, bus, events.TypeRunDiff)
	if err := e.StartDiffWatch(ctx, "ws1", "run1"); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { e.StopDiffWatch("run1") })
	next := func(what string) events.RunDiffPayload {
		t.Helper()
		ev, ok := nextEvent(t, diffs, 5*time.Second)
		if !ok {
			t.Fatalf("no run.diff: %s", what)
		}
		return ev.Payload.(events.RunDiffPayload)
	}
	none := func(what string) {
		t.Helper()
		if ev, ok := nextEvent(t, diffs, time.Second); ok {
			t.Fatalf("%s published %+v", what, ev.Payload)
		}
	}

	if err := os.WriteFile(filepath.Join(checkout, "notes.txt"), []byte("A\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	current := next("first change")
	if current.NotCurrent != nil || current.Tree == "" {
		t.Fatalf("first snapshot = %+v", current)
	}
	for deadline := time.Now().Add(5 * time.Second); e.lastSnapshotTree("run1") != current.Tree; time.Sleep(10 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("first snapshot was never acknowledged")
		}
	}

	// A file in place of the snapshot store fails every snapshot. The store
	// is swapped under the snapshot and alternates locks, since a snapshot or
	// a checkout read creates a missing store.
	store := checkout + snapshotStoreSuffix
	swap := func(steps ...func() error) {
		t.Helper()
		lock := e.snapshotLock("run1")
		lock.Lock()
		defer lock.Unlock()
		alternates := e.storeLocksOf("run1").alternates
		alternates.Lock()
		defer alternates.Unlock()
		for _, step := range steps {
			if err := step(); err != nil {
				t.Fatal(err)
			}
		}
	}
	swap(func() error { return os.Rename(store, store+".away") }, func() error { return os.WriteFile(store, nil, 0o600) })
	extra := filepath.Join(checkout, "extra.txt")
	if err := os.WriteFile(extra, []byte("B\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	failed := next("failed snapshot")
	if failed.NotCurrent == nil || failed.NotCurrent.Error == "" || failed.NotCurrent.Since.IsZero() || len(failed.Files) != 0 || failed.Tree != "" {
		t.Fatalf("failed snapshot = %+v", failed)
	}
	// Back to the published tree: only the forced publication after the
	// store returns can say the diff is current again.
	if err := os.Remove(extra); err != nil {
		t.Fatal(err)
	}
	none("a retry that failed with the same error")

	swap(func() error { return os.Remove(store) }, func() error { return os.Rename(store+".away", store) })
	recovered := next("retry after the store returned")
	if recovered.NotCurrent != nil || recovered.Tree != current.Tree || len(recovered.Files) != len(current.Files) {
		t.Fatalf("recovered snapshot = %+v, want the tree of %+v and no not_current", recovered, current)
	}
}

func TestRestartedDiffWatchClearsANotCurrentDiff(t *testing.T) {
	ctx := t.Context()
	bus, err := events.NewInProc(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = bus.Close() })
	e := newTestEngine(t, bus)
	seedWorkspace(t, e, serveTransport(t, e), "ws1")
	checkout, _, err := e.CreateRunCheckout(ctx, "ws1", "run1", "main", "not current", "")
	if err != nil {
		t.Fatal(err)
	}
	meta, err := e.readRunMeta("run1")
	if err != nil {
		t.Fatal(err)
	}
	head, err := e.checkoutHead(ctx, "run1", checkout)
	if err != nil {
		t.Fatal(err)
	}
	base, err := e.gitCheckout(ctx, "run1", checkout, "rev-parse", meta.Base+"^{tree}")
	if err != nil {
		t.Fatal(err)
	}
	e.mu.Lock()
	e.registry["run1"] = runInfo{workspace: "ws1", branch: meta.Branch}
	e.mu.Unlock()
	diffs := subscribeTypes(t, bus, events.TypeRunDiff)
	w := &diffWatch{e: e, ctx: t.Context(), run: "run1", checkout: checkout, base: meta.Base, lastHead: head, lastTree: base}
	if err := os.WriteFile(filepath.Join(checkout, "notes.txt"), []byte("A\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	w.snapshot()
	// A base that is no commit fails the stats, not the store.
	w.base = strings.Repeat("0", 40)
	w.snapshot()
	for _, want := range []bool{false, true} {
		ev, ok := nextEvent(t, diffs, 5*time.Second)
		if !ok || (ev.Payload.(events.RunDiffPayload).NotCurrent != nil) != want {
			t.Fatalf("event = %+v, %t; want not_current %t", ev.Payload, ok, want)
		}
	}

	if err := e.StartDiffWatch(ctx, "ws1", "run1"); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { e.StopDiffWatch("run1") })
	ev, ok := nextEvent(t, diffs, 5*time.Second)
	if !ok || ev.Payload.(events.RunDiffPayload).NotCurrent != nil || ev.Payload.(events.RunDiffPayload).Tree != w.lastTree {
		t.Fatalf("restarted watch published %+v, %t; want the unchanged tree %s as current", ev.Payload, ok, w.lastTree)
	}
	// The watch removes the record after it publishes.
	for deadline := time.Now().Add(5 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		_, err := os.Stat(checkout + snapshotStoreSuffix + "/" + notCurrentFile)
		if os.IsNotExist(err) {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("not-current state still recorded: %v", err)
		}
	}
}
