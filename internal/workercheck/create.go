package workercheck

import (
	"crypto/sha256"
	"crypto/subtle"
	"errors"
	"fmt"
	"maps"
	"slices"
	"time"

	"github.com/3xDevOps/cloudfield/internal/teamslice"
)

// Created is a checked and journaled create.
type Created struct {
	Grant PlacementGrant
	// Repeat says this same grant was journaled before: the caller answers
	// with what it did then and starts nothing.
	Repeat bool
}

func (s Shape) inside(limit Shape) bool {
	in := func(v, max int64) bool { return v > 0 && (max == 0 || v <= max) }
	return in(s.VCPUs, limit.VCPUs) && in(s.MemoryBytes, limit.MemoryBytes) && in(s.DiskBytes, limit.DiskBytes)
}

// Create checks the placement grant a controller sends with a create on
// link l against limits, the limits of the link's team on this machine,
// and writes it to the journal. The caller starts the VM only after a nil
// error with Repeat false.
func (w *Worker) Create(l *Link, grant string, limits Shape, now time.Time) (Created, error) {
	var g PlacementGrant
	if err := w.verify(w.cfg.Placement, KindPlacementGrant, grant, &g); err != nil {
		return Created{}, err
	}
	switch {
	case g.ID == "" || g.Session == "" || g.Generation == 0 || g.IssuedAt.IsZero() ||
		!g.CreateBy.After(g.IssuedAt) || g.CreateBy.Sub(g.IssuedAt) > GrantLife:
		return Created{}, fmt.Errorf("%w: a grant names a session and a generation and lives at most %s", ErrDocument, GrantLife)
	case g.Cell != w.cfg.Cell || g.Worker != w.cfg.Worker:
		return Created{}, fmt.Errorf("%w: grant for %q in %q", ErrScope, g.Worker, g.Cell)
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	if err := w.live(l); err != nil {
		return Created{}, err
	}
	switch {
	case g.Team != l.Team.String():
		return Created{}, ErrOtherTeam
	case g.Epoch != l.Epoch:
		return Created{}, fmt.Errorf("%w: grant at epoch %d, link at %d", ErrStaleEpoch, g.Epoch, l.Epoch)
	case now.Before(g.IssuedAt.Add(-ClockSkew)):
		return Created{}, fmt.Errorf("%w: grant", ErrNotYetValid)
	case now.After(g.CreateBy.Add(ClockSkew)):
		return Created{}, fmt.Errorf("%w: grant, create by %s", ErrExpired, g.CreateBy.Format(time.RFC3339))
	case !g.Shape.inside(limits):
		return Created{}, ErrOverLimits
	}
	digest := sha256.Sum256([]byte(grant))
	if used, ok := w.state.Grants[g.ID]; ok {
		if used.Digest != digest {
			return Created{}, fmt.Errorf("%w: %s", ErrGrantUsed, g.ID)
		}
		return Created{Grant: g, Repeat: true}, nil
	}
	at := slices.IndexFunc(w.state.VMs, func(r VMRecord) bool { return r.Team == g.Team && r.Session == g.Session })
	if at >= 0 && w.state.VMs[at].Generation >= g.Generation {
		return Created{}, fmt.Errorf("%w: %d", ErrGeneration, g.Generation)
	}
	record := VMRecord{Team: g.Team, Session: g.Session, Controller: l.Controller, Generation: g.Generation, Grant: g.ID}
	if err := w.update(func(s *State) {
		maps.DeleteFunc(s.Grants, func(_ string, u UsedGrant) bool { return now.After(u.CreateBy.Add(ClockSkew)) })
		put(&s.Grants, g.ID, UsedGrant{Digest: digest, CreateBy: g.CreateBy})
		if at >= 0 {
			s.VMs[at] = record
		} else {
			s.VMs = append(s.VMs, record)
		}
	}); err != nil {
		return Created{}, err
	}
	return Created{Grant: g}, nil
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
// VM.
func (w *Worker) Destroy(l *Link, session string) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	if err := w.live(l); err != nil {
		return err
	}
	at := w.find(l, session)
	if at < 0 {
		return ErrNoSuchSession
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
