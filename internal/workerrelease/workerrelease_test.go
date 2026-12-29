package workerrelease

import (
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/artifact"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/workercheck"
	"github.com/cloudfield-ai/cloudfield/wire/signed"
)

type fixture struct {
	record    workercheck.VMRecord
	request   Request
	inventory Inventory
}

func (f fixture) verify() error { return Verify(f.record, f.request, f.inventory) }

// booted is a stopped sandbox created under a serve order, with a state
// disk and two checkouts, and every receipt for it.
func booted() fixture {
	const (
		run        = domain.RunID("session-1")
		generation = 3
		wake       = 7
	)
	admission := workercheck.Admission{
		Under: workercheck.UnderOrder, GrantID: "order-ref", Epoch: 2, Seq: 5, CreateID: "create-1",
		CreatedAt: signed.At(time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)),
	}
	disk := artifact.Digest{9}
	receipt := func(kind string, checkout domain.RunID, id byte) artifact.Receipt {
		return artifact.Receipt{Run: run, Generation: generation, Wake: wake, Kind: kind, Checkout: checkout,
			Manifest: artifact.Digest{id}, Size: 100, At: time.Date(2026, 1, 2, 4, 0, 0, 0, time.UTC)}
	}
	state := receipt("state", "", 1)
	state.Disk = disk
	return fixture{
		record: workercheck.VMRecord{
			Team: "team-a", Session: string(run), Controller: "controller-a", Kind: "session", Class: "standard",
			Generation: generation, Grant: admission.CreateID, Admission: admission,
		},
		request: Request{
			Worker: "worker-1", Team: "team-a", Controller: "controller-a", CreateID: admission.CreateID,
			Run: run, Generation: generation, Admission: admission,
			Receipts: []artifact.Receipt{state, receipt("tree", run, 2), receipt("carry", run, 3), receipt("park", "extra", 4)},
		},
		inventory: Inventory{
			Worker: "worker-1", Booted: true, Stopped: true, Wake: wake, Disk: disk,
			Checkouts: []domain.RunID{run, "extra"},
		},
	}
}

func underLease(f *fixture) {
	f.record.Admission.Under = workercheck.UnderLease
	f.record.Admission.GrantID, f.record.Admission.LeaseID = "", "lease-ref"
	f.request.Admission = f.record.Admission
}

func TestVerifyAcceptsABootedStoredSandbox(t *testing.T) {
	f := booted()
	if err := f.verify(); err != nil {
		t.Fatal(err)
	}

	lease := booted()
	underLease(&lease)
	if err := lease.verify(); err != nil {
		t.Fatalf("under a lease: %v", err)
	}

	stored := booted()
	stored.record.Admission.CreatedAt.Time = stored.record.Admission.CreatedAt.In(time.FixedZone("", 3600))
	if err := stored.verify(); err != nil {
		t.Fatalf("stored time in another location: %v", err)
	}
}

func TestVerifyRefusesAnIncompleteReceiptSet(t *testing.T) {
	for i, r := range booted().request.Receipts {
		f := booted()
		f.request.Receipts = slices.Delete(f.request.Receipts, i, i+1)
		if err := f.verify(); !errors.Is(err, ErrRefused) {
			t.Errorf("without the %s receipt of %q: %v", r.Kind, r.Checkout, err)
		}
	}
	f := booted()
	f.request.Receipts = nil
	if err := f.verify(); !errors.Is(err, ErrRefused) {
		t.Errorf("without receipts: %v", err)
	}
}

