package workercheck

import "time"

// Behind is one VM record of a team that was admitted at an earlier epoch
// than the team is at now, as this machine's own operator reads it. It
// names no controller.
type Behind struct {
	Worker, Team, Session string
	Generation            int64
	Class                 string
	// Epoch is the epoch the record was admitted at and TeamEpoch the
	// team's now.
	Epoch, TeamEpoch int64
	// Since is when the team's epoch first rose above Epoch, and zero
	// where this machine did not keep that time.
	Since time.Time
	// Linked says a link of the record's own controller is open now, so
	// the record is still that controller's to call and to remove.
	Linked bool
}

// Behind is every VM record this machine holds that its team's epoch has
// risen above, of every team, in the order they are stored. Each is still
// counted as its team's. It is the machine's own read of itself: no
// controller is answered it, and it changes nothing. A record stored with
// no epoch is left out, since nothing says it is behind.
func (w *Worker) Behind() []Behind {
	w.mu.Lock()
	defer w.mu.Unlock()
	var behind []Behind
	for _, r := range w.state.VMs {
		at := w.state.Epochs[r.Team]
		if r.Admission.Epoch < 1 || r.Admission.Epoch >= at {
			continue
		}
		b := Behind{
			Worker: w.cfg.Worker, Team: r.Team, Session: r.Session, Generation: r.Generation, Class: r.Class,
			Epoch: r.Admission.Epoch, TeamEpoch: at, Since: r.BehindAt,
		}
		for l := range w.links {
			if l.Team.String() == r.Team && l.Controller == r.Controller {
				b.Linked = true
			}
		}
		behind = append(behind, b)
	}
	return behind
}

// outrun writes down, on each of team's VM records admitted at was, that
// the team's epoch rose above it at now. It is called inside the update
// that raises the epoch from was, so both are stored or neither is. A
// record admitted before was fell behind at an earlier rise and is left
// as it is, with or without its time.
func outrun(s *State, team string, was int64, now time.Time) {
	for i, v := range s.VMs {
		if v.Team == team && v.Admission.Epoch == was && v.BehindAt.IsZero() {
			s.VMs[i].BehindAt = now.UTC()
		}
	}
}
