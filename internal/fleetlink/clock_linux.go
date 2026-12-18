package fleetlink

import (
	"errors"
	"fmt"

	"golang.org/x/sys/unix"
)

// ClockSynchronized is nil when the kernel says a time service keeps this
// machine's clock.
func ClockSynchronized() error {
	var tx unix.Timex
	state, err := unix.Adjtimex(&tx)
	if err != nil {
		return fmt.Errorf("cannot tell whether the clock is synchronized: adjtimex: %w", err)
	}
	if state == unix.TIME_ERROR || tx.Status&unix.STA_UNSYNC != 0 {
		return errors.New("the clock is not synchronized and must be: no time service has set it")
	}
	return nil
}
