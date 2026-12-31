package fleetsession

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"math"
	"os"
	"slices"
	"sync"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/fleetlink"
	"github.com/cloudfield-ai/cloudfield/internal/selfupdate"
	"github.com/cloudfield-ai/cloudfield/internal/teamkey"
	"github.com/cloudfield-ai/cloudfield/internal/teamslice"
	"github.com/cloudfield-ai/cloudfield/internal/wakepool"
)

// Projection turns what a team has on this machine, each session counted
// once, and the floors it holds into the team as a placement counts it and
// as its CPU weight counts it. It only calculates.
type Projection func(team teamslice.Team, use wakepool.TeamUse) (admission, weight teamslice.Team, err error)

// Basis is the machine's own figures at one revision of what the operator
// provisioned for it.
type Basis struct {
	Revision string
	Machine  teamslice.Machine
	// SettingsSeq names the signed cell settings applied to the machine's
	// base. It changes independently of the revision the shares name.
	SettingsSeq uint64
	// Settings carry the wake allowance as the operator resolved it: the
	// pool sizes its headroom with it, and a placement's lines are drawn
	// with none.
	Settings teamslice.Settings
}

// Share is this machine's part of a team's sessions, in thousandths of a
// session, as a document verified for that team states it, and the
// revision of the machine's figures it was verified against.
type Share struct {
	PartMilli int64
	Revision  string
}

// VMState is what the machine finds of a session's VM.
type VMState uint8

const (
	VMAwake VMState = iota + 1
	VMPaused
	// VMStopped is a VM that is off, one that was made and never started
	// included.
	VMStopped
)

// VM is one session's VM on the machine.
type VM struct {
	ID         wakepool.ID
	Generation uint64
	State      VMState
}

// Census is everything the teams have on the machine now.
type Census struct {
	Sessions []VM
	// MemberVMs counts each team's VMs that take no session slot, and
	// Sandboxes its sandboxes with a disk here, in any state.
	MemberVMs, Sandboxes map[teamkey.Key]int64
}

// AccountParts is what a machine's accounts are kept with. Every one is
// required.
type AccountParts struct {
	// Path is the file the attempts are kept in.
	Path    string
	Project Projection
	Basis   func() (Basis, error)
	// Share is the part verified for team: false where the machine holds
	// none, which is not a part of zero.
	Share  func(team teamkey.Key) (Share, bool, error)
	Census func(ctx context.Context) (Census, error)
}

var (
	// ErrNoShare holds a placement while a team on the machine has no
	// verified part of it.
	ErrNoShare = errors.New("fleet sessions: this machine holds no part of the team's sessions")
	// ErrShareRevision holds a placement while a team's part was verified
	// against other figures than the machine has now.
	ErrShareRevision = errors.New("fleet sessions: the team's part is of another revision of this machine's figures")
	// ErrNoPart refuses a start for a team whose part is zero: such a part
	// lets what the team has here end and starts nothing.
	ErrNoPart = errors.New("fleet sessions: the team's part of this machine is zero")
	// ErrUnaccounted holds a placement while a session is awake that no
	// attempt holds a floor for.
	ErrUnaccounted = errors.New("fleet sessions: a session is awake that holds no floor")
)

const (
	stateWaiting = "waiting"
	stateHeld    = "held"
	stateAwake   = "awake"
	stateEnded   = "ended"
)

// attempt is a session's latest start or wake.
type attempt struct {
	Team       teamkey.Key   `json:"team"`
	Session    string        `json:"session"`
	Generation uint64        `json:"generation"`
	Attempt    uint64        `json:"attempt"`
	Key        string        `json:"key,omitempty"`
	Kind       wakepool.Kind `json:"kind"`
	State      string        `json:"state"`
	// Slept is, for a wake, the generation the session slept at before it.
	Slept      uint64    `json:"slept,omitempty"`
	Unattended bool      `json:"unattended,omitempty"`
	Since      time.Time `json:"since"`
	Requested  time.Time `json:"requested,omitzero"`
	Order      uint64    `json:"order"`
}

