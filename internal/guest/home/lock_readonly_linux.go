package home

import (
	"syscall"

	"golang.org/x/sys/unix"
)

// memfd stands in for a read-only share's file; refs counts the
// descriptors opened from it.
type memfd struct {
	node     uint64
	fd, refs int
}

// reopenMemfd opens node's memfd anew, so the descriptor holds locks of its
// own. s.mu is held.
func (l *locks) reopenMemfd(node uint64) (int, *memfd, syscall.Errno) {
	m := l.memfds[node]
	need := 1
	if m == nil {
		need = 2
	}
	if l.fds+need > maxLockFDs {
		return -1, nil, unix.ENOLCK
	}
	if m == nil {
		fd, err := unix.MemfdCreate("home-lock", unix.MFD_CLOEXEC)
		if err != nil {
			return -1, nil, errnoOf(err)
		}
		m = &memfd{node: node, fd: fd}
		l.memfds[node] = m
		l.fds++
	}
	fd, err := unix.Open(procPath(m.fd), unix.O_RDWR|unix.O_CLOEXEC, 0)
	if err != nil {
		l.unref(m)
		return -1, nil, errnoOf(err)
	}
	m.refs++
	l.fds++
	return fd, m, 0
}

func (l *locks) unref(m *memfd) {
	if m.refs == 0 {
		_ = unix.Close(m.fd)
		l.fds--
		delete(l.memfds, m.node)
	}
}
