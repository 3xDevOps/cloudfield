package workercheck

import (
	"crypto/sha256"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"math"
	"slices"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/teamlimit"
	"github.com/cloudfield-ai/cloudfield/internal/teamslice"
	inventoryv1 "github.com/cloudfield-ai/cloudfield/wire/inventory/v1"
	placementv1 "github.com/cloudfield-ai/cloudfield/wire/placement/v1"
	"github.com/cloudfield-ai/cloudfield/wire/signed"
)

// Shape is a CPU and a memory ceiling.
type Shape = placementv1.Shape

// Request is what a controller asks a worker to create.
type Request struct {
	Session string
	Kind    string
	Class   string
	Shape   Shape
	// EndsAt is when what is created ends on the worker.
	EndsAt time.Time
	// Call is the caller's own name for what it asks the machine first
	// under this create, kept with the record of a first use. It is no
	// part of what is asked: a repeat is the same request under any name.
	Call string `json:"-"`
}

// Created is a checked and journaled create.
type Created struct {
	// ID is the id of the grant or create statement it was made under.
	ID string
	// Repeat says this same request under this same document was journaled
	// before: the caller answers with what it did then and starts nothing.
	Repeat bool
	// Admission is what the generation was admitted under. A repeat has
	// what the first use stored.
	Admission Admission
}

func over(v, limit int64) bool { return limit != 0 && v > limit }

// authority is a verified document that lets one thing be created.
type authority struct {
	// id tells this create from another under the same team: the grant's
	// id or the statement's create id.
	id         string
	admission  Admission
	generation int64
	shape      Shape
	limitsSeq  int64
	createBy   time.Time
	// check is the document's own check of the create at now.
	check func(placementv1.Create, time.Time) error
}

