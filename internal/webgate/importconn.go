package webgate

import (
	"io"
	"net"
	"sync"
	"time"
)

// importConn bounds the socket writes of a connection while it carries an
// admitted import: each Write gets the import idle limit, so a client that
// stops reading fails the write (over TLS, every later one too) and the
// handler holding the slot returns. With no import in flight it writes as
// the accepted connection does. It sits below TLS, so it also bounds the
// writes net/http and crypto/tls make on their own, such as 100 Continue
// and a TLS 1.3 key update acknowledgement.
type importConn struct {
	net.Conn
	idle    time.Duration
	mu      sync.Mutex
	imports int
}

// begin also bounds a write already pending when the first import is
// admitted, such as another HTTP/2 reply to a client that stopped reading:
// a deadline applies to I/O in progress.
func (c *importConn) begin() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.imports == 0 {
		if err := c.SetWriteDeadline(time.Now().Add(c.idle)); err != nil {
			return err
		}
	}
	c.imports++
	return nil
}

func (c *importConn) end() {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.imports--; c.imports == 0 {
		_ = c.SetWriteDeadline(time.Time{})
	}
}

func (c *importConn) Write(p []byte) (int, error) {
	c.mu.Lock()
	if c.imports > 0 {
		if err := c.SetWriteDeadline(time.Now().Add(c.idle)); err != nil {
			c.mu.Unlock()
			return 0, err
		}
	}
	c.mu.Unlock()
	return c.Conn.Write(p)
}

// CloseWrite and ReadFrom keep what net/http looks for on a TCP
// connection: a half close before closing, and sendfile for static files.
// No import writes through ReadFrom.
func (c *importConn) CloseWrite() error {
	if cw, ok := c.Conn.(interface{ CloseWrite() error }); ok {
		return cw.CloseWrite()
	}
	return nil
}

func (c *importConn) ReadFrom(r io.Reader) (int64, error) {
	return io.Copy(c.Conn, r)
}

type importListener struct {
	net.Listener
	idle time.Duration
}

func (l importListener) Accept() (net.Conn, error) {
	c, err := l.Listener.Accept()
	if err != nil {
		return nil, err
	}
	return &importConn{Conn: c, idle: l.idle}, nil
}
