package scheduler

import (
	"context"
	"errors"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/guest"
	"github.com/cloudfield-ai/cloudfield/internal/store"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// While the runtime could not forget a removed helper its slot stays open:
// the end says why, and the next one forgets it and closes the slot.
func TestASlotStaysOpenWhileItsHelperIsNotForgotten(t *testing.T) {
	t.Parallel()
	e, _, vms, parent, child := withHelper(t)
	slot := e.slot(t, child.ID)
	id := vms.HelperID(parent.ID, guest.HelperRef{Run: string(child.ID), Generation: slot.Generation, Incarnation: slot.Incarnation})
	vms.mu.Lock()
	vms.forgetErr = errors.New("vm runtime: write the record: no space left on device")
	vms.mu.Unlock()
	_, _, err := e.sched.endHelperWhere(t.Context(), child.ID, "", false, false, false, nil)
	if err == nil || !strings.Contains(err.Error(), "forget the helper: vm runtime: write the record") {
		t.Fatalf("the end whose forget fails = %v, want the runtime's error", err)
	}
	if got := e.slot(t, child.ID); got.State != store.HelperEnding {
		t.Fatalf("slot after that end = %+v, want it ending", got)
	}
	if kept, keptErr := vms.HelperEnvKept(id); keptErr != nil || !kept || !slices.Contains(vms.guest.made(), "remove") {
		t.Fatalf("after that end the runtime keeps the helper = %v, %v, guest calls %v; want it kept and the helper removed", kept, keptErr, vms.guest.made())
	}

	// The guest holds the helper no more.
	vms.guest.mu.Lock()
	vms.guest.fail = func(string, int) error { return status.Error(codes.NotFound, "no such helper") }
	vms.guest.mu.Unlock()
	if _, _, err = e.sched.endHelperWhere(t.Context(), child.ID, "", false, false, false, nil); err != nil {
		t.Fatalf("the next end = %v", err)
	}
	if got := e.slot(t, child.ID); got.State != store.HelperRemoved {
		t.Fatalf("slot after the next end = %+v, want it removed", got)
	}
	if kept, keptErr := vms.HelperEnvKept(id); keptErr != nil || kept {
		t.Fatalf("after the next end the runtime keeps the helper = %v, %v; want it forgotten", kept, keptErr)
	}
}

// closeFails refuses the write that closes a helper's slot while armed.
type closeFails struct {
	store.HelperSlotStore
	armed atomic.Bool
}

func (c *closeFails) MoveHelperSlot(ctx context.Context, run domain.RunID, incarnation, to string, now time.Time, from ...string) error {
	if to == store.HelperRemoved && c.armed.Swap(false) {
		return errors.New("store: the database is busy")
	}
	return c.HelperSlotStore.MoveHelperSlot(ctx, run, incarnation, to, now, from...)
}

// The runtime forgets a helper its guest removed before the slot is
// closed: an end that stops at that write has left nothing of the helper
// with the runtime, and the next one closes the slot.
func TestAHelperIsForgottenBeforeItsSlotIsClosed(t *testing.T) {
	t.Parallel()
	e, _, vms, parent, child := withHelper(t)
	slots := &closeFails{HelperSlotStore: e.sched.cfg.HelperSlots}
	e.sched.cfg.HelperSlots = slots
	slot := e.slot(t, child.ID)
	id := vms.HelperID(parent.ID, guest.HelperRef{Run: string(child.ID), Generation: slot.Generation, Incarnation: slot.Incarnation})
	if kept, err := vms.HelperEnvKept(id); err != nil || !kept {
		t.Fatalf("the runtime keeps the placed helper = %v, %v", kept, err)
	}

	slots.armed.Store(true)
	if _, _, err := e.sched.endHelperWhere(t.Context(), child.ID, "", false, false, false, nil); err == nil || slots.armed.Load() {
		t.Fatalf("the end whose close of the slot fails = %v", err)
	}
	if got := e.slot(t, child.ID); got.State != store.HelperEnding {
		t.Fatalf("slot after that end = %+v, want it ending", got)
	}
	if !slices.Contains(vms.guest.made(), "remove") {
		t.Fatalf("guest calls = %v, want the helper removed", vms.guest.made())
	}
	if kept, err := vms.HelperEnvKept(id); err != nil || kept {
		t.Fatalf("after the end that stopped at the slot the runtime keeps the helper = %v, %v; want it forgotten", kept, err)
	}

	// The guest holds the helper no more.
	vms.guest.mu.Lock()
	vms.guest.fail = func(string, int) error { return status.Error(codes.NotFound, "no such helper") }
	vms.guest.mu.Unlock()
	if _, _, err := e.sched.endHelperWhere(t.Context(), child.ID, "", false, false, false, nil); err != nil {
		t.Fatalf("the next end = %v", err)
	}
	if got := e.slot(t, child.ID); got.State != store.HelperRemoved {
		t.Fatalf("slot after the next end = %+v, want it removed", got)
	}
}
