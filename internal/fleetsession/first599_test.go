package fleetsession

import (
	"context"
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"

	"github.com/3xDevOps/cloudfield/internal/hostcall"
	"github.com/3xDevOps/cloudfield/internal/hostproto/hostpb"
	"github.com/3xDevOps/cloudfield/internal/workercheck"
	placementv1 "github.com/3xDevOps/cloudfield/wire/placement/v1"
	"github.com/3xDevOps/cloudfield/wire/signed"
)

// first599Trailer carries, in these tests alone, the admission the checks
// returned for a create's first use, on that create's own reply. No machine
// sets or reads it.
const first599Trailer = "cloudfield-test-first-admission-bin"

// first599Create is statementHost's create, which also returns the
// admission of the statement's first use: as the trailer of the reply and
// to its caller. Both are empty for a repeat, a refusal and a create the
// machine did not finish. The admission is what Residents.create set, from
// the checks' own answer inside the create: nothing is read back for it.
func first599Create(ctx context.Context, r *Residents, req *hostpb.CallRequest) (*hostpb.CallReply, workercheck.Admission, error) {
	statement, refusal := carriedStatement(ctx, req)
	if refusal != nil {
		return refusal, workercheck.Admission{}, nil
	}
	var first workercheck.Admission
	reply, err := r.create(ctx, statement, req, &first)
	if err != nil || first == (workercheck.Admission{}) {
		return reply, workercheck.Admission{}, err
	}
	encoded, err := json.Marshal(first)
	if err == nil {
		err = grpc.SetTrailer(ctx, metadata.Pairs(first599Trailer, string(encoded)))
	}
	if err != nil {
		return nil, workercheck.Admission{}, status.Error(codes.Internal, "the create's first admission could not be returned")
	}
	return reply, first, nil
}

// first599Host is statementHost with first599Create as its create.
type first599Host struct{ *Residents }

func (s first599Host) Call(ctx context.Context, req *hostpb.CallRequest) (*hostpb.CallReply, error) {
	if req.GetOp() != "create" {
		return s.Residents.Call(ctx, req)
	}
	reply, _, err := first599Create(ctx, s.Residents, req)
	return reply, err
}

// openFirst599 is the one admission a create's reply carried in trailer,
// where it is whole and is of the create createID under order: under that
// serve order's reference, epoch and seq, under no lease, and made at a
// time after the epoch's start. Its errors name no ID and no reference.
func openFirst599(trailer metadata.MD, order workercheck.DialTarget, createID string) (workercheck.Admission, error) {
	values := trailer.Get(first599Trailer)
	if len(values) != 1 {
		return workercheck.Admission{}, fmt.Errorf("the create's reply carried %d first admissions, and a first create carries one", len(values))
	}
	var a workercheck.Admission
	dec := json.NewDecoder(strings.NewReader(values[0]))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&a); err != nil {
		return workercheck.Admission{}, errors.New("the create's first admission does not read as one")
	}
	if err := dec.Decode(&struct{}{}); !errors.Is(err, io.EOF) {
		return workercheck.Admission{}, errors.New("the create's first admission is followed by something else")
	}
	switch {
	case a.Under != workercheck.UnderOrder || a.LeaseID != "":
		return workercheck.Admission{}, errors.New("the create's first admission is not under a serve order alone")
	case order.Ref == "" || a.GrantID != order.Ref:
		return workercheck.Admission{}, errors.New("the create's first admission is not under the reference of the order the create was stated under")
	case order.Epoch <= 0 || order.Seq <= 0 || a.Epoch != order.Epoch || a.Seq != order.Seq:
		return workercheck.Admission{}, fmt.Errorf("the create's first admission is at epoch %d, seq %d, and the order at epoch %d, seq %d", a.Epoch, a.Seq, order.Epoch, order.Seq)
	case createID == "" || a.CreateID != createID:
		return workercheck.Admission{}, errors.New("the create's first admission is of another create")
	case a.CreatedAt.Unix() <= 0:
		return workercheck.Admission{}, errors.New("the create's first admission has no time it was made at")
	}
	return a, nil
}

