package workercheck

import (
	"slices"

	"github.com/cloudfield-ai/cloudfield/internal/teamkey"
	"github.com/cloudfield-ai/cloudfield/internal/vmkind"
)

// SampleTeams snapshots the current assignments with retained limits.
// A team's limits outlive withdrawal and their expiry, so the document
// alone never puts a team in the sample.
func (w *Worker) SampleTeams() []teamkey.Key {
	w.mu.Lock()
	defer w.mu.Unlock()
	teams := []teamkey.Key{}
	for id, doc := range w.state.Limits {
		if doc.TeamID != id || doc.Operator != w.cfg.Operator || doc.Seq == 0 {
			continue
		}
		order := w.state.Serve[id]
		if w.mine("serve order", order.Operator, order.CellID, order.WorkerID) != nil {
			continue
		}
		if t, ok := w.target(id); ok && !t.Withdrawn && t.Team.Valid() && t.Team != teamkey.Local {
			teams = append(teams, t.Team)
		}
	}
	slices.Sort(teams)
	return teams
}

// HasSession checks a single census entry without taking a link or
// copying the machine's inventory again.
func (w *Worker) HasSession(r Resident) bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	return slices.ContainsFunc(w.state.VMs, func(v VMRecord) bool {
		return v.Team == r.Team && v.Session == r.Session && v.Generation == r.Generation &&
			v.Kind == string(vmkind.Session) && !v.Unmade
	})
}
