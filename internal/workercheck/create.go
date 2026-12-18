package workercheck

import (
	"crypto/ed25519"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"time"

	"github.com/3xDevOps/cloudfield/internal/teamlimit"
	"github.com/3xDevOps/cloudfield/internal/teamslice"
	placementv1 "github.com/3xDevOps/cloudfield/wire/placement/v1"
	"github.com/3xDevOps/cloudfield/wire/signed"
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
}

// Created is a checked and journaled create.
type Created struct {
	// ID is the id of the grant or create statement it was made under.
	ID string
	// Repeat says this same request under this same document was journaled
	// before: the caller answers with what it did then and starts nothing.
	Repeat bool
}

func over(v, limit int64) bool { return limit != 0 && v > limit }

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
	return w.admit(l, grant, g, r, 0, now)
}

// statement opens a create statement signed with the host key of l's team
// certificate and returns it as the grant it stands for.
func (w *Worker) statement(l *Link, doc, under string, seq int64) (placementv1.Grant, error) {
	var c CreateStatement
	if err := open(doc, signed.LeaseCreate, []ed25519.PublicKey{l.hostKey}, &c, func(c *CreateStatement) int { return c.Version }); err != nil {
		return placementv1.Grant{}, err
	}
	switch {
	case c.Under != under || c.Seq != seq:
		return placementv1.Grant{}, fmt.Errorf("%w: statement under %s %d, this create is under %s %d", ErrStale, c.Under, c.Seq, under, seq)
	case c.Session == "" || c.Kind == "" || c.Generation < 1 || c.CreateID == "" || c.Shape.CPUMillis < 1 || c.Shape.MemoryBytes < 1 ||
		c.IssuedAt.IsZero() || c.CreateBy.Before(c.IssuedAt.Time) || c.CreateBy.Sub(c.IssuedAt.Time) > placementv1.Life:
		return placementv1.Grant{}, fmt.Errorf("%w: a create statement names a session, a kind, a generation, a shape and an id, and gives at most %s to start", ErrDocument, placementv1.Life)
	}
	return placementv1.Grant{
		Cell: c.Cell, Worker: c.Worker, Team: c.Team, Controller: c.Controller, Epoch: c.Epoch,
		Session: c.Session, Kind: c.Kind, Class: c.Class, Generation: c.Generation, Shape: c.Shape, EndBy: c.EndBy,
		GrantID: c.CreateID, IssuedAt: c.IssuedAt, CreateBy: c.CreateBy,
	}, nil
}

