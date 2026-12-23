package localfleet

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"io"
	"log/slog"
	"math/big"
	"net"
	"net/http"
	"sync"
	"time"
)

// requestTimeout bounds one connection's request and one's answer, as the
// machine's own client bounds its call.
const requestTimeout = 30 * time.Second

// Caller is the machine a connection is from, as the host link proved it.
type Caller struct {
	Machine string
	Key     ed25519.PublicKey
}

type callerKey struct{}

// CallerFrom is the machine a request is from, by the connection it came
// on.
func CallerFrom(ctx context.Context) (Caller, bool) {
	c, ok := ctx.Value(callerKey{}).(Caller)
	return c, ok
}

// selfSigned is a certificate for key: a machine pins the key, which it
// verified as the server's SSH host key, and reads nothing else of it.
func selfSigned(key ed25519.PrivateKey) (tls.Certificate, error) {
	template := &x509.Certificate{SerialNumber: big.NewInt(1), NotBefore: time.Unix(0, 0), NotAfter: time.Date(9999, 1, 1, 0, 0, 0, 0, time.UTC)}
	der, err := x509.CreateCertificate(rand.Reader, template, template, key.Public(), key)
	if err != nil {
		return tls.Certificate{}, err
	}
	return tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key}, nil
}

// single is a net.Listener of one connection. Accept blocks after it until
// Close.
type single struct {
	conn chan net.Conn
	done chan struct{}
	once sync.Once
	addr net.Addr
}

func (l *single) Accept() (net.Conn, error) {
	select {
	case c := <-l.conn:
		return c, nil
	case <-l.done:
		return nil, net.ErrClosed
	}
}

func (l *single) Close() error {
	l.once.Do(func() { close(l.done) })
	return nil
}

func (l *single) Addr() net.Addr { return l.addr }

// ServeConn serves the fleet endpoints to caller on conn, and closes conn,
// until either side ends it or ctx does. conn is one channel of caller's
// host connection, whose deadlines do nothing: it is carried over a pipe
// that has them.
func (i *Issuer) ServeConn(ctx context.Context, caller Caller, conn net.Conn) {
	i.ServeOn(ctx, caller, conn, i.Handler())
}

// ServeOn is ServeConn for another handler, which reads the machine with
// CallerFrom. A handler that takes longer than a request may moves its
// deadlines itself.
func (i *Issuer) ServeOn(ctx context.Context, caller Caller, conn net.Conn, handler http.Handler) {
	near, far := net.Pipe()
	var carried sync.WaitGroup
	for _, way := range [2][2]net.Conn{{far, conn}, {conn, far}} {
		carried.Go(func() {
			_, _ = io.Copy(way[0], way[1])
			_ = far.Close()
			_ = conn.Close()
		})
	}
	l := &single{conn: make(chan net.Conn, 1), done: make(chan struct{}), addr: conn.LocalAddr()}
	l.conn <- tls.Server(near, &tls.Config{MinVersion: tls.VersionTLS13, Certificates: []tls.Certificate{i.tls}})
	srv := &http.Server{
		Handler: handler, ReadTimeout: requestTimeout, WriteTimeout: requestTimeout, IdleTimeout: requestTimeout,
		BaseContext: func(net.Listener) context.Context { return context.WithValue(ctx, callerKey{}, caller) },
		ConnState: func(_ net.Conn, s http.ConnState) {
			if s == http.StateClosed {
				_ = l.Close()
			}
		},
		ErrorLog: slog.NewLogLogger(slog.Default().Handler(), slog.LevelDebug),
	}
	stop := context.AfterFunc(ctx, func() { _ = srv.Close() })
	_ = srv.Serve(l)
	stop()
	_ = near.Close()
	carried.Wait()
}
