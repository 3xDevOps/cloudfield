//go:build linux

package server

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"golang.org/x/crypto/ssh"

	"github.com/cloudfield-ai/cloudfield/internal/artifact"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/fleetlink"
	"github.com/cloudfield-ai/cloudfield/internal/gitengine"
	"github.com/cloudfield-ai/cloudfield/internal/hostcall"
	"github.com/cloudfield-ai/cloudfield/internal/hostlink/linkwire"
	"github.com/cloudfield-ai/cloudfield/internal/hostproto/hostpb"
	"github.com/cloudfield-ai/cloudfield/internal/operator"
	"github.com/cloudfield-ai/cloudfield/internal/scheduler"
	"github.com/cloudfield-ai/cloudfield/internal/sshd"
	"github.com/cloudfield-ai/cloudfield/internal/sshd/workerlink"
	"github.com/cloudfield-ai/cloudfield/internal/store"
	"github.com/cloudfield-ai/cloudfield/internal/teamlimit"
	"github.com/cloudfield-ai/cloudfield/internal/vmkind"
	"github.com/cloudfield-ai/cloudfield/internal/workeradmission"
	"github.com/cloudfield-ai/cloudfield/internal/workercapture"
	"github.com/cloudfield-ai/cloudfield/internal/workercheck"
	"github.com/cloudfield-ai/cloudfield/internal/workerlifecycle"
	"github.com/cloudfield-ai/cloudfield/internal/workerplacement"
	"github.com/cloudfield-ai/cloudfield/internal/workerpoint"
	"github.com/cloudfield-ai/cloudfield/internal/workerrecovery"
	"github.com/cloudfield-ai/cloudfield/internal/workerrelease"
	placementv1 "github.com/cloudfield-ai/cloudfield/wire/placement/v1"
	releasev1 "github.com/cloudfield-ai/cloudfield/wire/release/v1"
)

const (
	// workerReadEvery is how soon a read of the team's view that is due,
	// or that failed, is made again.
	workerReadEvery = 10 * time.Second
	// workerReadTimeout bounds one read, from its dial to its answer.
	workerReadTimeout = 30 * time.Second
	// admitRetry is how soon a connection that waits for the first view is
	// tried again.
	admitRetry = 50 * time.Millisecond
)

// workerConn is what the controller asks of a worker's connection, beside
// a create and a first boot.
type workerConn interface {
	comparable
	workeradmission.Calls
	// Admitted is the worker's own stored record of the create of
	// generation of run, for the link's team and controller only.
	Admitted(ctx context.Context, run string, generation int64) (workercheck.Admission, error)
	// Made is Admitted answered only where the worker would first start
	// the VM that create made.
	Made(ctx context.Context, run string, generation int64) (workercheck.Admission, error)
	// Linked returns nil once the connection carries calls, and Thaw
	// lifts the worker's hold on the VMs it has for this controller.
	Linked(ctx context.Context) error
	Thaw(ctx context.Context) error
	// Abort closes the connection. It waits for nothing of the
	// controller's.
	Abort()
}

// workers is one controller's admitted links and the placer that creates
// on them.
type workers[C workerConn] struct {
	scope   workeradmission.Scope
	placing workerplacement.Scope
	control *workeradmission.Control[C]
	placer  *workerplacement.Placer
	// discardsMade has a worker asked to discard a VM that was made and
	// whose first boot is not recorded as done. Only a joined machine
	// takes that, and it decides from its own record.
	discardsMade bool
	// opened is told each worker whose new link carries calls and is
	// thawed; nil is told nothing.
	opened func(worker string)
	// admitWait and certificate are WorkerSessions.AdmitWait and
	// MachineCertificate.
	admitWait   time.Duration
	certificate func(worker string) string
}

