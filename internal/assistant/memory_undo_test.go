package assistant

import (
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/memstore"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
)

func TestMemoryUndoRestoresPreviousVersion(t *testing.T) {
	f := newMemFixture(t)
	first := f.a.mustWrite("lessons/a.md", "lesson", "first")
	f.a.say(2)
	second := f.a.mustWrite("lessons/a.md", "lesson", "second")
	got, err := f.svc.UndoMemoryWrite(t.Context(), f.a.m.id, second.ID, second.Version, "dev-1")
	if err != nil {
		t.Fatal(err)
	}
	if got.Body != "first" || got.Version != 3 || got.State != string(memstore.StateActive) {
		t.Errorf("undo of an update = %+v", got)
	}
	created := f.a.mustWrite("lessons/b.md", "lesson", "new")
	got, err = f.svc.UndoMemoryWrite(t.Context(), f.a.m.id, created.ID, 1, "dev-1")
	if err != nil || got.State != string(memstore.StateRetired) {
		t.Errorf("undo of a create = %+v, %v; want it retired", got, err)
	}
	if _, ok := f.store.entries[first.ID]; !ok {
		t.Error("undo removed the entry")
	}
}

func TestMemoryUndoRefusedAfterALaterChange(t *testing.T) {
	f := newMemFixture(t)
	first := f.a.mustWrite("lessons/a.md", "lesson", "first")
	f.a.mustWrite("lessons/a.md", "lesson", "second")
	_, err := f.svc.UndoMemoryWrite(t.Context(), f.a.m.id, first.ID, 1, "dev-1")
	refused(t, "undo of an older version", asProtocol(err), refuseUndo("lessons/a.md"))
}

func TestMemoryUndoRefusedAfter24Hours(t *testing.T) {
	f := newMemFixture(t)
	res := f.a.mustWrite("lessons/a.md", "lesson", "first")
	f.store.entries[res.ID].UpdatedAt = time.Now().Add(-25 * time.Hour)
	_, err := f.svc.UndoMemoryWrite(t.Context(), f.a.m.id, res.ID, 1, "dev-1")
	refused(t, "undo after a day", asProtocol(err), refuseUndo("lessons/a.md"))
}

func TestMemoryUndoOfAnotherMembersEntryReadsAsMissing(t *testing.T) {
	f := newMemFixture(t)
	res := f.a.mustWrite("lessons/a.md", "lesson", "first")
	_, other := f.svc.UndoMemoryWrite(t.Context(), f.b.m.id, res.ID, 1, "dev-2")
	_, missing := f.svc.UndoMemoryWrite(t.Context(), f.b.m.id, "mem-none", 1, "dev-2")
	o, m := asProtocol(other), asProtocol(missing)
	if o == nil || m == nil || o.Code != protocol.CodeNotFound || m.Code != protocol.CodeNotFound {
		t.Fatalf("another member's entry: %v; a missing one: %v", other, missing)
	}
	if f.store.entries[res.ID].Version != 1 {
		t.Error("member-b's undo changed member-a's entry")
	}
}

func TestMemoryUndoNeedsASignedInDevice(t *testing.T) {
	f := newMemFixture(t)
	res := f.a.mustWrite("lessons/a.md", "lesson", "first")
	_, err := f.svc.UndoMemoryWrite(t.Context(), f.a.m.id, res.ID, 1, "")
	if p := asProtocol(err); p == nil || p.Code != protocol.CodeDenied {
		t.Fatalf("undo with no device = %v", err)
	}
}

func asProtocol(err error) *protocol.Error {
	p, _ := err.(*protocol.Error)
	return p
}
