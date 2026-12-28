package workercheck

import (
	"cmp"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	inventoryv1 "github.com/cloudfield-ai/cloudfield/wire/inventory/v1"
	placementv1 "github.com/cloudfield-ai/cloudfield/wire/placement/v1"
	"github.com/cloudfield-ai/cloudfield/wire/signed"
)

// Why a worker gives no inventory. Each is wrapped with detail; test with
// errors.Is.
var (
	ErrNoInventory = errors.New("this machine keeps no inventory journal")
	// ErrInventory is a journal that cannot answer for everything this
	// machine holds or held. Nothing is made up in its place.
	ErrInventory = errors.New("the inventory journal does not answer for what this machine holds")
)

// InventoryJournal is what a worker with Config.InventoryClock set keeps
// of its creates and ends until its fleet service has settled them. It is
// written in the same Save as the record each event is of. Usage reads
// none of it: State.Ended and Settle are apart. Once kept it takes each
// team's last link and lease also while it is turned off, so turning it
// on again finds them; a create or an end then leaves a gap.
type InventoryJournal struct {
	// Last is the number of the last event ever journaled, from 1 without
	// a gap. Events are those not yet settled, in order, ending at Last.
	Last   uint64              `json:"last"`
	Events []inventoryv1.Event `json:"events,omitempty"`
	// Linked is the last link checked for each team, until the team is
	// removed.
	Linked map[string]LinkSeen `json:"linked,omitempty"`
	// Leases is the highest seq of a lease taken for each team at each
	// epoch, with that lease's class. State.Leases keeps one lease a
	// team, so a later epoch's takes an earlier one's place there. No row
	// is taken out.
	Leases []inventoryv1.LeaseSeen `json:"leases,omitempty"`
	// Sent is the header of the snapshot being posted. Only the service's
	// applied tuple of exactly this header forgets an event.
	Sent *inventoryv1.Header `json:"sent,omitempty"`
	// Gap, once set, says why the journal does not hold every create
	// and end. Nothing here clears it.
	Gap string `json:"gap,omitempty"`
}

// LinkSeen is the controller and the epoch of a checked link.
type LinkSeen struct {
	Controller string `json:"controller"`
	Epoch      int64  `json:"epoch"`
}

func (j *InventoryJournal) clone() *InventoryJournal {
	if j == nil {
		return nil
	}
	c := *j
	c.Events, c.Linked, c.Leases = slices.Clone(j.Events), maps.Clone(j.Linked), slices.Clone(j.Leases)
	return &c
}

// begun is the journal of a machine that starts to keep one. A machine
// that already admitted a VM, even one long ended and settled, or took a
// lease, has creates, ends and leases of earlier epochs no journal holds.
// One that was already assigned a team has that team's epoch, stored by
// its assignment and by a link alike, and no record of whether a link was
// checked. Its journal starts with a gap, and nothing is made up for them.
func begun(s *State) *InventoryJournal {
	j := &InventoryJournal{}
	if len(s.Epochs)+len(s.VMs)+len(s.Ended)+len(s.Generations)+len(s.Grants)+len(s.Leases) > 0 {
		j.Gap = "this machine was assigned a team, admitted a VM or took a lease before it kept the journal"
	}
	return j
}

// floor is the number of the last event forgotten.
func (j *InventoryJournal) floor() uint64 { return j.Last - uint64(len(j.Events)) }

// holding is v as an inventory names it, with the time of its admission.
// A record stored without all of an exact identity has none.
func holding(v VMRecord) (inventoryv1.Holding, error) {
	a := v.Admission
	h := inventoryv1.Holding{
		Identity:  inventoryv1.Identity{Team: v.Team, Session: v.Session, Generation: v.Generation, Kind: v.Kind, Class: v.Class, Epoch: a.Epoch},
		CreatedAt: a.CreatedAt,
	}
	known := false
	switch a.Under {
	case string(signed.PlacementGrant):
		h.GrantID, known = a.GrantID, a.GrantID != ""
	case UnderLease, UnderOrder:
		h.Under, h.Seq, h.CreateID = a.Under, a.Seq, a.CreateID
		known = a.Seq >= 1 && a.CreateID != ""
	}
	if !known || v.Team == "" || v.Session == "" || v.Kind == "" || v.Generation < 1 || a.Epoch < 1 || a.CreatedAt.IsZero() {
		return inventoryv1.Holding{}, fmt.Errorf("%w: %s generation %d of %s", ErrNoReference, v.Session, v.Generation, v.Team)
	}
	return h, nil
}