// newWorkers composes the admission and placement of cfg under dataDir.
// hostKey is the private half of the server's SSH host key. unused and
// called are workerplacement.Config's, and failed is told each read of the
// team's view that installed none. It dials nothing: Control.Run reads,
// and the placer asks only when it is called.
func newWorkers[C workerConn](cfg WorkerSessions, dataDir string, hostKey ed25519.PrivateKey, policy *operator.Policy,
	unused func(ctx context.Context, scope workerplacement.Scope, session string, generation int64) error,
	called func(ctx context.Context, scope workerplacement.Scope, session string, generation int64) (int64, error), failed func(error)) (*workers[C], error) {
	if len(hostKey) != ed25519.PrivateKeySize || cfg.Epoch < 1 || unused == nil || called == nil {
		return nil, errors.New("sessions on workers need the server's Ed25519 host key, an epoch from 1 and the record of calls made on worker links")
	}
	public := hostKey.Public().(ed25519.PublicKey)
	name := placementv1.ControllerName(public)
	w := &workers[C]{
		scope:   workeradmission.Scope{Operator: cfg.Operator, Cell: cfg.Cell, Team: cfg.Team, ControllerKey: name, Epoch: uint64(cfg.Epoch)},
		placing: workerplacement.Scope{Operator: cfg.Operator, Cell: cfg.Cell, Team: cfg.Team, Controller: name, Epoch: cfg.Epoch},

		discardsMade: cfg.Joined, admitWait: cfg.AdmitWait, certificate: cfg.MachineCertificate,
	}
	limits := cfg.Limits
	if limits == nil {
		limits = placementLimits(policy)
	}
	dir := filepath.Join(dataDir, "workers")
	admission := filepath.Join(dir, "admission")
	if err := os.MkdirAll(admission, 0o700); err != nil {
		return nil, fmt.Errorf("sessions on workers: %w", err)
	}
	source := cfg.Source
	if source == nil {
		connect, host, err := readerConnection(cfg)
		if err != nil {
			return nil, err
		}
		source = func(r workeradmission.Reports) (workeradmission.Source, error) {
			return workeradmission.NewClient(workeradmission.ClientConfig{
				Scope: w.scope, Connect: connect, Host: host, Reports: r, Rand: rand.Reader, Timeout: workerReadTimeout, Retry: workerReadEvery,
			})
		}
	}
	var err error
	if w.control, err = workeradmission.NewControl[C](workeradmission.ControlConfig{
		Anchor: cfg.Anchor, Scope: w.scope, HostKey: public, Reader: cfg.Reader.Pin, Dir: admission, Source: source,
		Failed: failed, Every: workerReadEvery, Timeout: workerReadTimeout, Rand: rand.Reader, Now: time.Now,
	}); err != nil {
		return nil, err
	}
	if w.placer, err = workerplacement.Compose(workerplacement.Parts[C]{
		On: true, Scope: w.placing, Key: hostKey, Service: cfg.Service, Path: cfg.Path,
		Certificate: cfg.Certificate, GetClientCertificate: cfg.GetClientCertificate,
		HoldPath: cfg.HoldPath, FinalizePath: cfg.FinalizePath, ReleaseHoldPath: cfg.ReleaseHoldPath,
		Selector: cfg.Selector, Holder: cfg.Holder,
		Reservations: workerplacement.Dir(filepath.Join(dir, "reservations")), Links: w.control.Links,
		Limits: limits, Unused: unused, Called: called, Now: time.Now, Check: cfg.environmentDispatch(),
	}); err != nil {
		return nil, err
	}
	return w, nil
}

// readerConnection is workeradmission.ClientConfig's Connect and Host for
// cfg.Reader: a connection of its own for each request, accepted only
// from the pinned key, that shows the controller's certificate.
func readerConnection(cfg WorkerSessions) (connect func(context.Context) (*tls.Conn, error), host string, err error) {
	var client *http.Client
	if cfg.GetClientCertificate != nil {
		client, err = cfg.Reader.ClientWithCertificate(cfg.GetClientCertificate)
	} else {
		client, err = cfg.Reader.ClientAs(cfg.Certificate)
	}
	if err != nil {
		return nil, "", err
	}
	u, err := url.Parse(cfg.Reader.URL)
	if err != nil {
		return nil, "", err
	}
	address := u.Host
	if u.Port() == "" {
		address = net.JoinHostPort(u.Hostname(), "443")
	}
	transport := client.Transport.(*http.Transport)
	dial := transport.DialTLSContext
	if dial == nil {
		dial = (&tls.Dialer{Config: transport.TLSClientConfig}).DialContext
	}
	return func(ctx context.Context) (*tls.Conn, error) {
		conn, dialErr := dial(ctx, "tcp", address)
		if dialErr != nil {
			return nil, dialErr
		}
		return conn.(*tls.Conn), nil
	}, u.Host, nil
}

