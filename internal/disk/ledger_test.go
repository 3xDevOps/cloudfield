package disk

import (
	"errors"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
)

const gib = uint64(1 << 30)

// fakeFilesystem is a filesystem whose free space the test moves.
type fakeFilesystem struct {
	total uint64
	free  atomic.Uint64
}

func (f *fakeFilesystem) measure() (Usage, error) {
	return Usage{TotalBytes: f.total, FreeBytes: f.free.Load()}, nil
}

func newFake(total, free uint64) *fakeFilesystem {
	f := &fakeFilesystem{total: total}
	f.free.Store(free)
	return f
}

func TestLinesOfTheMeasuredHostASmallOneAndOneThatSavesNoMemory(t *testing.T) {
	for _, tc := range []struct {
		name                     string
		total, memory            uint64
		override                 int64
		reserve, growth, reclaim uint64
	}{
		{name: "629 GB disk, 29 GiB RAM", total: 629e9, memory: 29 * gib, reserve: 20 * gib, growth: 49 * gib, reclaim: 53 * gib},
		// A tenth of the disk is less than the RAM, so it is the band.
		{name: "64 GB disk, 8 GiB RAM", total: 64e9, memory: 8 * gib, reserve: 5 * gib, growth: 5*gib + 64e8, reclaim: 9*gib + 64e8},
		{name: "20 GiB disk, 2 GiB RAM", total: 20 * gib, memory: 2 * gib, reserve: 5 * gib, growth: 9 * gib, reclaim: 13 * gib},
		{name: "no VM memory to save", total: 629e9, reserve: 20 * gib, growth: 20 * gib, reclaim: 24 * gib},
		{name: "reserve override", total: 629e9, memory: 29 * gib, override: int64(7 * gib), reserve: 7 * gib, growth: 36 * gib, reclaim: 40 * gib},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := LinesFor(tc.total, tc.override, tc.memory)
			if want := (Lines{Reserve: tc.reserve, Growth: tc.growth, Reclaim: tc.reclaim}); got != want {
				t.Fatalf("lines = %+v, want %+v", got, want)
			}
		})
	}
}

// Six cache copies that started within a minute took a production host from
// 25.7 GB free to 0: each fit alone, and each checked alone.
func TestWritersThatFitAloneAndNotTogetherAreNotAllAdmitted(t *testing.T) {
	const total, memory, each = uint64(629e9), 29 * gib, 8 * gib
	lines := LinesFor(total, 0, memory)
	fs := newFake(total, lines.Reclaim+20*gib)
	ledger := NewLedger(fs.measure, 0, memory)

	var lowest atomic.Uint64
	lowest.Store(fs.free.Load())
	var admitted, refused atomic.Int32
	var wg sync.WaitGroup
	start := make(chan struct{})
	for range 6 {
		wg.Go(func() {
			<-start
			release, err := ledger.Book(Optional, each, "a cache publication")
			var short *Shortage
			if errors.As(err, &short) {
				refused.Add(1)
				return
			}
			if err != nil {
				t.Error(err)
				return
			}
			admitted.Add(1)
			for range each / gib {
				free := fs.free.Add(^(gib - 1))
				for low := lowest.Load(); free < low && !lowest.CompareAndSwap(low, free); low = lowest.Load() {
				}
			}
			release()
		})
	}
	close(start)
	wg.Wait()

	if admitted.Load() != 2 || refused.Load() != 4 {
		t.Fatalf("admitted %d and refused %d of six 8 GiB writes with 20 GiB above the line, want 2 and 4", admitted.Load(), refused.Load())
	}
	if low := lowest.Load(); low < lines.Reclaim || low < lines.Growth {
		t.Fatalf("free space fell to %d, below the line at %d", low, lines.Reclaim)
	}
	if booked := ledger.Booked(); booked != 0 {
		t.Fatalf("%d bytes stayed booked after every write ended", booked)
	}
	if _, err := ledger.Book(Optional, each, "a cache publication"); err == nil {
		t.Fatal("a third write was admitted into the 4 GiB the first two left above the line")
	}
}

