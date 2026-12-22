package fleetsession

import (
	"context"
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"time"

	"github.com/3xDevOps/cloudfield/internal/fleetlink"
	"github.com/3xDevOps/cloudfield/internal/teamkey"
	"github.com/3xDevOps/cloudfield/internal/wakepool"
	"github.com/3xDevOps/cloudfield/internal/workercheck"
)

// HeldParts is what the machine retires a held VM with
// (workercheck.RetireHeldVMOrder). Every one is required.
type HeldParts struct {
	// Frozen reports whether team's VMs are held at the fence with their
	// slice's freeze confirmed.
	Frozen func(team teamkey.Key) bool
	// QuarantineVM puts the VM of that generation of team's session
	// aside under id, whole, with the engine's lock of it held, and
	// deletes nothing. It refuses a VM whose unit is up or that it cannot
	// read as that generation's. It answers nil for a VM already aside
	// under id, and calls nothing of the checks.
	QuarantineVM func(ctx context.Context, team teamkey.Key, session string, generation int64, id string) error
	// Untouched reports whether an error of QuarantineVM says it changed
	// nothing, as for a VM whose unit is up: only then is the order not
	// left bound to its team.
	Untouched func(err error) bool
	// QuarantineDisks does the same for the disks bound for that create,
	// beside the VM under id.
	QuarantineDisks func(ctx context.Context, team teamkey.Key, session string, generation int64, create, id string) error
	// FinishQuarantine has the machine forget what it keeps beside a VM
	// of that generation, once the VM and its disks are both aside.
	FinishQuarantine func(ctx context.Context, team teamkey.Key, session string, generation int64, id string) error
	// Accounts is the machine's accounts, which count the VM until its
	// record is ended.
	Accounts *Accounts
	// AuditPath is the file every use is appended to, one JSON line each.
	AuditPath string
}

// heldAudit is one line of HeldParts.AuditPath. It holds no key and
// nothing of the signed order but what it names.
type heldAudit struct {
	At         time.Time `json:"at"`
	Step       string    `json:"step"`
	Worker     string    `json:"worker"`
	Actor      string    `json:"actor,omitempty"`
	Team       string    `json:"team,omitempty"`
	Session    string    `json:"session,omitempty"`
	Generation int64     `json:"generation,omitempty"`
	Create     string    `json:"create,omitempty"`
	Order      string    `json:"order,omitempty"`
	Quarantine string    `json:"quarantine,omitempty"`
	Outcome    string    `json:"outcome,omitempty"`
	Error      string    `json:"error,omitempty"`
}

// RetireHeldVM is the fleet link's hook for the machine order that
// retires one held VM. The checks decide whether the order is one to
// carry out (workercheck.Worker.RetireHeldVM). Before anything is moved
// the order's intent is appended to the audit file, and an intent that
// cannot be written refuses the order. The team's VMs must be held
// frozen; the VM and then its disks are put aside under one name, and
// what the machine keeps beside the VM is forgotten; only then do the
// checks end the record, and the machine's accounts forget that
// generation last. Every outcome, a refusal and a repeat too, is appended
// and logged.
//
// The same order again finds what is done and goes on from there: it
// ends in the accounts what an interruption left counted.
func (s *Sessions) RetireHeldVM(parts HeldParts) (fleetlink.Check, error) {
	if parts.Frozen == nil || parts.QuarantineVM == nil || parts.Untouched == nil || parts.QuarantineDisks == nil || parts.FinishQuarantine == nil ||
		parts.Accounts == nil || !filepath.IsAbs(parts.AuditPath) {
		return nil, errors.New("fleet sessions: retiring a held VM needs the fence, the VM's and the disks' quarantine and its finish, the accounts and an audit file")
	}
	var writing sync.Mutex
	audit := func(now time.Time, step string, vm workercheck.HeldVM, outcome string, failed error) error {
		line := heldAudit{
			At: now.UTC(), Step: step, Worker: s.worker.Name(), Actor: vm.Actor, Team: vm.Team.String(), Session: vm.Session,
			Generation: vm.Generation, Create: vm.CreateID, Order: vm.OrderID, Quarantine: vm.Quarantine, Outcome: outcome,
		}
		if failed != nil {
			line.Error = failed.Error()
		}
		raw, err := json.Marshal(line)
		if err != nil {
			return err
		}
		writing.Lock()
		defer writing.Unlock()
		f, err := os.OpenFile(parts.AuditPath, os.O_WRONLY|os.O_APPEND|os.O_CREATE, 0o600)
		if err != nil {
			return err
		}
		_, err = f.Write(append(raw, '\n'))
		return errors.Join(err, f.Sync(), f.Close())
	}
	return func(ctx context.Context, operator, cellID, kind, envelope string, keys []ed25519.PublicKey, now time.Time) error {
		// A move that began is finished or refused, not cut off.
		ctx = context.WithoutCancel(ctx)
		ready := func(_ context.Context, vm workercheck.HeldVM) error {
			if auditErr := audit(now, "intent", vm, "", nil); auditErr != nil {
				return fmt.Errorf("the retirement is not written down before it begins: %w", auditErr)
			}
			if !parts.Frozen(vm.Team) {
				return errors.New("the team's VMs are not held frozen at the fence")
			}
			return nil
		}
		quarantine := func(moving context.Context, vm workercheck.HeldVM) error {
			if moveErr := parts.QuarantineVM(moving, vm.Team, vm.Session, vm.Generation, vm.Quarantine); moveErr != nil {
				if parts.Untouched(moveErr) {
					return fmt.Errorf("%w: %w", workercheck.ErrNothingMoved, moveErr)
				}
				return moveErr
			}
			if moveErr := parts.QuarantineDisks(moving, vm.Team, vm.Session, vm.Generation, vm.CreateID, vm.Quarantine); moveErr != nil {
				return moveErr
			}
			return parts.FinishQuarantine(moving, vm.Team, vm.Session, vm.Generation, vm.Quarantine)
		}
		vm, err := s.worker.RetireHeldVM(ctx, operator, cellID, kind, envelope, keys, now, ready, quarantine)
		outcome := "retired"
		if err == nil {
			if err = s.forgetHeld(parts.Accounts, vm); err != nil {
				outcome = "retired, still counted"
			}
		} else {
			outcome = "refused"
		}
		auditErr := audit(now, "outcome", vm, outcome, err)
		slog.Warn("fleet sessions: an order to retire a held VM", "outcome", outcome, "actor", vm.Actor, "worker", s.worker.Name(), "team", vm.Team,
			"session", vm.Session, "generation", vm.Generation, "create", vm.CreateID, "order", vm.OrderID, "error", errors.Join(err, auditErr))
		return errors.Join(err, auditErr)
	}, nil
}

// forgetHeld ends in the accounts what they hold of the generation vm
// names, and of no other: a floor it holds, and its sleep. The session's
// ended attempts are forgotten only while the checks record nothing of
// the session, so a generation made here since keeps its own.
func (s *Sessions) forgetHeld(a *Accounts, vm workercheck.HeldVM) error {
	id, generation := wakepool.ID{Team: vm.Team, Session: vm.Session}, uint64(vm.Generation)
	if err := a.Ended(id, generation, false); err != nil {
		return err
	}
	if err := a.Removed(id, generation); err != nil {
		return err
	}
	if slices.ContainsFunc(s.worker.Residents(), func(r workercheck.Resident) bool { return r.Team == vm.Team.String() && r.Session == vm.Session }) {
		return nil
	}
	_, err := a.Retire(id)
	return err
}
