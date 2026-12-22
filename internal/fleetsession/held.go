package fleetsession

import (
	"context"
	"errors"
	"fmt"
	"slices"

	"github.com/3xDevOps/cloudfield/internal/fleetlink"
	"github.com/3xDevOps/cloudfield/internal/hostvm"
	"github.com/3xDevOps/cloudfield/internal/teamkey"
	"github.com/3xDevOps/cloudfield/internal/wakepool"
	"github.com/3xDevOps/cloudfield/wire/signed"
)

// ErrHeldChanged is a capture of the held records during which what the
// checks hold of them changed: nothing of it is given, and the caller
// captures again.
var ErrHeldChanged = errors.New("fleet sessions: the held records changed while they were read")

// HeldRecords is every displaced VM record this machine holds, of every
// team, as the fleet link's held snapshot carries them
// (fleetlink.Endpoint.HeldSnapshotAs): each record the checks hold whose
// team's epoch rose above it and whose own controller has opened no link
// since, eligible for retirement or not. It reads and changes nothing: no
// link, order, VM, fence or account, and it opens no team's journal. It
// decides nothing either: an order to retire one is checked whole, again,
// when it arrives (RetireHeldVM).
//
// What the checks hold is read under their lock, before and after
// everything else, and a capture across which it changed is
// ErrHeldChanged. The admission, the time the record fell behind, the
// withdrawal and the current controller are the checks' own
// (workercheck.Held), and stay empty or zero where they have none.
//
// A flag is known only where this machine read it:
//
//   - Frozen is the fence holding the team with its slice's freeze
//     confirmed and nothing of the team in flight
//     (workercheck.Fence.FrozenRead). No fence bound is not known.
//   - Linked is a link of the team, of any key, open in the checks or
//     with its connection kept here. It is not known while no link of
//     the team is open and a connection of a link that ended, whose team
//     is no longer kept, is still to be shut.
//   - Running is the VM of exactly that generation with its unit up or
//     frozen, or booting or committing for capture; false is only that
//     VM read whole and confirmed stopped (hostvm.Teams.Running). No VM,
//     another generation's, one in the middle of anything and one that
//     cannot be read are not known.
//   - CapacityCounted is accounts counting the session at exactly that
//     generation (Accounts.Counted). A count that cannot be drawn is not
//     known for any record, and neither is a session that holds a floor
//     for another generation than it is counted at.
//
// Every read that can wait ends with ctx, and a capture ctx ended is an
// error. A machine that holds no record reads no VM and no account.
func (s *Sessions) HeldRecords(ctx context.Context, teams *hostvm.Teams, accounts *Accounts) ([]fleetlink.HeldRecord, error) {
	if teams == nil || accounts == nil {
		return nil, errors.New("fleet sessions: the held records need the VMs' call service and the accounts")
	}
	fence := s.fenced()
	held := s.worker.Held()
	s.linksMu.Lock()
	kept, ending := map[teamkey.Key]bool{}, len(s.cut) > 0
	for l := range s.links {
		kept[l.Team] = true
	}
	s.linksMu.Unlock()
	if len(held) == 0 {
		return []fleetlink.HeldRecord{}, nil
	}
	counted, floors, countErr := accounts.Counted(ctx)

	records := make([]fleetlink.HeldRecord, 0, len(held))
	for _, h := range held {
		if err := ctx.Err(); err != nil {
			return nil, fmt.Errorf("fleet sessions: read the held records: %w", err)
		}
		r := fleetlink.HeldRecord{
			TeamID: h.Team.String(), Session: h.Session, Generation: h.Generation, CreateID: h.CreateID, AdmissionEpoch: h.AdmissionEpoch,
			PriorController: h.PriorController, Epoch: h.Epoch, WithdrawalSeq: h.WithdrawalSeq, CurrentController: h.CurrentController,
		}
		if !h.Since.IsZero() {
			since := signed.At(h.Since)
			r.HeldSince = &since
		}
		if fence != nil {
			r.Frozen, r.FrozenKnown = fence.FrozenRead(h.Team)
		}
		r.Linked = h.Linked || kept[h.Team]
		r.LinkedKnown = r.Linked || !ending
		if running, err := teams.Running(ctx, h.Team, h.Session, h.Generation); err == nil {
			r.Running, r.RunningKnown = running, true
		}
		id := wakepool.ID{Team: h.Team, Session: h.Session}
		floor, floored := floors[id]
		if at, ok := counted[id]; countErr == nil && h.Generation >= 1 && (!floored || floor == at) {
			r.CapacityCounted, r.CapacityCountedKnown = ok && at == uint64(h.Generation), true
		}
		records = append(records, r)
	}
	if !slices.Equal(held, s.worker.Held()) {
		return nil, ErrHeldChanged
	}
	return records, nil
}