// placementLimits is workerplacement.Config.Limits over the team's signed
// limits: a VM is refused while no signed document is applied, while the
// operator holds the team's starts, and when its own ceilings are above
// the team's. The team's total is the scheduler's to hold and each
// worker's to enforce.
func placementLimits(policy *operator.Policy) func(context.Context, workerplacement.Scope, workerplacement.Request) error {
	return func(_ context.Context, scope workerplacement.Scope, r workerplacement.Request) error {
		st := policy.Status()
		switch {
		case st.SignedSeq == 0:
			return errors.New("no signed limits document is applied to this controller")
		case st.TeamID != scope.Team:
			return fmt.Errorf("the signed limits applied are of team %q", st.TeamID)
		}
		if err := policy.CheckStart(); err != nil {
			return err
		}
		cpu, err := teamlimit.MilliCores(int64(st.Limits.VCPUs))
		switch {
		case err != nil:
			return err
		case cpu > 0 && r.Shape.CPUMillis > cpu:
			return fmt.Errorf("the VM's CPU ceiling is above the team's limit of %d vCPUs", st.Limits.VCPUs)
		case st.Limits.MemoryBytes > 0 && r.Shape.MemoryBytes > st.Limits.MemoryBytes:
			return fmt.Errorf("the VM's memory ceiling is above the team's limit of %d bytes", st.Limits.MemoryBytes)
		}
		return nil
	}
}

// admit opens the link of a worker's connection that brought p, and
// returns the team certificate the worker is to be shown and what ends the
// link once the connection is gone. p.PeerKey is the key the connection's
// own handshake proved. An error admits nothing: the connection is closed
// having been told nothing of the team.
func (w *workers[C]) admit(p workeradmission.Presented, conn C) (teamCertificate string, ended func(), err error) {
	var k *workeradmission.Link[C]
	for until := time.Now().Add(w.admitWait); ; time.Sleep(admitRetry) {
		teamCertificate, err = w.control.TeamCertificate(time.Now())
		// Without its own certificate this server has read no view yet.
		unread := err != nil
		if err == nil {
			k, err = w.control.Open(p, conn, conn.Abort)
		}
		if err == nil {
			break
		}
		for _, pending := range []error{workeradmission.ErrNoLiveRead, workeradmission.ErrChangePending, workeradmission.ErrNotAssigned} {
			unread = unread || errors.Is(err, pending)
		}
		if !unread || !time.Now().Before(until) {
			return "", nil, err
		}
	}
	if w.certificate != nil {
		if certificate := w.certificate(k.Worker); certificate != "" && certificate != p.MachineCertificate {
			if err = w.control.Renew(k.Worker, certificate); err != nil {
				slog.Warn("server: a worker's link keeps the certificate it opened with", "worker", k.Worker, "error", err)
			}
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), workerReadTimeout)
	go func() {
		defer cancel()
		thawErr := w.thaw(ctx, k.Worker, conn)
		switch {
		case thawErr != nil && ctx.Err() == nil:
			slog.Warn("server: the team's VMs on a worker were not thawed after its link opened", "worker", k.Worker, "error", thawErr)
		case thawErr == nil && w.opened != nil:
			w.opened(k.Worker)
		}
	}()
	return teamCertificate, func() {
		cancel()
		w.control.Close(k)
	}, nil
}

// thaw lifts worker's hold on the team's VMs once conn carries calls: a
// worker holds them from its own restart, and from the time its link to
// this controller was lost, until the controller is back on an admitted
// link. Nothing is thawed on a connection that is no longer the link the
// controller admits for worker.
func (w *workers[C]) thaw(ctx context.Context, worker string, conn C) error {
	if err := conn.Linked(ctx); err != nil {
		return err
	}
	switch on, _, err := w.reach(ctx, worker); {
	case err != nil:
		return err
	case on != conn:
		return errors.New("the worker's admitted link is another connection now")
	}
	return conn.Thaw(ctx)
}

// reach is the connection of the link worker has open now, and whether it
// serves existing residents only. It is asked again before every call: a
// link that a review ended carries no later one.
func (w *workers[C]) reach(_ context.Context, worker string) (conn C, residentOnly bool, err error) {
	k, residentOnly, err := w.control.ForResident(w.scope, worker)
	if err != nil {
		return conn, false, err
	}
	return k.Conn, residentOnly, nil
}

func (w *workers[C]) assignedOrder(r workerplacement.Reservation) (workeradmission.Entry, error) {
	order, err := w.control.Assigned(w.scope, r.Worker)
	switch {
	case err != nil:
		return workeradmission.Entry{}, err
	case order.OrderRef != r.OrderRef || order.OrderSeq != uint64(r.Seq):
		return workeradmission.Entry{}, fmt.Errorf("worker %s is not assigned under the order generation %d of session %s was selected with", r.Worker, r.Request.Generation, r.Request.Session)
	}
	return order, nil
}

