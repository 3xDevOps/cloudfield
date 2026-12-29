// Package linktest puts a host's link through a TCP proxy a test can slow
// down, stall and cut, to see what the host and the primary make of a bad
// network.
package linktest

import (
	"errors"
	"io"
	"net"
	"sync"
	"testing"
	"time"
)

// Proxy forwards every connection made to Addr to a target address.
type Proxy struct {
	ln     net.Listener
	target string

	mu    sync.Mutex
	delay time.Duration
	drop  bool
	// resume is closed when drop ends.
	resume chan struct{}
	conns  map[net.Conn]struct{}
	wg     sync.WaitGroup
}

// New starts a proxy to target on a loopback port; the test's end closes it.
func New(t testing.TB, target string) *Proxy {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("linktest: listen: %v", err)
	}
	p := &Proxy{ln: ln, target: target, resume: make(chan struct{}), conns: map[net.Conn]struct{}{}}
	close(p.resume)
	p.wg.Add(1)
	go p.accept()
	t.Cleanup(p.Close)
	return p
}

// Addr is the address to dial instead of the target.
func (p *Proxy) Addr() string { return p.ln.Addr().String() }

// SetDelay holds every chunk of bytes, in both directions, for d before
// it is forwarded.
func (p *Proxy) SetDelay(d time.Duration) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.delay = d
}

// SetDrop stops forwarding anything, in both directions, while on: the
// connections stay open and their bytes wait, as on a link that went
// quiet, and neither end learns that the other closed. New connections are accepted and wait too.
func (p *Proxy) SetDrop(on bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	switch {
	case on && !p.drop:
		p.resume = make(chan struct{})
	case !on && p.drop:
		close(p.resume)
	}
	p.drop = on
}

// Cut closes every connection open now, as a reset would.
func (p *Proxy) Cut() {
	p.mu.Lock()
	defer p.mu.Unlock()
	for c := range p.conns {
		_ = c.Close()
	}
}

// Close stops the proxy and closes its connections.
func (p *Proxy) Close() {
	_ = p.ln.Close()
	p.SetDrop(false)
	p.Cut()
	p.wg.Wait()
}

func (p *Proxy) accept() {
	defer p.wg.Done()
	for {
		in, err := p.ln.Accept()
		if err != nil {
			return
		}
		p.wg.Add(1)
		go p.serve(in)
	}
}

func (p *Proxy) track(c net.Conn, on bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if on {
		p.conns[c] = struct{}{}
	} else {
		delete(p.conns, c)
	}
}

func (p *Proxy) serve(in net.Conn) {
	defer p.wg.Done()
	p.track(in, true)
	defer p.track(in, false)
	defer in.Close() //nolint:errcheck // proxy end
	out, err := net.DialTimeout("tcp", p.target, 5*time.Second)
	if err != nil {
		return
	}
	p.track(out, true)
	defer p.track(out, false)
	defer out.Close() //nolint:errcheck // proxy end
	done := make(chan struct{}, 2)
	go func() { p.pipe(out, in); done <- struct{}{} }()
	go func() { p.pipe(in, out); done <- struct{}{} }()
	<-done
}

// pipe copies src to dst chunk by chunk, each one waiting out a drop and
// the delay.
func (p *Proxy) pipe(dst, src net.Conn) {
	defer dst.Close() //nolint:errcheck // ends the other direction too
	buf := make([]byte, 32<<10)
	for {
		n, err := src.Read(buf)
		if n > 0 {
			p.mu.Lock()
			delay, resume := p.delay, p.resume
			p.mu.Unlock()
			<-resume
			time.Sleep(delay)
			if _, werr := dst.Write(buf[:n]); werr != nil {
				return
			}
		}
		if err != nil {
			p.mu.Lock()
			resume := p.resume
			p.mu.Unlock()
			<-resume
			if !errors.Is(err, io.EOF) {
				_ = src.Close()
			}
			return
		}
	}
}
