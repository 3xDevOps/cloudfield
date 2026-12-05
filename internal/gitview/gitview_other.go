//go:build !linux

package gitview

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
)

var errLinuxOnly = errors.New("git view: needs Linux")

// Git starts git in views, which only Linux has.
type Git struct{}

// New refuses: a view needs Linux.
func New(string, string, View) (*Git, error) { return nil, errLinuxOnly }

// Command is never reached: New refuses.
func (*Git) Command(context.Context, View, ...string) *exec.Cmd { panic(errLinuxOnly) }

// Main refuses.
func Main([]string) int {
	_, _ = fmt.Fprintln(os.Stderr, errLinuxOnly)
	return Failed
}