func TestEachClassStopsAtItsLine(t *testing.T) {
	const total, memory = uint64(629e9), 29 * gib
	lines := LinesFor(total, 0, memory)
	for _, tc := range []struct {
		name     string
		free     uint64
		admitted []Class
	}{
		{name: "above the reclaim line", free: lines.Reclaim + 2*gib, admitted: []Class{Optional, Growth, Save, Wake}},
		{name: "between the growth and reclaim lines", free: lines.Growth + 2*gib, admitted: []Class{Growth, Save, Wake}},
		{name: "in the save band", free: lines.Reserve + 2*gib, admitted: []Class{Save, Wake}},
		{name: "below the reserve", free: lines.Reserve - gib, admitted: []Class{Wake}},
		{name: "with less than the write", free: gib - 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ledger := NewLedger(newFake(total, tc.free).measure, 0, memory)
			for _, class := range []Class{Optional, Growth, Save, Wake} {
				release, err := ledger.Book(class, gib, "a write")
				want := false
				for _, c := range tc.admitted {
					want = want || c == class
				}
				if (err == nil) != want {
					t.Errorf("class %d with %d free: admitted %v, want %v (%v)", class, tc.free, err == nil, want, err)
				}
				if err == nil {
					release()
				}
			}
		})
	}
}

func TestABookingHoldsItsRoomUntilReleasedAndOnlyOnce(t *testing.T) {
	const total = 100 * gib
	lines := LinesFor(total, 0, 0)
	ledger := NewLedger(newFake(total, lines.Reserve+3*gib).measure, 0, 0)
	first, err := ledger.Book(Save, 2*gib, "a memory save")
	if err != nil {
		t.Fatal(err)
	}
	_, err = ledger.Book(Save, 2*gib, "a memory save")
	var short *Shortage
	if !errors.As(err, &short) || short.Booked != 2*gib || short.Short() != gib {
		t.Fatalf("a second save into 1 GiB of unbooked room: %v", err)
	}
	// A wake is held to no line, but not to no ledger.
	if _, err = ledger.Book(Wake, lines.Reserve+2*gib, "a wake"); err == nil {
		t.Fatal("a wake was admitted into room a save had booked")
	}
	first()
	first()
	if booked := ledger.Booked(); booked != 0 {
		t.Fatalf("booked %d after one booking was released twice", booked)
	}
	second, err := ledger.Book(Save, 2*gib, "a memory save")
	if err != nil {
		t.Fatalf("the room was not given back: %v", err)
	}
	second()
}

func TestARefusalSaysWhatIsFreeBookedKeptAndShort(t *testing.T) {
	const total, memory = uint64(629e9), 29 * gib
	lines := LinesFor(total, 0, memory)
	ledger := NewLedger(newFake(total, lines.Growth+3*gib).measure, 0, memory)
	if _, err := ledger.Book(Save, 2*gib, "a memory save"); err != nil {
		t.Fatal(err)
	}
	_, err := ledger.Book(Growth, 2*gib, "a launch")
	want := "Cloudfield data filesystem has 55834574848 free bytes, 2147483648 of them booked by writes under way; " +
		"a launch needs 2147483648 bytes above the 52613349376 kept free (the 21474836480 reserve, 31138512896 for saving session VM memory): 1073741824 bytes short"
	if err == nil || err.Error() != want {
		t.Fatalf("refusal = %v\nwant      %s", err, want)
	}
	_, err = ledger.Book(Optional, gib, "a cache publication")
	if err == nil || !strings.Contains(err.Error(), "above the 56908316672 kept free (the 21474836480 reserve, 31138512896 for saving session VM memory, 4294967296 that keeps disk cleanup from starting)") {
		t.Fatalf("optional refusal = %v", err)
	}
	_, err = NewLedger(newFake(total, gib/2).measure, 0, memory).Book(Wake, gib, "a wake")
	if err == nil || err.Error() != "Cloudfield data filesystem has 536870912 free bytes, 0 of them booked by writes under way; a wake needs 1073741824 bytes: 536870912 bytes short" {
		t.Fatalf("wake refusal = %v", err)
	}
}

