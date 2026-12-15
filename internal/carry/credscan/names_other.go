//go:build !linux

package credscan

import "io/fs"

// OtherNames reports whether the file behind info has a second name.
func OtherNames(fs.FileInfo) bool { return false }
