//go:build !linux

package gitengine

import (
	"errors"
	"os"
)

func linkOpenFile(*os.File, string) error {
	return errors.ErrUnsupported
}
