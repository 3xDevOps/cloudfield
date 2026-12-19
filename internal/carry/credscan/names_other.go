//go:build !linux

package credscan

import "io/fs"

// otherNames reports whether the file behind info has a second name.
func otherNames(fs.FileInfo) bool { return false }