func (e *attempt) hold() wakepool.Hold {
	return wakepool.Hold{ID: wakepool.ID{Team: e.Team, Session: e.Session}, Generation: e.Generation, Attempt: e.Attempt}
}

func (e *attempt) floor() bool { return e != nil && (e.State == stateHeld || e.State == stateAwake) }

type accountFile struct {
	Order    uint64        `json:"order"`
	Attempts []attempt     `json:"attempts"`
	Receipts []WakeReceipt `json:"wake_receipts,omitempty"`
}

// Accounts is one machine's account of the floors its teams' sessions
// hold. Every start and wake asks it first, one at a time across the whole
// machine, and it writes each attempt down before the attempt may run: the
// same start or wake asked again is answered as the one attempt it is,
// also after a restart, and holds one floor.
//
// What the file says never holds less than the pool does. A write that
// fails leaves the floor held, or the attempt refused.
type Accounts struct {
	parts        AccountParts
	holdSettings func(Basis) (release func(), ok bool)

	mu       sync.Mutex
	pool     *wakepool.Pool
	attempts map[wakepool.ID]*attempt
	order    uint64
	receipts []WakeReceipt
	// unsettled is the attempts a restart found admitted and not known to
	// be up.
	unsettled map[wakepool.ID]bool
}

// OpenAccounts reads the attempts the machine kept and what the teams have
// on it now, and restores the pool from both. An attempt that was admitted
// holds its floor until Up, Failed or Slept settles it: Unsettled lists
// those. An attempt that waited waits on. A session that is awake with no
// attempt is given one, so that its floor is counted.
func OpenAccounts(parts AccountParts) (*Accounts, error) {
	if parts.Path == "" || parts.Project == nil || parts.Basis == nil || parts.Share == nil || parts.Census == nil {
		return nil, errors.New("fleet sessions: a machine's accounts need a file, a projection, the machine's figures, the teams' parts and what the teams have here")
	}
	a := &Accounts{parts: parts, attempts: map[wakepool.ID]*attempt{}, unsettled: map[wakepool.ID]bool{}}
	b, err := os.ReadFile(parts.Path)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, fmt.Errorf("fleet sessions: read the attempts: %w", err)
	}
	if err == nil {
		var f accountFile
		if err = json.Unmarshal(b, &f); err != nil {
			return nil, fmt.Errorf("fleet sessions: attempts %s: %w", parts.Path, err)
		}
		a.order = f.Order
		a.receipts = f.Receipts
		for _, e := range f.Attempts {
			id := e.hold().ID
			if a.attempts[id] != nil {
				return nil, fmt.Errorf("fleet sessions: attempts %s list session %s of %s twice", parts.Path, e.Session, e.Team)
			}
			a.attempts[id] = &e
		}
	}
	basis, census, err := a.read()
	if err != nil {
		return nil, err
	}
	settings, err := poolSettings(basis, census)
	if err != nil {
		return nil, err
	}
	if a.pool, err = wakepool.New(settings); err != nil {
		return nil, err
	}
	here := make(map[wakepool.ID]VM, len(census.Sessions))
	for _, v := range census.Sessions {
		if _, twice := here[v.ID]; twice {
			return nil, fmt.Errorf("fleet sessions: session %s of %s is on this machine twice", v.ID.Session, v.ID.Team)
		}
		here[v.ID] = v
	}
	ids := slices.Collect(maps.Keys(here))
	for id := range a.attempts {
		if _, ok := here[id]; !ok {
			ids = append(ids, id)
		}
	}
	var (
		residents []wakepool.Resident
		ended     []wakepool.Hold
		waiting   []wakepool.Waiting
	)
	for _, id := range ids {
		v, ok := here[id]
		e := a.attempts[id]
		asleep := ok && v.State != VMAwake
		// A session written down as awake that is not has slept or gone,
		// and an attempt that waits for what is no longer so has ended.
		if e != nil && e.State == stateAwake && (!ok || asleep || v.Generation != e.Generation) {
			e.State = stateEnded
		}
		if e != nil && e.State == stateWaiting {
			if e.Kind == wakepool.Start && ok || e.Kind == wakepool.Wake && (!asleep || v.Generation > e.Generation) {
				e.State = stateEnded
			}
		}
		switch {
		case e != nil && e.State == stateHeld:
			r := wakepool.Resident{Hold: e.hold(), State: wakepool.Uncertain}
			if e.Kind == wakepool.Wake {
				r.SleptGeneration = e.Slept
			}
			residents = append(residents, r)
			a.unsettled[id] = true
			continue
		case e != nil && e.State == stateAwake:
			residents = append(residents, wakepool.Resident{Hold: e.hold(), State: wakepool.Awake})
			continue
		case e != nil && e.State == stateWaiting:
			waiting = append(waiting, wakepool.Waiting{Hold: e.hold(), Kind: e.Kind, Unattended: e.Unattended, Since: e.Since, Order: e.Order})
		case e != nil && (!ok || asleep):
			ended = append(ended, e.hold())
		}
		switch {
		case !ok:
		case asleep:
			residents = append(residents, wakepool.Resident{Hold: wakepool.Hold{ID: id, Generation: v.Generation}, State: wakepool.Sleeping})
		default:
			given := &attempt{Team: id.Team, Session: id.Session, Generation: v.Generation, Attempt: 1, Kind: wakepool.Start, State: stateAwake}
			if e != nil && e.Generation > v.Generation {
				return nil, fmt.Errorf("fleet sessions: session %s of %s is awake at generation %d, before the %d its last attempt had", id.Session, id.Team, v.Generation, e.Generation)
			}
			if e != nil && e.Generation == v.Generation {
				given.Attempt = e.Attempt + 1
			}
			a.attempts[id] = given
			residents = append(residents, wakepool.Resident{Hold: given.hold(), State: wakepool.Awake})
		}
	}
	if err = a.save(); err != nil {
		return nil, err
	}
	if err = a.pool.Restore(residents, ended, waiting); err != nil {
		return nil, err
	}
	return a, nil
}

