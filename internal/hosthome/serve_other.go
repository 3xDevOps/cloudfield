//go:build !linux

package hosthome

import (
	"errors"

	"github.com/3xDevOps/cloudfield/internal/guest/home"
)

func serve(string, home.Config, home.Reserve) error {
	return errors.New("vm home: the file service runs only on Linux")
}
