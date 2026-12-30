package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"maps"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"golang.org/x/crypto/ssh"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/guest/home"
	"github.com/cloudfield-ai/cloudfield/internal/hosthome"
	"github.com/cloudfield-ai/cloudfield/internal/hosttunnel"
	"github.com/cloudfield-ai/cloudfield/internal/selfupdate"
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
	Restore(ctx context.Context, runID string, cfg home.Config) error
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
	// from the generation from, and an error where they hold none. That
	// the VM the handover made presents the home and the sockets the
	// source's did is the caller's of Hold to have checked: only a held
	// VM is handed over to.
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
	// unchecked holds the homes loaded from disk until their first
	// admitted home stream checks that the unit survived.
	unchecked map[string]bool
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
	Native     *workerNativeHome `json:"native,omitempty"`
	Worker     string            `json:"worker"`
	Generation int64             `json:"generation"`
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
	// Held is the VM that is taking this one's place while its handover
	// is not recorded yet, and nil where there is none. The rest of the
	// route stays the VM it replaces: what a retry or a kept handover
	// goes on.
	Held *workerHeld `json:"held,omitempty"`
}

// Only the locations of the selected conversation survive the launch.
type workerNativeHome struct {
	Harness, Guest, Source, CWD string
}

// workerHeld is the VM of a later generation, on another worker, that a
// route's home and sockets are served to in its place until the session
// is handed over or the replacement is given up.
type workerHeld struct {
	Worker     string `json:"worker"`
	Generation int64  `json:"generation"`
	// Spec is the sum of the spec its create sent.
	Spec string `json:"spec"`
	// Served is set once the home's unit runs for it.
	Served bool `json:"served,omitempty"`
}

// active is the VM whose streams r carries: the held one while there is
// one, and never both.
func (r workerRoute) active() (worker string, generation int64) {
	if r.Held != nil {
		return r.Held.Worker, r.Held.Generation
	}
	return r.Worker, r.Generation
}

