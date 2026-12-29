// Package addrlimit bounds the open connections of one address block
// (edgeproto.RateLimitKey) at an edge's public listener.
package addrlimit

import (
	"net"
	"net/netip"
	"sync"

	edgeproto "github.com/cloudfield-ai/cloudfield/internal/edge/proto"
)

// MaxOpen bounds an edge's open connections from one address block. It
// sits far above what an office behind one NAT address holds:
// edgeproto.MaxConnsPerDevice SSH streams per install, plus sign-in pages.
const MaxOpen = 1024

// Limiter counts open connections per address block.
type Limiter struct {
	limit int
	mu    sync.Mutex
	open  map[netip.Prefix]int
}

// New returns a Limiter that lets each address block hold limit open
// connections.
func New(limit int) *Limiter {
	return &Limiter{limit: limit, open: map[netip.Prefix]int{}}
}

// Take counts one more open connection from key, or reports false when key
// is at the limit.
func (l *Limiter) Take(key netip.Prefix) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.open[key] >= l.limit {
		return false
	}
	l.open[key]++
	return true
}

// Release gives back a connection Take counted.
func (l *Limiter) Release(key netip.Prefix) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.open[key]--; l.open[key] <= 0 {
		delete(l.open, key)
	}
}

// Listener wraps ln so that an accepted connection past its address
// block's limit is closed at once, after refused is called.
func (l *Limiter) Listener(ln net.Listener, refused func()) net.Listener {
	return &listener{Listener: ln, l: l, refused: refused}
}

type listener struct {
	net.Listener
	l       *Limiter
	refused func()
}

func (ln *listener) Accept() (net.Conn, error) {
	for {
		conn, err := ln.Listener.Accept()
		if err != nil {
			return nil, err
		}
		key := addrKey(conn.RemoteAddr())
		if ln.l.Take(key) {
			return &addrConn{Conn: conn, release: func() { ln.l.Release(key) }}, nil
		}
		ln.refused()
		_ = conn.Close()
	}
}

func addrKey(a net.Addr) netip.Prefix {
	ap, _ := netip.ParseAddrPort(a.String()) // an unparsable address counts as the zero block
	return edgeproto.RateLimitKey(ap.Addr())
}

// addrConn gives back its address's slot when it is closed.
type addrConn struct {
	net.Conn
	release func()
	once    sync.Once
}

func (c *addrConn) Close() error {
	err := c.Conn.Close()
	c.once.Do(c.release)
	return err
}
