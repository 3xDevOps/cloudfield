//go:build !linux

package acphost

import "os"

// publishNew links staged at path unless path exists, which fails with
// fs.ErrExist; the caller removes the staged name.
func publishNew(staged, path string) error {
	return os.Link(staged, path)
}
