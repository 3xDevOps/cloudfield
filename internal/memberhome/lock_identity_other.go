//go:build !linux

package memberhome

import "os"

func repeatsInodes(*os.File) (string, error) { return "", nil }
