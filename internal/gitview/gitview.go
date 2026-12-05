// Package gitview runs git in a view of one session checkout: a mount
// namespace of its own whose root is an otherwise empty read-only folder
// holding only the paths the caller names, git's own files, /dev/null and
// /dev/urandom.
package gitview

// Command is the server subcommand that sets up a view and starts git in it.
const Command = "git-view"

// Bind is one path of a view: git finds Source at Target, read-only unless
// Write.
type Bind struct {
	Target, Source string
	Write          bool
}

// View is what a git sees besides its own files, /dev/null and /dev/urandom.
type View struct {
	Binds []Bind
}
