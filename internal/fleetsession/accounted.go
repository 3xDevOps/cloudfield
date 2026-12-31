package fleetsession

import (
	"context"
	"errors"
	"fmt"
	"log/slog"

	"github.com/cloudfield-ai/cloudfield/internal/hostcall"
	"github.com/cloudfield-ai/cloudfield/internal/runtime/vm"
	"github.com/cloudfield-ai/cloudfield/internal/teamkey"
	"github.com/cloudfield-ai/cloudfield/internal/teamslice"
	"github.com/cloudfield-ai/cloudfield/internal/wakepool"
)

// BindAccounts has every start and wake of a VM ask a for a floor first,
// and tells a what became of each. It is called before a link opens.
// Without it nothing is asked. A call that is answered from the record of
// an earlier one asks for nothing: only new work does.
func (r *Residents) BindAccounts(a *Accounts) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.accounts = a
}

var errSettings = errors.New("fleet sessions: the machine's figures do not have the cell settings in force")

// BindSharedAccounts also requires every start and wake to reserve its
// floor under the signed settings applied to the team's slice.
func (r *Residents) BindSharedAccounts(a *Accounts, base teamslice.Settings) {
	a.holdSettings = func(b Basis) (func(), bool) {
		return r.sessions.worker.HoldSettings(r.now(), b.SettingsSeq, base, b.Settings)
	}
	r.BindAccounts(a)
}

// BindClaims gives the listing of sessions whose disks are on the machine
// that the accounts' census counts with: a create of one of them adds no
// sandbox to the count. It is called before a link opens.
func (r *Residents) BindClaims(staged func() ([]Staged, error)) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.claims = staged
}

// adds is how many sandboxes a create of team's session adds to those the
// census counts.
func (r *Residents) adds(team teamkey.Key, run string) (int64, error) {
	r.mu.Lock()
	claims := r.claims
	r.mu.Unlock()
	if claims == nil {
		return 1, nil
	}
	staged, err := claims()
	if err != nil {
		return 0, err
	}
	for _, d := range staged {
		if d.Team == team && d.Session == run {
			return 0, nil
		}
	}
	return 1, nil
}

func (r *Residents) accounted() *Accounts {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.accounts
}

// errNoFloor is a start or a wake the machine's accounts give no floor.
// class is the line it crossed, as a controller is told it. ended says
// the attempt itself is over on this machine, or another holds the
// session's floor: asking again with the same key never gets one.
type errNoFloor struct {
	class hostcall.Class
	ended bool
}

func (e *errNoFloor) Error() string {
	if e.ended {
		return "this start or wake has ended on this machine or another is under way, and is not carried out again"
	}
	return "this machine has no floor for the session now"
}

// floor asks the machine's accounts for the floor of one start or wake of
// team's session, named by key, and returns what settles it once the
// caller knows what became of it. A machine with no accounts settles
// nothing. An *errNoFloor refuses the call with nothing written: the same
// key asked again is the same attempt, and one that has ended, as after a
// restart found it had started nothing, is refused for good. Any other
// error is the machine's own. The session's turn is held.
func (r *Residents) floor(team teamkey.Key, run string, generation int64, kind wakepool.Kind, key string, sandboxes int64) (settle func(Outcome), err error) {
	a := r.accounted()
	if a == nil {
		return func(Outcome) {}, nil
	}
	settled, _, err := a.Admit(Ask{
		ID: wakepool.ID{Team: team, Session: run}, Generation: uint64(generation), Kind: kind, Key: key, Sandboxes: sandboxes, Now: r.now(),
	})
	var over *teamslice.Refused
	var waits *Waits
	switch {
	case errors.As(err, &over):
		return nil, &errNoFloor{class: hostcall.Class(over.Class)}
	case errors.As(err, &waits):
		return nil, &errNoFloor{class: hostcall.ClassCPU}
	case errors.Is(err, ErrNoShare), errors.Is(err, ErrShareRevision), errors.Is(err, ErrNoPart), errors.Is(err, errSettings):
		return nil, &errNoFloor{class: hostcall.ClassTeam}
	case errors.Is(err, wakepool.ErrStale), errors.Is(err, wakepool.ErrBusy):
		// A definite answer: its caller makes a new start under a new
		// generation, or sends a new call for a wake.
		return nil, &errNoFloor{ended: true}
	case err != nil:
		slog.Warn("fleet sessions: the machine's accounts did not answer", "team", team, "session", run, "error", err)
		return nil, err
	}
	return func(o Outcome) {
		if settleErr := settled(o); settleErr != nil {
			slog.Warn("fleet sessions: an attempt's outcome is not written down, and its floor stays held", "team", team, "session", run, "error", settleErr)
		}
	}, nil
}