// Create checks the placement grant a controller sends with the create r
// on link l, against the operator's limits for the link's team, and writes
// it to the journal. The caller starts the VM only after a nil error with
// Repeat false.
func (w *Worker) Create(l *Link, grant string, r Request, now time.Time) (Created, error) {
	g, err := placementv1.Open(grant, w.cfg.Placement(now)...)
	if err != nil {
		return Created{}, fmt.Errorf("%w: %w", ErrDocument, err)
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	if err := w.live(l); err != nil {
		return Created{}, err
	}
	return w.admit(l, grant, authority{
		id: g.GrantID, admission: Admission{Under: string(signed.PlacementGrant), GrantID: g.GrantID, Epoch: g.Epoch},
		generation: g.Generation, shape: g.Shape, limitsSeq: g.LimitsSeq, createBy: g.CreateBy.Time,
		check: func(c placementv1.Create, now time.Time) error {
			if g.Epoch != l.Epoch {
				return fmt.Errorf("%w: grant at epoch %d, link at %d", ErrStaleEpoch, g.Epoch, l.Epoch)
			}
			if err := g.Check(c, now); err != nil {
				return fmt.Errorf("%w: %w", ErrGrant, err)
			}
			return nil
		},
	}, r, 0, now)
}

// statement opens a create statement signed with the host key of l's team
// certificate.
func statement(l *Link, doc string) (placementv1.Statement, error) {
	s, err := placementv1.OpenStatement(doc, l.hostKey)
	if err != nil {
		return placementv1.Statement{}, fmt.Errorf("%w: %w", ErrDocument, err)
	}
	return s, nil
}

// under is the verified statement s as the authority of one create on l,
// under the standing document of kind under numbered seq, which admission
// stands for: its reference is in it.
func under(l *Link, s placementv1.Statement, under string, seq int64, admission Admission) authority {
	admission.Under, admission.Epoch, admission.Seq, admission.CreateID = under, s.Epoch, seq, s.CreateID
	return authority{
		id: s.CreateID, admission: admission, generation: s.Generation, shape: s.Shape, createBy: s.CreateBy.Time,
		check: func(c placementv1.Create, now time.Time) error {
			err := s.Check(c, under, seq, now)
			switch {
			case err == nil:
				return nil
			case s.Epoch != l.Epoch:
				return fmt.Errorf("%w: %w", ErrStaleEpoch, err)
			case s.Under != under || s.Seq != seq:
				return fmt.Errorf("%w: %w", ErrStale, err)
			}
			return fmt.Errorf("%w: %w", ErrGrant, err)
		},
	}
}

// CreateUnderOrder is Create on a worker with StatementCreates set: in
// place of a grant the controller sends a create statement under the serve
// order this worker holds for its team now, an assignment at the link's
// epoch. Each statement is used once, as a grant is. What is created is
// admitted under the order: its Admission has the order's reference as its
// grant id.
func (w *Worker) CreateUnderOrder(l *Link, doc string, r Request, now time.Time) (Created, error) {
	if !w.cfg.StatementCreates {
		return Created{}, ErrNoStatements
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	if err := w.live(l); err != nil {
		return Created{}, err
	}
	team := l.Team.String()
	s, err := statement(l, doc)
	if err != nil {
		return Created{}, err
	}
	order, ref := w.state.Serve[team], w.state.ServeRefs[team]
	if _, repeat := w.used(team, s.CreateID, doc, r); repeat {
		// The journal holds the order it was first checked under.
		return w.admit(l, doc, under(l, s, UnderOrder, s.Seq, Admission{}), r, 0, now)
	}
	switch {
	case order.Action == ActionAssign && order.Epoch != l.Epoch:
		return Created{}, fmt.Errorf("%w: serve order at epoch %d, link at %d", ErrStaleEpoch, order.Epoch, l.Epoch)
	case order.Action == ActionAssign && s.Seq == order.Seq && ref == "":
		return Created{}, fmt.Errorf("%w: serve order %d for %s", ErrNoReference, order.Seq, team)
	}
	return w.admit(l, doc, under(l, s, UnderOrder, order.Seq, Admission{GrantID: ref}), r, 0, now)
}

// leaseRefusal is which refusal a lease that fails its own check is.
func leaseRefusal(p placementv1.Lease, h placementv1.Holder, now time.Time) error {
	switch {
	case p.Cell != h.Cell || !slices.ContainsFunc(p.Workers, func(w placementv1.LeaseWorker) bool { return w.Worker == h.Worker }):
		return ErrScope
	case now.Before(p.IssuedAt.Add(-signed.ClockTolerance)):
		return ErrNotYetValid
	case now.After(p.NotAfter.Add(signed.ClockTolerance)):
		return ErrExpired
	}
	return ErrGrant
}

// CreateUnderLease is Create for a controller that cannot reach whoever
// grants placements: it sends its team's placement lease and a create
// statement under it. The worker counts the team's sandboxes of the
// lease's class here, this one included and whatever they were created
// under, against this machine's own entry in the lease. It takes one lease
// per team and epoch, the one with the highest seq it has seen, of
// whatever class: a lower seq is stale, and the same seq is the same
// signed envelope or a conflict. What is created is admitted under the
// lease: its Admission has the lease's reference as its lease id.
func (w *Worker) CreateUnderLease(l *Link, lease, made string, r Request, now time.Time) (Created, error) {
	p, err := placementv1.OpenLease(lease, w.cfg.Placement(now)...)
	if err != nil {
		return Created{}, fmt.Errorf("%w: %w", ErrDocument, err)
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	if err = w.live(l); err != nil {
		return Created{}, err
	}
	team, ref := l.Team.String(), Reference(lease)
	holder := placementv1.Holder{Cell: w.cfg.Cell, Worker: w.cfg.Worker, Team: team, Epoch: l.Epoch, Class: r.Class}
	residents, err := p.Check(holder, now)
	if err != nil {
		return Created{}, fmt.Errorf("%w: %w", leaseRefusal(p, holder, now), err)
	}
	s, err := statement(l, made)
	if err != nil {
		return Created{}, err
	}
	a, doc := under(l, s, UnderLease, p.Seq, Admission{LeaseID: ref}), lease+"."+made
	if _, journaled := w.state.Grants[team+"/"+a.id]; journaled {
		// A used id is a repeat or refused, whatever lease is held now.
		return w.admit(l, doc, a, r, residents, now)
	}
	held, known := w.state.Leases[team]
	known = known && held.Lease.Epoch == p.Epoch
	switch {
	case known && p.Seq < held.Lease.Seq:
		return Created{}, fmt.Errorf("%w: lease %d, this machine has seen %d", ErrStale, p.Seq, held.Lease.Seq)
	case known && p.Seq == held.Lease.Seq && ref != held.Ref:
		return Created{}, fmt.Errorf("%w: lease %d", ErrConflict, p.Seq)
	}
	// The statement is checked as admit will check it, so a lease takes
	// the place of the one held only with a create it covers.
	next, err := w.next(team, r.Session)
	if err != nil {
		return Created{}, err
	}
	if err = a.check(w.asked(l, r, next), now); err != nil {
		return Created{}, err
	}
	if !known || p.Seq > held.Lease.Seq {
		if err = w.update(func(s *State) {
			put(&s.Leases, team, HeldLease{Lease: p, Ref: ref})
			leased(s, p)
		}); err != nil {
			return Created{}, err
		}
	}
	return w.admit(l, doc, a, r, residents, now)
}

// journalDigest is what a journal entry keeps of the signed bytes doc and
// the request r they came with.
func journalDigest(doc string, r Request) ([32]byte, error) {
	ask, err := json.Marshal(r)
	if err != nil {
		return [32]byte{}, err
	}
	return sha256.Sum256(append([]byte(doc+"\x00"), ask...)), nil
}

// used is the journal entry of id for team, and whether it is of these
// same signed bytes and this same request.
func (w *Worker) used(team, id, doc string, r Request) (UsedGrant, bool) {
	entry, ok := w.state.Grants[team+"/"+id]
	digest, err := journalDigest(doc, r)
	return entry, ok && err == nil && entry.Digest == digest
}

// next is the generation the next create of team's session makes at
// least: one above every generation the session ever had here, standing,
// ended or settled. A journal written before Generations was kept has
// the standing record in its place.
func (w *Worker) next(team, session string) (int64, error) {
	if _, spent := w.state.SpentSignIns[team+"/"+session]; spent {
		return 0, fmt.Errorf("%w: the sign-in was removed before it was made here", ErrGrant)
	}
	highest := w.state.Generations[team+"/"+session]
	for _, v := range w.state.VMs {
		if v.Team == team && v.Session == session {
			highest = max(highest, v.Generation)
		}
	}
	if highest == math.MaxInt64 {
		return highest, fmt.Errorf("%w: %s has had its last generation", ErrGrant, session)
	}
	return highest + 1, nil
}

// asked is r as a document checks it, for a generation of at least next.
func (w *Worker) asked(l *Link, r Request, next int64) placementv1.Create {
	return placementv1.Create{
		Cell: w.cfg.Cell, Worker: w.cfg.Worker, Team: l.Team.String(), Controller: l.Controller, MinEpoch: l.Epoch,
		Session: r.Session, Kind: r.Kind, Class: r.Class, MinGeneration: next, Shape: r.Shape, EndsAt: r.EndsAt,
	}
}

// admit checks the create r against the verified authority a, whose signed
// bytes are doc, and journals it with what it is admitted under.
// residents, when not zero, is the most sandboxes of r's class the team
// may then have here. The journal is per team, so no team can use up
// another's ids. A repeat is answered also once the team is withdrawn or
// held, or its standing document was replaced: it starts nothing and
// rewrites nothing.
func (w *Worker) admit(l *Link, doc string, a authority, r Request, residents int64, now time.Time) (Created, error) {
	team := l.Team.String()
	at := slices.IndexFunc(w.state.VMs, func(v VMRecord) bool { return v.Team == team && v.Session == r.Session })
	entry := team + "/" + a.id
	digest, err := journalDigest(doc, r)
	if err != nil {
		return Created{}, err
	}
	used, repeat := w.state.Grants[entry]
	next, err := w.next(team, r.Session)
	if repeat {
		// The first use made a generation that stands or has ended, and
		// a used id admits nothing: it is a repeat or ErrGrantUsed.
		next, err = min(next, a.generation), nil
	}
	if err != nil {
		return Created{}, err
	}
	if err = a.check(w.asked(l, r, next), now); err != nil {
		return Created{}, err
	}
	if repeat {
		if used.Digest != digest {
			return Created{}, fmt.Errorf("%w: %s", ErrGrantUsed, a.id)
		}
		return Created{ID: a.id, Repeat: true, Admission: used.Admission}, nil
	}
	// A displaced record is not replaced: it goes only when its VM is
	// removed for what it is.
	if at >= 0 && displaced(&w.state, w.state.VMs[at]) {
		return Created{}, fmt.Errorf("%w: session %s", ErrDisplaced, r.Session)
	}
	if held, _ := w.held(team); held.Action != ActionAssign {
		return Created{}, fmt.Errorf("%w: %s", ErrWithdrawn, team)
	}
	limits, err := w.policyFor(l.Team, a.limitsSeq)
	if err != nil {
		return Created{}, err
	}
	// A limit of zero is none. The team's vCPU limit is in whole CPUs.
	cpu, err := teamlimit.MilliCores(int64(limits.VCPUs))
	if err != nil {
		return Created{}, fmt.Errorf("%w: %w", ErrOverLimits, err)
	}
	if over(a.shape.CPUMillis, cpu) || over(a.shape.MemoryBytes, limits.MemoryBytes) || limits.MemoryBytes < 0 {
		return Created{}, ErrOverLimits
	}
	if residents > 0 {
		var here int64
		for _, v := range w.state.VMs {
			if v.Team == team && v.Class == r.Class && v.Session != r.Session {
				here++
			}
		}
		if here >= residents {
			return Created{}, fmt.Errorf("%w: %d of class %q", ErrLeaseFull, residents, r.Class)
		}
	}
	a.admission.CreatedAt = signed.At(now)
	record := VMRecord{Team: team, Session: r.Session, Controller: l.Controller, Kind: r.Kind, Class: r.Class, Generation: a.generation, Grant: a.id, Admission: a.admission, EndsAt: r.EndsAt.UTC(), Call: r.Call}
	if err := w.update(func(s *State) {
		maps.DeleteFunc(s.Grants, func(_ string, u UsedGrant) bool { return now.After(u.CreateBy.Add(signed.ClockTolerance)) })
		put(&s.Grants, entry, UsedGrant{Digest: digest, CreateBy: a.createBy, Admission: a.admission})
		put(&s.Generations, team+"/"+r.Session, a.generation)
		if at >= 0 {
			w.journal(s, inventoryv1.EventEnd, s.VMs[at], now)
			s.Ended = append(s.Ended, s.VMs[at])
			s.VMs[at] = record
		} else {
			s.VMs = append(s.VMs, record)
		}
		w.journal(s, inventoryv1.EventCreate, record, record.Admission.CreatedAt.Time)
	}); err != nil {
		return Created{}, err
	}
	return Created{ID: a.id, Admission: a.admission}, nil
}

// find is the owner check: the record of session for the link's own team
// and controller. A session that is not there and one of another team are
// both a missing entry of the same lookup, so they cost the same.
func (w *Worker) find(l *Link, session string) int {
	team := l.Team.String()
	return slices.IndexFunc(w.state.VMs, func(r VMRecord) bool {
		return subtle.ConstantTimeCompare([]byte(r.Team), []byte(team))&
			subtle.ConstantTimeCompare([]byte(r.Session), []byte(session))&
			subtle.ConstantTimeCompare([]byte(r.Controller), []byte(l.Controller)) == 1
	})
}

// VM is the check before every call on a VM. The error is ErrNoSuchSession
// whether the session is unknown or another team's.
func (w *Worker) VM(l *Link, session string) (VMRecord, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if err := w.live(l); err != nil {
		return VMRecord{}, err
	}
	at := w.find(l, session)
	if at < 0 {
		return VMRecord{}, ErrNoSuchSession
	}
	return w.state.VMs[at], nil
}

// Retired reports whether the last generation admitted for the session
// has left the checks. A standing record under any controller counts.
func (w *Worker) Retired(l *Link, session string, generation int64) bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.live(l) != nil || generation <= 0 {
		return false
	}
	team := l.Team.String()
	for _, v := range w.state.VMs {
		if v.Team == team && v.Session == session {
			return false
		}
	}
	return w.state.Generations[team+"/"+session] == generation
}

// Destroy forgets the record of session once the caller has removed its
// VM of that generation. A removal that finishes after a later generation
// took the session's place leaves the later record alone.
func (w *Worker) Destroy(l *Link, session string, generation int64) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	if err := w.live(l); err != nil {
		return err
	}
	at := w.find(l, session)
	if at < 0 {
		return ErrNoSuchSession
	}
	if generation < 1 || w.state.VMs[at].Generation != generation {
		return fmt.Errorf("%w: %s is at generation %d, not %d", ErrGeneration, session, w.state.VMs[at].Generation, generation)
	}
	return w.end(at)
}

// end ends the record at the place at in VMs. Its caller holds w.mu.
func (w *Worker) end(at int) error {
	// A record of a journal written before Generations was kept is its
	// session's only floor, so the floor is written as the record goes.
	r := w.state.VMs[at]
	floor := r.Team + "/" + r.Session
	return w.update(func(s *State) {
		if s.Generations[floor] < r.Generation {
			put(&s.Generations, floor, r.Generation)
		}
		w.journal(s, inventoryv1.EventEnd, s.VMs[at], time.Time{})
		s.Ended = append(s.Ended, s.VMs[at])
		s.VMs = slices.Delete(s.VMs, at, at+1)
	})
}

// Unmade writes down that the machine refused the create of generation of
// the link's own session, the one made under the grant or statement with
// id create, before it made a VM. The caller has read that refusal as the
// machine's recorded answer to that create. Only the record that stands
// for exactly that create is marked, and a mark is never taken back: the
// generation and the id stay used.
func (w *Worker) Unmade(l *Link, session string, generation int64, create string) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	if err := w.live(l); err != nil {
		return err
	}
	at := w.find(l, session)
	if at < 0 {
		return ErrNoSuchSession
	}
	held := w.state.VMs[at]
	if generation < 1 || held.Generation != generation || held.Grant != create {
		return fmt.Errorf("%w: %s is at generation %d under another create", ErrGeneration, session, held.Generation)
	}
	if held.Unmade {
		return nil
	}
	return w.update(func(s *State) { s.VMs[at].Unmade = true })
}