// journal writes the event typ of v into s, inside the update that makes
// or ends v's record, so both are stored or neither is. A zero at is the
// journal's clock. An event that cannot name v exactly, and one that
// happens while a journal is kept but turned off, leave a gap in its
// place.
func (w *Worker) journal(s *State, typ string, v VMRecord, at time.Time) {
	if w.cfg.InventoryClock == nil {
		if s.Inventory != nil && s.Inventory.Gap == "" {
			s.Inventory.Gap = "a create or an end happened while the journal was off"
		}
		return
	}
	j := s.Inventory
	h, err := holding(v)
	if err != nil {
		if j.Gap == "" {
			j.Gap = err.Error()
		}
		return
	}
	if at.IsZero() {
		at = w.cfg.InventoryClock()
	}
	j.Last++
	j.Events = append(j.Events, inventoryv1.Event{N: j.Last, Type: typ, Identity: h.Identity, At: signed.At(at)})
}

// unseen reports whether the journal does not yet hold l as its team's
// last link. A journal that is kept holds it also while turned off; a
// machine that never kept one stores none.
func (w *Worker) unseen(l *Link) bool {
	j := w.state.Inventory
	if j == nil {
		return w.cfg.InventoryClock != nil
	}
	return j.Linked[l.Team.String()] != LinkSeen{Controller: l.Controller, Epoch: l.Epoch}
}

func saw(s *State, l *Link) {
	put(&s.Inventory.Linked, l.Team.String(), LinkSeen{Controller: l.Controller, Epoch: l.Epoch})
}

// leased writes p into the journal s keeps, turned on or off, inside the
// update that takes p for its team: the row of its team and epoch only
// ever rises.
func leased(s *State, p placementv1.Lease) {
	j := s.Inventory
	if j == nil {
		return
	}
	seen := inventoryv1.LeaseSeen{Team: p.Team, Epoch: p.Epoch, Class: p.Class, Seq: p.Seq}
	at := slices.IndexFunc(j.Leases, func(l inventoryv1.LeaseSeen) bool { return l.Team == p.Team && l.Epoch == p.Epoch })
	switch {
	case at < 0:
		j.Leases = append(j.Leases, seen)
	case j.Leases[at].Seq < p.Seq:
		j.Leases[at] = seen
	}
}

// kept is the journal, with w.mu held. A worker that has stored none yet
// has the one it would begin.
func (w *Worker) kept() (InventoryJournal, error) {
	if w.cfg.InventoryClock == nil {
		return InventoryJournal{}, ErrNoInventory
	}
	if w.state.Inventory == nil {
		return *begun(&w.state), nil
	}
	return *w.state.Inventory, nil
}

// Inventory is one capture: a snapshot, the number of the worker's last
// event then, and the worker's clock.
type Inventory struct {
	Snapshot   inventoryv1.Snapshot
	Cursor     uint64
	CapturedAt signed.Time
}

