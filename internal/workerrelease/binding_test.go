package workerrelease

import (
	"encoding/hex"
	"fmt"
	"reflect"
	"slices"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/artifact"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/workercheck"
	"github.com/cloudfield-ai/cloudfield/wire/signed"
)

// captured is an operation and the inventory it was made for, as a
// controller builds them after it stored a stopped sandbox with a state
// disk and its own checkout.
func captured() (Operation, Inventory) {
	const run = domain.RunID("session-1")
	at := time.Date(2026, 1, 2, 4, 0, 0, 5, time.UTC)
	disk := artifact.Digest{9}
	inv := Inventory{
		Worker: "worker-1", Booted: true, Stopped: true, Wake: 7, Disk: disk,
		Checkouts: []domain.RunID{run},
	}
	admission := workercheck.Admission{
		Under: workercheck.UnderOrder, GrantID: "order-ref", Epoch: 2, Seq: 5, CreateID: "create-1",
		CreatedAt: signed.At(time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)),
	}
	op := Operation{
		ID: "operation-1", Epoch: 4, Wake: 7,
		Request: Request{
			Worker: "worker-1", Team: "team-a", Controller: "controller-a", CreateID: "create-1",
			Run: run, Generation: 3, Admission: admission,
			Receipts: []artifact.Receipt{
				{Run: run, Generation: 3, Wake: 7, Kind: "state", Manifest: artifact.Digest{1}, Size: 100, At: at, Clean: true, Disk: disk},
				{Run: run, Generation: 3, Wake: 7, Checkout: run, Kind: "park", Manifest: artifact.Digest{2}, Size: 50, At: at},
			},
		},
	}
	bind(&op, inv)
	return op, inv
}

// bind names inv in op.
func bind(op *Operation, inv Inventory) {
	d, err := InventoryDigest(inv)
	if err != nil {
		panic(err)
	}
	op.InventoryDigest = d
}

func operationDigest(t *testing.T, op Operation) artifact.Digest {
	t.Helper()
	d, err := OperationDigest(op)
	if err != nil {
		t.Fatal(err)
	}
	return d
}

func inventoryDigest(t *testing.T, inv Inventory) artifact.Digest {
	t.Helper()
	d, err := InventoryDigest(inv)
	if err != nil {
		t.Fatal(err)
	}
	return d
}

// eachField changes every field under v in turn, calls changed, and puts
// the field back. A field of a kind it does not know fails the test, so
// a field added to a bound type cannot go unbound unnoticed.
func eachField(t *testing.T, v reflect.Value, path string, changed func(path string)) {
	t.Helper()
	switch {
	case v.Kind() == reflect.Pointer:
		eachField(t, v.Elem(), path, changed)
	case v.Type() == reflect.TypeFor[time.Time]():
		old := v.Interface().(time.Time)
		v.Set(reflect.ValueOf(old.Add(time.Nanosecond)))
		changed(path)
		v.Set(reflect.ValueOf(old))
	case v.Kind() == reflect.Struct:
		for i := range v.NumField() {
			eachField(t, v.Field(i), path+"."+v.Type().Field(i).Name, changed)
		}
	case v.Kind() == reflect.Slice:
		if v.Len() == 0 {
			t.Fatalf("%s: the fixture's list is empty", path)
		}
		for i := range v.Len() {
			eachField(t, v.Index(i), fmt.Sprintf("%s[%d]", path, i), changed)
		}
	case v.Kind() == reflect.Array:
		last := v.Index(v.Len() - 1)
		old := last.Uint()
		last.SetUint(old + 1)
		changed(path)
		last.SetUint(old)
	case v.Kind() == reflect.String:
		old := v.String()
		v.SetString(old + "x")
		changed(path)
		v.SetString(old)
	case v.CanInt():
		old := v.Int()
		v.SetInt(old + 1)
		changed(path)
		v.SetInt(old)
	case v.CanUint():
		old := v.Uint()
		v.SetUint(old + 1)
		changed(path)
		v.SetUint(old)
	case v.Kind() == reflect.Bool:
		old := v.Bool()
		v.SetBool(!old)
		changed(path)
		v.SetBool(old)
	default:
		t.Fatalf("%s: no digest binds a %s", path, v.Kind())
	}
}

func TestDigestsAreTheSameEverywhere(t *testing.T) {
	op, inv := captured()
	for name, c := range map[string]struct {
		got  artifact.Digest
		want string
	}{
		"operation": {operationDigest(t, op), "0806d4e1beaa059f73312fd78c0b52b1d4bce7ba3c9d327c7530c53d11a1825d"},
		"inventory": {inventoryDigest(t, inv), "48841f29e1aad5d6599ddb10961f40a3a62ac90b493340f70625f5369035bc6f"},
	} {
		if got := hex.EncodeToString(c.got[:]); got != c.want {
			t.Errorf("%s digest %s, want %s: the layout changed without a new version", name, got, c.want)
		}
	}
	again, _ := captured()
	if operationDigest(t, again) != operationDigest(t, op) {
		t.Error("two equal operations have two digests")
	}
}

func TestOperationDigestBindsEveryField(t *testing.T) {
	op, _ := captured()
	op.Frozen = &Frozen{Instance: "vm", Checkout: artifact.Digest{8}}
	base := operationDigest(t, op)
	seen := map[artifact.Digest]string{base: "the unchanged operation"}
	eachField(t, reflect.ValueOf(&op).Elem(), "Operation", func(path string) {
		d := operationDigest(t, op)
		if other, dup := seen[d]; dup {
			t.Errorf("a change to %s gives the digest of %s", path, other)
		}
		seen[d] = "a change to " + path
	})
	if operationDigest(t, op) != base {
		t.Fatal("the walk did not put every field back")
	}
}

