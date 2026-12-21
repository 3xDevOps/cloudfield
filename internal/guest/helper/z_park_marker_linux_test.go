//go:build linux

package helper

import (
	"os"
	"path/filepath"
	"testing"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

func TestParkMarkerPlainAfterDiscard(t *testing.T) {
	if !apartFromTheReaper(t) {
		return
	}
	ctx, h := t.Context(), newTreeHost(t)
	head := h.worked(t)
	mark(t, filepath.Join(h.files("a"), "same.txt"))
	reply, err := h.svc.Park(ctx, h.park("a", true))
	if err != nil || reply.GetHead() != head {
		t.Fatalf("park with discard returned %v, %v, want head %s", reply, err, head)
	}
	_, err = h.svc.Park(ctx, h.park("a", false))
	if status.Code(err) != codes.FailedPrecondition || status.Convert(err).Message() != "park tree a-tree: the tree has uncommitted files" {
		t.Fatalf("plain park returned %v, want refusal for uncommitted files", err)
	}
}

func TestParkMarkerRepeatDiscard(t *testing.T) {
	if !apartFromTheReaper(t) {
		return
	}
	ctx, h := t.Context(), newTreeHost(t)
	head := h.worked(t)
	for i := range 2 {
		if i == 1 {
			// A fresh park would now return the kept ref.
			h.moved(t)
		}
		reply, err := h.svc.Park(ctx, h.park("a", true))
		if err != nil || reply.GetHead() != head || reply.GetKept() != "" || reply.GetDropped() {
			t.Fatalf("park with discard returned %v, %v, want only head %s", reply, err, head)
		}
	}
}

func TestParkMarkerWithoutDiscardField(t *testing.T) {
	if !apartFromTheReaper(t) {
		return
	}
	ctx, h := t.Context(), newTreeHost(t)
	head := h.worked(t)
	marker := parkedPath(h.svc.slots.records, "a", "a-tree")
	data := `{"incarnation":"one","quiesces":1,"head":"` + head + `"}`
	if err := os.WriteFile(marker, []byte(data), 0o600); err != nil {
		t.Fatal(err)
	}
	h.moved(t)
	for _, discard := range []bool{false, true} {
		reply, err := h.svc.Park(ctx, h.park("a", discard))
		if err != nil || reply.GetHead() != head || reply.GetKept() != "" || reply.GetDropped() {
			t.Fatalf("park with discard=%v returned %v, %v, want only head %s", discard, reply, err, head)
		}
	}
}
