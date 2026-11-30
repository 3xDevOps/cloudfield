package disk

import (
	"errors"
	"math/rand/v2"
	"testing"
)

// Disk cleanup frees space exactly while free space is low and memory saves
// are running. Each sequence ends with a save that fits only if space freed
// under several bookings is taken for bytes each of them has yet to write.
func TestSpaceFreedUnderSeveralBookingsAdmitsNoWriteIntoTheReserve(t *testing.T) {
	const total, memory = uint64(629e9), 29 * gib
	lines := LinesFor(total, 0, memory)
	book := func(ledger *Ledger, n uint64) func() {
		t.Helper()
		release, err := ledger.Book(Save, n, "a memory save")
		if err != nil {
			t.Fatal(err)
		}
		return release
	}

	t.Run("a rise smaller than what is booked", func(t *testing.T) {
		fs := newFake(total, lines.Reserve+30*gib)
		ledger := NewLedger(fs.measure, 0, memory)
		a := book(ledger, 10*gib)
		fs.free.Add(^(10*gib - 1))
		b := book(ledger, 10*gib)
		book(ledger, 10*gib)
		fs.free.Add(5 * gib)
		a()
		fs.free.Add(^(10*gib - 1))
		b()
		if booked := ledger.Booked(); booked != 10*gib {
			t.Fatalf("%d bytes booked with one save of 10 GiB yet to write", booked)
		}
		_, err := ledger.Book(Save, 10*gib, "a memory save")
		var short *Shortage
		if !errors.As(err, &short) || short.Short() != 5*gib {
			t.Fatalf("a save of 10 GiB with 15 GiB above the reserve and 10 GiB of it booked: %v", err)
		}
	})

	t.Run("a rise larger than what is booked, after a booking has written", func(t *testing.T) {
		fs := newFake(total, lines.Reserve+10*gib)
		ledger := NewLedger(fs.measure, 0, memory)
		a := book(ledger, 4*gib)
		fs.free.Add(^(2*gib - 1))
		b := book(ledger, 4*gib)
		fs.free.Add(10 * gib)
		book(ledger, 10*gib)
		a()
		fs.free.Add(^(4*gib - 1))
		b()
		if booked := ledger.Booked(); booked != 10*gib {
			t.Fatalf("%d bytes booked with one save of 10 GiB yet to write", booked)
		}
		_, err := ledger.Book(Save, 6*gib, "a memory save")
		var short *Shortage
		if !errors.As(err, &short) || short.Short() != 2*gib {
			t.Fatalf("a save of 6 GiB with 14 GiB above the reserve and 10 GiB of it booked: %v", err)
		}
	})
}

// With nothing but the bookings taking space, whatever else frees space and
// whenever the ledger measures, it never counts less left to write than there
// is, never more than is booked, and so admits nothing into the reserve.
func TestTheLedgerNeverCountsLessLeftToWriteThanThereIs(t *testing.T) {
	const total, memory = uint64(629e9), 29 * gib
	lines := LinesFor(total, 0, memory)
	type booking struct {
		n, written uint64
		release    func()
	}
	for seed := range uint64(200) {
		rng := rand.New(rand.NewPCG(seed, 0))
		fs := newFake(total, lines.Reserve+rng.Uint64N(40*gib))
		ledger := NewLedger(fs.measure, 0, memory)
		var held []*booking
		for step := range 400 {
			switch rng.IntN(5) {
			case 0:
				b := &booking{n: 1 + rng.Uint64N(12*gib)}
				var err error
				if b.release, err = ledger.Book(Save, b.n, "a memory save"); err == nil {
					held = append(held, b)
				} else if !errors.As(err, new(*Shortage)) {
					t.Fatal(err)
				}
			case 1:
				if len(held) > 0 {
					b := held[rng.IntN(len(held))]
					wrote := rng.Uint64N(b.n - b.written + 1)
					b.written += wrote
					fs.free.Add(^(wrote - 1))
				}
			case 2:
				if len(held) > 0 {
					i := rng.IntN(len(held))
					held[i].release()
					held = append(held[:i], held[i+1:]...)
				}
			case 3:
				fs.free.Add(rng.Uint64N(12 * gib))
			case 4:
				ledger.Booked()
			}
			var booked, left uint64
			for _, b := range held {
				booked, left = booked+b.n, left+b.n-b.written
			}
			if free := fs.free.Load(); free < lines.Reserve+left {
				t.Fatalf("seed %d step %d: %d free with %d yet to write leaves less than the %d reserve", seed, step, free, left, lines.Reserve)
			}
			if rng.IntN(4) == 0 {
				if got := ledger.Booked(); got < left || got > booked {
					t.Fatalf("seed %d step %d: %d counted as left to write, want between the %d left and the %d booked", seed, step, got, left, booked)
				}
			}
		}
	}
}

// A release that cannot measure leaves a fall nobody can place: the booking
// that ended may have written it, so it counts for none still held.
func TestAFallAcrossAReleaseThatCouldNotMeasureCountsForNoBooking(t *testing.T) {
	const total = 100 * gib
	fs := newFake(total, 50*gib)
	failing := false
	ledger := NewLedger(func() (Usage, error) {
		if failing {
			return Usage{}, errors.New("statfs failed")
		}
		return fs.measure()
	}, 0, 0)
	first, err := ledger.Book(Save, 4*gib, "a memory save")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = ledger.Book(Save, 4*gib, "a memory save"); err != nil {
		t.Fatal(err)
	}
	fs.free.Add(^(4*gib - 1))
	failing = true
	first()
	failing = false
	if booked := ledger.Booked(); booked != 4*gib {
		t.Fatalf("%d bytes booked after the first save wrote and ended unmeasured, want the 4 GiB the second has yet to write", booked)
	}
}
