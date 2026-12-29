package vm

import "testing"

func TestGrowthReservationV1(t *testing.T) {
	const current, target = 16 << 10, 20 << 10
	before := record{MemoryMiB: current}
	after := before
	after.MemoryMiB = target
	delta := unitMemoryMiB(&after) - unitMemoryMiB(&before)
	if delta <= target-current || delta != guestMiB(target)-guestMiB(current) {
		t.Fatalf("host reservation increase = %d MiB, guest increase = %d MiB, session increase = %d MiB",
			delta, guestMiB(target)-guestMiB(current), target-current)
	}
}