// Ended is the record of a generation of the link's own session that was
// replaced or destroyed, until Settle drops it. Any other generation
// answers ErrNoSuchSession, as another team's does.
func (w *Worker) Ended(l *Link, session string, generation int64) (VMRecord, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if err := w.live(l); err != nil {
		return VMRecord{}, err
	}
	at := w.ended(l, session, generation)
	if at < 0 {
		return VMRecord{}, ErrNoSuchSession
	}
	return w.state.Ended[at], nil
}

// ended is the place in Ended of the link's own generation of session.
func (w *Worker) ended(l *Link, session string, generation int64) int {
	team := l.Team.String()
	return slices.IndexFunc(w.state.Ended, func(r VMRecord) bool {
		return r.Team == team && r.Session == session && r.Controller == l.Controller && r.Generation == generation
	})
}

// Admitted is what one generation of the link's own session was admitted
// under, whether it stands, was replaced by a later generation or was
// destroyed: what a usage record of that generation names. A generation
// this machine has no record of answers ErrNoSuchSession, as another
// team's does, and one recorded before admissions were stored answers
// ErrNoReference: nothing is made up from what the session is under now.
// A generation whose create is written down as refused by the machine
// before it made a VM (Unmade) answers ErrUnmade: it has no usage to name.
func (w *Worker) Admitted(l *Link, session string, generation int64) (Admission, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if err := w.live(l); err != nil {
		return Admission{}, err
	}
	var record VMRecord
	if at := w.find(l, session); at >= 0 && w.state.VMs[at].Generation == generation {
		record = w.state.VMs[at]
	} else if at = w.ended(l, session, generation); at >= 0 {
		record = w.state.Ended[at]
	} else {
		return Admission{}, ErrNoSuchSession
	}
	if record.Unmade {
		return Admission{}, fmt.Errorf("%w: %s generation %d", ErrUnmade, session, generation)
	}
	a := record.Admission
	if a.Under == "" {
		return Admission{}, fmt.Errorf("%w: %s generation %d", ErrNoReference, session, generation)
	}
	return a, nil
}