func (a *Accounts) save() error {
	f := accountFile{Order: a.order, Receipts: a.receipts}
	for _, e := range a.attempts {
		f.Attempts = append(f.Attempts, *e)
	}
	slices.SortFunc(f.Attempts, func(x, y attempt) int {
		return cmp.Or(cmp.Compare(x.Team, y.Team), cmp.Compare(x.Session, y.Session))
	})
	b, err := json.Marshal(f)
	if err != nil {
		return fmt.Errorf("fleet sessions: write the attempts: %w", err)
	}
	if err = selfupdate.WriteFileAtomic(a.parts.Path, b); err != nil {
		return fmt.Errorf("fleet sessions: write the attempts: %w", err)
	}
	return nil
}

func (a *Accounts) figures() (Basis, error) {
	basis, err := a.parts.Basis()
	if err != nil {
		return Basis{}, fmt.Errorf("fleet sessions: this machine's figures are not known: %w", err)
	}
	if basis.Revision == "" {
		return Basis{}, errors.New("fleet sessions: this machine's figures name no revision")
	}
	return basis, nil
}

// read is the machine's figures and what the teams have on it.
func (a *Accounts) read() (Basis, Census, error) {
	basis, err := a.figures()
	if err != nil {
		return Basis{}, Census{}, err
	}
	ctx, cancel := fleetlink.WithCensusTimeout(context.Background())
	defer cancel()
	census, err := a.parts.Census(ctx)
	if err == nil {
		err = ctx.Err()
	}
	if err != nil {
		return Basis{}, Census{}, fmt.Errorf("fleet sessions: what the teams have on this machine is not known: %w", err)
	}
	return basis, census, nil
}

func poolSettings(b Basis, c Census) (wakepool.Settings, error) {
	var members int64
	for team, n := range c.MemberVMs {
		if n < 0 || n > math.MaxInt64-members {
			return wakepool.Settings{}, fmt.Errorf("fleet sessions: team %s has %d VMs that take no session slot", team, n)
		}
		members += n
	}
	floor := b.Settings.MemberVMFloorMilliCores
	if b.Machine.PhysicalCores < 0 || b.Machine.PhysicalCores > math.MaxInt64/1000 || floor < 0 || members > 0 && floor > math.MaxInt64/members {
		return wakepool.Settings{}, errors.New("fleet sessions: this machine's CPU figures are out of range")
	}
	return wakepool.Settings{
		CapacityMillicores: b.Machine.PhysicalCores * 1000, HostMillicores: b.Settings.HostReserveMilliCores,
		MemberMillicores: floor * members, FloorMillicores: b.Settings.SlotFloorMilliCores,
		AllowanceThousandths: b.Settings.WakeAllowance,
	}, nil
}

