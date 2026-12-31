package workeradmission

import (
	"context"
	"crypto/ed25519"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/hostproto/hostpb"
)

var (
	ErrNoLink        = errors.New("no admitted link from this worker is open")
	ErrResidentOnly  = errors.New("the link serves existing residents only")
	ErrChangePending = errors.New("a change was signalled and no read begun since has installed")
)

// Presented is what a worker's connection brought. PeerKey is the key the
// worker proved it holds on that connection, taken from the connection's
// own handshake. The order is the worker's claim of what it dialed under.
type Presented struct {
	PeerKey            ed25519.PublicKey
	MachineCertificate string
	OrderAction        Action
	OrderRef           string
	OrderEpoch         uint64
	OrderSeq           uint64
}

type LinksConfig struct {
	Reader *Reader
	// Identity returns the identity keys in force at now.
	Identity func(now time.Time) []ed25519.PublicKey
	// Controller returns this controller's own scope and the dates of the
	// team certificate that gives it, as ControllerCertificate read them.
	Controller func(now time.Time) (Scope, Validity, error)
	// Held reports a signalled change that no later read has answered:
	// Refresher.Held. It is asked after Admit, so a change signalled while
	// Admit waited for the Reader counts. It holds new links and creates
	// only.
	Held func() bool
	Now  func() time.Time
}

// Link is one admitted connection from a worker. Conn is whatever carries
// calls on it, as the caller of Open gave it.
type Link[C any] struct {
	Conn   C
	Worker string

	candidate Candidate
	// presented is what the connection brought, read again under the
	// identity keys in force before each create.
	presented Presented
	admission Admission
	shut      func()
	// residentOnly is what the last Review said, with Links.mu held.
	residentOnly bool
}

// Links holds the admitted links of one controller, one a worker. A link
// carries a call only through ForCreate or ForResident, which ask the
// Reader again each time.
type Links[C any] struct {
	cfg LinksConfig

	// mu is taken before the Reader's lock and held from a link's
	// admission until it is registered, so Review finds every link that an
	// earlier view admitted.
	mu    sync.Mutex
	links map[string]*Link[C]
	// cut holds the links that ended until shutCut ran their shut, which
	// it does with mu released.
	cut []*Link[C]
	// held and thaw are what OnHeld gave.
	held func(error) bool
	thaw func(context.Context, C) error
}

func NewLinks[C any](cfg LinksConfig) (*Links[C], error) {
	if cfg.Reader == nil || cfg.Identity == nil || cfg.Controller == nil || cfg.Held == nil || cfg.Now == nil {
		return nil, errors.New("workeradmission: incomplete links config")
	}
	return &Links[C]{cfg: cfg, links: map[string]*Link[C]{}}, nil
}

// OnHeld has a create and a first boot that a worker answers as held,
// which is every error held reports, lift the hold with thaw on the very
// connection that answered and go out there once more, unchanged. It is
// set before any link opens. Without it such an answer is the call's
// error.
func (l *Links[C]) OnHeld(held func(error) bool, thaw func(ctx context.Context, conn C) error) {
	l.held, l.thaw = held, thaw
}

// row is the installed view's entry for worker. Only Admit says whether it
// may be used.
func (r *Reader) row(worker string) (Entry, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.st.View == nil {
		return Entry{}, false
	}
	return r.st.View.entry(worker)
}

// Open admits the connection of the worker whose machine certificate
// verifies for the key the connection proved, under the order it claims,
// and registers its link. An earlier link from the same worker ends. shut
// shuts the connection: it runs once, with no lock held, when the link
// ends, and never for a link that was refused. Until Open returned a link
// the connection carries nothing and is told nothing of the team. The
// certificate is read again just before the link is registered, so an
// identity key that changed while Open ran opens no link.
func (l *Links[C]) Open(p Presented, conn C, shut func()) (*Link[C], error) {
	if shut == nil {
		return nil, errors.New("workeradmission: a link needs what shuts its connection")
	}
	now := l.cfg.Now()
	m, err := machineCertificate(p.MachineCertificate, p.PeerKey, l.cfg.Identity(now))
	if err != nil {
		return nil, err
	}
	scope, cert, err := l.cfg.Controller(now)
	if err != nil {
		return nil, fmt.Errorf("this controller's certificate: %w", err)
	}
	k := &Link[C]{Conn: conn, Worker: m.worker, shut: shut, presented: p, candidate: Candidate{
		Controller: scope, ControllerCert: cert,
		Worker: m.worker, WorkerOperator: m.operator, WorkerCell: m.cell, WorkerCert: m.valid,
		OrderAction: p.OrderAction, OrderRef: p.OrderRef, OrderEpoch: p.OrderEpoch, OrderSeq: p.OrderSeq,
	}}
	defer l.shutCut()
	l.mu.Lock()
	defer l.mu.Unlock()
	if k.admission, err = l.cfg.Reader.Admit(k.candidate); err != nil {
		return nil, err
	}
	if l.cfg.Held() {
		return nil, ErrChangePending
	}
	if _, err = machineCertificate(p.MachineCertificate, p.PeerKey, l.cfg.Identity(l.cfg.Now())); err != nil {
		return nil, err
	}
	k.residentOnly = k.admission.ResidentOnly
	if old := l.links[k.Worker]; old != nil {
		l.drop(old)
	}
	l.links[k.Worker] = k
	return k, nil
}

