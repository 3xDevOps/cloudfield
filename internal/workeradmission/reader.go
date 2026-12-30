// Package workeradmission is the controller's decision on whether a link from
// a worker may carry this team's work. The controller configures Control
// with the team's scope and pinned reader when it enables worker sessions.
//
// A link is admitted only against a complete team view that the pinned
// current-state reader confirmed as current since this process started, that
// is still inside its signed life, and that names the exact worker and order.
// A lost channel leaves that decision in place until the view expires. A
// restart, a known newer revision with no installed view, an authenticated
// recovery-unconfirmed answer or a failed write close new admission until a
// current read installs.
//
// The package decides on typed evidence and trusts none of it to be verified
// here. The caller owes:
//   - every signature, chain, purpose and key floor, the envelope size limit
//     and the digest in Head;
//   - that Response.Channel, Peer and Nonce are those of the end-to-end
//     authenticated exchange the answer arrived on, with one Channel value
//     per connection, and an unpredictable Config.Rand;
//   - that the worker certificate in a Candidate is the one matching the key
//     proven on that connection, and Candidate.Controller the controller's
//     own current certificate;
//   - recorded ownership and generation of residents, grants and every other
//     check on a create;
//   - calling Review for each admitted link after every Apply and on a
//     denial, and closing the links it refuses.
package workeradmission

import (
	"errors"
	"fmt"
	"io"
	"slices"
	"sync"
	"time"
)

// State is what must survive a restart. Bound is the newest head the reader
// authenticated as current, which can be ahead of View when its bytes were
// missing or unusable, and BoundScope the scope it was bound under: a head
// for another scope needs a newer revision. MinRevision is the lowest
// revision a view may have.
type State struct {
	Scope        Scope
	View         *View
	Bound        Head
	BoundScope   Scope
	MinRevision  uint64
	NeedLiveRead bool
}

// Store keeps one State. Save is atomic and durable before it returns.
type Store interface {
	Load() (st State, found bool, err error)
	Save(State) error
}

type Config struct {
	Scope Scope
	// Reader is the pinned identity of the current-state reader.
	Reader         string
	Store          Store
	Rand           io.Reader
	RequestTimeout time.Duration
	// Now is read under the admission lock, so a decision never uses a time
	// taken before a wait for that lock.
	Now func() time.Time
	// Denied reports the caller's current deny list. It runs under the
	// admission lock and must not call back into the Reader.
	Denied func(worker string) bool
}

type Request struct {
	Channel string
	Nonce   [16]byte
}

type Kind uint8

const (
	// Current binds Head to the request. View is nil when its bytes could
	// not be fetched or verified, which never opens admission: for a head
	// already installed the caller passes the installed view again after
	// rechecking it.
	Current Kind = iota + 1
	// Superseded carries MinRevision only.
	Superseded
	// RecoveryUnconfirmed carries no facts.
	RecoveryUnconfirmed
)

type Response struct {
	Channel     string
	Peer        string
	Nonce       [16]byte
	Scope       Scope
	Kind        Kind
	Head        Head
	MinRevision uint64
	View        *View
}

type Validity struct {
	NotBefore time.Time
	NotAfter  time.Time
}

func (v Validity) covers(now time.Time) bool {
	return !now.Before(v.NotBefore) && now.Before(v.NotAfter)
}

// Candidate is one link about to be committed. The order fields are the
// worker's claim and count only when they equal the view's entry.
type Candidate struct {
	Controller     Scope
	ControllerCert Validity
	Worker         string
	WorkerOperator string
	WorkerCell     string
	WorkerCert     Validity
	OrderAction    Action
	OrderRef       string
	OrderEpoch     uint64
	OrderSeq       uint64
}

// Admission records how a link was admitted and the controller scope that
// admitted it. It is never authority to create, which takes a grant; a
// ResidentOnly link serves existing residents only.
type Admission struct {
	Scope        Scope
	Worker       string
	OrderRef     string
	OrderEpoch   uint64
	ResidentOnly bool
}

type Reader struct {
	cfg Config

	mu sync.Mutex
	st State
	// binding is every view an admitted link must still pass: the one the
	// last completed install saved, then each installed since whose save
	// failed. Views with equal rows are held once.
	binding []*View
	live    bool
	pending *Request
	begun   time.Time
}

// New loads the stored state and starts closed: a stored view cannot show
// that nothing changed while the process was down.
func New(cfg Config) (*Reader, error) {
	if cfg.Store == nil || cfg.Rand == nil || cfg.Denied == nil || cfg.Now == nil || cfg.Reader == "" || cfg.RequestTimeout <= 0 {
		return nil, errors.New("workeradmission: incomplete config")
	}
	st, found, err := cfg.Store.Load()
	if err != nil {
		return nil, fmt.Errorf("load admission state: %w", err)
	}
	if found {
		s := st.Scope
		if s.Operator != cfg.Scope.Operator || s.Cell != cfg.Scope.Cell || s.Team != cfg.Scope.Team {
			return nil, fmt.Errorf("%w: stored state is for another team", ErrScope)
		}
		if s.Epoch > cfg.Scope.Epoch {
			return nil, fmt.Errorf("%w: stored epoch %d is above this controller's %d", ErrScope, s.Epoch, cfg.Scope.Epoch)
		}
	}
	if st.View != nil && st.View.Scope != cfg.Scope {
		st.View = nil
	}
	st.Scope = cfg.Scope
	return &Reader{cfg: cfg, st: st, binding: []*View{st.View}}, nil
}

