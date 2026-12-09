//go:build !windows

package attribution

import "os"

func virtualTerminal(*os.File) bool { return true }
