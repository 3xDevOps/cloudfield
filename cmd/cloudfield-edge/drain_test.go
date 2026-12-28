package main

import (
	"context"
	"net"
	"net/http"
	"sync"
	"testing"
)

// onceClosed is a listener whose Accept blocks until it is closed and whose
// second Close fails as a TCP listener's does.
type onceClosed struct {
	accepting chan struct{}
	closed    chan struct{}
	again     chan struct{}
	once      sync.Once
	twice     sync.Once
}

func (l *onceClosed) Accept() (net.Conn, error) {
	l.accepting <- struct{}{}
	<-l.closed
	return nil, net.ErrClosed
}

func (l *onceClosed) Close() error {
	first := false
	l.once.Do(func() { close(l.closed); first = true })
	if first {
		return nil
	}
	l.twice.Do(func() { close(l.again) })
	return &net.OpError{Op: "close", Net: "tcp", Err: net.ErrClosed}
}

func (l *onceClosed) Addr() net.Addr { return &net.TCPAddr{} }

// A stop closes the public listener and then shuts down the server that
// serves on it. When the server has not yet seen the listener close, its
// Shutdown closes it again: that second close must not turn a clean stop
// into a failed one, which made the process exit 1 on SIGTERM.
func TestWaitAndDrainAllowsTheServerToCloseThePublicListenerAgain(t *testing.T) {
	public := &onceClosed{accepting: make(chan struct{}, 1), closed: make(chan struct{}), again: make(chan struct{})}
	// Holds Serve's return until Shutdown has closed the listener again, so
	// Shutdown finds it still registered.
	held := &heldListener{Listener: public, release: public.again}
	web := &http.Server{}
	served := make(chan error, 1)
	go func() { served <- web.Serve(held) }()
	<-public.accepting

	ctx, stop := context.WithCancel(context.Background())
	stop()
	err := waitAndDrain(ctx, stop, make(chan error), func(context.Context) error { return nil }, public, web, &http.Server{})
	<-served
	if err != nil {
		t.Fatalf("a stop that closed the public listener twice failed: %v", err)
	}
}

// heldListener keeps Accept from returning its error until release closes.
type heldListener struct {
	net.Listener
	release chan struct{}
}

func (l *heldListener) Accept() (net.Conn, error) {
	conn, err := l.Listener.Accept()
	if err != nil {
		<-l.release
	}
	return conn, err
}
