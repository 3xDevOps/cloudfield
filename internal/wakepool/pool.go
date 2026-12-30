package wakepool

import (
	"cmp"
	"errors"
	"fmt"
	"slices"
	"sync"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/teamkey"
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
	// ErrStale refuses an attempt that has ended, or one before the
	// session's latest.
	ErrStale = errors.New("wakepool: the attempt has ended or a later one was made")
	// ErrBusy refuses an attempt for a session that an earlier one still
	// holds a floor or waits for.
	ErrBusy = errors.New("wakepool: an earlier attempt has the session")
	// ErrUnknown refuses a wake of a session that does not sleep here.
	ErrUnknown = errors.New("wakepool: no such session sleeps on this worker")
	// ErrResident refuses a start of a session that sleeps here.
	ErrResident = errors.New("wakepool: the session is already on this worker")
	// ErrNoHold says the attempt holds no floor: the caller must not run
	// the session for it.
	ErrNoHold = errors.New("wakepool: the attempt holds no floor")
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
	// Generation is the generation of the session's sandbox, 1 or more. It
	// may stay the same from one wake to the next.
	Generation uint64
	// Attempt numbers the session's starts and wakes within a generation,
	// upward from 1 and never twice. The same attempt asked again is a
	// retry; one that has ended, or any before it, is refused.
	Attempt uint64
}

func (h Hold) check() error {
	if err := h.ID.check(); err != nil {
		return err
	}
	if h.Generation == 0 || h.Attempt == 0 {
		return fmt.Errorf("wakepool: session %s of %s has generation %d and attempt %d, want 1 or more of each", h.ID.Session, h.ID.Team, h.Generation, h.Attempt)
	}
	return nil
}

// after orders the attempts of one session: by generation, then attempt.
func (h Hold) after(o Hold) bool {
	return h.Generation > o.Generation || h.Generation == o.Generation && h.Attempt > o.Attempt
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
	// Hold is the session and its generation, with the attempt that woke
	// or started it. A Sleeping session has attempt 0.
	Hold
	State State
	// SleptGeneration is, for an Uncertain wake, the generation the
	// session slept at before it: the session sleeps here at that
	// generation again when the attempt is released. It is the attempt's
	// own generation where the wake kept it, never later, and 0 for a
	// start and for every other state.
	SleptGeneration uint64
}

type session struct {
	// gen is the generation the session sleeps at, or that of the attempt
	// that holds its floor, which is attempt.
	gen     uint64
	attempt uint64
	state   State
	// resumable says the session sleeps here again, at generation slept,
	// when the attempt is released before it is up.
	resumable bool
	slept     uint64
}

type waiter struct {
	hold       Hold
	kind       Kind
	unattended bool
	first      time.Time
	// seq is the order the attempts first came in.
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
	// ended is the latest attempt of each session that was released or
	// slept, whether the session is still here or not, until Retire.
	ended map[ID]Hold
	seq   uint64
}

