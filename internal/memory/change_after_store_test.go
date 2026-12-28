package memory

import (
	"context"
	"errors"
	"slices"
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/store/storetest"
)

func (f *fixture) downBus() *Service {
	f.t.Helper()
	svc, err := New(Config{Store: storetest.Unscoped{DB: f.db}, Bus: downBus{f.bus}, Log: f.log})
	if err != nil {
		f.t.Fatal(err)
	}
	return svc
}

func (f *fixture) pinned() []string {
	f.t.Helper()
	found, err := f.svc.Search(context.Background(), f.dana.ID, protocol.MemorySearchParams{WorkspaceID: string(f.ws.ID), Pinned: true})
	if err != nil {
		f.t.Fatal(err)
	}
	var ids []string
	for _, item := range found.Items {
		ids = append(ids, item.ID)
	}
	return ids
}

// Once a pin is stored, an event that is not published is a warning on the
// result, so the caller does not retry a change that is done.
func TestPinReturnsThePinnedNoteWhenTheEventFails(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t)
	ws := string(f.ws.ID)
	id := f.memberAdd(f.dana, protocol.MemoryAddParams{Kind: protocol.MemoryKindConvention, Text: "Use bun in web/; never npm."}).Item.ID

	pinned, err := f.downBus().Pin(ctx, f.dana.ID, protocol.MemoryPinParams{WorkspaceID: ws, ID: id})
	if want := []string{"Activity may not show that " + id + " was pinned: bus down"}; err != nil || pinned.Item.PinnedAt == nil || !slices.Equal(pinned.Warnings, want) {
		t.Fatalf("Pin = %+v, %v; want the pinned note with warnings %q", pinned, err, want)
	}
	if got := f.pinned(); !slices.Equal(got, []string{id}) {
		t.Fatalf("pinned notes = %v, want only %s", got, id)
	}
	again, err := f.svc.Pin(ctx, f.dana.ID, protocol.MemoryPinParams{WorkspaceID: ws, ID: id})
	if err != nil || again.Item.PinnedAt == nil || len(again.Warnings) != 0 || !slices.Equal(f.pinned(), []string{id}) {
		t.Fatalf("second Pin = %+v, %v; pinned notes %v; want %s pinned once", again, err, f.pinned(), id)
	}
}

func TestUnpinReturnsTheUnpinnedNoteWhenTheEventFails(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t)
	ws := string(f.ws.ID)
	id := f.memberAdd(f.dana, protocol.MemoryAddParams{Kind: protocol.MemoryKindConvention, Text: "Use bun in web/; never npm.", Pin: true}).Item.ID

	unpinned, err := f.downBus().Unpin(ctx, f.dana.ID, protocol.MemoryUnpinParams{WorkspaceID: ws, ID: id})
	if want := []string{"Activity may not show that " + id + " was unpinned: bus down"}; err != nil || unpinned.Item.PinnedAt != nil || !slices.Equal(unpinned.Warnings, want) {
		t.Fatalf("Unpin = %+v, %v; want the unpinned note with warnings %q", unpinned, err, want)
	}
	if got := f.pinned(); len(got) != 0 {
		t.Fatalf("pinned notes = %v, want none", got)
	}
	again, err := f.svc.Unpin(ctx, f.dana.ID, protocol.MemoryUnpinParams{WorkspaceID: ws, ID: id})
	if err != nil || again.Item.PinnedAt != nil || len(again.Warnings) != 0 || len(f.pinned()) != 0 {
		t.Fatalf("second Unpin = %+v, %v; pinned notes %v; want none", again, err, f.pinned())
	}
}

// A removal whose events are not published still returns every note it
// deleted, with one warning per note, and a retry finds nothing to delete.
func TestRemoveReturnsTheDeletedNotesWhenTheEventFails(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t)
	ws := string(f.ws.ID)
	keep := f.memberAdd(f.dana, protocol.MemoryAddParams{Kind: protocol.MemoryKindGotcha, Text: "The CI runner needs Docker."}).Item.ID
	one := f.memberAdd(f.dana, protocol.MemoryAddParams{Kind: protocol.MemoryKindGotcha, Text: "The lease expires after an hour."}).Item.ID
	run := f.run(f.dana, "codex", "fix ci")
	var wrote []string
	for _, text := range []string{"Close the pool first.", "Retry the fetch once."} {
		res, err := f.agentAdd(run, protocol.MemoryAddParams{WorkspaceID: ws, Kind: protocol.MemoryKindGotcha, Text: text})
		if err != nil {
			t.Fatal(err)
		}
		wrote = append(wrote, res.Item.ID)
	}
	slices.Sort(wrote)
	down := f.downBus()

	removed, err := down.Remove(ctx, f.dana.ID, protocol.MemoryRmParams{WorkspaceID: ws, ID: one})
	if want := []string{"Activity may not show that " + one + " was removed: bus down"}; err != nil || !slices.Equal(removed.IDs, []string{one}) || !slices.Equal(removed.Warnings, want) {
		t.Fatalf("Remove = %+v, %v; want %s removed with warnings %q", removed, err, one, want)
	}
	byRun, err := down.Remove(ctx, f.dana.ID, protocol.MemoryRmParams{WorkspaceID: ws, RunID: string(run.ID)})
	want := []string{"Activity may not show that " + wrote[0] + " was removed: bus down",
		"Activity may not show that " + wrote[1] + " was removed: bus down"}
	if err != nil || !slices.Equal(byRun.IDs, wrote) || !slices.Equal(byRun.Warnings, want) {
		t.Fatalf("Remove --run = %+v, %v; want %v removed with warnings %q", byRun, err, wrote, want)
	}

	var rpcErr *protocol.Error
	if _, err = f.svc.Remove(ctx, f.dana.ID, protocol.MemoryRmParams{WorkspaceID: ws, ID: one}); !errors.As(err, &rpcErr) || rpcErr.Code != protocol.CodeNotFound {
		t.Fatalf("second Remove = %v, want not found", err)
	}
	again, err := f.svc.Remove(ctx, f.dana.ID, protocol.MemoryRmParams{WorkspaceID: ws, RunID: string(run.ID)})
	if err != nil || len(again.IDs) != 0 {
		t.Fatalf("second Remove --run = %+v, %v; want nothing removed", again, err)
	}
	found, err := f.svc.Search(ctx, f.dana.ID, protocol.MemorySearchParams{WorkspaceID: ws})
	if err != nil {
		t.Fatal(err)
	}
	if len(found.Items) != 1 || found.Items[0].ID != keep {
		t.Fatalf("live notes = %+v, want only %s", found.Items, keep)
	}
}