func TestAWriteMustFitEveryFilesystemItLandsOn(t *testing.T) {
	const total = 100 * gib
	ledger := NewLedger(newFake(total, 80*gib).measure, 0, 0)
	other := Measured{Name: "Docker data-root", Usage: Usage{TotalBytes: total, FreeBytes: 5*gib + gib - 1}}
	_, err := ledger.Book(Growth, gib, "a launch", other)
	var short *Shortage
	if !errors.As(err, &short) || short.Filesystem != "Docker data-root" || short.Short() != 1 {
		t.Fatalf("a launch one byte short on another filesystem: %v", err)
	}
	if booked := ledger.Booked(); booked != 0 {
		t.Fatalf("a refused booking left %d booked", booked)
	}
	other.FreeBytes++
	if _, err = ledger.Book(Growth, gib, "a launch", other); err != nil {
		t.Fatalf("exact room refused: %v", err)
	}
}

func TestANegativeReserveAdmitsEverythingAndAFailedMeasurementNothing(t *testing.T) {
	release, err := NewLedger(nil, -1, 0).Book(Optional, 1<<60, "a cache publication")
	if err != nil {
		t.Fatalf("with the checks off: %v", err)
	}
	release()
	failing := NewLedger(func() (Usage, error) { return Usage{}, errors.New("statfs failed") }, 0, 0)
	_, err = failing.Book(Wake, 1, "a wake")
	if err == nil || errors.As(err, new(*Shortage)) || !strings.Contains(err.Error(), "statfs failed") {
		t.Fatalf("a failed measurement: %v", err)
	}
	invalid := NewLedger(func() (Usage, error) { return Usage{FreeBytes: 1}, nil }, 0, 0)
	if _, err = invalid.Book(Wake, 1, "a wake"); err == nil || errors.As(err, new(*Shortage)) {
		t.Fatalf("an invalid measurement: %v", err)
	}
}

// A write under way has taken part of the free space its whole booking
// still stood for. Counted in both, seven memory saves that had written
// their 28 GiB refused a wake with 21 GiB free.
func TestAWriteUnderWayIsNotCountedInFreeSpaceAndInItsBookingToo(t *testing.T) {
	const total, memory = uint64(629e9), 29 * gib
	lines := LinesFor(total, 0, memory)
	book := func(ledger *Ledger, class Class, n uint64, what string) error {
		t.Helper()
		_, err := ledger.Book(class, n, what)
		return err
	}

	fs := newFake(total, lines.Growth)
	ledger := NewLedger(fs.measure, 0, memory)
	for range 7 {
		if err := book(ledger, Save, 4*gib, "a memory save"); err != nil {
			t.Fatal(err)
		}
	}
	if err := book(ledger, Save, 2*gib, "a memory save"); err == nil {
		t.Fatal("a save was admitted into room seven saves that have written nothing booked")
	}
	fs.free.Add(^(28*gib - 1))
	if booked := ledger.Booked(); booked != 0 {
		t.Fatalf("%d bytes count as booked once every save has written its memory", booked)
	}
	if err := book(ledger, Wake, gib, "a wake"); err != nil {
		t.Fatalf("a wake with 21 GiB free, all of it written by the saves under way: %v", err)
	}

	fs = newFake(total, lines.Reclaim+47*gib)
	ledger = NewLedger(fs.measure, 0, memory)
	for range 10 {
		if err := book(ledger, Save, 4*gib, "a memory save"); err != nil {
			t.Fatal(err)
		}
	}
	// Half written: 80 GiB free, 20 GiB of it still to be taken.
	fs.free.Add(^(20*gib - 1))
	err := book(ledger, Growth, 11*gib+1, "a launch")
	var short *Shortage
	if !errors.As(err, &short) || short.Booked != 20*gib || short.Short() != 1 {
		t.Fatalf("a launch one byte past what the saves leave above the line: %v", err)
	}
	// A booking given back with nothing written leaves no trace: the room
	// is there for the write it was asked for.
	asked, err := ledger.Book(Growth, 11*gib, "a launch")
	if err != nil {
		t.Fatalf("a launch into the room the saves leave above the line: %v", err)
	}
	asked()
	if booked := ledger.Booked(); booked != 20*gib {
		t.Fatalf("%d bytes booked after a booking that wrote nothing was given back, want the 20 GiB the saves have yet to write", booked)
	}
	if err = book(ledger, Growth, 11*gib, "a launch"); err != nil {
		t.Fatalf("a launch into room asked about and given back: %v", err)
	}
}

