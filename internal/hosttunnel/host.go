package hosttunnel

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"os"
	"sync"
	"time"

	"golang.org/x/crypto/ssh"
	"golang.org/x/time/rate"

	"github.com/cloudfield-ai/cloudfield/internal/guest"
)

// guestPorts are the ports in a VM the primary may open: the helper's API,
// its git service and the development browser.
var guestPorts = map[uint32]bool{guest.APIPort: true, guest.GitPort: true, guest.BrowserPort: true}

// VMs is what the host's end asks of the host's engine.
type VMs interface {
	// Vsock returns the vsock device of the VM of run when that VM is at
	// generation, and an error saying why not otherwise.
	Vsock(run string, generation int64) (string, error)
}

// Dialer is a VMs that connects a guest stream itself, for one that has
// more to settle than where the VM's device is. Its error is all the
// primary is told of why a stream was refused.
type Dialer interface {
	DialGuest(ctx context.Context, run string, generation int64, port uint32) (net.Conn, error)
}

// Router is a VMs that opens the stream of a connection a VM made itself,
// on the link that VM's streams go to, with extra as the stream's payload.
// The stream ends with the context it returns.
type Router interface {
	OpenStream(run string, generation int64, extra []byte) (ssh.Channel, context.Context, error)
}

// Host is a host's end of the tunnel: hostlink.ServeOptions.Tunnel.
type Host struct {
	refusals *rate.Limiter
	vms      VMs

	mu sync.Mutex
	// open opens a stream on the current link, which ends with linkCtx;
	// nil while there is none.
	open    func(extra []byte) (ssh.Channel, error)
	linkCtx context.Context
	link    uint64
}

func NewHost(vms VMs) *Host {
	return &Host{refusals: rate.NewLimiter(rate.Every(5*time.Second), 1), vms: vms}
}

// Guest takes a guest stream the primary opened: it connects it to the
// port in the VM itself, so the primary sends no CONNECT.
func (h *Host) Guest(ctx context.Context, nc ssh.NewChannel) {
	t, err := parseTarget(nc.ExtraData())
	if err != nil {
		_ = nc.Reject(ssh.Prohibited, err.Error())
		return
	}
	if !guestPorts[t.Port] {
		_ = nc.Reject(ssh.Prohibited, fmt.Sprintf("port %d is not one the primary may open in a VM", t.Port))
		return
	}
	conn, reason, err := h.dial(ctx, t)
	if err != nil {
		_ = nc.Reject(reason, err.Error())
		return
	}
	ch, reqs, err := nc.Accept()
	if err != nil {
		_ = conn.Close()
		return
	}
	go ssh.DiscardRequests(reqs)
	pipe(ctx, ch, conn)
}

// dial connects to t's port in its VM, within dialTimeout, and names the
// SSH reason of a refusal.
func (h *Host) dial(ctx context.Context, t Target) (net.Conn, ssh.RejectionReason, error) {
	if d, ok := h.vms.(Dialer); ok {
		timed, cancel := context.WithTimeout(ctx, dialTimeout)
		defer cancel()
		conn, err := d.DialGuest(timed, t.RunID, t.Generation, t.Port)
		return conn, ssh.Prohibited, err
	}
	vsock, err := h.vms.Vsock(t.RunID, t.Generation)
	if err != nil {
		return nil, ssh.Prohibited, err
	}
	timed, cancel := context.WithTimeout(ctx, dialTimeout)
	defer cancel()
	conn, err := guest.DialVsock(timed, vsock, t.Port)
	return conn, ssh.ConnectionFailed, err
}

// stream opens the stream of a connection the VM of t made: on the link a
// Router names, or on the host's one link. The stream ends with the
// context it returns.
func (h *Host) stream(t Target) (ssh.Channel, context.Context, error) {
	if r, ok := h.vms.(Router); ok {
		return r.OpenStream(t.RunID, t.Generation, t.payload())
	}
	h.mu.Lock()
	open, ctx := h.open, h.linkCtx
	h.mu.Unlock()
	if open == nil {
		return nil, nil, errors.New("hosttunnel: this host has no link")
	}
	ch, err := open(t.payload())
	return ch, ctx, err
}

// Linked takes the way to open streams on a new link until ctx ends.
func (h *Host) Linked(ctx context.Context, open func(extra []byte) (ssh.Channel, error)) {
	h.mu.Lock()
	h.link++
	link := h.link
	h.open = open
	h.linkCtx = ctx
	h.mu.Unlock()
	context.AfterFunc(ctx, func() {
		h.mu.Lock()
		if h.link == link {
			h.open, h.linkCtx = nil, nil
		}
		h.mu.Unlock()
	})
}

// Listen listens on each socket path of sockets, by vsock port, for the
// connections the VM of run at generation makes to that port on the host,
// and carries each to the primary. A connection made while the host has
// no link, or that the primary refuses, is closed at once: the client in
// the VM tries again. Close the result when the VM stops.
func (h *Host) Listen(run string, generation int64, sockets map[uint32]string) (io.Closer, error) {
	var lns listeners
	for port, path := range sockets {
		_ = os.Remove(path)
		ln, err := net.Listen("unix", path)
		if err != nil {
			_ = lns.Close()
			return nil, fmt.Errorf("hosttunnel: listen for port %d of session %s: %w", port, run, err)
		}
		lns = append(lns, ln)
		t := Target{RunID: run, Generation: generation, Port: port}
		go h.accept(ln, t)
	}
	return lns, nil
}

// accept takes ln's connections until ln is closed. A failed Accept, such
// as running out of file descriptors, is tried again after a pause, as
// net/http does, so a burst does not stop the port for good.
func (h *Host) accept(ln net.Listener, t Target) {
	pause := 5 * time.Millisecond
	for {
		conn, err := ln.Accept()
		if errors.Is(err, net.ErrClosed) {
			return
		}
		if err != nil {
			time.Sleep(pause)
			pause = min(2*pause, time.Second)
			continue
		}
		pause = 5 * time.Millisecond
		go h.carry(conn, t)
	}
}

func (h *Host) carry(conn net.Conn, t Target) {
	ch, ctx, err := h.stream(t)
	if err != nil {
		if h.refusals.Allow() {
			slog.Warn("hosttunnel: cannot open stream to primary", "run", t.RunID, "generation", t.Generation, "port", t.Port, "error", err)
		}
		_ = conn.Close()
		return
	}
	pipe(ctx, ch, conn)
}

type listeners []net.Listener

func (l listeners) Close() error {
	var errs []error
	for _, ln := range l {
		errs = append(errs, ln.Close())
	}
	return errors.Join(errs...)
}