// carries reports whether r carries any stream now.
func (r workerRoute) carries() bool {
	if r.Held != nil {
		return r.Held.Served
	}
	return !r.Stopped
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
	s := &workerStreams[C]{reach: reach, placed: placed, reserved: reserved, handed: handed, homes: homes, dir: dir, routes: map[string]workerRoute{}, unchecked: map[string]bool{}}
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
		// A VM that was held in another's place when this controller
		// stopped carries nothing until Hold is asked again, by a caller
		// that checked it against its records anew.
		if r.Held != nil {
			held := *r.Held
			held.Served = false
			r.Held = &held
		}
		if !r.Stopped && r.Files != nil {
			s.unchecked[run] = true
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
	if h := r.Held; h != nil && (h.Worker == "" || h.Worker == r.Worker || h.Generation <= r.Generation || h.Spec == "") {
		return fmt.Errorf("it holds worker %q at generation %d in place of worker %q at generation %d", h.Worker, h.Generation, r.Worker, r.Generation)
	}
	return nil
}

// route puts r in place for run. mu is held, or s is not yet shared.
func (s *workerStreams[C]) route(run string, r workerRoute) {
	s.routes[run] = r
	if r.Stopped {
		delete(s.unchecked, run)
	}
	if !r.carries() {
		s.tunnel.End(run)
		return
	}
	worker, generation := r.active()
	s.tunnel.Route(run, domain.HostID(worker), generation, r.Sockets)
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
	return s.serve(ctx, run, generation, spec, files, ports, nil)
}

func (s *workerStreams[C]) serve(ctx context.Context, run string, generation int64, spec string, files *home.Config, ports map[uint32]string, native *workerNativeHome) error {
	path, err := s.file(run)
	if err != nil {
		return err
	}
	worker, err := s.placed(run, generation)
	if err != nil {
		return fmt.Errorf("server: serve the streams of session %s: %w", run, err)
	}
	r := workerRoute{Worker: worker, Generation: generation, Spec: spec, Files: files, Sockets: ports, Native: native}
	if err = r.check(); err != nil {
		return fmt.Errorf("server: serve the streams of session %s: %w", run, err)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	old, served := s.routes[run]
	if served && old.Held != nil {
		return fmt.Errorf("server: serve the streams of session %s: generation %d is held in place of what is served", run, old.Held.Generation)
	}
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
	return r.Worker == next.Worker && r.Generation == next.Generation && r.Spec != "" && r.Spec == next.Spec &&
		sameHome(r.Files, next.Files) && maps.Equal(r.Sockets, next.Sockets) &&
		(r.Native == nil && next.Native == nil || r.Native != nil && next.Native != nil && *r.Native == *next.Native)
}

// sameHome reports whether a and b are one home: both none, or both the
// same owner's with the same shares in the same order. No home is not an
// empty one.
func sameHome(a, b *home.Config) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	return a.UID == b.UID && a.GID == b.GID && slices.Equal(a.Shares, b.Shares)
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
	if !ok || r.Held != nil || r.Worker != worker || r.Generation != generation {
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
	if r.Held != nil {
		return fmt.Errorf("server: generation %d of session %s is held in place of generation %d, whose route is kept", r.Held.Generation, run, generation)
	}
	return s.stopRoute(ctx, string(run), path, r)
}

// stopRoute keeps both generations until the unit confirms the stop. mu is held.
func (s *workerStreams[C]) stopRoute(ctx context.Context, run, path string, r workerRoute) error {
	if r.Held != nil {
		held := *r.Held
		held.Served = false
		r.Held = &held
	}
	r.Stopped = true
	if err := s.store(run, path, r); err != nil {
		return err
	}
	s.route(run, r)
	if err := s.homes.Stop(ctx, run); err != nil {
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

// Hold serves the home and the sockets of run to the VM of generation to
// on worker, which is taking the place of the VM of generation from
// before the session is handed over to it: a VM that is made again boots
// with its home. What is stored of the VM it replaces stays as it is, and
// carries no stream while the other is held: its streams close, and one
// route is carried at a time. The held VM is stored before anything is
// served to it, so a controller that stops in between finds it.
//
// It is refused, with the route as it was, unless a route of exactly the
// generation from is stored, nothing else is held in its place, and the
// stored create of the generation to stands on worker, another machine
// than the route's. spec is the sum of the spec that create sent, which
// its caller holds to its reservation. Asked again with the same values
// it serves what is not yet served and changes nothing else: so it is
// after a restart, when nothing is carried for a held VM until it is
// asked.
func (s *workerStreams[C]) Hold(ctx context.Context, run domain.RunID, from int64, worker string, to int64, spec string) error {
	path, err := s.file(string(run))
	if err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	switch on, placedErr := s.placed(string(run), to); {
	case placedErr != nil:
		return fmt.Errorf("server: hold session %s for its replacement: %w", run, placedErr)
	case worker == "" || on != worker:
		return fmt.Errorf("server: generation %d of session %s is not made on worker %q", to, run, worker)
	}
	r, ok := s.routes[string(run)]
	held := workerHeld{Worker: worker, Generation: to, Spec: spec}
	switch {
	case !ok || r.Generation != from || to <= from || worker == r.Worker || spec == "":
		return fmt.Errorf("server: nothing is stored for generation %d of session %s that generation %d on worker %q may take the place of", from, run, to, worker)
	case r.Held != nil && (r.Held.Worker != worker || r.Held.Generation != to || r.Held.Spec != spec):
		return fmt.Errorf("server: generation %d of session %s is held already, in place of generation %d", r.Held.Generation, run, from)
	case r.Held != nil && r.Held.Served:
		return nil
	}
	// The unit serves the same home to either VM: it is started only
	// where the route it was started for is stopped.
	start := r.Stopped
	r.Held = &held
	if err = s.store(string(run), path, r); err != nil {
		return err
	}
	s.route(string(run), r)
	if start {
		if err = s.homes.Stop(ctx, string(run)); err != nil {
			return fmt.Errorf("server: stop the home of session %s: %w", run, err)
		}
		if r.Files != nil {
			if err = s.homes.Start(ctx, string(run), *r.Files); err != nil {
				return fmt.Errorf("server: serve the home of session %s: %w", run, err)
			}
		}
	}
	held.Served = true
	r.Held, r.Stopped = &held, false
	if err = s.store(string(run), path, r); err != nil {
		return err
	}
	s.route(string(run), r)
	return nil
}

// Unhold gives up the VM of generation to that Hold serves in place of
// run's: its streams close, the home's unit stops, and the route of the
// VM it would have replaced stays stored, stopped, for the next Hold.
// With nothing held it changes nothing.
func (s *workerStreams[C]) Unhold(ctx context.Context, run domain.RunID, to int64) error {
	path, err := s.file(string(run))
	if err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	r, ok := s.routes[string(run)]
	switch {
	case !ok || r.Held == nil:
		return nil
	case r.Held.Generation != to:
		return fmt.Errorf("server: generation %d of session %s is held, not %d", r.Held.Generation, run, to)
	}
	if err = s.stopRoute(ctx, string(run), path, r); err != nil {
		return err
	}
	r.Held, r.Stopped = nil, true
	if err = s.store(string(run), path, r); err != nil {
		return err
	}
	s.route(string(run), r)
	return nil
}

// HandedOver makes the VM of run at generation to on worker, which Hold
// serves in place of the generation from, the session's own once its
// handover is kept. Its streams stay open: nothing is served anew. It is
// refused, with the route as it was, unless exactly that VM is held, the
// records hold a handover of run from that generation and the stored
// route's worker to exactly that worker and generation, and the stored
// create of the destination stands there. A handover of a VM that was
// never held moves no route. Asked again for the same handover, it
// serves what is not yet served and changes nothing else.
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
	if ok && r.Held == nil && r.Generation == to && r.Worker == worker {
		return s.again(ctx, string(run), path, r)
	}
	if !ok || r.Generation != from || r.Held == nil || r.Held.Worker != worker || r.Held.Generation != to {
		return fmt.Errorf("server: generation %d of session %s on worker %q is not held in place of generation %d", to, run, worker, from)
	}
	h, handedErr := s.handed(ctx, run, from)
	switch {
	case handedErr != nil:
		return fmt.Errorf("server: serve session %s after its handover: %w", run, handedErr)
	case h.FromWorker != r.Worker || h.ToWorker != worker || h.ToGeneration != to:
		return fmt.Errorf("server: the handover kept of generation %d of session %s is not from its worker to generation %d on worker %q", from, run, to, worker)
	}
	next := workerRoute{Worker: worker, Generation: to, Spec: r.Held.Spec, Files: r.Files, Sockets: r.Sockets, Stopped: !r.Held.Served}
	if err = s.store(string(run), path, next); err != nil {
		return err
	}
	// The tunnel carries the held VM's streams already: they stay.
	s.routes[string(run)] = next
	return s.again(ctx, string(run), path, next)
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
	r, ok := s.routes[string(run)]
	if !ok || r.Generation != generation {
		return nil
	}
	if r.Held != nil {
		return fmt.Errorf("server: generation %d of session %s is held in place of generation %d, whose route is kept", r.Held.Generation, run, generation)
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
	if r, ok := s.routes[run]; ok {
		if err := s.stopRoute(ctx, run, path, r); err != nil {
			return err
		}
	} else if err := s.homes.Stop(ctx, run); err != nil {
		return fmt.Errorf("server: stop the home of session %s: %w", run, err)
	}
	if err := os.Remove(path); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("server: forget the route of session %s: %w", run, err)
	}
	delete(s.routes, run)
	return nil
}

// routed is the route of run while conn may carry a stream of it at
// generation: conn is the link its worker has open now and the create
// stands on that worker.
func (s *workerStreams[C]) routed(ctx context.Context, conn C, run string, generation int64) (workerRoute, error) {
	s.mu.Lock()
	r, ok := s.routes[run]
	s.mu.Unlock()
	worker, active := r.active()
	if !ok || !r.carries() || active != generation {
		return workerRoute{}, errNoWorkerSession
	}
	on, _, err := s.reach(ctx, worker)
	if err != nil || on != conn {
		return workerRoute{}, errNoWorkerSession
	}
	if made, placedErr := s.placed(run, generation); placedErr != nil || made != worker {
		return workerRoute{}, errNoWorkerSession
	}
	return r, nil
}

// restoreHome serializes the check with route changes. A guest retries
// the stream if the unit could not start or its socket is not ready yet.
func (s *workerStreams[C]) restoreHome(ctx context.Context, run string, admitted workerRoute) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.unchecked[run] {
		return nil
	}
	r := s.routes[run]
	worker, generation := r.active()
	on, active := admitted.active()
	if !r.carries() || worker != on || generation != active || r.Files != admitted.Files {
		return errNoWorkerSession
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	if r.Held == nil {
		spec, err := s.reserved(ctx, run, generation)
		if err != nil || spec == "" || spec != r.Spec {
			return errNoWorkerSession
		}
	}
	if err := s.homes.Restore(ctx, run, *r.Files); err != nil {
		slog.Warn("server: restore a session home", "session", run, "error", err)
		return errNoWorkerSession
	}
	delete(s.unchecked, run)
	return nil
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
	if err == nil && t.Port == home.Port && r.Files != nil {
		err = s.restoreHome(ctx, t.RunID, r)
	}
	if err != nil {
		_ = nc.Reject(ssh.Prohibited, err.Error())
		return
	}
	worker, _ := r.active()
	s.tunnel.Stream(ctx, domain.HostID(worker), nc)
}

// DialGuest opens a stream to port in the VM of run at generation, on the
// link its worker has open now, while that is the VM the route carries
// and its create stands there. A VM held in another's place is reached
// only by its own generation, and the one it replaces by none. Close the
// connection when done.
func (s *workerStreams[C]) DialGuest(ctx context.Context, run string, generation int64, port uint32) (net.Conn, error) {
	s.mu.Lock()
	r, ok := s.routes[run]
	s.mu.Unlock()
	if !ok || !r.carries() {
		return nil, fmt.Errorf("%w: %s", hosttunnel.ErrNoRoute, run)
	}
	worker, active := r.active()
	if active != generation {
		return nil, fmt.Errorf("%w: %s at generation %d", hosttunnel.ErrNoRoute, run, generation)
	}
	switch made, err := s.placed(run, generation); {
	case err != nil:
		return nil, fmt.Errorf("server: open port %d of session %s: %w", port, run, err)
	case made != worker:
		return nil, fmt.Errorf("server: open port %d of session %s: generation %d is made on another worker", port, run, generation)
	}
	return s.tunnel.DialGuest(ctx, run, port)
}
