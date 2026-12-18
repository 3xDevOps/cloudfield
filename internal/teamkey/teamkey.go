// Package teamkey is the key that names one team in everything a machine
// keeps for it: a folder, a systemd unit, a slice, a firewall set.
package teamkey

import "fmt"

// Key is a team's key. The zero Key is not valid: a caller with no key has
// an error, never a team.
type Key string

// Local is the key of the one team of a self-hosted server.
const Local Key = "tlocal"

// assignedLen is "t" and the twelve characters after it.
const assignedLen = 13

// Parse returns s as a Key, or an error that quotes s.
func Parse(s string) (Key, error) {
	k := Key(s)
	if !k.Valid() {
		return "", fmt.Errorf("team key %q: want %q, or \"t\" and 12 characters of a-z and 2-7", s, Local)
	}
	return k, nil
}

func (k Key) String() string { return string(k) }

// Valid reports whether k is Local or an assigned key. A valid key holds
// only a-z and 2-7, so it is one component of a path and of a systemd unit
// name, where "-" and "/" split.
func (k Key) Valid() bool {
	if k == Local {
		return true
	}
	if len(k) != assignedLen || k[0] != 't' {
		return false
	}
	for i := 1; i < len(k); i++ {
		c := k[i]
		if (c < 'a' || c > 'z') && (c < '2' || c > '7') {
			return false
		}
	}
	return true
}
