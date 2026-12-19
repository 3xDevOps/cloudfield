package wakepool

import (
	"cmp"
	"errors"
	"fmt"
	"slices"
	"sync"
	"time"

	"github.com/3xDevOps/cloudfield/internal/teamkey"
)

// ID names one session on the worker. Two teams' sessions never share an
// ID, whatever their session names.
type ID struct {
	Team    teamkey.Key
	Session string
}

func (id ID) check() error {
	if !id.Team.Valid() {
		return fmt.Errorf("wakepool: team key %q is not valid", id.Team)
	}
	if id.Session == "" {
		return errors.New("wakepool: the session has no name")
	}
	return nil
}

// Kind says what an ask is for.
type Kind uint8

const (
	// Start is a session new to the worker.
	Start Kind = iota + 1
	// Wake is a session asleep on the worker.
	Wake
)

// Reason says why an ask waits, for the queue of the team that asked.
type Reason string

const (
	// ReasonNoFloor: every floor on the worker is held.
	ReasonNoFloor Reason = "no_free_floor"
	// ReasonHeadroom: the free floors are kept for wakes, and this is a
	// start.
	ReasonHeadroom Reason = "wake_headroom"
)

var (
	// ErrNotRestored refuses an ask before Restore.
	ErrNotRestored = errors.New("wakepool: the pool has not been restored")
	// ErrStale refuses a request that has ended, or one for a generation
	// the session is past.
	ErrStale = errors.New("wakepool: the request has ended or its generation has passed")
	// ErrBusy refuses a request for a session that another request holds
	// a floor or waits for.
	ErrBusy = errors.New("wakepool: another request has the session")
	// ErrUnknown refuses a wake of a session that does not sleep here.
	ErrUnknown = errors.New("wakepool: no such session sleeps on this worker")
	// ErrResident refuses a start of a session that sleeps here.
	ErrResident = errors.New("wakepool: the session is already on this worker")
	// ErrNoHold says the request holds no floor: the caller must not run
	// the session for it.
	ErrNoHold = errors.New("wakepool: the request holds no floor")
	// ErrAwake refuses to release a session that is awake: Sleep ends it.
	ErrAwake = errors.New("wakepool: the session is awake")
)

// Settings are the worker's figures, each as Budget has it. The caller
// reads them from the same revision of the operator's settings that
// placement uses.
type Settings struct {
	CapacityMillicores, HostMillicores, MemberMillicores int64
	FloorMillicores                                      int64
	AllowanceThousandths                                 int64
}

func (s Settings) check() error {
	_, err := s.budget(tally{}).Headroom()
	return err
}

func (s Settings) budget(t tally) Budget {
	return Budget{
		CapacityMillicores:   s.CapacityMillicores,
		HostMillicores:       s.HostMillicores,
		MemberMillicores:     s.MemberMillicores,
		FloorMillicores:      s.FloorMillicores,
		Awake:                t.awake,
		InFlight:             t.held + t.uncertain,
		Sleepers:             t.sleepers,
		AllowanceThousandths: s.AllowanceThousandths,
	}
}

// Hold names one start or wake of a session: what asks for a floor, holds
// it and gives it back. Every call that settles a floor names the Hold it
// settles, and one that names another changes nothing.
type Hold struct {
	ID ID
	// Generation is the generation of the session's sandbox. It may stay
	// the same from one wake to the next.
	Generation uint64
	// Request is the caller's own name for this one start or wake. The
	// same request asked again is a retry; the next start or wake of the
	// session has another.
	Request string
}

func (h Hold) check() error {
	if err := h.ID.check(); err != nil {
		return err
	}
	if h.Request == "" {
		return fmt.Errorf("wakepool: session %s of %s has no request", h.ID.Session, h.ID.Team)
	}
	return nil
}

// State is what the worker found of a session when it restarted.
type State uint8

const (
	// Sleeping is asleep and able to wake on this worker.
	Sleeping State = iota + 1
	// Uncertain is a start or wake that was under way: the worker does
	// not know yet whether the session is up. It holds a floor until
	// Awake, Release or Sleep settles it.
	Uncertain
	// Awake is up.
	Awake
)

// held is a start or wake admitted in this process and not yet up.
const held State = Awake + 1

// Resident is one session on the worker at Restore.
type Resident struct {
	// Hold is the session and its generation, with the request that woke
	// or started it. A Sleeping session's request is the last that held a
	// floor for it, or empty where the worker kept none.
	Hold
	State State
	// Resumable says an Uncertain session sleeps here again when its
	// request is released: it was a wake, not a start.
	Resumable bool
}

type session struct {
	gen uint64
	// request holds the floor, or is the last that did where the session
	// sleeps.
	request string
	state   State
	// resumable says the session sleeps here again, at generation slept,
	// when the request is released before it is up.
	resumable bool
	slept     uint64
}

type waiter struct {
	hold       Hold
	kind       Kind
	unattended bool
	first      time.Time
	// seq is the order the requests first came in.
	seq uint64
}