// Begin starts a read on one authenticated channel and ends any earlier one.
func (r *Reader) Begin(channel string) (Request, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.pending = nil
	req := Request{Channel: channel}
	if _, err := io.ReadFull(r.cfg.Rand, req.Nonce[:]); err != nil {
		return Request{}, fmt.Errorf("read nonce: %w", err)
	}
	r.pending, r.begun = &req, r.cfg.Now()
	return req, nil
}

// Abandon ends the read on a channel that closed. It changes nothing else.
func (r *Reader) Abandon(channel string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.pending != nil && r.pending.Channel == channel {
		r.pending = nil
	}
}

// Apply takes the answer to the outstanding request. An answer from another
// peer, channel or nonce, or one past the timeout, changes nothing. A matching
// answer is used once and closes new admission until it ends with the
// installed view equal to the bound head and the state saved.
func (r *Reader) Apply(resp Response) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	p := r.pending
	if p == nil || resp.Channel != p.Channel || resp.Nonce != p.Nonce || resp.Peer != r.cfg.Reader {
		return ErrRequest
	}
	r.pending = nil
	now := r.cfg.Now()
	if now.Sub(r.begun) > r.cfg.RequestTimeout {
		return fmt.Errorf("%w: answer came after %s", ErrRequest, r.cfg.RequestTimeout)
	}
	r.live = false
	if resp.Scope != r.cfg.Scope {
		return fmt.Errorf("%w: answer is for another scope", ErrScope)
	}

	next := r.st
	var payloadErr error
	switch resp.Kind {
	case RecoveryUnconfirmed:
		next.NeedLiveRead = true
	case Superseded:
		m := resp.MinRevision
		if m < next.MinRevision || next.Bound != (Head{}) && m <= next.Bound.Revision {
			return fmt.Errorf("%w: superseded at revision %d", ErrStale, m)
		}
		next.MinRevision = m
	case Current:
		h := resp.Head
		switch {
		case h.Issuance == 0 || h.Digest == [32]byte{}:
			return fmt.Errorf("%w: empty head", ErrInvalidView)
		case h.Revision < next.MinRevision || h.Issuance < next.Bound.Issuance:
			return fmt.Errorf("%w: head %d/%d", ErrStale, h.Revision, h.Issuance)
		case next.Bound != (Head{}) && h.Revision == next.Bound.Revision && next.BoundScope != r.cfg.Scope:
			return fmt.Errorf("%w: revision %d was bound under another scope", ErrConflict, h.Revision)
		case h.Issuance == next.Bound.Issuance && h != next.Bound:
			return fmt.Errorf("%w: issuance %d was bound to other bytes", ErrConflict, h.Issuance)
		}
		next.MinRevision, next.Bound, next.BoundScope = h.Revision, h, r.cfg.Scope
		var v *View
		if v, payloadErr = r.payload(resp.View, h, now); payloadErr == nil {
			next.View, next.NeedLiveRead = v, false
		}
	default:
		return fmt.Errorf("%w: unknown answer kind %d", ErrRequest, resp.Kind)
	}

	r.st = next
	if err := r.cfg.Store.Save(next); err != nil {
		v := next.View
		if v != nil && !slices.ContainsFunc(r.binding, func(b *View) bool { return b != nil && slices.Equal(b.Workers, v.Workers) }) {
			r.binding = append(r.binding, v)
		}
		return fmt.Errorf("save admission state: %w", err)
	}
	if payloadErr != nil {
		return payloadErr
	}
	if resp.Kind == Current {
		r.live, r.binding = true, []*View{next.View}
	}
	return nil
}

func (r *Reader) payload(v *View, h Head, now time.Time) (*View, error) {
	if v == nil {
		return nil, ErrNoPayload
	}
	cur := r.st.View
	same := cur != nil && cur.Head == h
	if err := v.check(r.cfg.Scope, h, now); err != nil {
		return nil, err
	}
	if same {
		if !cur.equal(v) {
			return nil, fmt.Errorf("%w: issuance %d differs from the installed view", ErrConflict, h.Issuance)
		}
		return cur, nil
	}
	if cur != nil && cur.Head.Revision == h.Revision && !slices.Equal(cur.Workers, v.Workers) {
		return nil, fmt.Errorf("%w: facts changed at revision %d", ErrConflict, h.Revision)
	}
	c := *v
	c.Workers = slices.Clone(v.Workers)
	return &c, nil
}

