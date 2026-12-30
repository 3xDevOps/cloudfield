package fleetsession

import (
	"context"
	"fmt"

	"github.com/cloudfield-ai/cloudfield/internal/runtime/vm"
	"github.com/cloudfield-ai/cloudfield/internal/teamkey"
	"github.com/cloudfield-ai/cloudfield/internal/wakepool"
	"github.com/cloudfield-ai/cloudfield/internal/workercheck"
)

// Census counts what every team has on this machine now, for the
// machine's own accounts: each VM the checks record, at its recorded
// generation, as the engine's list reads it. list is the engine's list of
// every VM (vm.Host.ListForCensus), whose key of a team's session is the team's
// key, "-" and the session's ID.
//
// It takes no session's turn and no link, so it is a snapshot: a VM that
// is being made or removed meanwhile may be read either way. A VM the
// engine lists and the checks record nothing of is an error, never left
// out: what the machine cannot account for is not counted as nothing. A
// record whose VM the engine does not list, as after a create that made
// nothing, is read as stopped and has no disk.
//
// Awake is a VM whose unit is up or that is booting, and is not paused. One
// whose session's processes ended is stopped, also while its unit lingers:
// its floor went with its stop.
// A team's sandboxes are its VMs the engine lists. A worker makes no
// member VM.
func (r *Residents) Census(list func(context.Context) ([]vm.VM, error), staged func() ([]Staged, error)) func(context.Context) (Census, error) {
	return CensusOf(r.sessions.worker.Residents, list, staged)
}

// Staged is one session whose disks are on this machine for a create,
// whether or not a VM was made of them.
type Staged struct {
	Team    teamkey.Key
	Session string
}

// CensusOf is Residents.Census over records, which reads the VM records
// the machine's checks hold: for what counts the machine before it has a
// session path, as Parts.Loaded is given it.
//
// staged, when not nil, lists the sessions whose disks are on the machine:
// one with no VM in the engine's list counts as a sandbox of its team too,
// so a session's disks are counted from when they are staged, and once.
func CensusOf(records func() []workercheck.Resident, list func(context.Context) ([]vm.VM, error), staged func() ([]Staged, error)) func(context.Context) (Census, error) {
	return func(ctx context.Context) (Census, error) {
		// Before the list: disks staged between the two reads are missed
		// here and counted by the start that stages them, never twice.
		var disks []Staged
		if staged != nil {
			var stagedErr error
			if disks, stagedErr = staged(); stagedErr != nil {
				return Census{}, fmt.Errorf("fleet sessions: this machine cannot list its staged disks: %w", stagedErr)
			}
		}
		// The records first: a VM made between the two reads is in the
		// list with no record, and is reported, not missed.
		recorded := records()
		vms, err := list(ctx)
		if err != nil {
			return Census{}, fmt.Errorf("fleet sessions: this machine cannot list its VMs: %w", err)
		}
		listed := make(map[string]vm.VM, len(vms))
		for _, v := range vms {
			listed[v.Key] = v
		}
		census := Census{MemberVMs: map[teamkey.Key]int64{}, Sandboxes: map[teamkey.Key]int64{}}
		for _, d := range disks {
			census.MemberVMs[d.Team] += 0
			if _, made := listed[d.Team.String()+"-"+d.Session]; !made {
				census.Sandboxes[d.Team]++
			}
		}
		for _, record := range recorded {
			team := teamkey.Key(record.Team)
			key := record.Team + "-" + record.Session
			v, made := listed[key]
			delete(listed, key)
			state := VMStopped
			switch {
			case made && v.Paused:
				state = VMPaused
			case made && v.Booting, made && v.UnitActive && !v.Exited:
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