// staging is what a stage for the create r is of goes out under: the
// order the controller's view assigns the worker r selected now, which
// must be the one r was selected under, and a check that holds only while
// r is still the stored, open reservation of its generation, with the
// same worker, order, create and spec.
func (w *workers[C]) staging(run domain.RunID, r workerplacement.Reservation) (workeradmission.Entry, func(context.Context) error, error) {
	return w.stageBinding(run, r, false)
}

// A closed selection still identifies what must be discarded. It never
// authorizes a new transfer, and a made VM precludes a discard unless
// discardsMade is set and it never started.
func (w *workers[C]) stageBinding(run domain.RunID, r workerplacement.Reservation, discard bool) (workeradmission.Entry, func(context.Context) error, error) {
	none := workeradmission.Entry{}
	generation := r.Request.Generation
	if r.Request.Session != string(run) || r.Worker == "" || r.Request.CreateID == "" || r.Seq < 1 || (r.Closed && !discard) {
		return none, nil, fmt.Errorf("the reservation is no usable selection of a worker for session %s", run)
	}
	order, err := w.assignedOrder(r)
	if err != nil {
		return none, nil, err
	}
	return order, func(context.Context) error {
		now, ok, readErr := w.placer.Reservation(string(run), generation)
		switch {
		case readErr != nil:
			return readErr
		case !ok || (now.Closed && !discard) || (discard && now.Create.State == hostcall.StatusDone && (!w.discardsMade || now.Boot.State == hostcall.StatusDone)) || now.Worker != r.Worker || now.OrderRef != r.OrderRef || now.Seq != r.Seq ||
			now.Request.CreateID != r.Request.CreateID || now.Spec != r.Spec:
			return fmt.Errorf("generation %d of session %s is no longer reserved on worker %s as it was staged for", generation, run, r.Worker)
		}
		return nil
	}, nil
}

// made returns the stored reservation of generation of session once its
// create is answered as made. Closing the dispatch window does not
// invalidate a VM confirmed after its reply was lost.
func (w *workers[C]) made(session string, generation int64) (workerplacement.Reservation, error) {
	r, ok, err := w.placer.Reservation(session, generation)
	switch {
	case err != nil:
		return workerplacement.Reservation{}, err
	case !ok:
		return workerplacement.Reservation{}, fmt.Errorf("no create is reserved for generation %d of session %s", generation, session)
	case r.Closed && r.Create.State != hostcall.StatusDone:
		return workerplacement.Reservation{}, workerplacement.ErrExpired
	case r.Create.State != hostcall.StatusDone:
		return workerplacement.Reservation{}, fmt.Errorf("%w: what is stored of its answer is %q", workerplacement.ErrUnsettled, r.Create.State)
	}
	return r, nil
}

// admitted is what the controller kept of the create of generation of
// session and the record its worker made of it, read from that worker
// alone on the link it has open. A record that is not of the stored
// statement's create is refused: nothing in it is taken on the worker's
// word but when the worker first accepted the create.
func (w *workers[C]) admitted(ctx context.Context, session string, generation int64) (workercapture.Admitted, error) {
	r, err := w.made(session, generation)
	if err != nil {
		return workercapture.Admitted{}, err
	}
	return w.admissionOf(ctx, r)
}

// admissionOf is the worker's stored admission of the create r is of,
// which says that the worker accepted the create and not that it made
// the VM.
func (w *workers[C]) admissionOf(ctx context.Context, r workerplacement.Reservation) (workercapture.Admitted, error) {
	return w.recordOf(ctx, r, func(conn C, session string, generation int64) (workercheck.Admission, error) {
		return conn.Admitted(ctx, session, generation)
	})
}

// madeOf is admissionOf answered only where the worker's own record says
// the create was answered as made, as its first boot requires: what a
// create whose answer was lost is settled on. An older worker refuses the
// ask, and nothing falls back to the admission.
func (w *workers[C]) madeOf(ctx context.Context, r workerplacement.Reservation) (workercapture.Admitted, error) {
	return w.recordOf(ctx, r, func(conn C, session string, generation int64) (workercheck.Admission, error) {
		return conn.Made(ctx, session, generation)
	})
}