// Admit is the final check for a new link. It runs under the same lock as
// Apply, so no install or restriction can land between its checks.
func (r *Reader) Admit(c Candidate) (Admission, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	v, now := r.st.View, r.cfg.Now()
	switch {
	case c.Controller != r.cfg.Scope:
		return Admission{}, fmt.Errorf("%w: controller certificate", ErrScope)
	case c.WorkerOperator != r.cfg.Scope.Operator || c.WorkerCell != r.cfg.Scope.Cell:
		return Admission{}, fmt.Errorf("%w: worker certificate", ErrScope)
	case !c.ControllerCert.covers(now):
		return Admission{}, fmt.Errorf("%w: controller", ErrCertificate)
	case !c.WorkerCert.covers(now):
		return Admission{}, fmt.Errorf("%w: worker %s", ErrCertificate, c.Worker)
	case r.cfg.Denied(c.Worker):
		return Admission{}, fmt.Errorf("%w: %s", ErrDenied, c.Worker)
	case r.st.NeedLiveRead:
		return Admission{}, ErrRecoveryUnconfirmed
	case v == nil && r.st.MinRevision > 0 || v != nil && v.Head.Revision < r.st.MinRevision:
		return Admission{}, fmt.Errorf("%w: revision %d is required", ErrSuperseded, r.st.MinRevision)
	case !r.live || v == nil || v.Head != r.st.Bound:
		return Admission{}, ErrNoLiveRead
	case !v.covers(now):
		return Admission{}, fmt.Errorf("%w: issued %s, expires %s", ErrExpired, v.IssuedAt, v.ExpiresAt)
	}
	e, ok := v.entry(c.Worker)
	switch {
	case !ok:
		return Admission{}, fmt.Errorf("%w: %s is not in the view", ErrNotAssigned, c.Worker)
	case e.Action != c.OrderAction || e.OrderRef != c.OrderRef || e.OrderEpoch != c.OrderEpoch || e.OrderSeq != c.OrderSeq:
		return Admission{}, fmt.Errorf("%w: worker %s", ErrOrderMismatch, c.Worker)
	case e.OrderEpoch != r.cfg.Scope.Epoch:
		return Admission{}, fmt.Errorf("%w: order epoch %d is not controller epoch %d", ErrOrderMismatch, e.OrderEpoch, r.cfg.Scope.Epoch)
	case e.Action == Withdraw && !e.ResidentOnly:
		return Admission{}, fmt.Errorf("%w: %s is withdrawn", ErrNotAssigned, c.Worker)
	}
	return Admission{Scope: r.cfg.Scope, Worker: e.Worker, OrderRef: e.OrderRef, OrderEpoch: e.OrderEpoch, ResidentOnly: e.Action == Withdraw}, nil
}

// Review says whether an admitted link may stay and whether it is now for
// residents only. An error means close it. Expiry, a lost channel and a hold
// on new admission close nothing; removal, denial, an order epoch that changed
// or is not this controller's, admission under another controller scope and,
// for a link opened under a withdrawal, reassignment or lost coverage do.
//
// A view whose save failed removes and restricts at once and lifts nothing:
// the link must also pass every view held since the last saved install, and
// is for residents only when any of them says so.
func (r *Reader) Review(a Admission) (residentOnly bool, err error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.cfg.Denied(a.Worker) {
		return false, fmt.Errorf("%w: %s", ErrDenied, a.Worker)
	}
	for _, v := range r.binding {
		if v == nil {
			return false, ErrNoLiveRead
		}
		e, ok := v.entry(a.Worker)
		switch {
		case !ok:
			return false, fmt.Errorf("%w: %s is not in the view", ErrNotAssigned, a.Worker)
		case e.OrderEpoch != a.OrderEpoch:
			return false, fmt.Errorf("%w: worker %s order epoch changed", ErrOrderMismatch, a.Worker)
		case e.OrderEpoch != r.cfg.Scope.Epoch:
			return false, fmt.Errorf("%w: order epoch %d is not controller epoch %d", ErrOrderMismatch, e.OrderEpoch, r.cfg.Scope.Epoch)
		case a.Scope != r.cfg.Scope:
			return false, fmt.Errorf("%w: worker %s was admitted under another controller scope", ErrScope, a.Worker)
		case a.ResidentOnly && (e.Action != Withdraw || !e.ResidentOnly || e.OrderRef != a.OrderRef):
			return false, fmt.Errorf("%w: resident coverage for %s ended", ErrNotAssigned, a.Worker)
		}
		residentOnly = residentOnly || e.Action == Withdraw
	}
	return residentOnly, nil
}

// RefreshDue reports whether a fresh read is owed: admission is closed or the
// installed view has reached RenewAfter or left its signed life.
func (r *Reader) RefreshDue() bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	v := r.st.View
	now := r.cfg.Now()
	return !r.live || v == nil || !v.covers(now) || !now.Before(v.IssuedAt.Add(RenewAfter))
}
