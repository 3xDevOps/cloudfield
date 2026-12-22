package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"path/filepath"
	"sync"

	"golang.org/x/crypto/ssh"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/guest/home"
	"github.com/3xDevOps/cloudfield/internal/hosthome"
	"github.com/3xDevOps/cloudfield/internal/hosttunnel"
)

// streamConn is what the streams of a session on a worker ask of that
// worker's connection.
type streamConn interface {
	comparable
	OpenGuest(ctx context.Context, extra []byte) (ssh.Channel, error)
}

// workerStreams carries the connections between this controller and the
// VMs of its sessions on certified workers: the streams a VM opens to its
// home and to the sockets its session mounts, and the streams the
// controller opens to a port in the VM.
//
// A stream is carried only for a session this controller routed, on the
// connection that is the admitted link of the worker the route names, at
// the route's generation, while the controller's stored create of that
// generation stands on that worker. All of it is asked again for each
// stream. Nothing of who a stream is for is taken from the worker beyond
// the session and generation it names to be looked up, and a stream ends
// with its route and with its connection.
type workerStreams[C streamConn] struct {
	// reach is the connection of the link worker has open now, asked of
	// the links before every stream.
	reach func(ctx context.Context, worker string) (conn C, residentOnly bool, err error)
	// placed is the worker this controller's stored, open reservation
	// holds the made VM of generation of session on.
	placed func(session string, generation int64) (worker string, err error)
	tunnel *hosttunnel.Primary

	mu     sync.Mutex
	routes map[string]workerRoute
}

type workerRoute struct {
	worker     string
	generation int64
}

// errNoWorkerSession is every refusal of a stream that names a session
// this controller does not route on the stream's connection. It tells one
// such session from another in nothing.
var errNoWorkerSession = errors.New("no such session")

// newWorkerStreams returns the streams of the sessions whose homes are
// served under dataDir, as hosthome serves them. It routes nothing until
// Route.
func newWorkerStreams[C streamConn](dataDir string,
	reach func(ctx context.Context, worker string) (C, bool, error),
	placed func(session string, generation int64) (string, error)) *workerStreams[C] {
	s := &workerStreams[C]{reach: reach, placed: placed, routes: map[string]workerRoute{}}
	s.tunnel = hosttunnel.NewPrimary(guestOpener[C]{reach: reach}, func(run string) string { return hosthome.Socket(dataDir, run) })
	return s
}

// guestOpener opens a guest stream on the link a worker has open at that
// moment. The tunnel names a worker as a host.
type guestOpener[C streamConn] struct {
	reach func(ctx context.Context, worker string) (C, bool, error)
}

func (o guestOpener[C]) OpenHostGuest(ctx context.Context, host domain.HostID, extra []byte) (ssh.Channel, error) {
	conn, _, err := o.reach(ctx, string(host))
	if err != nil {
		return nil, err
	}
	return conn.OpenGuest(ctx, extra)
}

// Route admits the streams of the VM of run at generation on worker.
// sockets maps each vsock port the session's mounts forward to the socket
// it reaches on this machine, as the session's own spec gives them; the
// home's port is the route's own and reaches the session's home unit. A
// route is made only for a create this controller stored as made on that
// worker, and replaces an earlier route of run, whose streams close.
func (s *workerStreams[C]) Route(run domain.RunID, worker string, generation int64, sockets map[uint32]string) error {
	for port, path := range sockets {
		if port == home.Port || port == 0 || !filepath.IsAbs(path) {
			return fmt.Errorf("server: session %s forwards port %d to %q, which no route carries", run, port, path)
		}
	}
	if err := s.stands(string(run), worker, generation); err != nil {
		return fmt.Errorf("server: route the streams of session %s: %w", run, err)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.routes[string(run)] = workerRoute{worker: worker, generation: generation}
	s.tunnel.Route(string(run), domain.HostID(worker), generation, sockets)
	return nil
}

// End closes every stream of run and forgets its route: when its VM
// stops, is released or is lost.
func (s *workerStreams[C]) End(run domain.RunID) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.routes, string(run))
	s.tunnel.End(string(run))
}

// EndWorker does End for every session routed on worker.
func (s *workerStreams[C]) EndWorker(worker string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for run, r := range s.routes {
		if r.worker == worker {
			delete(s.routes, run)
		}
	}
	s.tunnel.EndHost(domain.HostID(worker))
}

// stands is nil while this controller's stored create of generation of
// run is made, open and on worker.
func (s *workerStreams[C]) stands(run, worker string, generation int64) error {
	on, err := s.placed(run, generation)
	switch {
	case err != nil:
		return err
	case worker == "" || on != worker:
		return fmt.Errorf("generation %d of the session is not made on worker %q", generation, worker)
	}
	return nil
}

// routed is the route of run while conn may carry a stream of it at
// generation: conn is the link its worker has open now and the create
// stands.
func (s *workerStreams[C]) routed(ctx context.Context, conn C, run string, generation int64) (workerRoute, error) {
	s.mu.Lock()
	r, ok := s.routes[run]
	s.mu.Unlock()
	if !ok || r.generation != generation {
		return workerRoute{}, errNoWorkerSession
	}
	on, _, err := s.reach(ctx, r.worker)
	if err != nil || on != conn {
		return workerRoute{}, errNoWorkerSession
	}
	if err = s.stands(run, r.worker, generation); err != nil {
		return workerRoute{}, errNoWorkerSession
	}
	return r, nil
}

// Stream takes a stream a VM opened on conn, an admitted worker's
// connection: sshd.Config.WorkerStreams. It is refused, the same way for
// every session conn may not carry, before anything is dialed.
func (s *workerStreams[C]) Stream(ctx context.Context, conn C, nc ssh.NewChannel) {
	var t hosttunnel.Target
	if err := json.Unmarshal(nc.ExtraData(), &t); err != nil {
		_ = nc.Reject(ssh.Prohibited, errNoWorkerSession.Error())
		return
	}
	r, err := s.routed(ctx, conn, t.RunID, t.Generation)
	if err != nil {
		_ = nc.Reject(ssh.Prohibited, err.Error())
		return
	}
	s.tunnel.Stream(ctx, domain.HostID(r.worker), nc)
}

// DialGuest opens a stream to port in the VM of run, on the link its
// worker has open now. Close the connection when done.
func (s *workerStreams[C]) DialGuest(ctx context.Context, run domain.RunID, port uint32) (net.Conn, error) {
	s.mu.Lock()
	r, ok := s.routes[string(run)]
	s.mu.Unlock()
	if !ok {
		return nil, fmt.Errorf("%w: %s", hosttunnel.ErrNoRoute, run)
	}
	if err := s.stands(string(run), r.worker, r.generation); err != nil {
		return nil, fmt.Errorf("server: open port %d of session %s: %w", port, run, err)
	}
	return s.tunnel.DialGuest(ctx, string(run), port)
}
