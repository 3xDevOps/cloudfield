// Package gitview runs git in a view of one session checkout: mount, PID,
// IPC and network namespaces of its own, the mount namespace's root an
// otherwise empty read-only folder holding only the paths the caller
// names, git's own files, /dev/null and /dev/urandom.
package gitview

// Command is the server subcommand that sets up a view and starts git in it.
const Command = "git-view"

// Failed is the helper's exit status when it cannot set up a view, which
// no git answer uses.
const Failed = 125

// Bind is one path of a view: git finds Source at Target, read-only unless
// Write. A NoFollow bind is a folder inside a read-only one, read-write
// where the kernel can mount it following no link, else read-only. A
// NoSymfollow bind is read-only, and the kernel follows no link inside it;
// a view that has one needs Linux 5.14.
type Bind struct {
	Target, Source               string
	Write, NoFollow, NoSymfollow bool
}

// View is what a git sees besides its own files, /dev/null and /dev/urandom.
type View struct {
	Binds []Bind
}