func (w *workers[C]) recordOf(ctx context.Context, r workerplacement.Reservation, read func(conn C, session string, generation int64) (workercheck.Admission, error)) (workercapture.Admitted, error) {
	statement, selected := r.Statement()
	if !selected || r.Operator != w.placing.Operator || statement.Cell != w.placing.Cell || statement.Team != w.placing.Team ||
		statement.Controller != w.placing.Controller || statement.Epoch != w.placing.Epoch || statement.CreateID == "" {
		return workercapture.Admitted{}, workerplacement.ErrNoSelection
	}
	session, generation := statement.Session, statement.Generation
	conn, _, err := w.reach(ctx, r.Worker)
	if err != nil {
		return workercapture.Admitted{}, err
	}
	a, err := read(conn, session, generation)
	switch {
	case err != nil:
		return workercapture.Admitted{}, fmt.Errorf("worker %s's record of the create: %w", r.Worker, err)
	case a.Under != workercheck.UnderOrder || a.GrantID != r.OrderRef || a.LeaseID != "" ||
		a.CreateID != statement.CreateID || a.Epoch != statement.Epoch || a.Seq != statement.Seq || a.CreatedAt.IsZero():
		return workercapture.Admitted{}, fmt.Errorf("worker %s's record is not of the create this controller stored for generation %d of session %s", r.Worker, generation, session)
	}
	return workercapture.Admitted{Statement: statement, OrderRef: r.OrderRef, Admission: a}, nil
}

// earlierAdmitted is admitted for a sandbox the team's controller made at
// an earlier epoch under the key this one holds, read only to take that
// sandbox off its worker: to stop it, store its points and release it.
// The reservation is read as that controller stored it. It is answered
// only where the session's record has the sandbox on exactly that worker
// at exactly that generation, the stored create was answered as made and
// its first boot as done, and the worker's own record, read on the link
// this controller holds now, is of exactly that create at the epoch it
// was admitted at. Another key's reservation, a sandbox that never
// started and a record that differs are refused, and nothing is created,
// first started, staged or discarded under what it returns.
func (s *workerSessions) earlierAdmitted(ctx context.Context, run domain.RunID, generation int64) (workercapture.Admitted, error) {
	none := workercapture.Admitted{}
	r, ok, err := s.placer.Superseded(string(run), generation)
	if err != nil {
		return none, err
	}
	p, err := s.db.WorkerPlacement(ctx, run)
	if err != nil {
		return none, err
	}
	statement, selected := r.Statement()
	switch {
	case !ok || !selected || statement.CreateID == "":
		return none, workerplacement.ErrNoSelection
	case r.Operator != s.placing.Operator || statement.Cell != s.placing.Cell || statement.Team != s.placing.Team ||
		statement.Controller != s.placing.Controller || statement.Epoch >= s.placing.Epoch:
		return none, fmt.Errorf("%w: the create of generation %d of session %s is not one this controller's key made at an earlier epoch", workerplacement.ErrReserved, generation, run)
	case r.Create.State != hostcall.StatusDone || r.Boot.State != hostcall.StatusDone:
		return none, fmt.Errorf("%w: the sandbox of generation %d of session %s is not stored as made and first started", workerplacement.ErrSuperseded, generation, run)
	case (p.State != store.WorkerPlaced && p.State != store.WorkerReleasing) || p.Worker != r.Worker || p.Generation != generation:
		return none, fmt.Errorf("%w: the session's record does not have generation %d of session %s on worker %s", workerplacement.ErrSuperseded, generation, run, r.Worker)
	}
	conn, _, err := s.reach(ctx, r.Worker)
	if err != nil {
		return none, err
	}
	a, err := conn.Made(ctx, string(run), generation)
	switch {
	case err != nil:
		return none, fmt.Errorf("worker %s's record of the create: %w", r.Worker, err)
	case a.Under != workercheck.UnderOrder || a.GrantID != r.OrderRef || a.LeaseID != "" ||
		a.CreateID != statement.CreateID || a.Epoch != statement.Epoch || a.Seq != statement.Seq || a.CreatedAt.IsZero():
		return none, fmt.Errorf("worker %s's record is not of the create stored for generation %d of session %s at epoch %d", r.Worker, generation, run, statement.Epoch)
	}
	return workercapture.Admitted{Statement: statement, OrderRef: r.OrderRef, Admission: a}, nil
}

// reserved is nil only while dst is the worker this controller's stored,
// open reservation of dst's session selected for dst's generation. The
// create need not have left yet.
func (w *workers[C]) reserved(_ context.Context, dst workerrecovery.Target) error {
	r, ok, err := w.placer.Reservation(string(dst.Source.Run), dst.Generation)
	switch {
	case err != nil:
		return err
	case !ok || r.Closed || r.Worker == "" || r.Worker != dst.Worker:
		return fmt.Errorf("worker %q is not where generation %d of session %s is reserved", dst.Worker, dst.Generation, dst.Source.Run)
	}
	return nil
}

// The waits of one export of a session's disks from a worker.
var workerExport = linkwire.ExportBudgets{Header: 10 * time.Minute, Idle: time.Minute, Answer: 10 * time.Minute}

