package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"

	"golang.org/x/crypto/ssh"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/guest/home"
	"github.com/3xDevOps/cloudfield/internal/hosthome"
	"github.com/3xDevOps/cloudfield/internal/hosttunnel"
	"github.com/3xDevOps/cloudfield/internal/selfupdate"
)

// streamConn is what the streams of a session on a worker ask of that
// worker's connection.
type streamConn interface {
	comparable
	OpenGuest(ctx context.Context, extra []byte) (ssh.Channel, error)
}

// sessionHomes runs the file service of a session whose VM is on another
// machine: *hosthome.Manager.
type sessionHomes interface {
	Start(ctx context.Context, runID string, cfg home.Config) error
	Stop(ctx context.Context, runID string) error
}

// workerStreams carries the connections between this controller and the
// VMs of its sessions on certified workers: the streams a VM opens to its
// home and to the sockets its session mounts, and the streams the
// controller opens to a port in the VM.
//
// A stream is carried only for a session this controller serves, on the
// connection that is the admitted link of the worker the session's route
// names, at the route's generation, while the controller's stored create
// of that generation stands on that worker. All of it is asked again for
// each stream. Nothing of who a stream is for is taken from the worker
// beyond the session and generation it names to be looked up, and a
// stream ends with its route and with its connection. A route outlives a
// connection: the VM's clients try again on the worker's next link.
type workerStreams[C streamConn] struct {
	// reach is the connection of the link worker has open now, asked of
	// the links before every stream.
	reach func(ctx context.Context, worker string) (conn C, residentOnly bool, err error)
	// placed is the worker this controller's stored, open reservation
	// holds the made VM of generation of session on.
	placed func(session string, generation int64) (worker string, err error)
	// reserved is the sum of the spec that the stored, made create of
	// generation of session was reserved for, while the session's record
	// names that generation on that create's worker now.
	reserved func(ctx context.Context, session string, generation int64) (spec string, err error)
	// handed is the kept handover this controller's records hold of run
	// from the generation from, and an error where they hold none. It is
	// also an error unless the VM the handover made presents the sockets
	// and home entries the source's did: what was served is carried over
	// as it is.
	handed func(ctx context.Context, run domain.RunID, from int64) (workerHandover, error)
	homes  sessionHomes
	// dir holds one file a served session, so that a restarted controller
	// serves the VMs it left running and a stopped VM boots with what its
	// create was served.
	dir    string
	tunnel *hosttunnel.Primary

	// mu is held over every change of routes and of the tunnel's.
	mu     sync.Mutex
	routes map[string]workerRoute
}

// workerHandover is where a kept handover took a session from and to.
type workerHandover struct {
	FromWorker   string
	ToWorker     string
	ToGeneration int64
}

// workerRoute is what one session's VM is served, as its file under
// workerStreams.dir holds it.
type workerRoute struct {
	Worker     string `json:"worker"`
	Generation int64  `json:"generation"`
	// Spec is the sum of the spec the create of Generation sent, as its
	// reservation keeps it. The spec itself is never stored.
	Spec string `json:"spec,omitempty"`
	// Files is the session's own home, which its unit serves, and nil for
	// a VM with none.
	Files *home.Config `json:"files,omitempty"`
	// Stopped is a route whose VM was stopped: it carries no stream and
	// its home's unit does not run, until Routed.
	Stopped bool `json:"stopped,omitempty"`
	// Sockets is the socket on this machine of each port the session's
	// own mounts forward.
	Sockets map[uint32]string `json:"sockets,omitempty"`
}

// errNoWorkerSession is every refusal of a stream that names a session
// this controller does not serve on the stream's connection. It tells one
// such session from another in nothing.
var errNoWorkerSession = errors.New("no such session")

