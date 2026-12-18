package workercheck

import (
	"slices"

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
