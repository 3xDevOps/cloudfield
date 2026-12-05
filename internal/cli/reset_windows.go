//go:build windows

package cli

import (
	"errors"
	"syscall"
)

// Windows reports a reset connection as WSAECONNRESET, which is not the
// ECONNRESET constant the syscall package defines for it.
func connReset(err error) bool {
	return errors.Is(err, syscall.WSAECONNRESET) || errors.Is(err, syscall.ECONNRESET)
}