// CreateUnderOrder is Create on a worker with StatementCreates set: in
// place of a grant the controller sends a create statement under the serve
// order this worker holds for its team now. Each statement is used once,
// as a grant is.
func (w *Worker) CreateUnderOrder(l *Link, statement string, r Request, now time.Time) (Created, error) {
	if !w.cfg.StatementCreates {
		return Created{}, ErrNoStatements
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	if err := w.live(l); err != nil {
		return Created{}, err
	}
	g, err := w.statement(l, statement, UnderOrder, w.state.Serve[l.Team.String()].Seq)
	if err != nil {
		return Created{}, err
	}
	return w.admit(l, statement, g, r, 0, now)
}

// CreateUnderLease is Create for a controller that cannot reach whoever
// grants placements: it sends its team's placement lease and a create
// statement under it. The worker counts the team's sandboxes of the
// lease's class here, this one included, against the lease with the
// highest seq it has seen.
func (w *Worker) CreateUnderLease(l *Link, lease, statement string, r Request, now time.Time) (Created, error) {
	var p PlacementLease
	if err := open(lease, signed.PlacementLease, w.cfg.Placement(now), &p, func(p *PlacementLease) int { return p.Version }); err != nil {
		return Created{}, err
	}
	switch {
	case p.Class == "" || p.Residents < 1 || p.Seq < 1 || len(p.Workers) < 2 || len(slices.Compact(slices.Sorted(slices.Values(p.Workers)))) != len(p.Workers) ||
		p.IssuedAt.IsZero() || !p.NotAfter.After(p.IssuedAt.Time) || p.NotAfter.Sub(p.IssuedAt.Time) > LeaseLife:
		return Created{}, fmt.Errorf("%w: a lease names a class, a count, at least two machines, each once, and lives at most %s", ErrDocument, LeaseLife)
	case p.Cell != w.cfg.Cell || !slices.Contains(p.Workers, w.cfg.Worker):
		return Created{}, fmt.Errorf("%w: the lease does not name this machine", ErrScope)
	case now.Before(p.IssuedAt.Add(-signed.ClockTolerance)):
		return Created{}, fmt.Errorf("%w: lease", ErrNotYetValid)
	case now.After(p.NotAfter.Add(signed.ClockTolerance)):
		return Created{}, fmt.Errorf("%w: lease at %s", ErrExpired, p.NotAfter.Format(time.RFC3339))
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	if err := w.live(l); err != nil {
		return Created{}, err
	}
	team := l.Team.String()
	held, known := w.state.Leases[team]
	switch {
	case p.Team != team || p.Epoch != l.Epoch:
		return Created{}, fmt.Errorf("%w: the lease is for another team or epoch", ErrGrant)
	case known && held.Epoch == p.Epoch && p.Seq < held.Seq:
		return Created{}, fmt.Errorf("%w: lease %d, this machine has seen %d", ErrStale, p.Seq, held.Seq)
	case known && held.Epoch == p.Epoch && p.Seq == held.Seq && !same(p, held):
		return Created{}, fmt.Errorf("%w: lease %d", ErrConflict, p.Seq)
	case r.Class != p.Class:
		return Created{}, fmt.Errorf("%w: the lease is for class %q", ErrGrant, p.Class)
	}
	g, err := w.statement(l, statement, UnderLease, p.Seq)
	if err != nil {
		return Created{}, err
	}
	if !known || held.Epoch != p.Epoch || p.Seq > held.Seq {
		if err := w.update(func(s *State) { put(&s.Leases, team, p) }); err != nil {
			return Created{}, err
		}
	}
	return w.admit(l, lease+"."+statement, g, r, p.Residents, now)
}

// admit checks the create r against the verified grant g, whose signed
// bytes are doc, and journals it. residents, when not zero, is the most
// sandboxes of r's class the team may then have here. The journal is per
// team, so no team can use up another's ids. A repeat is answered also
// once the team is withdrawn or held: it starts nothing.
func (w *Worker) admit(l *Link, doc string, g placementv1.Grant, r Request, residents int64, now time.Time) (Created, error) {
	team := l.Team.String()
	at := slices.IndexFunc(w.state.VMs, func(v VMRecord) bool { return v.Team == team && v.Session == r.Session })
	next := int64(1)
	if at >= 0 {
		next = w.state.VMs[at].Generation + 1
	}
	entry := team + "/" + g.GrantID
	ask, err := json.Marshal(r)
	if err != nil {
		return Created{}, err
	}
	digest := sha256.Sum256(append([]byte(doc+"\x00"), ask...))
	used, repeat := w.state.Grants[entry]
	if repeat && used.Digest == digest {
		// The first use made the generation that now stands.
		next--
	}
	if g.Epoch != l.Epoch {
		return Created{}, fmt.Errorf("%w: grant at epoch %d, link at %d", ErrStaleEpoch, g.Epoch, l.Epoch)
	}
	if err = g.Check(placementv1.Create{
		Cell: w.cfg.Cell, Worker: w.cfg.Worker, Team: team, Controller: l.Controller, MinEpoch: l.Epoch,
		Session: r.Session, Kind: r.Kind, Class: r.Class, MinGeneration: next, Shape: r.Shape, EndsAt: r.EndsAt,
	}, now); err != nil {
		return Created{}, fmt.Errorf("%w: %w", ErrGrant, err)
	}
	if repeat {
		if used.Digest != digest {
			return Created{}, fmt.Errorf("%w: %s", ErrGrantUsed, g.GrantID)
		}
		return Created{ID: g.GrantID, Repeat: true}, nil
	}
	if held, _ := w.held(team); held.Action != ActionAssign {
		return Created{}, fmt.Errorf("%w: %s", ErrWithdrawn, team)
	}
	limits, err := w.policyFor(l.Team, g.LimitsSeq)
	if err != nil {
		return Created{}, err
	}
	// A limit of zero is none. The team's vCPU limit is in whole CPUs.
	cpu, err := teamlimit.MilliCores(int64(limits.VCPUs))
	if err != nil {
		return Created{}, fmt.Errorf("%w: %w", ErrOverLimits, err)
	}
	if over(g.Shape.CPUMillis, cpu) || over(g.Shape.MemoryBytes, limits.MemoryBytes) || limits.MemoryBytes < 0 {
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
	record := VMRecord{Team: team, Session: r.Session, Controller: l.Controller, Kind: r.Kind, Class: r.Class, Generation: g.Generation, Grant: g.GrantID}
	if err := w.update(func(s *State) {
		maps.DeleteFunc(s.Grants, func(_ string, u UsedGrant) bool { return now.After(u.CreateBy.Add(signed.ClockTolerance)) })
		put(&s.Grants, entry, UsedGrant{Digest: digest, CreateBy: g.CreateBy.Time})
		if at >= 0 {
			s.VMs[at] = record
		} else {
			s.VMs = append(s.VMs, record)
		}
	}); err != nil {
		return Created{}, err
	}
	return Created{ID: g.GrantID}, nil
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
	return w.update(func(s *State) { s.VMs = slices.Delete(s.VMs, at, at+1) })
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