// CaptureInventory is everything this machine holds at now, taken under
// one lock and shared with nothing: for each team the last link checked,
// up only while a link of that controller and epoch is live, every VM
// record, the highest lease taken for each team at each epoch, and every
// event after the one numbered after, the last the service holds. It
// changes nothing. It refuses, with no snapshot, a journal with a gap,
// an after outside the events kept, a record with no exact identity or
// admission time, a time later than now, and a team with live links to
// more than the one controller and epoch last checked. It carries no
// refuse event: this package stores no refusal that is final.
func (w *Worker) CaptureInventory(after uint64, now time.Time) (Inventory, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	j, err := w.kept()
	if err != nil {
		return Inventory{}, err
	}
	floor, at := j.floor(), signed.At(now)
	switch {
	case j.Gap != "":
		return Inventory{}, fmt.Errorf("%w: %s", ErrInventory, j.Gap)
	case uint64(len(j.Events)) > j.Last || after < floor || after > j.Last:
		return Inventory{}, fmt.Errorf("%w: it keeps the events after %d through %d, not those after %d", ErrInventory, floor, j.Last, after)
	}
	s := inventoryv1.Snapshot{
		Version: inventoryv1.Version, Links: []inventoryv1.Link{}, Holdings: []inventoryv1.Holding{}, Leases: []inventoryv1.LeaseSeen{},
		Events: append([]inventoryv1.Event{}, j.Events[after-floor:]...),
	}
	for i, e := range s.Events {
		switch {
		case e.N != after+uint64(i)+1:
			return Inventory{}, fmt.Errorf("%w: event %d is where event %d belongs", ErrInventory, e.N, after+uint64(i)+1)
		case e.At.After(at.Time):
			return Inventory{}, fmt.Errorf("%w: event %d is after the capture", ErrInventory, e.N)
		}
	}
	for _, v := range w.state.VMs {
		var h inventoryv1.Holding
		if h, err = holding(v); err != nil {
			return Inventory{}, err
		}
		if h.CreatedAt.After(at.Time) {
			return Inventory{}, fmt.Errorf("%w: %s of %s was created after the capture", ErrInventory, v.Session, v.Team)
		}
		s.Holdings = append(s.Holdings, h)
	}
	slices.SortFunc(s.Holdings, func(a, b inventoryv1.Holding) int {
		if c := strings.Compare(a.Team, b.Team); c != 0 {
			return c
		}
		return strings.Compare(a.Session, b.Session)
	})
	s.Leases = append(s.Leases, j.Leases...)
	slices.SortFunc(s.Leases, func(a, b inventoryv1.LeaseSeen) int {
		if c := strings.Compare(a.Team, b.Team); c != 0 {
			return c
		}
		return cmp.Compare(a.Epoch, b.Epoch)
	})
	up := map[string]bool{}
	for l := range w.links {
		team := l.Team.String()
		if seen, ok := j.Linked[team]; !ok || seen != (LinkSeen{Controller: l.Controller, Epoch: l.Epoch}) {
			return Inventory{}, fmt.Errorf("%w: %s has a live link that is not the last one checked for it", ErrInventory, team)
		}
		up[team] = true
	}
	for team, seen := range j.Linked {
		link := inventoryv1.Link{Team: team, Controller: seen.Controller, Epoch: seen.Epoch, State: inventoryv1.LinkDown}
		if up[team] {
			link.State = inventoryv1.LinkUp
		}
		s.Links = append(s.Links, link)
	}
	slices.SortFunc(s.Links, func(a, b inventoryv1.Link) int { return strings.Compare(a.Team, b.Team) })
	return Inventory{Snapshot: s, Cursor: j.Last, CapturedAt: at}, nil
}

// InventorySending stores h, the header of a snapshot signed from a
// capture, and returns nil only once it would survive a restart: the
// caller posts the first part after that. It takes the place of the
// header stored before it.
func (w *Worker) InventorySending(h inventoryv1.Header) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	j, err := w.kept()
	if err != nil {
		return err
	}
	after := h.Applied.Cursor
	if h.Staged.Digest != "" {
		after = h.Staged.Through
	}
	switch {
	case j.Gap != "":
		return fmt.Errorf("%w: %s", ErrInventory, j.Gap)
	case h.Op != inventoryv1.OpSnapshot:
		return fmt.Errorf("%w: a %s is no snapshot", ErrInventory, h.Op)
	case h.Operator != w.cfg.Operator || h.Cell != w.cfg.Cell || h.Worker != w.cfg.Worker:
		return fmt.Errorf("%w: snapshot of worker %q", ErrScope, h.Worker)
	case after < j.floor() || h.Cursor < after || h.Cursor > j.Last:
		return fmt.Errorf("%w: the snapshot carries the events after %d through %d, it keeps those after %d through %d", ErrInventory, after, h.Cursor, j.floor(), j.Last)
	}
	return w.update(func(s *State) { s.Inventory.Sent = &h })
}

// InventoryPending is a copy of the header InventorySending stored, while
// no answer has settled it and none has taken its place. It changes
// nothing.
func (w *Worker) InventoryPending() (h inventoryv1.Header, pending bool, err error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	j, err := w.kept()
	if err != nil || j.Sent == nil {
		return inventoryv1.Header{}, false, err
	}
	return *j.Sent, true, nil
}

// InventoryApplied reads applied, what the service says it has applied in
// a settlement or the answer to a cursor read, against the header
// InventorySending stored. settled is true only when applied is exactly
// that header's own tuple and the events through its cursor, and no
// others, are forgotten on disk. Any other answer, and a failed write,
// forget nothing.
func (w *Worker) InventoryApplied(applied inventoryv1.Applied) (settled bool, err error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	j, err := w.kept()
	if err != nil {
		return false, err
	}
	if j.Sent == nil {
		return false, fmt.Errorf("%w: no snapshot is being sent", ErrInventory)
	}
	if settled, err = j.Sent.Outcome(applied); !settled {
		return false, err
	}
	through := j.Sent.Cursor
	err = w.update(func(s *State) {
		s.Inventory.Events = slices.DeleteFunc(s.Inventory.Events, func(e inventoryv1.Event) bool { return e.N <= through })
		s.Inventory.Sent = nil
	})
	return err == nil, err
}