// count is each team's sessions on the machine, every one once: a session
// an attempt holds a floor for is the pool's to count and no sleeper, and
// so is the session an ask is for.
func (a *Accounts) count(c Census, asked *wakepool.ID) (map[teamkey.Key]*teamslice.Team, error) {
	counts := map[teamkey.Key]*teamslice.Team{}
	of := func(team teamkey.Key) *teamslice.Team {
		if counts[team] == nil {
			counts[team] = &teamslice.Team{Key: team}
		}
		return counts[team]
	}
	seen := make(map[wakepool.ID]bool, len(c.Sessions))
	for _, v := range c.Sessions {
		if !v.ID.Team.Valid() || v.ID.Session == "" || v.Generation == 0 || seen[v.ID] {
			return nil, fmt.Errorf("fleet sessions: session %q of %q is not one VM of a team at a generation", v.ID.Session, v.ID.Team)
		}
		seen[v.ID] = true
		t, e := of(v.ID.Team), a.attempts[v.ID]
		switch {
		case e.floor() && e.State == stateAwake && v.State == VMAwake:
			t.Awake++
		case e.floor():
		case asked != nil && v.ID == *asked && v.State != VMAwake:
		case v.State == VMAwake:
			return nil, fmt.Errorf("%w: session %s of %s", ErrUnaccounted, v.ID.Session, v.ID.Team)
		case v.State == VMPaused:
			t.Paused++
		case v.State == VMStopped:
			t.Stopped++
		default:
			return nil, fmt.Errorf("fleet sessions: session %s of %s has no known state", v.ID.Session, v.ID.Team)
		}
	}
	for team, n := range c.MemberVMs {
		if !team.Valid() {
			return nil, fmt.Errorf("fleet sessions: team key %q is not valid", team)
		}
		of(team).MemberVMs = n
	}
	for team, n := range c.Sandboxes {
		if !team.Valid() {
			return nil, fmt.Errorf("fleet sessions: team key %q is not valid", team)
		}
		of(team).Sandboxes = n
	}
	for id, e := range a.attempts {
		if e.floor() {
			of(id.Team)
		}
	}
	if asked != nil {
		of(asked.Team)
	}
	return counts, nil
}

// share is the part verified for team against the figures b.
func (a *Accounts) share(b Basis, team teamkey.Key) (Share, error) {
	s, ok, err := a.parts.Share(team)
	switch {
	case err != nil:
		return Share{}, fmt.Errorf("fleet sessions: team %s: its part of this machine cannot be read: %w", team, err)
	case !ok:
		return Share{}, fmt.Errorf("%w: team %s", ErrNoShare, team)
	case s.Revision != b.Revision:
		return Share{}, fmt.Errorf("%w: team %s", ErrShareRevision, team)
	case s.PartMilli < 0:
		return Share{}, fmt.Errorf("fleet sessions: team %s has a part below zero", team)
	}
	return s, nil
}

// Ask is one start or wake of a session.
type Ask struct {
	ID         wakepool.ID
	Generation uint64
	// Kind is the caller's finding, as wakepool.Ask has it.
	Kind wakepool.Kind
	// Key names this start or wake and no other of the session: the call
	// it serves, sent again, has the same key. Only the session's latest
	// attempt is known by its key: a call older than that is answered
	// from the caller's own record, and never asks again.
	Key string
	// Sandboxes is how many sandboxes with a disk a start adds to those
	// the census counts: 0 where its disks are on the machine already.
	Sandboxes  int64
	Unattended bool
	// Requested is the team's first request time for a queued wake. A
	// retry keeps the original time, independently of the worker's Now.
	Requested time.Time
	Now       time.Time
}

