package disk

import (
	"fmt"
	"strings"
	"sync"
)

// Class is how far down a write may take a filesystem's free space.
type Class int

const (
	// Optional is a write the server can skip or make later. It leaves
	// Lines.Reclaim free, so it never starts disk reclaim.
	Optional Class = iota
	// Growth is a new session and what it builds. It leaves Lines.Growth
	// free.
	Growth
	// Save is a save of VM memory, or what a session that exists must
	// write to start. It leaves Lines.Reserve free.
	Save
	// Wake is the start of a session whose disks exist. It is held to no
	// line: refusing it would keep a saved VM's memory on disk.
	Wake
)

// ReclaimHeadroom is how far above the growth line disk reclaim keeps a
// filesystem's free space, so admission rarely meets a refusal.
const ReclaimHeadroom uint64 = 4 << 30

// Lines are the free-space levels of one filesystem.
type Lines struct {
	// Reserve is the free space no write the server makes takes.
	Reserve uint64
	// Growth is Reserve plus SaveBand. New sessions and running guests
	// stop here, so a save of VM memory fits below it.
	Growth uint64
	// Reclaim is Growth plus ReclaimHeadroom. Disk reclaim frees up to it.
	Reclaim uint64
}

// Reserve is the free space a filesystem of total bytes keeps: override when
// positive, else a twentieth of it, at least 5 GiB and at most 20 GiB.
func Reserve(total uint64, override int64) uint64 {
	if override > 0 {
		return uint64(override)
	}
	return max(uint64(5<<30), min(total/20, uint64(20<<30)))
}

// SaveBand is the free space a filesystem of total bytes keeps above its
// reserve for saving VM memory on a host with memory bytes of RAM: the RAM,
// at most a tenth of the filesystem and at least 4 GiB. A host that saves no
// VM memory passes 0 and keeps none.
func SaveBand(total, memory uint64) uint64 {
	if memory == 0 {
		return 0
	}
	return max(uint64(4<<30), min(memory, total/10))
}

// LinesFor are the lines of a filesystem of total bytes under the reserve
// override, on a host with memory bytes of RAM as SaveBand takes it.
func LinesFor(total uint64, override int64, memory uint64) Lines {
	reserve := Reserve(total, override)
	growth := reserve + SaveBand(total, memory)
	return Lines{Reserve: reserve, Growth: growth, Reclaim: growth + ReclaimHeadroom}
}

func (l Lines) of(class Class) uint64 {
	switch class {
	case Optional:
		return l.Reclaim
	case Growth:
		return l.Growth
	case Save:
		return l.Reserve
	}
	return 0
}

// Measured is a measured filesystem and the name a refusal gives it.
type Measured struct {
	Name string
	Usage
}

// Shortage is a booking refused for room. What names the write.
type Shortage struct {
	Filesystem string
	What       string
	Class      Class
	Need       uint64
	Free       uint64
	// Booked is what the writes under way have yet to take of Free.
	Booked uint64
	Lines  Lines
}

// Short is how many more free bytes the write needed.
func (e *Shortage) Short() uint64 {
	return e.Lines.of(e.Class) + e.Booked + e.Need - e.Free
}

func (e *Shortage) Error() string {
	kept := ""
	if line := e.Lines.of(e.Class); line > 0 {
		parts := []string{fmt.Sprintf("the %d reserve", e.Lines.Reserve)}
		if band := e.Lines.Growth - e.Lines.Reserve; band > 0 && e.Class != Save {
			parts = append(parts, fmt.Sprintf("%d for saving session VM memory", band))
		}
		if e.Class == Optional {
			parts = append(parts, fmt.Sprintf("%d that keeps disk cleanup from starting", ReclaimHeadroom))
		}
		kept = fmt.Sprintf(" above the %d kept free (%s)", line, strings.Join(parts, ", "))
	}
	return fmt.Sprintf("%s has %d free bytes, %d of them booked by writes under way; %s needs %d bytes%s: %d bytes short",
		e.Filesystem, e.Free, e.Booked, e.What, e.Need, kept, e.Short())
}

// DataFilesystem is what refusals call the filesystem of the data directory.
const DataFilesystem = "Cloudfield data filesystem"

