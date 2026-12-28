package fleetsession

import (
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/hostcall"
	"github.com/cloudfield-ai/cloudfield/internal/hostproto/hostpb"
)

// A controller that lost the answer to a create settles it on what Made
// answers, and then sends the first boot. A create the machine stopped
// during, after its VM was made whole and before its answer was written
// down, is one the first boot refuses for good: Made refuses it too,
// though the machine lists the VM and keeps the admission. A create that
// was answered as made is answered by both.
func TestMadeAnswersOnlyWhatAFirstBootStarts(t *testing.T) {
	h := newLot(t, true)
	ctx, _ := h.on(teamA, firstOfA)
	statement := h.stated(teamA, firstOfA, nil)
	reached, release, returned := make(chan struct{}), make(chan struct{}), make(chan struct{})
	h.yard.making = func() {
		h.yard.mu.Lock()
		for _, v := range h.yard.vms {
			v.Partial = false
		}
		h.yard.mu.Unlock()
		close(reached)
		<-release
	}
	cut := h.service
	go func() {
		defer close(returned)
		_, _ = cut.Create(ctx, statement, createCall("op-create", 2))
	}()
	t.Cleanup(func() {
		close(release)
		<-returned
	})
	<-reached
	h.restart()

	ctx, _ = h.on(teamA, firstOfA)
	list, err := h.service.List(ctx, &hostpb.ListRequest{})
	if err != nil || len(list.GetVms()) != 1 || list.GetVms()[0].GetGeneration() != 1 || list.GetVms()[0].GetPartial() {
		t.Fatalf("the machine lists %v, %v; want the VM of generation 1 whole", list, err)
	}
	if _, err = h.service.Admitted(ctx, "run-1", 1); err != nil {
		t.Fatalf("the admission of the create that was cut short: %v", err)
	}
	if reply := h.boot(ctx, bootCall("op-boot", 3)); reply.GetStatus() != hostcall.StatusRefused {
		t.Fatalf("the first boot of a VM whose create was cut short = %v", reply)
	}
	if made, madeErr := h.service.Made(ctx, "run-1", 1); madeErr == nil {
		t.Errorf("Made answered %+v for a create the first boot refuses", made)
	}

	whole := newLot(t, true)
	ctx, _ = whole.on(teamA, firstOfA)
	if reply := whole.create(ctx, whole.stated(teamA, firstOfA, nil), createCall("op-create", 2)); reply.GetStatus() != hostcall.StatusDone {
		t.Fatalf("the create = %v", reply)
	}
	admitted, err := whole.service.Admitted(ctx, "run-1", 1)
	if err != nil {
		t.Fatal(err)
	}
	if made, madeErr := whole.service.Made(ctx, "run-1", 1); madeErr != nil || made != admitted {
		t.Fatalf("Made of a create answered as made = %+v, %v; want %+v", made, madeErr, admitted)
	}
	if _, err = whole.service.Made(ctx, "run-1", 2); err == nil {
		t.Fatal("Made answered for a generation the machine made nothing of")
	}
	if reply := whole.boot(ctx, bootCall("op-boot", 3)); reply.GetStatus() != hostcall.StatusDone {
		t.Fatalf("the first boot = %v", reply)
	}
}