// sameAdmission is whether a and b are one admission: every member equal,
// the time as an instant.
func sameAdmission(a, b workercheck.Admission) bool {
	same := a.CreatedAt.Equal(b.CreatedAt.Time)
	b.CreatedAt = a.CreatedAt
	return same && a == b
}

// The admission the checks returned for a create comes back on that
// create's own reply, across the link the worker dialed, for the call that
// first used the statement and for no other: not for its repeat, a create
// that was refused, or any other call. What a later readback of the checks
// gives is the same admission.
func TestACreatesFirstAdmissionReturnsOnItsOwnReplyOnce(t *testing.T) {
	h := newCreateHouse(t)
	p := newPeer(t, firstOfA)
	h.assigned(p, teamA, 2)
	signer, err := ssh.NewSignerFromKey(workerKey)
	if err != nil {
		t.Fatal(err)
	}
	w, err := h.wiredServing(signer, h.now, teamA, h.certificate(h.identity, teamA, 3, firstOfA), nil, first599Host{h.service})
	if err != nil {
		t.Fatalf("the worker's connection: %v", err)
	}
	calls := p.linked()
	order := target(t, h.s, teamA)
	ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
	defer cancel()

	statement := h.stated(firstOfA, teamA, "run-8", 1, 1, func(st *placementv1.Statement) { st.Seq = 2 })
	stated, err := placementv1.OpenStatement(statement, firstOfA.Public().(ed25519.PublicKey))
	if err != nil {
		t.Fatal(err)
	}
	call := func(callCtx context.Context, req *hostpb.CallRequest) (*hostpb.CallReply, metadata.MD) {
		t.Helper()
		var trailer metadata.MD
		reply, callErr := calls.Call(callCtx, req, grpc.Trailer(&trailer))
		if callErr != nil {
			t.Fatalf("%s of %s: %v", req.GetOp(), req.GetRunId(), callErr)
		}
		return reply, trailer
	}
	none := func(what string, trailer metadata.MD) {
		t.Helper()
		if got := trailer.Get(first599Trailer); len(got) != 0 {
			t.Errorf("%s carried %d first admissions", what, len(got))
		}
		if _, openErr := openFirst599(trailer, order, stated.CreateID); openErr == nil {
			t.Errorf("%s was read as a first create", what)
		}
	}

	reply, trailer := call(ctx, asks("run-8", 1))
	if reply.GetStatus() != hostcall.StatusRefused {
		t.Fatalf("a create with no statement: %v", reply)
	}
	none("a create with no statement", trailer)
	reply, trailer = call(stating(ctx, h.stated(onlyOfB, teamB, "run-9", 1, 2, nil)), asks("run-9", 1))
	if reply.GetStatus() != hostcall.StatusRefused {
		t.Fatalf("a create under another team's statement: %v", reply)
	}
	none("a create under another team's statement", trailer)

	reply, trailer = call(stating(ctx, statement), asks("run-8", 1))
	if reply.GetStatus() != hostcall.StatusDone || reply.GetRepeat() {
		t.Fatalf("the create: %v", reply)
	}
	first, err := openFirst599(trailer, order, stated.CreateID)
	if err != nil {
		t.Fatalf("the first create's reply: %v", err)
	}
	admitted, err := h.s.worker.Admitted(w.link, "run-8", 1)
	if err != nil || !sameAdmission(admitted, first) {
		t.Errorf("the checks hold %+v for the create, %v; its reply carried %+v", admitted, err, first)
	}
	if _, err = openFirst599(trailer, order, "another-create"); err == nil {
		t.Error("the first admission was read as another create's")
	}

	reply, trailer = call(stating(ctx, statement), asks("run-8", 1))
	if reply.GetStatus() != hostcall.StatusDone || !reply.GetRepeat() {
		t.Errorf("the create asked again: %v", reply)
	}
	none("the create asked again", trailer)
	reply, trailer = call(ctx, &hostpb.CallRequest{OpId: "op-boot", RunId: "run-8", Generation: 1, Seq: 3, Op: "boot"})
	if reply.GetStatus() != hostcall.StatusDone {
		t.Errorf("the boot: %v", reply)
	}
	none("the boot", trailer)
}