// Ledger books the bytes the server's own writes are about to add to the
// data filesystem, so writers that start together cannot each count the
// same free space. A writer books before it writes and releases when it has
// finished or failed.
//
// Nobody reports how far a write has come, so the ledger reads it from the
// filesystem: free space that has fallen since a booking counts as that
// booking written, whoever wrote it, and a booking released with free space
// where it was wrote nothing. Free space above what the filesystem had with
// nothing booked written was freed by something else, and moves where every
// booking held counts from.
type Ledger struct {
	measure func() (Usage, error)
	minFree int64
	memory  uint64

	mu sync.Mutex
	// booked is the sum of the bookings held, and after the free space the
	// data filesystem has once all of it is written.
	booked uint64
	after  uint64
	// risen is all the free space that was ever freed by something else.
	risen uint64
	// elsewhere is the part of booked that lands on other filesystems too.
	elsewhere uint64
}

// NewLedger is the ledger of the data filesystem, which measure reads.
// minFree is the server's reserve override, negative to admit every booking,
// and memory is the host's RAM as SaveBand takes it.
func NewLedger(measure func() (Usage, error), minFree int64, memory uint64) *Ledger {
	return &Ledger{measure: measure, minFree: minFree, memory: memory}
}

// Lines are the lines the ledger holds the filesystem called name, of total
// bytes, to. Saved VM memory lands on the data filesystem, so only that one
// keeps the save band.
func (l *Ledger) Lines(name string, total uint64) Lines {
	if name != DataFilesystem {
		return LinesFor(total, l.minFree, 0)
	}
	return LinesFor(total, l.minFree, l.memory)
}

// Booked is what the writes under way have yet to take of the data
// filesystem: all they booked when it cannot be measured.
func (l *Ledger) Booked() uint64 {
	l.mu.Lock()
	defer l.mu.Unlock()
	data, err := l.measure()
	if err != nil {
		return l.booked
	}
	return l.left(data.FreeBytes)
}

// left is what the bookings have yet to take of free.
func (l *Ledger) left(free uint64) uint64 {
	if free <= l.after {
		return 0
	}
	if rise := free - l.after; rise > l.booked {
		l.risen += rise - l.booked
		l.after = free - l.booked
	}
	return free - l.after
}

// Book sets aside the n bytes the write named what is about to add, until
// release. It is refused with a *Shortage when the data filesystem's free
// space, less what the writes under way have yet to take, would fall below
// the line of class. also lists other filesystems the write lands on, which
// must hold it and the other writes booked on them above their own lines.
func (l *Ledger) Book(class Class, n uint64, what string, also ...Measured) (release func(), err error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	var data Usage
	if l.minFree >= 0 {
		if data, err = l.measure(); err != nil {
			return nil, fmt.Errorf("disk: measure %s: %w", DataFilesystem, err)
		}
		left := l.left(data.FreeBytes)
		if err = l.fits(class, n, what, Measured{Name: DataFilesystem, Usage: data}, left); err != nil {
			return nil, err
		}
		for _, fs := range also {
			if err = l.fits(class, n, what, fs, l.elsewhere); err != nil {
				return nil, err
			}
		}
		l.after = data.FreeBytes - left - n
	}
	elsewhere := uint64(0)
	if len(also) > 0 {
		elsewhere = n
	}
	l.booked, l.elsewhere = l.booked+n, l.elsewhere+elsewhere
	risen := l.risen
	var once sync.Once
	return func() {
		once.Do(func() {
			l.mu.Lock()
			defer l.mu.Unlock()
			if l.minFree >= 0 {
				if now, err := l.measure(); err == nil {
					l.left(now.FreeBytes)
					// The write took at most what free space fell by, and
					// leaves the rest of its booking free for good.
					start := data.FreeBytes + l.risen - risen
					l.after += n - min(n, start-min(start, now.FreeBytes))
				}
			}
			l.booked, l.elsewhere = l.booked-n, l.elsewhere-elsewhere
		})
	}, nil
}

// fits refuses n bytes of class on fs unless they fit above its line with
// booked bytes of its free space still to be taken.
func (l *Ledger) fits(class Class, n uint64, what string, fs Measured, booked uint64) error {
	if fs.TotalBytes == 0 || fs.FreeBytes > fs.TotalBytes {
		return fmt.Errorf("disk: %s disk measurement is invalid", fs.Name)
	}
	lines := l.Lines(fs.Name, fs.TotalBytes)
	if line := lines.of(class); fs.FreeBytes < line || fs.FreeBytes-line < booked || fs.FreeBytes-line-booked < n {
		return &Shortage{Filesystem: fs.Name, What: what, Class: class, Need: n, Free: fs.FreeBytes, Booked: booked, Lines: lines}
	}
	return nil
}