// Pool is one worker's floors. Its methods may be called from any
// goroutine, and none of them calls back into the caller.
type Pool struct {
	mu       sync.Mutex
	settings Settings
	restored bool
	sessions map[ID]*session
	waiters  map[ID]*waiter
	seq      uint64
}

// New is a pool that refuses every ask until Restore.
func New(s Settings) (*Pool, error) {
	if err := s.check(); err != nil {
		return nil, err
	}
	return &Pool{settings: s, sessions: map[ID]*session{}, waiters: map[ID]*waiter{}}, nil
}

// Configure puts new figures into force. Nothing held is taken back: with
// less room the pool admits nothing until enough is released.
func (p *Pool) Configure(s Settings) error {
	if err := s.check(); err != nil {
		return err
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	p.settings = s
	return nil
}

// Restore tells a new pool every session on the worker, once, before any
// ask: the sessions awake, those asleep that can wake here, and those
// whose start or wake the worker's last run left unsettled.
func (p *Pool) Restore(residents []Resident) error {
	sessions := make(map[ID]*session, len(residents))
	for _, r := range residents {
		if err := r.ID.check(); err != nil {
			return err
		}
		if r.State < Sleeping || r.State > Awake {
			return fmt.Errorf("wakepool: session %s of %s has no known state", r.ID.Session, r.ID.Team)
		}
		if r.State != Sleeping && r.Request == "" {
			return fmt.Errorf("wakepool: session %s of %s holds a floor for no request", r.ID.Session, r.ID.Team)
		}
		if sessions[r.ID] != nil {
			return fmt.Errorf("wakepool: session %s of %s is listed twice", r.ID.Session, r.ID.Team)
		}
		sessions[r.ID] = &session{gen: r.Generation, request: r.Request, state: r.State, resumable: r.Resumable, slept: r.Generation}
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.restored {
		return errors.New("wakepool: the pool was restored before")
	}
	p.sessions, p.restored = sessions, true
	return nil
}

// Ask is one start or wake that needs a floor.
type Ask struct {
	Hold
	// Kind is the caller's finding: Wake for a session that sleeps on the
	// worker and can wake on it, Start for any other.
	Kind Kind
	// Unattended says no person waits for it.
	Unattended bool
	// Now is the caller's clock at the ask.
	Now time.Time
}

// Decision is the answer to an ask.
type Decision struct {
	// Admitted says the request holds a floor.
	Admitted bool
	// Reason says why not.
	Reason Reason
	// Measured is set on the one answer that admitted a wake. Wait is then
	// how long the wake waited for its floor, from its first ask to this
	// one and 0 where the first ask was admitted: the caller counts it
	// with Week.Add. Later answers to the same request have neither.
	Measured bool
	Wait     time.Duration
}

// Acquire asks for a floor: a start gets one that the wake headroom does
// not keep, a wake any that is free. A request that is not admitted holds
// nothing and waits, from this first ask, until it is admitted or
// released; its queue asks again, and the pool admits whichever fitting
// request asks, in no order of its own.
//
// The pool counts floors only. The caller checks its team's own limits,
// such as the team's ceiling and its memory, before it asks, with TeamUse
// for what the team holds here, and lets one ask of a team through at a
// time.
func (p *Pool) Acquire(a Ask) (Decision, error) {
	if err := a.check(); err != nil {
		return Decision{}, err
	}
	switch {
	case a.Kind != Start && a.Kind != Wake:
		return Decision{}, errors.New("wakepool: the ask is neither a start nor a wake")
	case a.Now.IsZero():
		return Decision{}, errors.New("wakepool: the ask has no time")
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if !p.restored {
		return Decision{}, ErrNotRestored
	}
	s := p.sessions[a.ID]
	slept := a.Generation
	switch {
	case s == nil && a.Kind == Wake:
		return Decision{}, ErrUnknown
	case s == nil:
	case a.Generation < s.gen:
		return Decision{}, ErrStale
	case s.state != Sleeping && (a.Request != s.request || a.Generation != s.gen):
		return Decision{}, ErrBusy
	case s.state != Sleeping:
		return Decision{Admitted: true}, nil
	case a.Kind == Start:
		return Decision{}, ErrResident
	case a.Request == s.request:
		return Decision{}, ErrStale
	default:
		slept = s.gen
	}
	w := p.waiters[a.ID]
	if w != nil && w.hold != a.Hold {
		return Decision{}, ErrBusy
	}
	if w == nil {
		p.seq++
		w = &waiter{hold: a.Hold, kind: a.Kind, first: a.Now, seq: p.seq}
		p.waiters[a.ID] = w
	}
	w.unattended = a.Unattended
	h, err := p.settings.budget(p.tally("")).Headroom()
	if err != nil {
		return Decision{}, err
	}
	if reason := h.refuses(a.Kind); reason != "" {
		return Decision{Reason: reason}, nil
	}
	delete(p.waiters, a.ID)
	p.sessions[a.ID] = &session{gen: a.Generation, request: a.Request, state: held, resumable: a.Kind == Wake, slept: slept}
	if a.Kind == Start {
		return Decision{Admitted: true}, nil
	}
	return Decision{Admitted: true, Measured: true, Wait: max(a.Now.Sub(w.first), 0)}, nil
}

// holding is the session h holds a floor for, or nil. Caller holds p.mu.
func (p *Pool) holding(h Hold) *session {
	s := p.sessions[h.ID]
	if s == nil || s.state == Sleeping || s.gen != h.Generation || s.request != h.Request {
		return nil
	}
	return s
}

// Awake turns the floor h holds into the session's awake use, once: again
// it changes nothing. ErrNoHold means h holds no floor, as after a
// release, and the session must not run for it.
func (p *Pool) Awake(h Hold) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	s := p.holding(h)
	if s == nil {
		return ErrNoHold
	}
	s.state = Awake
	return nil
}

// Release gives up h: its wait, or its floor where it was admitted and
// the session is not up. A wake's session sleeps here again and a start's
// is forgotten. A second release, and one of a request that has ended,
// change nothing.
func (p *Pool) Release(h Hold) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if w := p.waiters[h.ID]; w != nil && w.hold == h {
		delete(p.waiters, h.ID)
		return nil
	}
	s := p.holding(h)
	switch {
	case s == nil:
	case s.state == Awake:
		return ErrAwake
	case s.resumable:
		s.gen, s.state = s.slept, Sleeping
	default:
		delete(p.sessions, h.ID)
	}
	return nil
}

// Sleep ends the floor h holds. With resumable the session sleeps here
// and counts toward the wake headroom; without, the worker forgets it. A
// second call, and one for a request that has ended, change nothing.
func (p *Pool) Sleep(h Hold, resumable bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	s := p.holding(h)
	switch {
	case s == nil:
	case resumable:
		s.state = Sleeping
	default:
		delete(p.sessions, h.ID)
	}
}

// Drop forgets a session that sleeps at that generation and can no longer
// wake here, and the wake that waits for it. For any other generation,
// and for a session that holds a floor, it changes nothing.
func (p *Pool) Drop(id ID, generation uint64) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if s := p.sessions[id]; s != nil && s.state == Sleeping && s.gen == generation {
		delete(p.sessions, id)
		delete(p.waiters, id)
	}
}