// newWorkerStreams returns the streams of the sessions whose homes are
// under dataDir, as hosthome serves them, with the routes stored under
// dir. A stored route is of a session Serve was called for and End was
// not; it carries a stream only while its create still stands.
func newWorkerStreams[C streamConn](dataDir, dir string, homes sessionHomes,
	reach func(ctx context.Context, worker string) (C, bool, error),
	placed func(session string, generation int64) (string, error),
	reserved func(ctx context.Context, session string, generation int64) (string, error),
	handed func(ctx context.Context, run domain.RunID, from int64) (workerHandover, error)) (*workerStreams[C], error) {
	s := &workerStreams[C]{reach: reach, placed: placed, reserved: reserved, handed: handed, homes: homes, dir: dir, routes: map[string]workerRoute{}}
	s.tunnel = hosttunnel.NewPrimary(guestOpener[C]{reach: reach}, func(run string) string {
		// Called by the tunnel's Route alone, which runs with mu held.
		if s.routes[run].Files == nil {
			return ""
		}
		return hosthome.Socket(dataDir, run)
	})
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, fmt.Errorf("server: the streams of sessions on workers: %w", err)
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, fmt.Errorf("server: the streams of sessions on workers: %w", err)
	}
	for _, entry := range entries {
		run, ok := strings.CutSuffix(entry.Name(), routeSuffix)
		if !ok {
			continue
		}
		data, readErr := os.ReadFile(filepath.Join(dir, entry.Name()))
		if readErr != nil {
			return nil, fmt.Errorf("server: the stored route of session %s: %w", run, readErr)
		}
		var r workerRoute
		if err = json.Unmarshal(data, &r); err == nil {
			err = r.check()
		}
		if err != nil {
			return nil, fmt.Errorf("server: the stored route of session %s: %w", run, err)
		}
		s.route(run, r)
	}
	return s, nil
}

const routeSuffix = ".json"

func (r workerRoute) check() error {
	if r.Worker == "" || r.Generation < 1 {
		return fmt.Errorf("it names worker %q and generation %d", r.Worker, r.Generation)
	}
	for port, path := range r.Sockets {
		if port == home.Port || port == 0 || !filepath.IsAbs(path) {
			return fmt.Errorf("it forwards port %d to %q, which no route carries", port, path)
		}
	}
	return nil
}

// route puts r in place for run. mu is held, or s is not yet shared.
func (s *workerStreams[C]) route(run string, r workerRoute) {
	s.routes[run] = r
	if r.Stopped {
		s.tunnel.End(run)
		return
	}
	s.tunnel.Route(run, domain.HostID(r.Worker), r.Generation, r.Sockets)
}

// store writes r as the stored route of run.
func (s *workerStreams[C]) store(run, path string, r workerRoute) error {
	data, err := json.Marshal(r)
	if err == nil {
		err = selfupdate.WriteFileAtomic(path, data)
	}
	if err != nil {
		return fmt.Errorf("server: store the route of session %s: %w", run, err)
	}
	return nil
}

