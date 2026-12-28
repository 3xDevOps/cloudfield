package hostcall

import (
	"errors"

	"github.com/cloudfield-ai/cloudfield/internal/hostproto/hostpb"
)

// Class is the line a host had no room past when it refused a start. A
// caller that is not the host's own learns the class and never a figure of
// the machine.
type Class string

const (
	ClassCPU    Class = "cpu"
	ClassMemory Class = "memory"
	ClassDisk   Class = "disk"
	// ClassTeam is the team's own limits.
	ClassTeam Class = "team"
)

// Valid reports whether c is one of the classes.
func (c Class) Valid() bool {
	switch c {
	case ClassCPU, ClassMemory, ClassDisk, ClassTeam:
		return true
	}
	return false
}

// NoRoom is a refusal for want of room of one class. Its words are the
// host's own and may hold the machine's figures.
type NoRoom struct {
	Class Class
	Err   error
}

func (n *NoRoom) Error() string { return n.Err.Error() }
func (n *NoRoom) Unwrap() error { return n.Err }

// ClassOf is the class of the refusal err, read from a NoRoom in it and
// never from its words: empty when it has none.
func ClassOf(err error) Class {
	var n *NoRoom
	if errors.As(err, &n) && n.Class.Valid() {
		return n.Class
	}
	return ""
}

// classOf is the class reply may carry: one of the classes, of a refusal.
func classOf(reply *hostpb.CallReply) string {
	if reply.GetStatus() != StatusRefused || !Class(reply.GetRefusedClass()).Valid() {
		return ""
	}
	return reply.GetRefusedClass()
}
