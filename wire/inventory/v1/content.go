package inventoryv1

import (
	"errors"
	"fmt"
	"regexp"

	"github.com/cloudfield-ai/cloudfield/wire/signed"
)

// The states of a link.
const (
	LinkUp   = "up"
	LinkDown = "down"
)

// The types of event.
const (
	// EventCreate is a create the worker took and wrote to its journal.
	EventCreate = "create"
	// EventEnd is the confirmed end of one generation: it is gone from
	// the worker and cannot come back.
	EventEnd = "end"
	// EventRefuse is a create the worker checked and did not take.
	EventRefuse = "refuse"
)

// What a create was made under without a grant.
const (
	UnderLease = string(signed.PlacementLease)
	UnderOrder = string(signed.ServeOrder)
)

// Source is the document a create was made under: a placement grant, by
// its id, or a create statement, by what it is under, the seq of that
// lease or serve order, and its create id.
type Source struct {
	GrantID  string `json:"grant_id,omitempty"`
	Under    string `json:"under,omitempty"`
	Seq      int64  `json:"seq,omitempty"`
	CreateID string `json:"create_id,omitempty"`
}

var createID = regexp.MustCompile(`^[0-9a-z]{16,64}$`)

func (s Source) validate() error {
	switch {
	case s.GrantID != "" && (s.Under != "" || s.Seq != 0 || s.CreateID != ""):
		return errors.New("inventory: a create is under a grant or a statement, not both")
	case s.GrantID != "":
		if !createID.MatchString(s.GrantID) {
			return errors.New("inventory: a grant id is 16 to 64 of 0-9 and a-z")
		}
	case s.Under != UnderLease && s.Under != UnderOrder:
		return fmt.Errorf("inventory: a create is under a grant, a %s or a %s", UnderLease, UnderOrder)
	case s.Seq < 1:
		return errors.New("inventory: the seq of a lease or serve order starts at 1")
	case !createID.MatchString(s.CreateID):
		return errors.New("inventory: a create id is 16 to 64 of 0-9 and a-z")
	}
	return nil
}

// Identity is one generation of one thing on the worker, with the
// document it was created under. Two identities are the same only when
// every field is: a session id means nothing without its team.
type Identity struct {
	Team       string `json:"team"`
	Session    string `json:"session"`
	Generation int64  `json:"generation"`
	Kind       string `json:"kind"`
	Class      string `json:"class"`
	// Epoch is the epoch of the controller that asked for the create.
	Epoch int64 `json:"epoch"`
	Source
}

func (i Identity) validate() error {
	switch {
	case i.Team == "" || i.Session == "" || i.Kind == "":
		return errors.New("inventory: team, session and kind are all set")
	case i.Generation < 1 || i.Epoch < 1:
		return errors.New("inventory: generation and epoch start at 1")
	}
	return i.Source.validate()
}

// Link is the worker's link to one team's controller.
type Link struct {
	Team string `json:"team"`
	// Controller is the controller's name on the link: on a certified
	// link, its key.
	Controller string `json:"controller"`
	Epoch      int64  `json:"epoch"`
	State      string `json:"state"`
}

// Holding is a generation the worker holds, from the moment its create
// is in the worker's journal, whatever state it is in.
type Holding struct {
	Identity
	// CreatedAt is the worker's clock when it first took the create. A
	// retry, a restart or a stop never changes it.
	CreatedAt signed.Time `json:"created_at"`
}

// LeaseSeen is the highest seq of a placement lease the worker has taken
// for a team at an epoch, with that lease's class.
type LeaseSeen struct {
	Team  string `json:"team"`
	Epoch int64  `json:"epoch"`
	Class string `json:"class"`
	Seq   int64  `json:"seq"`
}

// Event is one entry of the worker's journal of creates, ends and
// refusals. N numbers them from 1 without a gap, across restarts.
type Event struct {
	N    uint64 `json:"n"`
	Type string `json:"type"`
	Identity
	// At is the worker's clock at the event. On a create it is the
	// holding's CreatedAt.
	At signed.Time `json:"at"`
}

func (e Event) validate() error {
	switch {
	case e.Type != EventCreate && e.Type != EventEnd && e.Type != EventRefuse:
		return fmt.Errorf("inventory: an event is a %s, an %s or a %s", EventCreate, EventEnd, EventRefuse)
	case e.At.IsZero():
		return errors.New("inventory: an event has a time")
	}
	return e.Identity.validate()
}