// Answer is the answer to an Ask, and the attempt the ask is: every
// later call that settles the floor names Hold.
type Answer struct {
	wakepool.Decision
	Hold wakepool.Hold
}

// Begin asks for a floor for a start or a wake. The attempt may run only
// where the answer's Admitted is set, and is new work only where Again is
// not.
//
// A start is a placement. Every team on the machine must have a part
// verified against the machine's figures as they are, and the team that
// asks one above zero; the machine is then drawn with the start made, each
// session counted once, and teamslice.Admit decides: its *teamslice.Refused
// is returned as it is. Once the pool has given the floor, what it counts
// for the team is read back and must be what was drawn. A wake asks for no
// part and crosses no line of a placement: the pool alone decides it.
//
// An error leaves the attempt holding nothing, except where it says the
// floor is held.
func (a *Accounts) Begin(ask Ask) (Answer, error) {
	hold := wakepool.Hold{ID: ask.ID, Generation: ask.Generation, Attempt: 1}
	switch {
	case !ask.ID.Team.Valid() || ask.ID.Session == "" || ask.Generation == 0:
		return Answer{}, errors.New("fleet sessions: an ask names a session of a team at a generation")
	case ask.Kind != wakepool.Start && ask.Kind != wakepool.Wake:
		return Answer{}, errors.New("fleet sessions: an ask is a start or a wake")
	case ask.Key == "" || ask.Now.IsZero() || ask.Sandboxes < 0:
		return Answer{}, errors.New("fleet sessions: an ask has a key, a time and no sandboxes below zero")
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	e := a.attempts[ask.ID]
	switch {
	case e != nil && e.Generation > ask.Generation:
		return Answer{}, wakepool.ErrStale
	case e != nil && e.Generation == ask.Generation && e.Key == ask.Key && e.Kind == ask.Kind:
		hold.Attempt = e.Attempt
		if e.State == stateEnded {
			return Answer{Hold: hold}, wakepool.ErrStale
		}
	case e.floor():
		return Answer{}, wakepool.ErrBusy
	default:
		// An attempt that waits holds nothing: another start or wake of
		// the session takes its place.
		if e != nil && e.State == stateWaiting {
			if err := a.giveUp(e); err != nil {
				return Answer{}, err
			}
		}
		if e != nil && e.Generation == ask.Generation {
			hold.Attempt = e.Attempt + 1
		}
		e = nil
	}

	var (
		basis  Basis
		census Census
		err    error
	)
	// An awake attempt only repeats a result. A floor held for a VM
	// still awaiting first boot must use the settings in force now.
	checkSettings := a.holdSettings != nil && (e == nil || e.State != stateAwake)
	switch {
	case !e.floor():
		basis, census, err = a.read()
	case checkSettings:
		basis, err = a.figures()
	}
	if err != nil {
		return Answer{}, err
	}
	if checkSettings {
		release, ok := a.holdSettings(basis)
		if !ok {
			return Answer{}, errSettings
		}
		defer release()
	}
	if e.floor() {
		d, acquireErr := a.pool.Acquire(wakepool.Ask{Hold: hold, Kind: ask.Kind, Unattended: ask.Unattended, Now: ask.Now})
		return Answer{Decision: d, Hold: hold}, acquireErr
	}
	settings, err := poolSettings(basis, census)
	if err != nil {
		return Answer{}, err
	}
	if err = a.pool.Configure(settings); err != nil {
		return Answer{}, err
	}
	counts, err := a.count(census, &ask.ID)
	if err != nil {
		return Answer{}, err
	}
	var slept uint64
	if ask.Kind == wakepool.Wake {
		i := slices.IndexFunc(census.Sessions, func(v VM) bool { return v.ID == ask.ID })
		switch {
		case i < 0 || census.Sessions[i].State == VMAwake:
			return Answer{}, wakepool.ErrUnknown
		case census.Sessions[i].Generation > ask.Generation:
			return Answer{}, wakepool.ErrStale
		}
		slept = census.Sessions[i].Generation
	}
	var drawn teamslice.Team
	if ask.Kind == wakepool.Start {
		if drawn, err = a.place(basis, counts, ask); err != nil {
			return Answer{}, err
		}
	}

	if e == nil {
		prior := a.attempts[ask.ID]
		e = &attempt{
			Team: ask.ID.Team, Session: ask.ID.Session, Generation: ask.Generation, Attempt: hold.Attempt, Key: ask.Key,
			Kind: ask.Kind, State: stateWaiting, Slept: slept, Unattended: ask.Unattended, Since: ask.Now, Requested: ask.Requested.UTC(), Order: a.order + 1,
		}
		a.attempts[ask.ID] = e
		a.order++
		if err = a.save(); err != nil {
			a.order--
			if a.attempts[ask.ID] = prior; prior == nil {
				delete(a.attempts, ask.ID)
			}
			return Answer{}, err
		}
	}
	d, err := a.pool.Acquire(wakepool.Ask{Hold: hold, Kind: ask.Kind, Unattended: ask.Unattended, Now: ask.Now})
	if err != nil {
		return Answer{Hold: hold}, errors.Join(err, a.giveUp(e))
	}
	if !d.Admitted {
		return Answer{Decision: d, Hold: hold}, nil
	}
	if ask.Kind == wakepool.Start {
		after := *counts[ask.ID.Team]
		after.PartMilli, after.Sandboxes = drawn.PartMilli, after.Sandboxes+ask.Sandboxes
		read, _, readErr := a.parts.Project(after, a.pool.TeamUse(ask.ID.Team))
		if readErr != nil || read != drawn {
			return Answer{Hold: hold}, errors.Join(fmt.Errorf("fleet sessions: team %s holds other floors than the start was drawn with", ask.ID.Team), readErr, a.giveUp(e))
		}
	}
	e.State = stateHeld
	if err = a.save(); err != nil {
		e.State = stateWaiting
		return Answer{Hold: hold}, errors.Join(err, a.giveUp(e))
	}
	return Answer{Decision: d, Hold: hold}, nil
}

// Outcome is what became of an attempt that held a floor.
type Outcome uint8

const (
	// OutcomePending leaves the floor held: the session's VM is made and
	// not up, or the machine does not know what became of it.
	OutcomePending Outcome = iota
	OutcomeUp
	OutcomeFailed
)

// Waits is the error of an attempt that holds no floor yet. Asked again
// with the same key, it is the same attempt.
type Waits struct{ Reason wakepool.Reason }

func (w *Waits) Error() string { return "no floor: " + string(w.Reason) }

// Admit is Begin for a caller that makes one call before it starts or
// wakes a session and one after. It returns what settles the attempt,
// which the caller calls once the session is up or the attempt failed, or
// a *Waits where the attempt holds no floor.
//
// again says the attempt held its floor before this ask. The caller then
// reads the session's VM, as it does before any start, and runs only what
// has not run: after a restart this machine does not know whether such an
// attempt is up, and holds its floor until the caller settles it.
func (a *Accounts) Admit(ask Ask) (settle func(Outcome) error, again bool, err error) {
	got, err := a.Begin(ask)
	switch {
	case err != nil:
		return nil, false, err
	case !got.Admitted && !got.Unsettled:
		return nil, false, &Waits{Reason: got.Reason}
	}
	return func(o Outcome) error {
		switch o {
		case OutcomeUp:
			return a.Up(got.Hold)
		case OutcomeFailed:
			return a.Failed(got.Hold)
		}
		return nil
	}, got.Again || got.Unsettled, nil
}

// Ended is Slept for the attempt that holds a floor for a session at
// generation, whichever it is. A session that holds none changes nothing.
func (a *Accounts) Ended(id wakepool.ID, generation uint64, resumable bool) error {
	h, ok := a.Holding(id)
	if !ok || h.Generation != generation {
		return nil
	}
	return a.Slept(h, resumable)
}

// place draws the machine with ask's start made and returns the team that
// asks as the placement counts it.
func (a *Accounts) place(b Basis, counts map[teamkey.Key]*teamslice.Team, ask Ask) (teamslice.Team, error) {
	var (
		drawn teamslice.Team
		teams []teamslice.Team
	)
	for _, key := range slices.Sorted(maps.Keys(counts)) {
		t := *counts[key]
		share, err := a.share(b, key)
		if err != nil {
			return teamslice.Team{}, err
		}
		t.PartMilli = share.PartMilli
		use := a.pool.TeamUse(key)
		if key == ask.ID.Team {
			if share.PartMilli == 0 {
				return teamslice.Team{}, fmt.Errorf("%w: team %s", ErrNoPart, key)
			}
			if use.InFlight == math.MaxInt64 || t.Sandboxes > math.MaxInt64-ask.Sandboxes {
				return teamslice.Team{}, fmt.Errorf("fleet sessions: team %s has a count out of range", key)
			}
			use.InFlight++
			t.Sandboxes += ask.Sandboxes
		}
		admission, _, err := a.parts.Project(t, use)
		if err != nil {
			return teamslice.Team{}, fmt.Errorf("fleet sessions: team %s is not counted the same by the machine and its floors: %w", key, err)
		}
		if key == ask.ID.Team {
			drawn = admission
		}
		teams = append(teams, admission)
	}
	set := b.Settings
	set.WakeAllowance = 0
	return drawn, teamslice.Admit(b.Machine, teams, set)
}

// giveUp ends an attempt that Begin could not carry through: it holds no
// floor and is refused when asked again. Caller holds a.mu.
func (a *Accounts) giveUp(e *attempt) error {
	e.State = stateEnded
	err := a.save()
	if released := a.pool.Release(e.hold()); released != nil {
		// The pool holds a floor the file says has ended: no more than the
		// file says is ever freed.
		e.State = stateHeld
		return errors.Join(err, released)
	}
	return err
}

// open is the attempt h names, where it has not ended. Caller holds a.mu.
func (a *Accounts) open(h wakepool.Hold) *attempt {
	if e := a.attempts[h.ID]; e != nil && e.State != stateEnded && e.hold() == h {
		return e
	}
	return nil
}

// Up says the session of the attempt h is up, once: again it changes
// nothing. wakepool.ErrNoHold means h holds no floor and the session must
// not run for it. Any other error leaves the floor held and the session
// counted as up until this machine restarts, which finds the attempt
// unsettled: the caller says Up again.
func (a *Accounts) Up(h wakepool.Hold) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	e := a.open(h)
	if !e.floor() {
		return wakepool.ErrNoHold
	}
	if err := a.pool.Awake(h); err != nil {
		return err
	}
	delete(a.unsettled, h.ID)
	if e.State == stateAwake {
		return nil
	}
	e.State = stateAwake
	return a.save()
}