// Saved memory lands on the data filesystem only, so another filesystem
// keeps no room for it and counts no write booked there.
func TestAnotherFilesystemKeepsNoSaveBandAndCountsOnlyTheStartsOnIt(t *testing.T) {
	const memory = 64 * gib
	ledger := NewLedger(newFake(2000*gib, 1000*gib).measure, 0, memory)
	docker := Measured{Name: "Docker data-root", Usage: Usage{TotalBytes: 100 * gib, FreeBytes: 7 * gib}}
	if _, err := ledger.Book(Save, 4*gib, "a memory save"); err != nil {
		t.Fatal(err)
	}
	first, err := ledger.Book(Growth, gib, "a launch", docker)
	if err != nil {
		t.Fatalf("a launch with 2 GiB above the reserve of Docker's filesystem, while a save writes to the data filesystem: %v", err)
	}
	if _, err = ledger.Book(Growth, gib, "a launch", docker); err != nil {
		t.Fatalf("a second launch into the second GiB: %v", err)
	}
	_, err = ledger.Book(Growth, gib, "a launch", docker)
	var short *Shortage
	if !errors.As(err, &short) || short.Filesystem != "Docker data-root" || short.Booked != 2*gib || short.Lines.Growth != 5*gib {
		t.Fatalf("a third launch, with both GiB booked by starts under way: %v", err)
	}
	first()
	if _, err = ledger.Book(Growth, gib, "a launch", docker); err != nil {
		t.Fatalf("a launch into the GiB a finished start gave back: %v", err)
	}
}

// Disk cleanup frees space while writes are under way. A booking made after
// the rise counts it, so the write that ends next must not count it again
// as bytes it never wrote.
func TestSpaceFreedWhileWritesOverlapIsNotCountedTwice(t *testing.T) {
	const total, memory = uint64(629e9), 29 * gib
	lines := LinesFor(total, 0, memory)
	fs := newFake(total, lines.Reserve+10*gib)
	ledger := NewLedger(fs.measure, 0, memory)

	first, err := ledger.Book(Save, 4*gib, "a memory save")
	if err != nil {
		t.Fatal(err)
	}
	fs.free.Add(8 * gib)
	second, err := ledger.Book(Save, 4*gib, "a memory save")
	if err != nil {
		t.Fatal(err)
	}
	fs.free.Add(^(4*gib - 1))
	first()
	if booked := ledger.Booked(); booked != 4*gib {
		t.Fatalf("%d bytes booked once the first save has written and ended, want the 4 GiB the second has yet to write", booked)
	}
	_, err = ledger.Book(Save, 10*gib+1, "a memory save")
	var short *Shortage
	if !errors.As(err, &short) || short.Short() != 1 {
		t.Fatalf("a save one byte past what the second save leaves above the reserve: %v", err)
	}
	fs.free.Add(^(4*gib - 1))
	second()
	if booked := ledger.Booked(); booked != 0 {
		t.Fatalf("%d bytes stayed booked after both saves ended", booked)
	}
	if _, err = ledger.Book(Save, 10*gib, "a memory save"); err != nil {
		t.Fatalf("a save into the 10 GiB left above the reserve: %v", err)
	}

	// A rise nobody measured before the write ends is seen at its release.
	fs = newFake(total, lines.Reserve+10*gib)
	ledger = NewLedger(fs.measure, 0, memory)
	if first, err = ledger.Book(Save, 4*gib, "a memory save"); err != nil {
		t.Fatal(err)
	}
	if _, err = ledger.Book(Save, 4*gib, "a memory save"); err != nil {
		t.Fatal(err)
	}
	fs.free.Add(8 * gib)
	first()
	if booked := ledger.Booked(); booked != 4*gib {
		t.Fatalf("%d bytes booked after a booking that wrote nothing was given back on a filesystem that had gained room, want 4 GiB", booked)
	}
}