// Renew has the open link of worker carry certificate from now on: a link
// may outlive the machine certificate it opened with, and takes no create
// past that one's end. The certificate is checked as Open checks one, for
// the key the connection proved, and names the same worker. What does not
// hold changes nothing.
func (l *Links[C]) Renew(worker, certificate string) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	k := l.links[worker]
	if k == nil {
		return fmt.Errorf("%w: %s", ErrNoLink, worker)
	}
	m, err := machineCertificate(certificate, k.presented.PeerKey, l.cfg.Identity(l.cfg.Now()))
	switch {
	case err != nil:
		return err
	case m.worker != worker || m.operator != k.candidate.WorkerOperator || m.cell != k.candidate.WorkerCell:
		return fmt.Errorf("%w: the certificate is worker %s's", ErrScope, m.worker)
	}
	k.presented.MachineCertificate, k.candidate.WorkerCert = certificate, m.valid
	return nil
}

// Close ends k, for a connection that ended or is to end.
func (l *Links[C]) Close(k *Link[C]) {
	l.mu.Lock()
	l.drop(k)
	l.mu.Unlock()
	l.shutCut()
}

// Replace puts r in the Reader's place and ends every link, also when r is
// for the same scope: what the earlier Reader held of them in memory is
// gone with it. A Refresher of the earlier Reader is to end with it.
func (l *Links[C]) Replace(r *Reader) {
	l.mu.Lock()
	for _, k := range l.links {
		l.drop(k)
	}
	l.cfg.Reader = r
	l.mu.Unlock()
	l.shutCut()
}

// Review asks the Reader about every link, ends those it refuses and keeps
// what it says of the rest. Call it after every Apply, also one that
// returned an error, and after every change of the deny list.
func (l *Links[C]) Review() {
	l.mu.Lock()
	for _, k := range l.links {
		_ = l.check(k)
	}
	l.mu.Unlock()
	l.shutCut()
}

// check reviews k and ends it when the Reader refuses it. mu is held.
func (l *Links[C]) check(k *Link[C]) error {
	residentOnly, err := l.cfg.Reader.Review(k.admission)
	if err != nil {
		l.drop(k)
		return err
	}
	k.residentOnly = residentOnly
	return nil
}

// drop moves k, if it is open, to the links to shut. mu is held.
func (l *Links[C]) drop(k *Link[C]) {
	if l.links[k.Worker] == k {
		delete(l.links, k.Worker)
		l.cut = append(l.cut, k)
	}
}

func (l *Links[C]) shutCut() {
	l.mu.Lock()
	cut := l.cut
	l.cut = nil
	l.mu.Unlock()
	for _, k := range cut {
		k.shut()
	}
}

// Assigned returns the order worker may take a new create under now: the
// row of the installed view, once Admit takes it for the link the worker
// has open. scope is the scope the caller acts for, which must be this
// controller's own.
func (l *Links[C]) Assigned(scope Scope, worker string) (Entry, error) {
	_, e, err := l.creating(scope, worker, nil)
	return e, err
}

// ForCreate returns the link to send a new create on, under exactly the
// order e, which Assigned returned or a selection named. It asks as Open
// did, now: a view confirmed current and inside its life, both
// certificates in date and under an identity key in force, no denial, and
// the worker's row an assignment equal to e in reference, epoch and
// number. A link whose certificate a retired key signed stays for
// ForResident and takes no create.
func (l *Links[C]) ForCreate(scope Scope, e Entry) (*Link[C], error) {
	k, _, err := l.creating(scope, e.Worker, &e)
	return k, err
}