// Failed gives up the attempt h: its wait, or its floor where the session
// is not up, which wakepool.ErrAwake refuses. A wake's session sleeps here
// again. A second call changes nothing. An error leaves the floor held.
func (a *Accounts) Failed(h wakepool.Hold) error {
	return a.end(h, func() error { return a.pool.Release(h) }, true)
}

// Slept ends the floor the attempt h holds: with resumable the session
// sleeps here, without the machine forgets it. A second call changes
// nothing. An error leaves the floor held.
func (a *Accounts) Slept(h wakepool.Hold, resumable bool) error {
	return a.end(h, func() error { a.pool.Sleep(h, resumable); return nil }, false)
}

func (a *Accounts) end(h wakepool.Hold, settle func() error, failed bool) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	e := a.open(h)
	switch {
	case e == nil:
		return nil
	case failed && e.State == stateAwake:
		return wakepool.ErrAwake
	case !failed && e.State == stateWaiting:
		return wakepool.ErrNoHold
	}
	was := e.State
	e.State = stateEnded
	if err := a.save(); err != nil {
		e.State = was
		return err
	}
	delete(a.unsettled, h.ID)
	return settle()
}

// Removed forgets a session that sleeps at generation and can no longer
// wake here, and ends the wake that waits for it, as wakepool.Pool.Drop
// does.
func (a *Accounts) Removed(id wakepool.ID, generation uint64) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.pool.Drop(id, generation)
	e := a.attempts[id]
	if e == nil || e.State != stateWaiting || slices.ContainsFunc(a.pool.Waiting(), func(w wakepool.Waiting) bool { return w.ID == id }) {
		return nil
	}
	e.State = stateEnded
	return a.save()
}