// A create's reply is read as its first admission only where it carries
// exactly one, whole, for that create under that order.
func TestFirst599RefusesWhatIsNotTheCreatesOneAdmission(t *testing.T) {
	order := workercheck.DialTarget{Epoch: 3, Seq: 2, Ref: "order-reference"}
	whole := workercheck.Admission{
		Under: workercheck.UnderOrder, GrantID: order.Ref, Epoch: 3, Seq: 2, CreateID: "create-1",
		CreatedAt: signed.At(time.Unix(1_800_000_000, 0)),
	}
	carried := func(values ...string) metadata.MD {
		md := metadata.MD{}
		md.Append(first599Trailer, values...)
		return md
	}
	encoded := func(change func(*workercheck.Admission)) string {
		t.Helper()
		a := whole
		if change != nil {
			change(&a)
		}
		b, err := json.Marshal(a)
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	got, err := openFirst599(carried(encoded(nil)), order, "create-1")
	if err != nil || !sameAdmission(got, whole) {
		t.Fatalf("a whole admission: %+v, %v", got, err)
	}
	if _, err = openFirst599(carried(encoded(nil)), workercheck.DialTarget{Epoch: 3, Seq: 2}, "create-1"); err == nil {
		t.Error("an admission was taken under an order with no reference")
	}
	if _, err = openFirst599(carried(encoded(func(a *workercheck.Admission) { a.CreateID = "" })), order, ""); err == nil {
		t.Error("an admission was taken for a create with no ID")
	}
	for name, trailer := range map[string]metadata.MD{
		"no admission":       {},
		"two admissions":     carried(encoded(nil), encoded(nil)),
		"no JSON":            carried("admitted"),
		"an unknown member":  carried(`{"under":"` + workercheck.UnderOrder + `","grant_id":"order-reference","epoch":3,"seq":2,"create_id":"create-1","created_at":"2027-01-15T08:00:00Z","worker":"w"}`),
		"a second document":  carried(encoded(nil) + encoded(nil)),
		"a lease beside it":  carried(encoded(func(a *workercheck.Admission) { a.LeaseID = "lease-1" })),
		"a lease":            carried(encoded(func(a *workercheck.Admission) { a.Under, a.GrantID, a.LeaseID = placementv1.UnderLease, "", order.Ref })),
		"a grant":            carried(encoded(func(a *workercheck.Admission) { a.Under = string(signed.PlacementGrant) })),
		"another reference":  carried(encoded(func(a *workercheck.Admission) { a.GrantID = "another-reference" })),
		"no reference":       carried(encoded(func(a *workercheck.Admission) { a.GrantID = "" })),
		"another epoch":      carried(encoded(func(a *workercheck.Admission) { a.Epoch = 4 })),
		"another seq":        carried(encoded(func(a *workercheck.Admission) { a.Seq = 1 })),
		"another create":     carried(encoded(func(a *workercheck.Admission) { a.CreateID = "create-2" })),
		"no create":          carried(encoded(func(a *workercheck.Admission) { a.CreateID = "" })),
		"no time":            carried(encoded(func(a *workercheck.Admission) { a.CreatedAt = signed.Time{} })),
		"the Unix zero time": carried(encoded(func(a *workercheck.Admission) { a.CreatedAt = signed.At(time.Unix(0, 0)) })),
		"a time before that": carried(encoded(func(a *workercheck.Admission) { a.CreatedAt = signed.At(time.Unix(-5, 0)) })),
	} {
		if a, openErr := openFirst599(trailer, order, "create-1"); openErr == nil {
			t.Errorf("%s was taken as the create's first admission: %+v", name, a)
		}
	}
}
