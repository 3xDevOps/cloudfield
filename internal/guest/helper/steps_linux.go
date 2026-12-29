package helper

import (
	"slices"
	"sync"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/guest/guestpb"
	"golang.org/x/sys/unix"
)

// bootSteps is how long each step of the helper took, as PID 1 or in one
// call, in the order they ended.
type bootSteps struct {
	mu    sync.Mutex
	steps []*guestpb.Step
}

// begin records the time since the kernel started its clock as the kernel
// step, which holds mounting the helper's disk and loading the helper too,
// and returns where the next step begins.
func (b *bootSteps) begin() time.Time {
	var up unix.Timespec
	if err := unix.ClockGettime(unix.CLOCK_BOOTTIME, &up); err == nil {
		b.add("kernel", time.Duration(up.Nano()))
	}
	return time.Now()
}

// end records name as the time since from and returns where the next step
// begins.
func (b *bootSteps) end(name string, from time.Time) time.Time {
	now := time.Now()
	b.add(name, now.Sub(from))
	return now
}

func (b *bootSteps) add(name string, d time.Duration) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.steps = append(b.steps, &guestpb.Step{Name: name, Micros: uint64(d.Microseconds())})
}

func (b *bootSteps) list() []*guestpb.Step {
	if b == nil {
		return nil
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	return slices.Clone(b.steps)
}
