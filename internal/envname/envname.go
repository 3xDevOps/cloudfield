// Package envname reads a variable under its new CLOUDFIELD_ name, else
// under its CLOUDFIELD_ name.
//
// A name set to the empty string counts as unset, as every reader of an
// CLOUDFIELD_ variable already treats it. When both names are set, the
// CLOUDFIELD_ value wins without a warning.
package envname

import (
	"os"
	"strings"
)

const oldPrefix = "CLOUDFIELD_"

// New is the CLOUDFIELD_ name of old, an CLOUDFIELD_ name.
func New(old string) string {
	return "CLOUDFIELD_" + strings.TrimPrefix(old, oldPrefix)
}

// Names is old and New(old). A process that sets or clears old for a reader
// in a session sets both: a value left under New(old) would win.
func Names(old string) []string {
	return []string{old, New(old)}
}

// Get reads old through getenv: the value of New(old) when it is not empty,
// else the value of old.
func Get(getenv func(string) string, old string) string {
	if v := getenv(New(old)); v != "" {
		return v
	}
	return getenv(old)
}

// Getenv is Get through os.Getenv. It has os.Getenv's signature, so a reader
// that takes a getenv function can be handed it.
func Getenv(old string) string {
	return Get(os.Getenv, old)
}

// Legacy reads old under its CLOUDFIELD_ name alone, as an image older than
// v0.8.7, which knows no CLOUDFIELD_ names, reads it: for checking what a
// rollback to such an image would do.
func Legacy(old string) string {
	return os.Getenv(old)
}

// SetName is the name of the variable Get reads old from: New(old) when it is
// not empty, else old. A message about a set variable names it.
func SetName(getenv func(string) string, old string) string {
	if getenv(New(old)) != "" || getenv(old) == "" {
		return New(old)
	}
	return old
}
