package workercheck

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/3xDevOps/cloudfield/internal/teamkey"
)

// AssignedTeams is every team this machine is assigned to serve now, in
// order, whether or not it has a VM here: each team whose stored serve
// order is an assignment. A withdrawn team is not among them. The slice is
// the caller's.
func (w *Worker) AssignedTeams() []teamkey.Key {
	w.mu.Lock()
	defer w.mu.Unlock()
	teams := []teamkey.Key{}
	for id := range w.state.Serve {
		if o, ok := w.held(id); ok && o.Action == ActionAssign {
			teams = append(teams, teamkey.Key(id))
		}
	}
	slices.Sort(teams)
	return teams
}

// ErrTarget refuses a link dialed under anything but the order its team
// may be dialed under now.
var ErrTarget = errors.New("the dial target is not the team's order now")

// DialTarget is one serve order this machine verified and holds: where to
// dial Team's controller, and what the link is opened under. It is a
// value, and nothing reads it back but OpenLinkFor, which takes it only
// while it is still exactly what is held.
type DialTarget struct {
	Team    teamkey.Key
	Address string
	Epoch   int64
	Seq     int64
	// Ref is Reference of the serve order as it was verified.
	Ref string
	// Withdrawn says the order is a withdrawal: the team has sandboxes
	// here and gets nothing new, and Address is where its controller was
	// last assigned at this epoch.
	Withdrawn bool
}

// target is the order held for team, if this machine may dial under it:
// the order is at the team's current epoch, was stored with its reference,
// and neither the team nor this machine is denied. A withdrawal is one
// only while the team has a sandbox here and the route kept is that
// withdrawal's own.
func (w *Worker) target(team string) (DialTarget, bool) {
	o, ok := w.held(team)
	ref := w.state.ServeRefs[team]
	d := w.state.Deny
	if !ok || o.TeamID != team || ref == "" || o.Epoch != w.state.Epochs[team] ||
		slices.Contains(d.Workers, w.cfg.Worker) || slices.Contains(d.Teams, team) {
		return DialTarget{}, false
	}
	t := DialTarget{Team: teamkey.Key(team), Address: o.Address, Epoch: o.Epoch, Seq: o.Seq, Ref: ref, Withdrawn: o.Action == ActionWithdraw}
	if t.Withdrawn {
		kept := w.state.Routes[team]
		if kept.Seq != o.Seq || kept.Ref != ref || !slices.ContainsFunc(w.state.VMs, func(v VMRecord) bool { return v.Team == team }) {
			return DialTarget{}, false
		}
		t.Address = kept.Address
	} else if o.Action != ActionAssign {
		return DialTarget{}, false
	}
	return t, t.Address != ""
}

// DialTargets is every order this machine may dial under now, in team
// order: each assignment, and each withdrawal at the epoch of the
// assignment it ended whose team still has a sandbox here. A team that is
// removed or denied, whose epoch was raised past its order, or whose order
// was stored without its reference has none. The slice is the caller's.
func (w *Worker) DialTargets() []DialTarget {
	w.mu.Lock()
	defer w.mu.Unlock()
	targets := []DialTarget{}
	for id := range w.state.Serve {
		if t, ok := w.target(id); ok {
			targets = append(targets, t)
		}
	}
	slices.SortFunc(targets, func(a, b DialTarget) int { return strings.Compare(a.Team.String(), b.Team.String()) })
	return targets
}

// OpenLinkFor is OpenLink for a link this machine dialed to target. It
// opens the link only while target is still, in every member, what
// DialTargets would return for its team, and the certificate is for that
// team at that epoch. A refusal changes nothing: no epoch is raised and no
// link is closed, so cut is always empty. A link opened under a withdrawal
// is closed when its team is assigned again.
func (w *Worker) OpenLinkFor(target DialTarget, certificate string, hostKey []byte, now time.Time) (link *Link, cut []*Link, err error) {
	l, err := w.certified(certificate, hostKey, now)
	if err != nil {
		return nil, nil, err
	}

	w.mu.Lock()
	defer w.mu.Unlock()
	current, ok := w.target(target.Team.String())
	switch {
	case !ok || current != target:
		return nil, nil, fmt.Errorf("%w: serve order %d for %s at epoch %d", ErrTarget, target.Seq, target.Team, target.Epoch)
	case l.Team != target.Team:
		return nil, nil, fmt.Errorf("%w: certificate for team %s on a link dialed for %s", ErrTarget, l.Team, target.Team)
	case l.Epoch != target.Epoch:
		return nil, nil, fmt.Errorf("%w: certificate at epoch %d, team %s is assigned at %d", ErrStaleEpoch, l.Epoch, target.Team, target.Epoch)
	case w.denied(l):
		return nil, nil, fmt.Errorf("%w: team %s, controller %s", ErrDenied, l.Team, l.Controller)
	}
	if _, retiring := w.retiring[l.Team]; retiring {
		return nil, nil, fmt.Errorf("%w: %s", ErrRetiring, l.Team)
	}
	id := l.Team.String()
	unseen, arrived := w.unseen(l), !slices.Contains(w.state.Current[id], l.Controller)
	if unseen || arrived {
		if err = w.update(func(s *State) {
			if unseen {
				saw(s, l)
			}
			if arrived {
				put(&s.Current, id, append(slices.Clone(s.Current[id]), l.Controller))
			}
		}); err != nil {
			return nil, nil, err
		}
	}
	l.withdrawn = target.Withdrawn
	w.links[l] = struct{}{}
	return l, nil, nil
}