// workerSessions is a controller's links to its workers, its placer and
// the lifecycle of its sessions on them.
type workerSessions struct {
	*workers[*sshd.HostConn]
	lifecycle *workerlifecycle.Lifecycle
	db        *store.DB
	// basePack writes the pack of base in ws's repository.
	basePack func(ctx context.Context, ws domain.WorkspaceID, base string, w io.Writer) error
	// saveFiles copies the checkout of a session on a joined machine.
	saveFiles      func(ctx context.Context, run *domain.Run, c artifact.Capture, state artifact.Digest) (leftOut []string, err error)
	recovery       *workerrecovery.Controller
	kept           *workerrelease.Deliveries
	streams        sessionStreams
	packs          *checkoutPacks
	state          workerpoint.Mapping
	class          string
	sandboxImage   string
	lifetime       time.Duration
	joined         bool
	timedRelease   bool
	captureGitOnly bool
	native         *scheduler.Scheduler
	// confirmRelease runs for both ordinary and timed releases.
	confirmRelease releasev1.Confirm
	// environment is Config.Workers.Environment.
	environment         func(ctx context.Context, run, image string) (string, error)
	launchEnvironment   func(context.Context, workerplacement.Reservation, string, string) (WorkerEnvironment, error)
	environmentDefaults func(context.Context, string, string, string) ([]string, string, error)
	// build is what Config.Workers.Build gave, with running the SHA-256
	// of the binary this process was started from; nil where none was
	// given.
	build   *WorkerBuild
	running string
	// replace is what Config.Workers.Replace gave, git the server's git
	// engine once it started and routes the streams' own records.
	replace *WorkerReplace
	git     func() *gitengine.Engine
	routes  *workerStreams[*sshd.HostConn]
	// fleet is what Config.Workers.Fleet gave.
	fleet MachineAssignments
	saved savedSessions
	// removing is the machines a removal is under way of.
	removing removals
	// moved is what the VM runtime gave to be told of a session whose
	// sandbox was handed over to another worker.
	moved atomic.Pointer[func(run string, host domain.HostID, generation int64)]
	// signInRoutes is what the VM runtime gave to be told of sign-ins.
	signInRoutes atomic.Pointer[signInRoutes]
}

