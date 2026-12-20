//go:build !aix && !darwin && !dragonfly && !freebsd && !linux && !netbsd && !openbsd && !solaris

package carry

import "io/fs"

const openNoFollow = 0

func hasOtherNames(fs.FileInfo) bool {
	return false
}
