//go:build !linux

package selfupdate

// carriesACL is hasACL: macOS reads access control lists only through cgo.
func carriesACL(p string) bool { return hasACL(p) }
