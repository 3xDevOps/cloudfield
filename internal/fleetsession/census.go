package fleetsession

import (
	"context"
	"fmt"

	"github.com/3xDevOps/cloudfield/internal/runtime/vm"
	"github.com/3xDevOps/cloudfield/internal/teamkey"
	"github.com/3xDevOps/cloudfield/internal/wakepool"
	"github.com/3xDevOps/cloudfield/internal/workercheck"
)

// Census counts what every team has on this machine now, for the
// machine's own accounts: each VM the checks record, at its recorded
// generation, as the engine's list reads it. list is the engine's list of
// every VM (vm.Host.List), whose key of a team's session is the team's
// key, "-" and the session's ID.
//
// It takes no session's turn and no link, so it is a snapshot: a VM that
// is being made or removed meanwhile may be read either way. A VM the
// engine lists and the checks record nothing of is an error, never left
// out: what the machine cannot account for is not counted as nothing. A
// record whose VM the engine does not list, as after a create that made
// nothing, is read as stopped and has no disk.
//
// Awake is a VM whose unit is up or that is booting, and is not paused.
// A team's sandboxes are its VMs the engine lists. A worker makes no
// member VM.
func (r *Residents) Census(list func(context.Context) ([]vm.VM, error)) func() (Census, error) {
	return CensusOf(r.sessions.worker.Residents, list)
}

// CensusOf is Residents.Census over records, which reads the VM records
// the machine's checks hold: for what counts the machine before it has a
// session path, as Parts.Loaded is given it.
func CensusOf(records func() []workercheck.Resident, list func(context.Context) ([]vm.VM, error)) func() (Census, error) {
	return func() (Census, error) {
		// The records first: a VM made between the two reads is in the
		// list with no record, and is reported, not missed.
		recorded := records()
		vms, err := list(context.Background())
		if err != nil {
			return Census{}, fmt.Errorf("fleet sessions: this machine cannot list its VMs: %w", err)
		}
		listed := make(map[string]vm.VM, len(vms))
		for _, v := range vms {
			listed[v.Key] = v
		}
		census := Census{MemberVMs: map[teamkey.Key]int64{}, Sandboxes: map[teamkey.Key]int64{}}
		for _, record := range recorded {
			team := teamkey.Key(record.Team)
			key := record.Team + "-" + record.Session
			v, made := listed[key]
			delete(listed, key)
			state := VMStopped
			switch {
			case made && v.Paused:
				state = VMPaused
			case made && (v.UnitActive || v.Booting):
				state = VMAwake
			}
			census.Sessions = append(census.Sessions, VM{
				ID: wakepool.ID{Team: team, Session: record.Session}, Generation: uint64(record.Generation), State: state,
			})
			census.MemberVMs[team] += 0
			if made {
				census.Sandboxes[team]++
			} else {
				census.Sandboxes[team] += 0
			}
		}
		if len(listed) != 0 {
			return Census{}, fmt.Errorf("fleet sessions: this machine has %d VMs its checks record nothing of", len(listed))
		}
		return census, nil
	}
}
