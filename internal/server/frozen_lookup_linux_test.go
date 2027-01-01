package server

import (
	"context"
	"encoding/hex"
	"io/fs"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/artifact"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/harness/native/binding"
	"github.com/cloudfield-ai/cloudfield/internal/hostcall"
	"github.com/cloudfield-ai/cloudfield/internal/store"
	"github.com/cloudfield-ai/cloudfield/internal/workercheck"
	"github.com/cloudfield-ai/cloudfield/internal/workerplacement"
	"github.com/cloudfield-ai/cloudfield/internal/workerrelease"
	"github.com/cloudfield-ai/cloudfield/wire/signed"
)

type frozenAnswer struct {
	got    []workerrelease.Operation
	answer workerrelease.Confirmation
}

func (f *frozenAnswer) LookupRelease(_ context.Context, op workerrelease.Operation) (workerrelease.Confirmation, error) {
	f.got = append(f.got, op)
	return f.answer, nil
}

func TestLookupFrozenResult(t *testing.T) {
	at := time.Unix(100, 0).UTC()
	current := workerplacement.Scope{Operator: "op", Cell: "cell", Team: "team", Controller: "controller", Epoch: 4}
	i := store.WorkerCaptureIntent{Team: current.Team, Controller: current.Controller, Worker: "source", Run: "run-a",
		Generation: 2, Wake: 5, Epoch: 3, CreateID: "create"}
	i.ID = timedReleaseID(i.Run, i.Generation, i.Wake)
	n := binding.Scope{Team: i.Team, Worker: i.Worker, Run: i.Run, Generation: i.Generation, Wake: i.Wake, ControllerRevision: i.Epoch,
		Attempt: 6, Adapter: "claude", NativeID: "conversation", Mode: "acp", Image: artifact.Digest{1}, Profile: artifact.Digest{2}, ACPHistory: artifact.Digest{3}}
	prior := workerplacement.Reservation{Operator: current.Operator, Worker: i.Worker, Revision: 4, Seq: 7, OrderRef: "order",
		Request: workerplacement.Request{Cell: current.Cell, Team: i.Team, Controller: i.Controller, Epoch: 2,
			Session: string(i.Run), Generation: i.Generation, Kind: "session", CreateID: i.CreateID, IssuedAt: signed.At(at)},
		Create: workerplacement.Call{State: hostcall.StatusDone}, Boot: workerplacement.Call{State: hostcall.StatusDone}, ImageDigest: hex.EncodeToString(n.Image[:])}
	tree := artifact.Receipt{Run: i.Run, Checkout: i.Run, Generation: i.Generation, Wake: i.Wake, Kind: "tree", At: at, Manifest: artifact.Digest{4}}
	carry := tree
	carry.Kind, carry.Manifest = "carry", artifact.Digest{5}
	p := artifact.Point{Capture: artifact.Capture{Run: i.Run, Generation: i.Generation, Wake: i.Wake, At: at.Add(-time.Second)},
		Manifest: artifact.Digest{6}, Disk: artifact.Digest{7}, Size: 12}
	proof := store.FrozenWorker{Intent: i, Point: p, Tree: tree, Carry: carry, Native: binding.Ref{Scope: n, Pin: artifact.Digest{8}}, PauseID: "pause"}
	state := artifact.Receipt{Kind: "state", Run: i.Run, Generation: i.Generation, Wake: i.Wake, At: p.At, Manifest: p.Manifest, Disk: p.Disk, Size: p.Size}
	op := workerrelease.Operation{ID: i.ID, Epoch: i.Epoch, Wake: i.Wake, Request: workerrelease.Request{
		Team: i.Team, Controller: i.Controller, Worker: i.Worker, Run: i.Run, Generation: i.Generation, CreateID: i.CreateID,
		Admission: workercheck.Admission{Under: workercheck.UnderOrder, GrantID: prior.OrderRef, CreateID: i.CreateID,
			Epoch: prior.Request.Epoch, Seq: prior.Seq, CreatedAt: signed.At(at)}, Receipts: []artifact.Receipt{state, tree, carry}}}
	inv := workerrelease.Inventory{Worker: i.Worker, Booted: true, Stopped: true, Wake: i.Wake, Disk: p.Disk, Checkouts: []domain.RunID{i.Run}}
	var err error
	if op.InventoryDigest, err = op.BindInventory(inv); err != nil {
		t.Fatal(err)
	}
	digest, err := workerrelease.OperationDigest(op)
	if err != nil {
		t.Fatal(err)
	}
	original := current
	original.Epoch = i.Epoch
	admission := op.Request.Admission
	stopped := inv
	stopped.Stopped = false
	if _, err = FrozenOperation(original, prior, proof, admission, stopped); err == nil {
		t.Fatal("accepted a pause alone")
	}
	proposed, err := FrozenOperation(original, prior, proof, admission, inv)
	if err != nil {
		t.Fatal(err)
	}
	name, raw, err := workerrelease.OperationRecord(proposed)
	if err != nil {
		t.Fatal(err)
	}
	pending, err := workerrelease.Pending(i.ID, func(path string) ([]byte, error) {
		if path == name {
			return raw, nil
		}
		if strings.HasSuffix(path, ".confirmation") {
			return nil, fs.ErrNotExist
		}
		return nil, fs.ErrInvalid
	})
	if err != nil {
		t.Fatal(err)
	}
	if got, digestErr := workerrelease.OperationDigest(pending); digestErr != nil || got != digest {
		t.Fatal("changed pending operation")
	}
	op = pending
	want := workerrelease.Confirmation{ID: op.ID, OperationDigest: digest}
	link := &frozenAnswer{answer: want}
	lookup := func() error { return LookupFrozenResult(t.Context(), current, prior, proof, op, want, link) }
	if err = lookup(); err != nil || !reflect.DeepEqual(link.got, []workerrelease.Operation{op}) {
		t.Fatalf("lookup of original operation: %v, calls %d", err, len(link.got))
	}
	for _, change := range []func(){
		func() { link.answer.ID += "other" },
		func() { link.answer.OperationDigest[0]++ },
	} {
		link.answer = want
		change()
		if lookup() == nil {
			t.Fatal("accepted a different worker result")
		}
	}
	link.answer, link.got = want, nil
	for name, change := range map[string]func(){
		"same epoch":        func() { current.Epoch = i.Epoch },
		"team":              func() { current.Team, prior.Request.Team = "other", "other" },
		"controller":        func() { current.Controller, prior.Request.Controller = "other", "other" },
		"cell":              func() { current.Cell += "other" },
		"operator":          func() { current.Operator += "other" },
		"order":             func() { prior.Seq++ },
		"image":             func() { prior.ImageDigest = "" },
		"state":             func() { proof.Point.At = at },
		"tree":              func() { proof.Tree.Manifest[0]++ },
		"wake":              func() { proof.Intent.Wake++ },
		"history":           func() { proof.Native.Scope.ACPHistory = artifact.Digest{} },
		"pause":             func() { proof.PauseID = "" },
		"park":              func() { op.Frozen = &workerrelease.Frozen{Instance: "instance", Checkout: artifact.Digest{9}} },
		"order of receipts": func() { op.Request.Receipts = []artifact.Receipt{state, carry, tree} },
		"result":            func() { want.OperationDigest = artifact.Digest{} },
	} {
		c, r, f, o, expected := current, prior, proof, op, want
		change()
		if lookup() == nil || len(link.got) != 0 {
			t.Fatalf("looked up a different %s", name)
		}
		current, prior, proof, op, want = c, r, f, o, expected
	}
}