// Retire forgets which attempts of a session have ended, and reports
// whether it did, under the rule of wakepool.Pool.Retire.
func (a *Accounts) Retire(id wakepool.ID) (bool, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if e := a.attempts[id]; e != nil && e.State != stateEnded || !a.pool.Retire(id) {
		return false, nil
	}
	e := a.attempts[id]
	delete(a.attempts, id)
	if err := a.save(); err != nil {
		if e != nil {
			a.attempts[id] = e
		}
		return false, err
	}
	return true, nil
}

// Holding is the attempt that holds a floor for a session.
func (a *Accounts) Holding(id wakepool.ID) (wakepool.Hold, bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	e := a.attempts[id]
	if !e.floor() {
		return wakepool.Hold{}, false
	}
	return e.hold(), true
}

// Unsettled lists the attempts a restart found admitted and not known to
// be up. Each holds its floor until Up, Failed or Slept names it.
func (a *Accounts) Unsettled() []wakepool.Hold {
	a.mu.Lock()
	defer a.mu.Unlock()
	var holds []wakepool.Hold
	for id := range a.unsettled {
		holds = append(holds, a.attempts[id].hold())
	}
	return holds
}

// Team is team as its CPU weight counts it now, with its verified part. An
// error is a part that is missing or of another revision, or counts that
// do not agree: the team is then held to nothing.
func (a *Accounts) Team(team teamkey.Key) (teamslice.Team, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	basis, census, err := a.read()
	if err != nil {
		return teamslice.Team{}, err
	}
	share, err := a.share(basis, team)
	if err != nil {
		return teamslice.Team{}, err
	}
	counts, err := a.count(census, &wakepool.ID{Team: team})
	if err != nil {
		return teamslice.Team{}, err
	}
	t := *counts[team]
	t.PartMilli = share.PartMilli
	_, weight, err := a.parts.Project(t, a.pool.TeamUse(team))
	return weight, err
}

