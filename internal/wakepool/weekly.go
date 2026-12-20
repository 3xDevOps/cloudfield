package wakepool

import (
	"errors"
	"fmt"
	"math"
	"math/bits"
	"time"
)

// SlowAfter is the longest a wake may wait for a floor and not count as
// slow: a wait of exactly SlowAfter is not slow.
const SlowAfter = time.Second

const (
	// MinAllowance and MaxAllowance bound the wake allowance a weekly step
	// leaves, in thousandths.
	MinAllowance = 100
	MaxAllowance = whole
	// allowanceStep is how far one week moves the allowance.
	allowanceStep = 100
	// slowPerWake is the wakes per slow wake at the target: one in a
	// hundred.
	slowPerWake = 100
)

// Week counts the wakes admitted in one week and how many of them waited
// longer than SlowAfter. The caller stores it.
type Week struct {
	Wakes, Slow uint64
}

// Add counts one admitted wake's wait (Decision.Wait where Measured is
// set).
func (w Week) Add(wait time.Duration) (Week, error) {
	if wait < 0 {
		return w, fmt.Errorf("wakepool: a wake waited %s, want 0 or more", wait)
	}
	if w.Wakes == math.MaxUint64 {
		return w, errors.New("wakepool: the week's wake count is full")
	}
	w.Wakes++
	if wait > SlowAfter {
		w.Slow++
	}
	return w, nil
}

// Allowance is the wake allowance in thousandths and the last week a step
// was taken for, 0 before the first. The caller stores it and numbers the
// weeks upward from 1.
type Allowance struct {
	Thousandths int64
	Week        uint64
}

// Step moves the allowance for one completed week's counts: down a step
// where fewer than one wake in a hundred was slow, up a step where more
// were, and not at all at exactly one in a hundred or with no wake. A week
// already taken, or one before it, changes nothing. While enabled is false
// the allowance stands as the caller set it and the week is taken all the
// same, so no week from before stepping was turned on moves it later.
func (a Allowance) Step(week uint64, counts Week, enabled bool) (Allowance, error) {
	switch {
	case a.Thousandths < MinAllowance || a.Thousandths > MaxAllowance:
		return a, fmt.Errorf("wakepool: the wake allowance is %d thousandths, want %d to %d", a.Thousandths, MinAllowance, MaxAllowance)
	case week == 0:
		return a, errors.New("wakepool: weeks are numbered from 1")
	case counts.Slow > counts.Wakes:
		return a, fmt.Errorf("wakepool: %d slow wakes of %d", counts.Slow, counts.Wakes)
	}
	if week <= a.Week {
		return a, nil
	}
	a.Week = week
	if !enabled {
		return a, nil
	}
	hi, lo := bits.Mul64(counts.Slow, slowPerWake)
	switch {
	case hi == 0 && lo < counts.Wakes:
		a.Thousandths = max(a.Thousandths-allowanceStep, MinAllowance)
	case hi > 0 || lo > counts.Wakes:
		a.Thousandths = min(a.Thousandths+allowanceStep, MaxAllowance)
	}
	return a, nil
}