// outcome is what a call's answer says became of the start or wake it
// carried out. Only a refusal or a failure the machine answered is
// definite: an answer that never came, and a call the machine stopped
// during, leave the floor held.
func outcome(status string, callErr error) Outcome {
	switch {
	case callErr != nil:
		return OutcomePending
	case status == hostcall.StatusDone:
		return OutcomeUp
	case status == hostcall.StatusRefused, status == hostcall.StatusFailed:
		return OutcomeFailed
	}
	return OutcomePending
}

// slept tells the accounts that team's session sleeps at generation, once
// a pause or a stop was answered done.
func (r *Residents) slept(team teamkey.Key, run string, generation int64) {
	a := r.accounted()
	if a == nil {
		return
	}
	if err := a.Ended(wakepool.ID{Team: team, Session: run}, uint64(generation), true); err != nil {
		slog.Warn("fleet sessions: a session that sleeps is not written down, and its floor stays held", "team", team, "session", run, "error", err)
	}
}

// removed tells the accounts that team's session has no VM here any more,
// once a release retired its generation.
func (r *Residents) removed(team teamkey.Key, run string, generation int64) {
	a := r.accounted()
	if a == nil {
		return
	}
	id := wakepool.ID{Team: team, Session: run}
	err := a.Removed(id, uint64(generation))
	if err == nil {
		_, err = a.Retire(id)
	}
	if err != nil {
		slog.Warn("fleet sessions: a released session is not forgotten by the machine's accounts", "team", team, "session", run, "error", err)
	}
}

// SettleAccounts settles each attempt the machine's accounts found
// admitted and not known to be up when they were opened, from what the
// engine's list reads now. It is called once at the machine's start,
// before a link opens, when nothing this service began is still under
// way. A VM that is up settles its attempt as up. A VM that was made and
// never started keeps its floor, for its first boot. Any other attempt,
// whose VM is off, paused or not there, did not start anything and is
// given up: a wake's session sleeps here again. A machine with no
// accounts settles nothing.
func (r *Residents) SettleAccounts(ctx context.Context, list func(context.Context) ([]vm.VM, error)) error {
	a := r.accounted()
	if a == nil {
		return nil
	}
	holds := a.Unsettled()
	if len(holds) == 0 {
		return nil
	}
	vms, err := list(ctx)
	if err != nil {
		return fmt.Errorf("fleet sessions: this machine cannot list its VMs: %w", err)
	}
	listed := make(map[string]vm.VM, len(vms))
	for _, v := range vms {
		listed[v.Key] = v
	}
	var failed []error
	for _, h := range holds {
		v, made := listed[h.ID.Team.String()+"-"+h.ID.Session]
		switch {
		case made && !v.Paused && (v.Booting || v.UnitActive && !v.Exited):
			err = a.Up(h)
		case made && !v.Partial && !v.Booted && v.Boots == 0:
			continue
		default:
			err = a.Failed(h)
		}
		if err != nil {
			failed = append(failed, fmt.Errorf("session %s of team %s: %w", h.ID.Session, h.ID.Team, err))
		}
	}
	return errors.Join(failed...)
}
