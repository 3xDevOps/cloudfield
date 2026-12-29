package fleetsession

import (
	"testing"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/cloudfield-ai/cloudfield/internal/hostcall"
	"github.com/cloudfield-ai/cloudfield/internal/workercheck"
)

// A controller reads the admission its create was stored with, as the
// checks keep it: the same after a restart, on a later link and at a later
// time. No other team, no other controller of its team and no other
// generation is answered it.
func TestAControllerReadsTheAdmissionItsCreateWasStoredWith(t *testing.T) {
	h := newLot(t, true)
	ctx, l := h.on(teamA, firstOfA)
	if reply := h.create(ctx, h.stated(teamA, firstOfA, nil), createCall("op-create", 2)); reply.GetStatus() != hostcall.StatusDone {
		t.Fatalf("the create = %v", reply)
	}
	record, err := h.s.worker.VM(l, "run-1")
	if err != nil {
		t.Fatal(err)
	}
	same := func(got workercheck.Admission) bool {
		at := got.CreatedAt.Equal(record.Admission.CreatedAt.Time)
		got.CreatedAt = record.Admission.CreatedAt
		return at && got == record.Admission
	}
	first, err := h.service.Admitted(ctx, "run-1", 1)
	if err != nil || !same(first) {
		t.Fatalf("the admission read = %+v, %v; the checks hold %+v", first, err, record.Admission)
	}
	if first.Under != workercheck.UnderOrder || first.CreateID != orderCreate || first.Epoch != 3 || first.Seq != 1 || !first.CreatedAt.Equal(h.clock) {
		t.Errorf("the admission read is not of the create under the team's order at the machine's time then: %+v", first)
	}

	other, _ := h.on(teamB, onlyOfB)
	beside, _ := h.on(teamA, testKey(21))
	if _, err = h.service.Admitted(other, "run-1", 1); status.Code(err) != codes.NotFound {
		t.Errorf("another team's controller read the admission: %v", err)
	}
	if _, err = h.service.Admitted(beside, "run-1", 1); status.Code(err) != codes.NotFound {
		t.Errorf("the team's other controller read the admission: %v", err)
	}
	if _, err = h.service.Admitted(ctx, "run-1", 2); status.Code(err) != codes.NotFound {
		t.Errorf("a generation this machine never made has an admission: %v", err)
	}
	if _, err = h.service.Admitted(t.Context(), "run-1", 1); status.Code(err) != codes.PermissionDenied {
		t.Errorf("a call on no link read the admission: %v", err)
	}

	h.clock = h.clock.Add(time.Hour)
	h.restart()
	if _, err = h.service.Admitted(ctx, "run-1", 1); status.Code(err) != codes.PermissionDenied {
		t.Errorf("a link from before the restart read the admission: %v", err)
	}
	later, _ := h.on(teamA, firstOfA)
	again, err := h.service.Admitted(later, "run-1", 1)
	if err != nil || !same(again) {
		t.Errorf("after a restart the admission read = %+v, %v; it was stored as %+v", again, err, record.Admission)
	}
}
