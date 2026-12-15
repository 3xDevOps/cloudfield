// Package home is the file service of a session VM. The host serves the
// member home, and every other host file a VM mounts, to the helper's FUSE
// filesystem over vsock, by path: the guest keeps every inode, so a VM saved
// and restored keeps its open files and working directories, which virtio-fs
// cannot. docs/vm-guest.md describes it.
package home

import (
	"path"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// The guest sends these with every call, as gRPC metadata. The operation's
// id is the mount's boot id and the operation's number, "<boot>-<n>"; the
// attempt counts from 1; every operation numbered below done-below has
// finished in the guest, so its result is never asked for again.
const (
	OpIDKey      = "cloudfield-op-id"
	AttemptKey   = "cloudfield-attempt"
	DoneBelowKey = "cloudfield-op-done-below"
	// ServiceKey names one run of the service: it sends its id in the
	// header of every reply, and the guest sends with every attempt of an
	// operation the id it last heard before the first attempt.
	ServiceKey = "cloudfield-service"
	// LocksKey is sent by a guest that holds locks: "<service>.<lock_gen>",
	// the run of the service and the generation it took them under. A call
	// that changes a file is refused when its stamp is not the current one.
	LocksKey = "cloudfield-locks"
)

// LockLease is how long the service keeps the locks of a guest it has not
// heard a lock call from. It is hostproto.Grace, within which a host and
// its primary must hear each other for their link to count as up;
// docs/vm-guest.md states the pair.
const LockLease = 30 * time.Second

// Port is the vsock port the helper reaches the service on; Cloud
// Hypervisor relays it to the host socket <vsock socket>_1023.
const Port = 1023

// Share is one host file or directory the service exposes. With Subpath set
// it is Source/Subpath, resolved beneath Source on every request, so a
// symlink there never leads out of Source. Hidden are paths relative to
// Source that the service answers as absent, with everything beneath them:
// a lookup, a listing, an open or a rename onto one finds nothing there.
type Share struct {
	Source   string   `json:"source"`
	Subpath  string   `json:"subpath,omitempty"`
	ReadOnly bool     `json:"read_only,omitempty"`
	Hidden   []string `json:"hidden,omitempty"`
}

// hides reports whether rel, a clean path relative to the share's root,
// names one of its hidden paths or a path beneath one.
func (s Share) hides(rel string) bool {
	if len(s.Hidden) == 0 || rel == "" {
		return false
	}
	full := path.Join(s.Subpath, rel)
	for _, h := range s.Hidden {
		if h = path.Clean(h); full == h || strings.HasPrefix(full, h+"/") {
			return true
		}
	}
	return false
}

// Config is what one VM's service serves. Every file the VM sees is owned
// by UID and GID, and every file it creates is created as them: the guest
// never chooses a host owner.
type Config struct {
	Shares []Share `json:"shares"`
	UID    uint32  `json:"uid"`
	GID    uint32  `json:"gid"`
}

// Reserve is the free space the service leaves on the server's data
// filesystem, the one holding Dir, where the member home lives: while it has
// less free than disk.Reserve gives for MinFree, the server's
// --min-free-disk, no file a VM writes takes more space. A negative MinFree
// turns that off, as it does the server's own disk checks.
type Reserve struct {
	Dir     string
	MinFree int64
}

// maxPath is Linux's PATH_MAX.
const maxPath = 4096

// split parses a service path: share is -1 for the root, and rel is the
// clean relative path inside the share, "" for its root.
func split(p string, shares int) (share int, rel string, ok bool) {
	if p == "" {
		return -1, "", true
	}
	if len(p) > maxPath || strings.ContainsRune(p, 0) {
		return 0, "", false
	}
	first, rel, nested := strings.Cut(p, "/")
	i, err := strconv.Atoi(first)
	if err != nil || i < 0 || i >= shares || strconv.Itoa(i) != first {
		return 0, "", false
	}
	if nested && (rel == "." || !filepath.IsLocal(rel) || path.Clean(rel) != rel) {
		return 0, "", false
	}
	return i, rel, true
}