// Settle forgets an ended generation of the link's own session once
// nothing of it is left to report. A generation that stands is not ended.
func (w *Worker) Settle(l *Link, session string, generation int64) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	if err := w.live(l); err != nil {
		return err
	}
	at := w.ended(l, session, generation)
	if at < 0 {
		return ErrNoSuchSession
	}
	return w.update(func(s *State) { s.Ended = slices.Delete(s.Ended, at, at+1) })
}

// List is the VMs of the link's team and controller, and nothing else of
// the machine.
func (w *Worker) List(l *Link) ([]VMRecord, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if err := w.live(l); err != nil {
		return nil, err
	}
	var own []VMRecord
	for _, r := range w.state.VMs {
		if r.Team == l.Team.String() && r.Controller == l.Controller {
			own = append(own, r)
		}
	}
	return own, nil
}

// Resident names one VM record this machine holds: its team, its session
// and its generation, and nothing of who made it.
type Resident struct {
	Team       string
	Session    string
	Generation int64
}

// Residents is every VM record this machine holds now, of every team, in
// the order they are stored. It is the machine's own count of itself: no
// controller is answered it, and it reads no link.
func (w *Worker) Residents() []Resident {
	w.mu.Lock()
	defer w.mu.Unlock()
	held := make([]Resident, 0, len(w.state.VMs))
	for _, r := range w.state.VMs {
		held = append(held, Resident{Team: r.Team, Session: r.Session, Generation: r.Generation})
	}
	return held
}

// Teams is every team with a VM record here.
func (w *Worker) Teams() []string {
	w.mu.Lock()
	defer w.mu.Unlock()
	var teams []string
	for _, r := range w.state.VMs {
		if !slices.Contains(teams, r.Team) {
			teams = append(teams, r.Team)
		}
	}
	return teams
}

// Report is all a controller is told about the machine: its own VM count,
// its own fence, and whether there is room, with a class and no figure.
type Report struct {
	VMs    int
	Fenced bool
	Room   bool
	Reason teamslice.Class
}

// Report builds the report for l. admit is what admission answered for one
// more VM of the link's team.
func (w *Worker) Report(l *Link, fenced bool, admit error) (Report, error) {
	own, err := w.List(l)
	if err != nil {
		return Report{}, err
	}
	r := Report{VMs: len(own), Fenced: fenced, Room: admit == nil}
	var refused *teamslice.Refused
	if errors.As(admit, &refused) {
		r.Reason = refused.Class
	}
	return r, nil
}