func TestStoppedInventory(t *testing.T) {
	op, inv := captured()
	original := op.InventoryDigest
	op.Frozen = &Frozen{Instance: "vm", Checkout: artifact.Digest{8}}
	var err error
	op.InventoryDigest, err = op.BindInventory(inv)
	if err != nil || op.InventoryDigest == original {
		t.Fatalf("bind stopped checkout: %v", err)
	}
	raw, err := operationBytes(op)
	if err != nil {
		t.Fatal(err)
	}
	got, err := operationOf(raw)
	if err != nil || operationDigest(t, got) != operationDigest(t, op) {
		t.Fatalf("read back: %v", err)
	}
	if err = VerifyInventory(got, inv); err != nil {
		t.Fatal(err)
	}
	got.Frozen = nil
	if VerifyInventory(got, inv) == nil {
		t.Fatal("accepted with ordinary inventory")
	}
}

func TestInventoryDigestBindsEveryField(t *testing.T) {
	_, inv := captured()
	base := inventoryDigest(t, inv)
	seen := map[artifact.Digest]string{base: "the unchanged inventory"}
	eachField(t, reflect.ValueOf(&inv).Elem(), "Inventory", func(path string) {
		d := inventoryDigest(t, inv)
		if other, dup := seen[d]; dup {
			t.Errorf("a change to %s gives the digest of %s", path, other)
		}
		seen[d] = "a change to " + path
	})
}

func TestOperationDigestBindsListsAndBoundaries(t *testing.T) {
	base, _ := captured()
	for name, change := range map[string]func(*Operation){
		"receipts in another order": func(op *Operation) { slices.Reverse(op.Request.Receipts) },
		"one receipt fewer":         func(op *Operation) { op.Request.Receipts = op.Request.Receipts[:1] },
		"no receipts":               func(op *Operation) { op.Request.Receipts = nil },
		"one receipt twice": func(op *Operation) {
			op.Request.Receipts = append(op.Request.Receipts, op.Request.Receipts[1])
		},
		"a byte moved between two names": func(op *Operation) {
			op.Request.Worker, op.Request.Team = "worker-1t", "eam-a"
		},
		"the two epochs swapped": func(op *Operation) {
			op.Epoch, op.Request.Admission.Epoch = op.Request.Admission.Epoch, op.Epoch
		},
		"the admission a second later": func(op *Operation) {
			op.Request.Admission.CreatedAt = signed.At(op.Request.Admission.CreatedAt.Add(time.Second))
		},
	} {
		op, _ := captured()
		change(&op)
		if operationDigest(t, op) == operationDigest(t, base) {
			t.Errorf("%s: the digest is unchanged", name)
		}
	}
}

func TestInventoryDigestBindsListOrder(t *testing.T) {
	_, inv := captured()
	inv.Checkouts = []domain.RunID{"session-1", "extra"}
	two := inventoryDigest(t, inv)
	inv.Checkouts = []domain.RunID{"extra", "session-1"}
	if inventoryDigest(t, inv) == two {
		t.Error("checkouts in another order have the same digest")
	}
	inv.Checkouts = []domain.RunID{"session-1extra"}
	if inventoryDigest(t, inv) == two {
		t.Error("two checkouts joined into one have the same digest")
	}
	inv.Checkouts = nil
	none := inventoryDigest(t, inv)
	inv.Checkouts = []domain.RunID{}
	if inventoryDigest(t, inv) != none {
		t.Error("an empty list and no list have two digests")
	}
}

func TestDigestsCompareTimesAsInstants(t *testing.T) {
	op, _ := captured()
	base := operationDigest(t, op)
	zone := time.FixedZone("", 5*3600)
	op.Request.Admission.CreatedAt.Time = op.Request.Admission.CreatedAt.In(zone)
	for i := range op.Request.Receipts {
		op.Request.Receipts[i].At = op.Request.Receipts[i].At.In(zone)
	}
	if operationDigest(t, op) != base {
		t.Error("the same instants in another location have another digest")
	}
}

func TestDigestsLeaveTheirArgumentAlone(t *testing.T) {
	op, inv := captured()
	wantOp, wantInv := captured()
	operationDigest(t, op)
	inventoryDigest(t, inv)
	if !reflect.DeepEqual(op, wantOp) || !reflect.DeepEqual(inv, wantInv) {
		t.Error("a digest changed what it was given")
	}
}

func TestDigestsUseTheirOwnDomains(t *testing.T) {
	domains := []string{operationDomain, inventoryDomain, confirmationDomain, nameDomain}
	for i, a := range domains {
		for _, b := range domains[i+1:] {
			if a == b {
				t.Errorf("domain %q is used twice", a)
			}
		}
	}
}

func TestDigestsRefuseWhatNamesNothing(t *testing.T) {
	for name, change := range map[string]func(*Operation){
		"no id":               func(op *Operation) { op.ID = "" },
		"no epoch":            func(op *Operation) { op.Epoch = 0 },
		"a negative epoch":    func(op *Operation) { op.Epoch = -1 },
		"no wake":             func(op *Operation) { op.Wake = 0 },
		"no inventory digest": func(op *Operation) { op.InventoryDigest = artifact.Digest{} },
		"nothing at all":      func(op *Operation) { *op = Operation{} },
	} {
		op, _ := captured()
		change(&op)
		if d, err := OperationDigest(op); err == nil || d != (artifact.Digest{}) {
			t.Errorf("%s: digest %x, error %v", name, d, err)
		}
	}
	if d, err := InventoryDigest(Inventory{}); err == nil || d != (artifact.Digest{}) {
		t.Errorf("an empty inventory: digest %x, error %v", d, err)
	}
}
