// Package chanconn carries gRPC over one SSH channel of a host's link, on
// both the primary and the host side.
package chanconn

import (
	"context"
	"errors"
	"net"
	"sync"
	"sync/atomic"
	"time"

	"golang.org/x/crypto/ssh"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/connectivity"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/status"
)

// Conn is an ssh.Channel as a net.Conn. Deadlines are no-ops: the link's
// heartbeat, not a socket timeout, decides when the connection is dead,
// and closing the Conn closes the channel.
type Conn struct {
	ssh.Channel
	local, remote net.Addr
	once          sync.Once
	done          chan struct{}
}

// New wraps ch; local and remote are the SSH connection's addresses.
func New(ch ssh.Channel, local, remote net.Addr) *Conn {
	return &Conn{Channel: ch, local: local, remote: remote, done: make(chan struct{})}
}

// Close closes the channel. gRPC closes its connection when the transport
// over it ends, so Done tells its owner the calls are over.
func (c *Conn) Close() error {
	c.once.Do(func() { close(c.done) })
	return c.Channel.Close()
}

// Done is closed once the Conn is.
func (c *Conn) Done() <-chan struct{} { return c.done }

func (c *Conn) LocalAddr() net.Addr              { return c.local }
func (c *Conn) RemoteAddr() net.Addr             { return c.remote }
func (c *Conn) SetDeadline(time.Time) error      { return nil }
func (c *Conn) SetReadDeadline(time.Time) error  { return nil }
func (c *Conn) SetWriteDeadline(time.Time) error { return nil }

// Listener hands out one Conn, then blocks in Accept until closed, which
// is what a grpc.Server serving a single connection needs.
type Listener struct {
	conn chan net.Conn
	done chan struct{}
	once sync.Once
	addr net.Addr
}

// Listen returns a Listener whose one connection is c.
func Listen(c *Conn) *Listener {
	l := &Listener{conn: make(chan net.Conn, 1), done: make(chan struct{}), addr: c.local}
	l.conn <- c
	return l
}

func (l *Listener) Accept() (net.Conn, error) {
	select {
	case c := <-l.conn:
		return c, nil
	case <-l.done:
		return nil, net.ErrClosed
	}
}

func (l *Listener) Close() error {
	l.once.Do(func() { close(l.done) })
	return nil
}

func (l *Listener) Addr() net.Addr { return l.addr }

// Client is a gRPC client connection over c alone: once c closes, every
// call on it fails with Unavailable and none dials again, also once the
// connection is closed, which gRPC answers with Canceled. It never goes
// idle: gRPC's idle mode would close c after 30 minutes without a call.
func Client(c *Conn) (*grpc.ClientConn, error) {
	var used atomic.Bool
	return grpc.NewClient("passthrough:///link",
		grpc.WithTransportCredentials(insecure.NewCredentials()),
		grpc.WithIdleTimeout(0),
		grpc.WithUnaryInterceptor(func(ctx context.Context, method string, req, reply any, cc *grpc.ClientConn, invoke grpc.UnaryInvoker, opts ...grpc.CallOption) error {
			err := invoke(ctx, method, req, reply, cc, opts...)
			if status.Code(err) == codes.Canceled && cc.GetState() == connectivity.Shutdown {
				return status.Error(codes.Unavailable, "chanconn: the channel is closed")
			}
			return err
		}),
		grpc.WithContextDialer(func(context.Context, string) (net.Conn, error) {
			if used.Swap(true) {
				return nil, errors.New("chanconn: the channel is closed")
			}
			return c, nil
		}))
}
