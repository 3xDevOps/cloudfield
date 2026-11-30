package disk

import (
	"errors"
	"math/rand/v2"
	"testing"
)

// The ledger reads nothing from how free space moves: a booking counts in
// full from Book to its release, whatever else writes or frees meanwhile.
func TestABookingCountsInFullWhateverFreeSpaceDoes(t *testing.T) {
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
	refused := func(ledger *Ledger, n, short uint64) {
		t.Helper()
		_, err := ledger.Book(Save, n, "a memory save")
		var s *Shortage
		if !errors.As(err, &s) || s.Short() != short {
			t.Fatalf("a save of %d, want it refused %d short: %v", n, short, err)
		}
	}

	t.Run("something else writes and frees while a save has written nothing", func(t *testing.T) {
		fs := newFake(total, lines.Reserve+6*gib)
		ledger := NewLedger(fs.measure, 0, memory)
		book(ledger, 4*gib)
		fs.free.Add(^(4*gib - 1))
		if booked := ledger.Booked(); booked != 4*gib {
			t.Fatalf("%d bytes booked after something else wrote 4 GiB, want the save's 4 GiB", booked)
		}
		fs.free.Add(4 * gib)
		refused(ledger, 4*gib, 2*gib)
	})

	t.Run("space freed between two bookings, then the first ends", func(t *testing.T) {
		fs := newFake(total, lines.Reserve+10*gib)
		ledger := NewLedger(fs.measure, 0, memory)
		first := book(ledger, 4*gib)
		fs.free.Add(8 * gib)
		book(ledger, 4*gib)
		fs.free.Add(^(4*gib - 1))
		first()
		if booked := ledger.Booked(); booked != 4*gib {
			t.Fatalf("%d bytes booked once the first save has written and ended, want the second's 4 GiB", booked)
		}
		refused(ledger, 10*gib+1, 1)
	})

	t.Run("a booking that ends unwritten takes nothing from the others", func(t *testing.T) {
		fs := newFake(total, lines.Reserve+30*gib)
		ledger := NewLedger(fs.measure, 0, memory)
		a := book(ledger, 10*gib)
		b := book(ledger, 10*gib)
		book(ledger, 10*gib)
		fs.free.Add(^(10*gib - 1))
		fs.free.Add(5 * gib)
		a()
		b()
		if booked := ledger.Booked(); booked != 10*gib {
			t.Fatalf("%d bytes booked with one save of 10 GiB held", booked)
		}
		refused(ledger, 16*gib, gib)
	})

	t.Run("a write part-way holds its whole size until it ends", func(t *testing.T) {
		fs := newFake(total, lines.Reserve+10*gib)
		ledger := NewLedger(fs.measure, 0, memory)
		save := book(ledger, 8*gib)
		fs.free.Add(^(6*gib - 1))
		// 4 GiB above the reserve, 2 GiB of it still to be written: the
		// 6 GiB written count in free space and in the booking too.
		refused(ledger, 2*gib, 6*gib)
		fs.free.Add(^(2*gib - 1))
		save()
		book(ledger, 2*gib)
	})
}

// Whatever order bookings, their writes, releases and other writers and
// cleaners come in, the ledger counts exactly the bookings held. With no
// other writer, no booking's write takes free space below its line.
func TestTheLedgerCountsTheBookingsHeldAndKeepsEachLine(t *testing.T) {
	const total, memory = uint64(629e9), 29 * gib
	lines := LinesFor(total, 0, memory)
	type booking struct {
		n, written uint64
		release    func()
	}
	for seed := range uint64(400) {
		rng := rand.New(rand.NewPCG(seed, 0))
		class := Class(seed % 4)
		others := seed%8 >= 4
		fs := newFake(total, lines.of(class)+rng.Uint64N(40*gib))
		ledger := NewLedger(fs.measure, 0, memory)
		var held []*booking
		for step := range 400 {
			switch rng.IntN(5) {
			case 0:
				b := &booking{n: 1 + rng.Uint64N(12*gib)}
				var err error
				if b.release, err = ledger.Book(class, b.n, "a write"); err == nil {
					held = append(held, b)
				} else if !errors.As(err, new(*Shortage)) {
					t.Fatal(err)
				}
			case 1:
				if len(held) > 0 {
					b := held[rng.IntN(len(held))]
					wrote := rng.Uint64N(b.n - b.written + 1)
					if !others && wrote > fs.free.Load() {
						t.Fatalf("seed %d step %d: a booked write of %d with %d free", seed, step, wrote, fs.free.Load())
					}
					wrote = min(wrote, fs.free.Load())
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
				fs.free.Add(rng.Uint64N(min(12*gib, total-fs.free.Load()) + 1))
			case 4:
				if others {
					fs.free.Add(^(rng.Uint64N(min(12*gib, fs.free.Load())+1) - 1))
				}
			}
			var booked, left uint64
			for _, b := range held {
				booked, left = booked+b.n, left+b.n-b.written
			}
			if got := ledger.Booked(); got != booked {
				t.Fatalf("seed %d step %d: %d booked, want the %d of the bookings held", seed, step, got, booked)
			}
			if free := fs.free.Load(); !others && free < lines.of(class)+left {
				t.Fatalf("seed %d step %d: %d free with %d yet to write leaves less than the %d line of class %d", seed, step, free, left, lines.of(class), class)
			}
		}
	}
}