func (l *Links[C]) creating(scope Scope, worker string, claim *Entry) (*Link[C], Entry, error) {
	now := l.cfg.Now()
	own, cert, err := l.cfg.Controller(now)
	switch {
	case err != nil:
		return nil, Entry{}, fmt.Errorf("this controller's certificate: %w", err)
	case own != scope:
		return nil, Entry{}, fmt.Errorf("%w: the call is for another controller scope", ErrScope)
	}
	defer l.shutCut()
	l.mu.Lock()
	defer l.mu.Unlock()
	k := l.links[worker]
	if k == nil {
		return nil, Entry{}, fmt.Errorf("%w: %s", ErrNoLink, worker)
	}
	if _, err = machineCertificate(k.presented.MachineCertificate, k.presented.PeerKey, l.cfg.Identity(now)); err != nil {
		return nil, Entry{}, err
	}
	e, ok := l.cfg.Reader.row(worker)
	if claim != nil {
		e, ok = *claim, true
	}
	switch {
	case !ok:
		return nil, Entry{}, fmt.Errorf("%w: %s is not in the view", ErrNotAssigned, worker)
	case e.Action != Assign:
		return nil, Entry{}, fmt.Errorf("%w: %s is withdrawn", ErrNotAssigned, worker)
	}
	c := k.candidate
	c.Controller, c.ControllerCert = own, cert
	c.OrderAction, c.OrderRef, c.OrderEpoch, c.OrderSeq = Assign, e.OrderRef, e.OrderEpoch, e.OrderSeq
	if _, err = l.cfg.Reader.Admit(c); err != nil {
		return nil, Entry{}, err
	}
	if l.cfg.Held() {
		return nil, Entry{}, ErrChangePending
	}
	if err = l.check(k); err != nil {
		return nil, Entry{}, err
	}
	if k.residentOnly {
		return nil, Entry{}, fmt.Errorf("%w: %s", ErrResidentOnly, worker)
	}
	return k, Entry{Worker: worker, Action: Assign, OrderEpoch: e.OrderEpoch, OrderSeq: e.OrderSeq, OrderRef: e.OrderRef}, nil
}

// ForResident returns the link to reach what worker already holds for this
// team, while the Reader lets the link stay. residentOnly says no create
// may go on it. scope is checked against the Reader's own, which admitted
// the link, and no certificate is read again: one that ran out, or an
// identity key that did, ends no link.
func (l *Links[C]) ForResident(scope Scope, worker string) (k *Link[C], residentOnly bool, err error) {
	defer l.shutCut()
	l.mu.Lock()
	defer l.mu.Unlock()
	if scope != l.cfg.Reader.cfg.Scope {
		return nil, false, fmt.Errorf("%w: the call is for another controller scope", ErrScope)
	}
	if k = l.links[worker]; k == nil {
		return nil, false, fmt.Errorf("%w: %s", ErrNoLink, worker)
	}
	if err = l.check(k); err != nil {
		return nil, false, err
	}
	return k, k.residentOnly, nil
}

// Calls are the two calls that make a VM under a serve order and start it,
// as a link's connection carries them to the worker.
type Calls interface {
	Create(ctx context.Context, statement string, req *hostpb.CallRequest) (*hostpb.CallReply, error)
	FirstBoot(ctx context.Context, req *hostpb.CallRequest) (*hostpb.CallReply, error)
}

// Creates returns the Calls of worker e.Worker under exactly the order e.
// Each call asks ForCreate again just before it is sent, and goes out on
// the link ForCreate returned then.
func Creates[C Calls](l *Links[C], scope Scope, e Entry) Calls {
	return CheckedCreates(l, scope, e, nil)
}

// CheckedCreates checks the controller's launch grant before each send,
// including the second attempt after a thaw.
func CheckedCreates[C Calls](l *Links[C], scope Scope, e Entry, check func(context.Context, *hostpb.CallRequest) error) Calls {
	return creates[C]{links: l, scope: scope, order: e, check: check}
}

type creates[C Calls] struct {
	links *Links[C]
	scope Scope
	order Entry
	check func(context.Context, *hostpb.CallRequest) error
}

func (c creates[C]) Create(ctx context.Context, statement string, req *hostpb.CallRequest) (*hostpb.CallReply, error) {
	return c.send(ctx, req, func(conn C) (*hostpb.CallReply, error) { return conn.Create(ctx, statement, req) })
}

func (c creates[C]) FirstBoot(ctx context.Context, req *hostpb.CallRequest) (*hostpb.CallReply, error) {
	return c.send(ctx, req, func(conn C) (*hostpb.CallReply, error) { return conn.FirstBoot(ctx, req) })
}

// send makes call on the link ForCreate gives now. A held answer is
// thawed on that connection and the call made there once more, while that
// link is still the one a create goes on. Whatever the second answer is,
// it is the call's: nothing is sent a third time.
func (c creates[C]) send(ctx context.Context, req *hostpb.CallRequest, call func(C) (*hostpb.CallReply, error)) (*hostpb.CallReply, error) {
	if c.check != nil {
		if err := c.check(ctx, req); err != nil {
			return nil, err
		}
	}
	l := c.links
	k, err := l.ForCreate(c.scope, c.order)
	if err != nil {
		return nil, err
	}
	reply, err := call(k.Conn)
	if err == nil || l.held == nil || !l.held(err) {
		return reply, err
	}
	if thawErr := l.thaw(ctx, k.Conn); thawErr != nil {
		return nil, fmt.Errorf("%w; and the thaw: %w", err, thawErr)
	}
	if c.check != nil {
		if checkErr := c.check(ctx, req); checkErr != nil {
			return nil, checkErr
		}
	}
	if again, againErr := l.ForCreate(c.scope, c.order); againErr != nil || again != k {
		return nil, err
	}
	return call(k.Conn)
}