// Snapshot is everything the worker holds at one moment, taken under one
// lock, with every event after those the service already has.
type Snapshot struct {
	Version int `json:"v"`
	// Links are in ascending order of team, one per team.
	Links []Link `json:"links"`
	// Holdings are in ascending order of team, then session, one per
	// pair.
	Holdings []Holding `json:"holdings"`
	// Leases are in ascending order of team, then epoch, one per pair.
	Leases []LeaseSeen `json:"leases"`
	// Events are in ascending order of N.
	Events []Event `json:"events"`
}

// checkEvents checks that list is every event after the one numbered
// after, through the one numbered through, in order, and none later than
// at.
func checkEvents(list []Event, after, through uint64, at signed.Time) error {
	if list == nil {
		return errors.New("inventory: a list with nothing in it is written []")
	}
	if through < after || uint64(len(list)) != through-after {
		return fmt.Errorf("inventory: the events are not every one after %d through %d", after, through)
	}
	for i, e := range list {
		if e.N != after+uint64(i)+1 {
			return fmt.Errorf("inventory: event %d is where event %d belongs", e.N, after+uint64(i)+1)
		}
		if err := e.validate(); err != nil {
			return err
		}
		if e.At.After(at.Time) {
			return fmt.Errorf("inventory: event %d is after the capture", e.N)
		}
	}
	return nil
}

func (s Snapshot) validate(h Header) error {
	if s.Version != Version {
		return fmt.Errorf("inventory: version %d, this side reads %d", s.Version, Version)
	}
	if s.Links == nil || s.Holdings == nil || s.Leases == nil {
		return errors.New("inventory: a list with nothing in it is written []")
	}
	for i, l := range s.Links {
		switch {
		case l.Team == "" || l.Controller == "" || l.Epoch < 1:
			return errors.New("inventory: a link has a team, a controller and an epoch from 1")
		case l.State != LinkUp && l.State != LinkDown:
			return fmt.Errorf("inventory: a link is %s or %s", LinkUp, LinkDown)
		case i > 0 && s.Links[i-1].Team >= l.Team:
			return errors.New("inventory: the links are in ascending order of team, one per team")
		}
	}
	type key struct {
		team, session string
		generation    int64
	}
	held := make(map[key]Holding, len(s.Holdings))
	for i, hold := range s.Holdings {
		if err := hold.validate(); err != nil {
			return err
		}
		switch {
		case hold.CreatedAt.IsZero():
			return errors.New("inventory: a holding has the time of its create")
		case hold.CreatedAt.After(h.CapturedAt.Time):
			return fmt.Errorf("inventory: the holding of %s for %s was created after the capture", hold.Session, hold.Team)
		}
		if i > 0 {
			prev := s.Holdings[i-1]
			if prev.Team > hold.Team || prev.Team == hold.Team && prev.Session >= hold.Session {
				return errors.New("inventory: the holdings are in ascending order of team, then session, one per pair")
			}
		}
		held[key{hold.Team, hold.Session, hold.Generation}] = hold
	}
	for i, l := range s.Leases {
		if l.Team == "" || l.Class == "" || l.Epoch < 1 || l.Seq < 1 {
			return errors.New("inventory: a lease seen has a team, a class, and an epoch and a seq from 1")
		}
		if i > 0 {
			prev := s.Leases[i-1]
			if prev.Team > l.Team || prev.Team == l.Team && prev.Epoch >= l.Epoch {
				return errors.New("inventory: the leases seen are in ascending order of team, then epoch, one per pair")
			}
		}
	}
	if err := checkEvents(s.Events, h.after(), h.Cursor, h.CapturedAt); err != nil {
		return err
	}
	// Last to first, so that only an end after a create answers for it.
	ended := map[Identity]bool{}
	for i := len(s.Events) - 1; i >= 0; i-- {
		e := s.Events[i]
		hold, ok := held[key{e.Team, e.Session, e.Generation}]
		switch {
		case e.Type == EventRefuse:
		case e.Type == EventEnd && ok:
			return fmt.Errorf("inventory: event %d ends a generation the snapshot still holds", e.N)
		case e.Type == EventEnd:
			ended[e.Identity] = true
		case !ok && !ended[e.Identity]:
			return fmt.Errorf("inventory: event %d creates a generation the snapshot neither holds nor ends after it", e.N)
		case ok && (e.Identity != hold.Identity || !e.At.Equal(hold.CreatedAt.Time)):
			return fmt.Errorf("inventory: event %d and the holding it created disagree", e.N)
		}
	}
	return nil
}
