//go:build !linux

package carry

import "io/fs"

func otherNames(fs.FileInfo) bool { return false }
