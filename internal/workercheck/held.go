package workercheck

import (
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/teamkey"
)

// Held is one displaced VM record as this machine reads itself, with
// what an order to retire it would count on (RetireHeldVMOrder). It is
// read whole under the checks' lock, changes nothing, and is no order's
// check: RetireHeldVM reads everything again.
type Held struct {
	Team       teamkey.Key
	Session    string
	Generation int64
	// CreateID is the create the generation was admitted under, and empty
	// where the record's grant is not that create's.
	CreateID       string
	AdmissionEpoch int64
	// PriorController is the key the record is of, as its team
	// certificate wrote it, which is placementv1.ControllerName of it.
	PriorController string
	// Since is when the team's epoch first rose above AdmissionEpoch, in
	// UTC, and zero where this machine did not keep that time.
	Since time.Time
	// Epoch and WithdrawalSeq are of the withdrawal this machine holds
	// for the team at the team's current epoch, and zero where the serve
	// order it holds is not one, is of another epoch, or the team was
	// removed.
	Epoch, WithdrawalSeq int64
	// CurrentController is the key of the last link this machine checked
	// for the team, where that link was at the team's current epoch, and
	// empty otherwise.
	CurrentController string
	// Linked says a link of the team, of whatever key, is open.
	Linked bool
}

// Held is every displaced VM record this machine holds, of every team,
// in the order they are stored.
func (w *Worker) Held() []Held {
	w.mu.Lock()
	defer w.mu.Unlock()
	var found []Held
	for _, r := range w.state.VMs {
		if !displaced(&w.state, r) {
			continue
		}
		h := Held{
			Team: teamkey.Key(r.Team), Session: r.Session, Generation: r.Generation, AdmissionEpoch: r.Admission.Epoch,
			PriorController: r.Controller, Since: r.BehindAt,
		}
		if r.Grant == r.Admission.CreateID {
			h.CreateID = r.Admission.CreateID
		}
		epoch := w.state.Epochs[r.Team]
		if o, ok := w.held(r.Team); ok && o.Action == ActionWithdraw && o.Epoch == epoch {
			h.Epoch, h.WithdrawalSeq = o.Epoch, o.Seq
		}
		if j := w.state.Inventory; j != nil && j.Linked[r.Team].Epoch == epoch {
			h.CurrentController = j.Linked[r.Team].Controller
		}
		for l := range w.links {
			if l.Team == h.Team {
				h.Linked = true
			}
		}
		found = append(found, h)
	}
	return found
}