// Counted is the generation at which the accounts count each session a
// team has on the machine now, and the generation each session holds a
// floor at, both under one turn: every session of the census they are
// kept with, once the count they draw from it for a placement is whole.
// An error is a census that cannot be read or does not add up, as with a
// session awake that holds no floor: nothing is then known to be counted.
//
// It waits for its turn and for the census no longer than ctx: a start
// whose own census waits on a VM that stopped answering holds the turn
// for as long, and a read that ended with ctx is an error too.
func (a *Accounts) Counted(ctx context.Context) (counted, floors map[wakepool.ID]uint64, err error) {
	if err = a.lock(ctx); err != nil {
		return nil, nil, fmt.Errorf("fleet sessions: what the teams have on this machine is not known: %w", err)
	}
	defer a.mu.Unlock()
	census, err := a.parts.Census(ctx)
	if err != nil {
		return nil, nil, fmt.Errorf("fleet sessions: what the teams have on this machine is not known: %w", err)
	}
	if _, err = a.count(census, nil); err != nil {
		return nil, nil, err
	}
	counted = make(map[wakepool.ID]uint64, len(census.Sessions))
	for _, v := range census.Sessions {
		counted[v.ID] = v.Generation
	}
	floors = map[wakepool.ID]uint64{}
	for id, e := range a.attempts {
		if e.floor() {
			floors[id] = e.Generation
		}
	}
	return counted, floors, nil
}

// lock takes the accounts' turn, or gives up when ctx ends first.
func (a *Accounts) lock(ctx context.Context) error {
	if a.mu.TryLock() {
		return nil
	}
	locked := make(chan struct{})
	go func() {
		a.mu.Lock()
		select {
		case locked <- struct{}{}:
		case <-ctx.Done():
			a.mu.Unlock()
		}
	}()
	select {
	case <-locked:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// Use is the pool's counts and headroom.
func (a *Accounts) Use() (wakepool.Use, error) { return a.pool.Use() }