// startWorkerSessions composes cfg for the server whose data is under
// dataDir. db syncs every commit and objects is the server's recovery
// storage: the lifecycle refuses every create on any other. git answers
// the server's git engine once that started, and homes runs the file
// service of each session's home.
func startWorkerSessions(cfg WorkerSessions, dataDir string, policy *operator.Policy, db *store.DB, objects *artifact.Folder,
	git func() *gitengine.Engine, homes sessionHomes) (workerLinks, error) {
	if cfg.Joined != (cfg.Fleet != nil) {
		return nil, errors.New("sessions on joined machines need what assigns those machines, and no other sessions take it")
	}
	if cfg.TimedRelease && cfg.ConfirmRelease == nil {
		return nil, errors.New("timed release on workers requires confirmation of recovery copies")
	}
	if cfg.CaptureGitOnly && (cfg.Joined || cfg.TimedRelease || objects == nil) {
		return nil, errors.New("worker Git capture requires recovery storage and excludes joined machines and release")
	}
	if cfg.SandboxImage != "" && (cfg.Joined || cfg.Build == nil || cfg.Holder == nil && (cfg.HoldPath == "" || cfg.FinalizePath == "")) {
		return nil, errors.New("worker sandboxes require a shared worker, a verified build and held selection")
	}
	state := workerpoint.Mapping{Dir: cfg.StateDir, Target: cfg.StateTarget}
	if state.Dir == "" || state.Target == "" || cfg.Class == "" || cfg.Lifetime <= 0 || git == nil || homes == nil {
		return nil, errors.New("sessions on workers need the directory of a session's state disk, the class and the lifetime of a sandbox, the git engine and the homes")
	}
	if cfg.SignIns && (cfg.HoldPath == "" || cfg.FinalizePath == "") {
		return nil, errors.New("sign-ins on workers need the selection service's hold and finalize paths")
	}
	if cfg.LaunchEnvironment != nil || cfg.CheckEnvironment != nil || cfg.EnvironmentDefaults != nil {
		held := cfg.HoldPath != "" && cfg.FinalizePath != ""
		if cfg.Selector != nil {
			held = cfg.Holder != nil
		}
		if cfg.Joined || !held || cfg.Environment == nil || cfg.LaunchEnvironment == nil || cfg.CheckEnvironment == nil || cfg.EnvironmentDefaults == nil {
			return nil, errors.New("shared worker environments need a held selection, a verified image with defaults and launch checks")
		}
	}
	dataDir, err := filepath.Abs(dataDir)
	if err != nil {
		return nil, fmt.Errorf("sessions on workers: %w", err)
	}
	raw, err := os.ReadFile(HostKeyPath(dataDir))
	if err != nil {
		return nil, fmt.Errorf("sessions on workers: read the host key: %w", err)
	}
	parsed, err := ssh.ParseRawPrivateKey(raw)
	if err != nil {
		return nil, fmt.Errorf("sessions on workers: read the host key: %w", err)
	}
	hostKey, ok := parsed.(*ed25519.PrivateKey)
	if !ok {
		return nil, errors.New("sessions on workers: the server's host key is no Ed25519 key")
	}
	w, err := newWorkers[*sshd.HostConn](cfg, dataDir, *hostKey, policy, workerlifecycle.Unused(db), workerlifecycle.Called(db), func(err error) {
		slog.Warn("server: no current view of this team's workers was read; no new worker link or create is admitted", "error", err)
	})
	if err != nil {
		return nil, err
	}
	w.control.OnHeld(linkwire.IsTeamHeld, func(ctx context.Context, conn *sshd.HostConn) error { return conn.Thaw(ctx) })
	dir := filepath.Join(dataDir, "workers")
	scratch := filepath.Join(dir, "scratch")
	if err = os.MkdirAll(scratch, 0o700); err != nil {
		return nil, fmt.Errorf("sessions on workers: %w", err)
	}
	recovery, err := workerrecovery.New(cfg.Team, db, objects, scratch)
	if err != nil {
		return nil, err
	}
	kept, err := workerrelease.OpenDeliveries(filepath.Join(dir, "releases"), cfg.Mark)
	if err != nil {
		return nil, err
	}
	packs := filepath.Join(dir, "packs")
	if err = os.MkdirAll(packs, 0o700); err != nil {
		return nil, fmt.Errorf("sessions on workers: %w", err)
	}
	s := &workerSessions{
		workers: w, db: db, recovery: recovery, kept: kept, packs: &checkoutPacks{dir: packs}, git: git,
		launchEnvironment:   cfg.LaunchEnvironment,
		environmentDefaults: cfg.EnvironmentDefaults,
		// The git engine starts after this does.
		basePack: func(ctx context.Context, ws domain.WorkspaceID, base string, out io.Writer) error {
			engine := git()
			if engine == nil {
				return errors.New("the git engine is not started")
			}
			return engine.BasePack(ctx, ws, base, out)
		},
		saveFiles: func(ctx context.Context, run *domain.Run, c artifact.Capture, state artifact.Digest) ([]string, error) {
			engine := git()
			if engine == nil {
				return nil, errors.New("the git engine is not started")
			}
			return engine.SaveRunning(ctx, run, c, gitengine.SavedState{Point: state, Conversation: run.HarnessSessionID, Keep: func(points ...artifact.Digest) error {
				return db.KeepStatePoints(ctx, run.ID, points...)
			}})
		},
		state: state, class: cfg.Class, lifetime: cfg.Lifetime, joined: cfg.Joined, timedRelease: cfg.TimedRelease, sandboxImage: cfg.SandboxImage,
		captureGitOnly: cfg.CaptureGitOnly,
		environment:    cfg.Environment, fleet: cfg.Fleet, confirmRelease: cfg.ConfirmRelease,
	}
	if s.routes, err = newWorkerStreams[*sshd.HostConn](dataDir, filepath.Join(dir, "streams"), homes, w.reach,
		func(session string, generation int64) (string, error) {
			r, madeErr := w.made(session, generation)
			if kind, _ := vmkind.WorkerSandbox(session); kind == vmkind.Assistant && madeErr == nil {
				madeErr = s.assistantRoute(r)
			}
			return r.Worker, madeErr
		},
		s.servedSpec, s.handed); err != nil {
		return nil, err
	}
	s.streams = s.routes
	if s.lifecycle, err = workerlifecycle.New(workerlifecycle.Config{
		On: true, Scope: w.placing, Records: db, Placer: w.placer,
		Reach: func(ctx context.Context, worker string) (workerlifecycle.Worker, bool, error) {
			_, residentOnly, reachErr := w.reach(ctx, worker)
			if reachErr != nil {
				return nil, false, reachErr
			}
			return workerlink.Resident{Links: w.control.Links, Scope: w.scope, Worker: worker, Budgets: workerExport, Blocks: cfg.Joined}, residentOnly, nil
		},
		Stage: s.stage, StageSaved: s.stageSaved, Unstage: s.unstage,
		StageEnvironment: func(ctx context.Context, r workerplacement.Reservation, spec *hostpb.HostSpec) error {
			return s.stageEnvironment(ctx, r, spec, nil)
		},
		Made: func(ctx context.Context, run domain.RunID, r workerplacement.Reservation) error {
			if r.Request.Session != string(run) {
				return workerplacement.ErrReserved
			}
			_, readErr := w.madeOf(ctx, r)
			return readErr
		},
		LeftNothing: func(ctx context.Context, run domain.RunID, r workerplacement.Reservation) error {
			if r.Request.Session != string(run) {
				return workerplacement.ErrReserved
			}
			return s.leftNothing(ctx, r)
		},
		Routed: s.routed, HandedOver: s.handedOver, Ended: s.streams.Ended, Released: s.released,
		Held:     linkwire.IsTeamHeld,
		Recovery: recovery, Points: db, State: state, KeepLive: cfg.Joined,
		Admitted: func(ctx context.Context, run domain.RunID, generation int64) (workercapture.Admitted, error) {
			a, admitErr := w.admitted(ctx, string(run), generation)
			if errors.Is(admitErr, workerplacement.ErrSuperseded) {
				return s.earlierAdmitted(ctx, run, generation)
			}
			return a, admitErr
		},
		DB: db, Objects: objects, Kept: kept, BeforeRelease: s.beforeRelease,
		Lost: s.lost, Replacement: s.replacement,
		Now: time.Now,
	}); err != nil {
		return nil, err
	}
	if cfg.Replace != nil {
		if cfg.Replace.Loss == nil || cfg.Replace.Confirm == nil || cfg.Replace.Prepared == nil {
			return nil, errors.New("sessions on workers: a replacement needs the proof of a loss, its confirmation and what was prepared")
		}
		replace := *cfg.Replace
		s.replace = &replace
	}
	if cfg.Build != nil {
		if cfg.Build.Artifact == "" || cfg.Build.Fleet == nil || len(cfg.Build.Eligible) == 0 && cfg.Build.Current == nil || cfg.Build.Worker == nil {
			return nil, errors.New("sessions on workers: the build's evidence names its artifact and its workers, and reads the fleet's build and each worker's")
		}
		if s.running, err = fleetlink.BinarySHA256(); err != nil {
			return nil, fmt.Errorf("sessions on workers: read this server's own binary: %w", err)
		}
		// The evidence and its set of workers are this server's from here
		// on: nothing the caller changes later reaches them.
		build := *cfg.Build
		build.Eligible = slices.Clone(cfg.Build.Eligible)
		s.build = &build
	}
	w.opened = s.reconcile
	if cfg.SignIns {
		return newSignInWorkers(s, cfg.Team, dir), nil
	}
	return s, nil
}

