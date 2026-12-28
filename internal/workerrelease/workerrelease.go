// Package workerrelease checks whether a worker may remove one stopped
// sandbox that a controller says it has stored.
//
// It covers one case only: a sandbox created under a serve order or a
// placement lease that booted, has a state disk and has at least one
// checkout. A sandbox created under a placement grant, one that never
// booted and one with no state disk or no checkout are refused.
package workerrelease

import (
	"errors"
	"fmt"

	"github.com/cloudfield-ai/cloudfield/internal/artifact"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/workercheck"
)

// ErrRefused is every refusal Verify gives.
var ErrRefused = errors.New("workerrelease: refused")

// Request is what the controller asks for. Every field comes from the
// authenticated link: the caller copies none of it from the worker's
// journal or inventory.
type Request struct {
	// Worker is the machine the controller addressed.
	Worker     string
	Team       string
	Controller string
	// CreateID is the id of the create statement the generation was
	// first admitted with.
	CreateID   string
	Run        domain.RunID
	Generation int64
	// Admission is what the worker answered that first create with.
	Admission workercheck.Admission
	Receipts  []artifact.Receipt
}

// Inventory is what the worker itself holds for the sandbox, read under
// the locks Verify's caller keeps.
type Inventory struct {
	// Worker is this machine's name from its own configuration.
	Worker string
	// Booted says the generation started at least once.
	Booted  bool
	Stopped bool
	// Wake is the wake number stored for the generation.
	Wake uint64
	// Disk is the digest of the state disk as it is now.
	Disk artifact.Digest
	// Checkouts is every checkout the sandbox has, each once.
	Checkouts []domain.RunID
}

// Verify reports whether request's receipts cover everything inventory
// holds for the sandbox record names. It reads and changes nothing.
//
// The caller authenticates the controller and builds request from that
// link alone, reads record as the journal holds it now, and builds
// inventory while holding whatever excludes a create, a boot and a resume
// of the sandbox. It keeps holding that from before the reads until the
// sandbox is physically gone, and records the decision durably itself.
//
// A non-nil error means nothing may be removed. A nil error is an answer
// about these three values at this moment: it is not kept, passed on or
// used again after the caller's exclusion ends.
func Verify(record workercheck.VMRecord, request Request, inventory Inventory) error {
	a := record.Admission
	switch {
	case inventory.Worker == "" || request.Worker != inventory.Worker:
		return refuse("the request is for another worker")
	case record.Team == "" || request.Team != record.Team:
		return refuse("the request is for another team")
	case record.Controller == "" || request.Controller != record.Controller:
		return refuse("the request is from another controller")
	case record.Session == "" || string(request.Run) != record.Session:
		return refuse("the request is for another session")
	case record.Generation <= 0 || request.Generation != record.Generation:
		return refuse("the request is for another generation")
	case !standing(a):
		return refuse("the generation was not created under a serve order or a lease")
	case record.Grant != a.CreateID || request.CreateID != a.CreateID:
		return refuse("the request names another create")
	case !sameAdmission(request.Admission, a):
		return refuse("the request names another admission")
	case !inventory.Booted:
		return refuse("the generation never booted")
	case !inventory.Stopped:
		return refuse("the sandbox is not stopped")
	case inventory.Wake == 0:
		return refuse("the generation has no wake")
	case inventory.Disk == (artifact.Digest{}):
		return refuse("the sandbox has no state disk")
	case len(inventory.Checkouts) == 0:
		return refuse("the sandbox has no checkout")
	}
	if err := artifact.VerifyDelete(request.Run, record.Generation, inventory.Wake, inventory.Disk, inventory.Checkouts, request.Receipts); err != nil {
		return fmt.Errorf("%w: %w", ErrRefused, err)
	}
	return nil
}

func refuse(why string) error { return fmt.Errorf("%w: %s", ErrRefused, why) }

// standing reports whether a is a complete admission under a serve order
// or a lease, as the worker writes one.
func standing(a workercheck.Admission) bool {
	if a.CreateID == "" || a.CreatedAt.IsZero() || a.Epoch < 1 || a.Seq < 1 {
		return false
	}
	switch a.Under {
	case workercheck.UnderOrder:
		return a.GrantID != "" && a.LeaseID == ""
	case workercheck.UnderLease:
		return a.LeaseID != "" && a.GrantID == ""
	}
	return false
}

// sameAdmission compares the time as an instant: a stored one comes back
// in another location.
func sameAdmission(a, b workercheck.Admission) bool {
	same := a.CreatedAt.Equal(b.CreatedAt.Time)
	a.CreatedAt = b.CreatedAt
	return same && a == b
}
