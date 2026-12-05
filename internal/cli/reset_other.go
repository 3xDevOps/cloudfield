//go:build !windows

package cli

import (
	"errors"
	"syscall"
)

func connReset(err error) bool { return errors.Is(err, syscall.ECONNRESET) }