// New is a pool that refuses every ask until Restore.
func New(s Settings) (*Pool, error) {
	if err := s.check(); err != nil {
		return nil, err
	}
	return &Pool{settings: s, sessions: map[ID]*session{}, waiters: map[ID]*waiter{}, ended: map[ID]Hold{}}, nil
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

// Restore tells a new pool what is on the worker, once, before any ask.
// residents is every session awake, asleep and able to wake here, or with
// a start or wake the worker's last run left unsettled. ended is, for any
// session whose earlier attempts may still be asked or settled again, the
// latest attempt it must refuse: the last that ended, or any the caller
// gave out since. A session that holds a floor refuses everything before
// its own attempt and needs none. waiting is every attempt that was asked
// for and neither admitted nor released, each as Waiting listed it, in
// any order: each waits on, from its first ask and in its Order, and none
// is admitted or measured until it asks again. A list that does not agree
// with the others is refused whole.
func (p *Pool) Restore(residents []Resident, ended []Hold, waiting []Waiting) error {
	sessions := make(map[ID]*session, len(residents))
	for _, r := range residents {
		if err := r.ID.check(); err != nil {
			return err
		}
		if r.State < Sleeping || r.State > Awake {
			return fmt.Errorf("wakepool: session %s of %s has no known state", r.ID.Session, r.ID.Team)
		}
		if (r.State == Sleeping) != (r.Attempt == 0) {
			return fmt.Errorf("wakepool: session %s of %s has attempt %d for its state", r.ID.Session, r.ID.Team, r.Attempt)
		}
		if r.Generation == 0 {
			return fmt.Errorf("wakepool: session %s of %s has generation 0, want 1 or more", r.ID.Session, r.ID.Team)
		}
		if r.SleptGeneration > 0 && r.State != Uncertain {
			return fmt.Errorf("wakepool: session %s of %s has a generation to sleep at and no unsettled wake", r.ID.Session, r.ID.Team)
		}
		if r.SleptGeneration > r.Generation {
			return fmt.Errorf("wakepool: session %s of %s slept at generation %d, after its wake's %d", r.ID.Session, r.ID.Team, r.SleptGeneration, r.Generation)
		}
		if sessions[r.ID] != nil {
			return fmt.Errorf("wakepool: session %s of %s is listed twice", r.ID.Session, r.ID.Team)
		}
		sessions[r.ID] = &session{gen: r.Generation, attempt: r.Attempt, state: r.State, resumable: r.SleptGeneration > 0, slept: r.SleptGeneration}
	}
	marks := make(map[ID]Hold, len(ended))
	for _, e := range ended {
		if err := e.check(); err != nil {
			return err
		}
		if _, ok := marks[e.ID]; ok {
			return fmt.Errorf("wakepool: session %s of %s has two ended attempts", e.ID.Session, e.ID.Team)
		}
		if s := sessions[e.ID]; s != nil && s.state != Sleeping && !(Hold{ID: e.ID, Generation: s.gen, Attempt: s.attempt}).after(e) {
			return fmt.Errorf("wakepool: session %s of %s holds a floor for an attempt that ended", e.ID.Session, e.ID.Team)
		}
		marks[e.ID] = e
	}
	waiters := make(map[ID]*waiter, len(waiting))
	orders := make(map[uint64]bool, len(waiting))
	var seq uint64
	for _, w := range waiting {
		if err := w.check(); err != nil {
			return err
		}
		s := sessions[w.ID]
		switch {
		case w.Since.IsZero():
			return fmt.Errorf("wakepool: the attempt that waits for session %s of %s has no first ask", w.ID.Session, w.ID.Team)
		case w.Order == 0 || orders[w.Order]:
			return fmt.Errorf("wakepool: the attempt that waits for session %s of %s has order %d, want one above 0 that no other has", w.ID.Session, w.ID.Team, w.Order)
		case waiters[w.ID] != nil:
			return fmt.Errorf("wakepool: two attempts wait for session %s of %s", w.ID.Session, w.ID.Team)
		case w.Kind == Start && s == nil:
		case w.Kind == Wake && s != nil && s.state == Sleeping && w.Generation >= s.gen:
		default:
			return fmt.Errorf("wakepool: the attempt that waits for session %s of %s does not fit what the session is", w.ID.Session, w.ID.Team)
		}
		if last, ok := marks[w.ID]; ok && !w.after(last) {
			return fmt.Errorf("wakepool: the attempt that waits for session %s of %s has ended", w.ID.Session, w.ID.Team)
		}
		waiters[w.ID] = &waiter{hold: w.Hold, kind: w.Kind, unattended: w.Unattended, first: w.Since, seq: w.Order}
		orders[w.Order] = true
		seq = max(seq, w.Order)
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.restored {
		return errors.New("wakepool: the pool was restored before")
	}
	p.sessions, p.ended, p.waiters, p.seq, p.restored = sessions, marks, waiters, seq, true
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

// Decision is the answer to an ask. The attempt may run only where
// Admitted is set.
type Decision struct {
	// Admitted says the attempt holds a floor.
	Admitted bool
	// Again says it held that floor before this ask: the ask is a retry
	// of one admitted earlier, not new work to launch.
	Again bool
	// Unsettled says the attempt holds a floor from before a restart and
	// the worker has not said what became of it. It is not admitted: the
	// worker finds out and calls Awake, Release or Sleep, and the floor
	// stays held until then.
	Unsettled bool
	// Reason says why an attempt that holds no floor waits.
	Reason Reason
	// Measured is set on the one answer that admitted a wake. Wait is then
	// how long the wake waited for its floor, from its first ask to this
	// one and 0 where the first ask was admitted: the caller counts it
	// with Week.Add. No other answer to the attempt has either.
	Measured bool
	Wait     time.Duration
}

// Acquire asks for a floor: a start gets one that the wake headroom does
// not keep, a wake any that is free. An attempt that is not admitted holds
// nothing and waits, from this first ask, until it is admitted or
// released; its queue asks again, and the pool admits whichever fitting
// attempt asks, in no order of its own.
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
	if s != nil && s.state != Sleeping {
		live := Hold{ID: a.ID, Generation: s.gen, Attempt: s.attempt}
		switch {
		case live.after(a.Hold):
			return Decision{}, ErrStale
		case a.after(live):
			return Decision{}, ErrBusy
		case s.state == Uncertain:
			return Decision{Unsettled: true}, nil
		}
		return Decision{Admitted: true, Again: true}, nil
	}
	if last, ok := p.ended[a.ID]; ok && !a.after(last) {
		return Decision{}, ErrStale
	}
	slept := a.Generation
	switch {
	case s == nil && a.Kind == Wake:
		return Decision{}, ErrUnknown
	case s == nil:
	case a.Generation < s.gen:
		return Decision{}, ErrStale
	case a.Kind == Start:
		return Decision{}, ErrResident
	default:
		slept = s.gen
	}
	w := p.waiters[a.ID]
	switch {
	case w == nil:
		p.seq++
		w = &waiter{hold: a.Hold, kind: a.Kind, first: a.Now, seq: p.seq}
		p.waiters[a.ID] = w
	case w.hold.after(a.Hold):
		return Decision{}, ErrStale
	case a.after(w.hold):
		return Decision{}, ErrBusy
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
	p.sessions[a.ID] = &session{gen: a.Generation, attempt: a.Attempt, state: held, resumable: a.Kind == Wake, slept: slept}
	if a.Kind == Start {
		return Decision{Admitted: true}, nil
	}
	return Decision{Admitted: true, Measured: true, Wait: max(a.Now.Sub(w.first), 0)}, nil
}

// holding is the session h holds a floor for, or nil. Caller holds p.mu.
func (p *Pool) holding(h Hold) *session {
	s := p.sessions[h.ID]
	if s == nil || s.state == Sleeping || s.gen != h.Generation || s.attempt != h.Attempt {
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
// the session is not up. A wake's session sleeps here again, as it slept
// before, and a start's is forgotten. The attempt has ended: a second
// release changes nothing and an ask for it is refused.
func (p *Pool) Release(h Hold) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if w := p.waiters[h.ID]; w != nil && w.hold == h {
		p.endWait(w)
		return nil
	}
	s := p.holding(h)
	switch {
	case s == nil:
		return nil
	case s.state == Awake:
		return ErrAwake
	case s.resumable:
		s.gen, s.attempt, s.state = s.slept, 0, Sleeping
	default:
		delete(p.sessions, h.ID)
	}
	p.ended[h.ID] = h
	return nil
}

// Sleep ends the floor h holds. With resumable the session sleeps here
// and counts toward the wake headroom; without, the worker forgets it.
// The attempt has ended: a second call changes nothing.
func (p *Pool) Sleep(h Hold, resumable bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	s := p.holding(h)
	switch {
	case s == nil:
		return
	case resumable:
		s.attempt, s.state = 0, Sleeping
	default:
		delete(p.sessions, h.ID)
	}
	p.ended[h.ID] = h
}

func (p *Pool) endWait(w *waiter) {
	delete(p.waiters, w.hold.ID)
	p.ended[w.hold.ID] = w.hold
}

// Abandoned is a queue observation. It never contributes to Week.
type Abandoned struct {
	Hold
	Wait time.Duration
}

// Abandoned measures from the team's first request, which can precede
// the worker's first ask. Use only for holds returned by CancelWake or Drop.
func (h Hold) Abandoned(queued, now time.Time) Abandoned {
	return Abandoned{h, max(now.Sub(queued), 0)}
}

// CancelWake returns the waiting wake it ended. A late cancellation
// cannot release an admitted floor.
func (p *Pool) CancelWake(h Hold) (Hold, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	w := p.waiters[h.ID]
	if w == nil || w.hold != h || w.kind != Wake {
		return Hold{}, false
	}
	p.endWait(w)
	return h, true
}

// Drop forgets a session that sleeps at that generation and can no longer
// wake here, and ends the wake that waits for it. For any other
// generation, and for a session that holds a floor, it changes nothing.
// It returns the waiting attempt it ended, if any.
func (p *Pool) Drop(id ID, generation uint64) (Hold, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if s := p.sessions[id]; s == nil || s.state != Sleeping || s.gen != generation {
		return Hold{}, false
	}
	delete(p.sessions, id)
	if w := p.waiters[id]; w != nil {
		p.endWait(w)
		return w.hold, true
	}
	return Hold{}, false
}

// Retire forgets which attempts of a session have ended, and reports
// whether it did: not while the session is on the worker or an attempt
// waits for it. The caller retires a session only when no ask and no
// settlement for an attempt it gave out can still arrive, as when the
// session is deleted and its queue holds nothing for it. Until then the
// caller keeps the session's latest attempt and gives it to Restore.
func (p *Pool) Retire(id ID) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.sessions[id] != nil || p.waiters[id] != nil {
		return false
	}
	delete(p.ended, id)
	return true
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

// Waiting is one attempt that waits.
type Waiting struct {
	Hold
	Kind       Kind
	Unattended bool
	// Since is when it was first asked.
	Since time.Time
	// Order is its place among every attempt the worker was asked for,
	// 1 or more: of two that wait, the one first asked has the lower. It
	// stays the same while the attempt waits.
	Order uint64
}

// Waiting lists the attempts that wait, people's before unattended ones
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
		out[i] = Waiting{Hold: w.hold, Kind: w.kind, Unattended: w.unattended, Since: w.first, Order: w.seq}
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
