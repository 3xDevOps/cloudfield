//go:build windows

package attribution

import (
	"os"

	"golang.org/x/sys/windows"
)

// The mode is left on at exit: restoring it would need every caller to
// defer, and cmd.exe and PowerShell both work with it on.
func virtualTerminal(f *os.File) bool {
	h := windows.Handle(f.Fd())
	var mode uint32
	if windows.GetConsoleMode(h, &mode) != nil {
		return false
	}
	return mode&windows.ENABLE_VIRTUAL_TERMINAL_PROCESSING != 0 ||
		windows.SetConsoleMode(h, mode|windows.ENABLE_VIRTUAL_TERMINAL_PROCESSING) == nil
}