// Use is what the worker's floors are held by.
type Use struct {
	// Awake, InFlight and Uncertain count the sessions that hold a floor:
	// up, admitted and not yet up, and left unsettled by a restart.
	Awake, InFlight, Uncertain int64
	// Sleepers counts the sessions the wake headroom is sized from.
	Sleepers int64
	Headroom
}

// Use reports the pool's counts and its headroom.
func (p *Pool) Use() (Use, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	t := p.tally("")
	h, err := p.settings.budget(t).Headroom()
	return Use{Awake: t.awake, InFlight: t.held, Uncertain: t.uncertain, Sleepers: t.sleepers, Headroom: h}, err
}

// TeamUse is the floors one team holds on the worker.
type TeamUse struct {
	// Awake counts its sessions that are up and InFlight its starts and
	// wakes admitted and not yet up, unsettled ones included.
	Awake, InFlight int64
}

// TeamUse reports what team holds, for the caller's own limits.
func (p *Pool) TeamUse(team teamkey.Key) TeamUse {
	p.mu.Lock()
	defer p.mu.Unlock()
	t := p.tally(team)
	return TeamUse{Awake: t.awake, InFlight: t.held + t.uncertain}
}

// Waiting is one request that waits.
type Waiting struct {
	Hold
	Kind       Kind
	Unattended bool
	// Since is when it was first asked.
	Since time.Time
}

// Waiting lists the requests that wait, people's before unattended ones
// and each in the order it first came. It is a hint for which queues to
// prompt first when a floor comes free: the queues keep their own order.
func (p *Pool) Waiting() []Waiting {
	p.mu.Lock()
	defer p.mu.Unlock()
	waiters := make([]*waiter, 0, len(p.waiters))
	for _, w := range p.waiters {
		waiters = append(waiters, w)
	}
	slices.SortFunc(waiters, func(a, b *waiter) int {
		if a.unattended != b.unattended {
			if a.unattended {
				return 1
			}
			return -1
		}
		return cmp.Compare(a.seq, b.seq)
	})
	out := make([]Waiting, len(waiters))
	for i, w := range waiters {
		out[i] = Waiting{Hold: w.hold, Kind: w.kind, Unattended: w.unattended, Since: w.first}
	}
	return out
}

type tally struct {
	awake, held, uncertain, sleepers int64
}

// tally counts the sessions of one team, or of every team for "". Caller
// holds p.mu.
func (p *Pool) tally(team teamkey.Key) tally {
	var t tally
	for id, s := range p.sessions {
		if team != "" && id.Team != team {
			continue
		}
		switch s.state {
		case Sleeping:
			t.sleepers++
		case Uncertain:
			t.uncertain++
		case Awake:
			t.awake++
		case held:
			t.held++
		}
	}
	return t
}