func TestVerifyRefuses(t *testing.T) {
	for name, change := range map[string]func(*fixture){
		"another worker addressed":        func(f *fixture) { f.request.Worker = "worker-2" },
		"no local worker name":            func(f *fixture) { f.request.Worker, f.inventory.Worker = "", "" },
		"same session name, other team":   func(f *fixture) { f.request.Team = "team-b" },
		"record of another team":          func(f *fixture) { f.record.Team = "team-b" },
		"another controller":              func(f *fixture) { f.request.Controller = "controller-b" },
		"another session":                 func(f *fixture) { f.record.Session = "session-2" },
		"request for an older generation": func(f *fixture) { f.request.Generation-- },
		"record at a newer generation":    func(f *fixture) { f.record.Generation++ },
		"generation zero": func(f *fixture) {
			f.record.Generation, f.request.Generation = 0, 0
			for i := range f.request.Receipts {
				f.request.Receipts[i].Generation = 0
			}
		},
		"another create id":           func(f *fixture) { f.request.CreateID = "create-2" },
		"record under another create": func(f *fixture) { f.record.Grant = "create-2" },
		"same create id, other admission": func(f *fixture) {
			f.request.Admission.GrantID = "other-order-ref"
		},
		"admission at another epoch": func(f *fixture) { f.request.Admission.Epoch++ },
		"admission at another time": func(f *fixture) {
			f.request.Admission.CreatedAt = signed.At(f.request.Admission.CreatedAt.Add(time.Second))
		},
		"created under a grant": func(f *fixture) {
			a := workercheck.Admission{Under: string(signed.PlacementGrant), GrantID: "grant-1", Epoch: 2, CreatedAt: f.record.Admission.CreatedAt}
			f.record.Grant, f.record.Admission = a.GrantID, a
			f.request.CreateID, f.request.Admission = a.GrantID, a
		},
		"admission with no create id": func(f *fixture) {
			f.record.Grant, f.record.Admission.CreateID = "", ""
			f.request.CreateID, f.request.Admission.CreateID = "", ""
		},
		"admission with no reference": func(f *fixture) {
			f.record.Admission.GrantID, f.request.Admission.GrantID = "", ""
		},
		"admission with two references": func(f *fixture) {
			f.record.Admission.LeaseID, f.request.Admission.LeaseID = "lease-ref", "lease-ref"
		},
		"admission with no epoch": func(f *fixture) {
			f.record.Admission.Epoch, f.request.Admission.Epoch = 0, 0
		},
		"admission with no seq": func(f *fixture) {
			f.record.Admission.Seq, f.request.Admission.Seq = 0, 0
		},
		"lease admission with no epoch": func(f *fixture) {
			underLease(f)
			f.record.Admission.Epoch, f.request.Admission.Epoch = 0, 0
		},
		"lease admission with no seq": func(f *fixture) {
			underLease(f)
			f.record.Admission.Seq, f.request.Admission.Seq = 0, 0
		},
		"admission with no time": func(f *fixture) {
			f.record.Admission.CreatedAt, f.request.Admission.CreatedAt = signed.Time{}, signed.Time{}
		},
		"empty record":  func(f *fixture) { f.record = workercheck.VMRecord{} },
		"empty request": func(f *fixture) { f.request = Request{} },
		"never booted":  func(f *fixture) { f.inventory.Booted = false },
		"still running": func(f *fixture) { f.inventory.Stopped = false },
		"no wake": func(f *fixture) {
			f.inventory.Wake = 0
			for i := range f.request.Receipts {
				f.request.Receipts[i].Wake = 0
			}
		},
		"woken since the receipts": func(f *fixture) { f.inventory.Wake++ },
		"no state disk": func(f *fixture) {
			f.inventory.Disk = artifact.Digest{}
			f.request.Receipts = f.request.Receipts[1:]
		},
		"disk changed since the receipt": func(f *fixture) { f.inventory.Disk[0]++ },
		"no checkout": func(f *fixture) {
			f.inventory.Checkouts = nil
			f.request.Receipts = f.request.Receipts[:1]
		},
		"a checkout the receipts miss": func(f *fixture) { f.inventory.Checkouts = append(f.inventory.Checkouts, "new") },
		"a checkout gone since":        func(f *fixture) { f.inventory.Checkouts = f.inventory.Checkouts[:1] },
		"empty inventory":              func(f *fixture) { f.inventory = Inventory{} },
	} {
		f := booted()
		change(&f)
		if err := f.verify(); !errors.Is(err, ErrRefused) {
			t.Errorf("%s: %v", name, err)
		}
	}
}