// servedSpec is the sum of the spec that the stored, made create of
// generation of session was reserved for, while the session's record
// names that generation on that create's worker now.
func (s *workerSessions) servedSpec(ctx context.Context, session string, generation int64) (string, error) {
	r, err := s.made(session, generation)
	if err != nil {
		return "", err
	}
	// These attempts each have one create and no session row.
	if kind, _ := vmkind.WorkerSandbox(session); kind == vmkind.Assistant {
		return r.Spec, s.assistantRoute(r)
	}
	if vmkind.IsSignIn(session) {
		return r.Spec, nil
	}
	switch p, rowErr := s.db.WorkerPlacement(ctx, domain.RunID(session)); {
	case rowErr != nil:
		return "", rowErr
	case p.State != store.WorkerPlaced || p.Worker != r.Worker || p.Generation != generation:
		return "", fmt.Errorf("session %s is not placed at generation %d on the worker that made it", session, generation)
	}
	return r.Spec, nil
}

func (s *workerSessions) admit(_ context.Context, conn *sshd.HostConn, p workeradmission.Presented) (string, func(), error) {
	return s.workers.admit(p, conn)
}

func (s *workerSessions) run(ctx context.Context) {
	if s.joined {
		s.settleRemovals(ctx, "")
		var wg sync.WaitGroup
		defer wg.Wait()
		wg.Go(func() { s.saveRunning(ctx) })
	}
	s.control.Run(ctx)
}

func (s *workerSessions) linked(worker string) error {
	_, err := s.control.Assigned(s.scope, worker)
	return err
}

func (s *workerSessions) renew(worker, certificate string) error {
	return s.control.Renew(worker, certificate)
}