func (s *workerStreams[C]) file(run string) (string, error) {
	if run == "" || run != filepath.Base(run) || strings.HasPrefix(run, ".") {
		return "", fmt.Errorf("server: %q is not a session id", run)
	}
	return filepath.Join(s.dir, run+routeSuffix), nil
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

// Serve has this controller answer the streams of the VM of run at
// generation: vm.SessionStager's Serve. spec is the sum of the spec that
// generation's create sent, and must be the one its stored reservation
// keeps. files is the session's own home, served from
// a unit of its own, and nil for a VM with none; ports maps each vsock
// port the session's mounts forward to its socket on this machine. The
// worker is the one this controller's stored create of that generation is
// made on, and with no such create nothing is served.
//
// A generation is served once. Asked again with the same spec, files and
// ports it changes nothing but to serve a route that is stopped, also
// after a restart. Asked with any other, it is an error and what is served
// stays as it is: a spec's sum says nothing of this machine's files and
// sockets, so both are held to what was first served. A later generation
// replaces what was served for run before, whose streams close; an earlier
// one than is stored is refused.
//
// The route is stored as stopped before the home's unit starts and as
// served only once it has: a controller that stops in between finds the
// unit to stop and a route that the same Serve, or Routed, serves.
func (s *workerStreams[C]) Serve(ctx context.Context, run string, generation int64, spec string, files *home.Config, ports map[uint32]string) error {
	path, err := s.file(run)
	if err != nil {
		return err
	}
	worker, err := s.placed(run, generation)
	if err != nil {
		return fmt.Errorf("server: serve the streams of session %s: %w", run, err)
	}
	r := workerRoute{Worker: worker, Generation: generation, Spec: spec, Files: files, Sockets: ports}
	if err = r.check(); err != nil {
		return fmt.Errorf("server: serve the streams of session %s: %w", run, err)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	old, served := s.routes[run]
	if served && old.Generation > generation {
		return fmt.Errorf("server: serve the streams of session %s: generation %d is served, and %d is before it", run, old.Generation, generation)
	}
	switch want, reservedErr := s.reserved(ctx, run, generation); {
	case reservedErr != nil:
		return fmt.Errorf("server: serve the streams of session %s: %w", run, reservedErr)
	case spec == "" || spec != want:
		return fmt.Errorf("server: serve the streams of session %s: the spec is not the one the create of generation %d was reserved for", run, generation)
	}
	if served && old.Generation == generation {
		if !old.serves(r) {
			return fmt.Errorf("server: generation %d of session %s is served already, and not with this spec, home and sockets", generation, run)
		}
		return s.again(ctx, run, path, old)
	}
	if err = s.end(ctx, run, path); err != nil {
		return err
	}
	r.Stopped = true
	if err = s.store(run, path, r); err != nil {
		return err
	}
	s.route(run, r)
	if files != nil {
		if err = s.homes.Start(ctx, run, *files); err != nil {
			return fmt.Errorf("server: serve the home of session %s: %w", run, err)
		}
	}
	r.Stopped = false
	if err = s.store(run, path, r); err != nil {
		return err
	}
	s.route(run, r)
	return nil
}

// serves reports whether r, served already, is what next asks for: the
// same worker, generation, spec, home and sockets. Whether it is stopped
// is not asked.
func (r workerRoute) serves(next workerRoute) bool {
	sameHome := r.Files == nil && next.Files == nil
	if r.Files != nil && next.Files != nil {
		sameHome = r.Files.UID == next.Files.UID && r.Files.GID == next.Files.GID && slices.Equal(r.Files.Shares, next.Files.Shares)
	}
	return r.Worker == next.Worker && r.Generation == next.Generation && r.Spec != "" && r.Spec == next.Spec && sameHome && maps.Equal(r.Sockets, next.Sockets)
}

// Routed is nil once the VM of run at generation on worker is served
// what Serve last took for exactly that generation and worker, while its
// create stands there: the lifecycle asks before each boot. A route that
// Ended stopped is served again, from what is stored; one that is served
// is left as it is. With nothing stored for that generation it is an
// error, and the VM is not to boot.
func (s *workerStreams[C]) Routed(ctx context.Context, run domain.RunID, worker string, generation int64) error {
	path, err := s.file(string(run))
	if err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	r, ok := s.routes[string(run)]
	if !ok || r.Worker != worker || r.Generation != generation {
		return fmt.Errorf("server: nothing is served for generation %d of session %s on worker %q", generation, run, worker)
	}
	switch on, placedErr := s.placed(string(run), generation); {
	case placedErr != nil:
		return fmt.Errorf("server: serve the streams of session %s: %w", run, placedErr)
	case on != worker:
		return fmt.Errorf("server: generation %d of session %s is made on another worker", generation, run)
	}
	return s.again(ctx, string(run), path, r)
}

// again serves r, the route of run, where it is stopped. mu is held.
func (s *workerStreams[C]) again(ctx context.Context, run, path string, r workerRoute) error {
	if !r.Stopped {
		return nil
	}
	// The unit may still run if the stop that stopped the route failed.
	if err := s.homes.Stop(ctx, run); err != nil {
		return fmt.Errorf("server: stop the home of session %s: %w", run, err)
	}
	if r.Files != nil {
		if err := s.homes.Start(ctx, run, *r.Files); err != nil {
			return fmt.Errorf("server: serve the home of session %s: %w", run, err)
		}
	}
	r.Stopped = false
	if err := s.store(run, path, r); err != nil {
		return err
	}
	s.route(run, r)
	return nil
}

// Ended closes every stream of run and stops its home, once its VM of
// generation stopped, and keeps what is stored for Routed at its next
// boot. A route of another generation is left alone.
func (s *workerStreams[C]) Ended(ctx context.Context, run domain.RunID, generation int64) error {
	path, err := s.file(string(run))
	if err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	r, ok := s.routes[string(run)]
	if !ok || r.Generation != generation {
		return nil
	}
	r.Stopped = true
	if err = s.store(string(run), path, r); err != nil {
		return err
	}
	s.route(string(run), r)
	if err = s.homes.Stop(ctx, string(run)); err != nil {
		return fmt.Errorf("server: stop the home of session %s: %w", run, err)
	}
	return nil
}

// End closes every stream of run, stops its home and forgets what is
// stored for it: when its VM is released, removed or lost, and when a
// create is refused after Serve. An error leaves the stored route, and
// End is to be called again.
func (s *workerStreams[C]) End(ctx context.Context, run string) error {
	path, err := s.file(run)
	if err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.end(ctx, run, path)
}

// HandedOver serves the VM of run at generation to on worker from what
// is stored for the generation from, which a kept handover left: the
// same session's own home and sockets, which no worker named. The move
// is stored, stopped, before anything of the destination is served, and
// the source's streams close with it. It is refused, with the source's
// route as it was, unless the records hold a handover of run from that
// generation and the stored route's worker to exactly that worker and
// generation, and the stored create of the destination stands there.
// Asked again for the same handover, it serves what is not yet served
// and changes nothing else.
func (s *workerStreams[C]) HandedOver(ctx context.Context, run domain.RunID, from int64, worker string, to int64) error {
	path, err := s.file(string(run))
	if err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	switch on, placedErr := s.placed(string(run), to); {
	case placedErr != nil:
		return fmt.Errorf("server: serve session %s after its handover: %w", run, placedErr)
	case worker == "" || on != worker:
		return fmt.Errorf("server: generation %d of session %s is not made on worker %q", to, run, worker)
	}
	r, ok := s.routes[string(run)]
	if !ok || r.Generation != to || r.Worker != worker {
		if !ok || r.Generation != from || to <= from {
			return fmt.Errorf("server: nothing is stored for generation %d of session %s to serve generation %d from", from, run, to)
		}
		h, handedErr := s.handed(ctx, run, from)
		switch {
		case handedErr != nil:
			return fmt.Errorf("server: serve session %s after its handover: %w", run, handedErr)
		case h.FromWorker != r.Worker || h.ToWorker != worker || h.ToGeneration != to:
			return fmt.Errorf("server: the handover kept of generation %d of session %s is not from its worker to generation %d on worker %q", from, run, to, worker)
		}
		r = workerRoute{Worker: worker, Generation: to, Files: r.Files, Sockets: r.Sockets, Stopped: true}
		if err = s.store(string(run), path, r); err != nil {
			return err
		}
		s.route(string(run), r)
	}
	return s.again(ctx, string(run), path, r)
}

// Released does End for run once its VM of generation is released or
// handed over. What is stored for another generation is left alone.
func (s *workerStreams[C]) Released(ctx context.Context, run domain.RunID, generation int64) error {
	path, err := s.file(string(run))
	if err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if r, ok := s.routes[string(run)]; !ok || r.Generation != generation {
		return nil
	}
	return s.end(ctx, string(run), path)
}

// EndWorker does End for every session served on worker: when the worker
// is removed or confirmed lost, never because its connection ended.
func (s *workerStreams[C]) EndWorker(ctx context.Context, worker string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	var errs []error
	for run, r := range s.routes {
		if r.Worker != worker {
			continue
		}
		path, err := s.file(run)
		if err == nil {
			err = s.end(ctx, run, path)
		}
		errs = append(errs, err)
	}
	return errors.Join(errs...)
}

// end is End with mu held. The home's unit is stopped whether or not a
// route says it runs: a unit outlives the controller that started it.
func (s *workerStreams[C]) end(ctx context.Context, run, path string) error {
	delete(s.routes, run)
	s.tunnel.End(run)
	if err := s.homes.Stop(ctx, run); err != nil {
		return fmt.Errorf("server: stop the home of session %s: %w", run, err)
	}
	if err := os.Remove(path); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("server: forget the route of session %s: %w", run, err)
	}
	return nil
}

// routed is the route of run while conn may carry a stream of it at
// generation: conn is the link its worker has open now and the create
// stands on that worker.
func (s *workerStreams[C]) routed(ctx context.Context, conn C, run string, generation int64) (workerRoute, error) {
	s.mu.Lock()
	r, ok := s.routes[run]
	s.mu.Unlock()
	if !ok || r.Stopped || r.Generation != generation {
		return workerRoute{}, errNoWorkerSession
	}
	on, _, err := s.reach(ctx, r.Worker)
	if err != nil || on != conn {
		return workerRoute{}, errNoWorkerSession
	}
	if worker, placedErr := s.placed(run, generation); placedErr != nil || worker != r.Worker {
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
	s.tunnel.Stream(ctx, domain.HostID(r.Worker), nc)
}

// DialGuest opens a stream to port in the VM of run, on the link its
// worker has open now, while the create of the route's generation stands
// there. Close the connection when done.
func (s *workerStreams[C]) DialGuest(ctx context.Context, run string, port uint32) (net.Conn, error) {
	s.mu.Lock()
	r, ok := s.routes[run]
	s.mu.Unlock()
	if !ok || r.Stopped {
		return nil, fmt.Errorf("%w: %s", hosttunnel.ErrNoRoute, run)
	}
	switch worker, err := s.placed(run, r.Generation); {
	case err != nil:
		return nil, fmt.Errorf("server: open port %d of session %s: %w", port, run, err)
	case worker != r.Worker:
		return nil, fmt.Errorf("server: open port %d of session %s: generation %d is made on another worker", port, run, r.Generation)
	}
	return s.tunnel.DialGuest(ctx, run, port)
}
