package fleetsession

import (
	"strings"
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/hostcall"
	"github.com/cloudfield-ai/cloudfield/internal/workercheck"
	placementv1 "github.com/cloudfield-ai/cloudfield/wire/placement/v1"
)

func TestACreateOverADisplacedVMIsRefused(t *testing.T) {
	h := newLot(t, true)
	h.recordBeforeCreate()
	h.restart()
	if err := h.assign(h.s, teamA, 4, 2); err != nil {
		t.Fatal(err)
	}
	other := testKey(14)
	link, _, err := h.connect(h.s, teamA, 4, other)
	if err != nil {
		t.Fatal(err)
	}
	statement := h.stated(teamA, other, func(s *placementv1.Statement) {
		s.Epoch, s.Seq, s.Generation, s.CreateID = 4, 2, 2, "create0000000002"
	})
	req := createCall("op-next", 4)
	req.Generation = 2
	for range 2 {
		reply := h.create(WithLink(t.Context(), link), statement, req)
		if reply.GetStatus() != hostcall.StatusRefused || !strings.Contains(reply.GetError(), workercheck.ErrDisplaced.Error()) {
			t.Fatalf("next create = %v", reply)
		}
	}
	if got := h.yard.did(); len(got) != 0 || h.recorded() != 1 {
		t.Errorf("engine calls %v, recorded generation %d", got, h.recorded())
	}
}
