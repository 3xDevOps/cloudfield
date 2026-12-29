package workercheck

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/workercheck/checktest"
	placementv1 "github.com/cloudfield-ai/cloudfield/wire/placement/v1"
	"github.com/cloudfield-ai/cloudfield/wire/signed"
)

// The shared placement vectors are of one team at epoch 7 on cell c1,
// signed with keys made from the seeds 1 (placement) and 2 (controller).
const (
	vectorTeam   = "tabcdefghijkl"
	vectorCreate = "fedcba9876543210"

	// vectorOrder assigns the vectors' team to w1 at seq 4, signed with the
	// key of seed 3. vectorOrderRef is the SHA-256 of those bytes.
	vectorOrder    = "eyJ2ZXJzaW9uIjoxLCJvcGVyYXRvciI6Im8iLCJjZWxsX2lkIjoiYzEiLCJ3b3JrZXJfaWQiOiJ3MSIsInRlYW1faWQiOiJ0YWJjZGVmZ2hpamtsIiwiZXBvY2giOjcsImFjdGlvbiI6ImFzc2lnbiIsImFkZHJlc3MiOiJjb250cm9sbGVyLmV4YW1wbGUudGVzdDo0NDMiLCJzZXEiOjQsImlzc3VlZF9hdCI6IjIwMjctMDEtMTVUMDg6MDA6MDBaIn0.ywO4mIAp_v8kFECrY0rBVO53bzEFLOXQhlE5RNJ4JVmDA3vQkry3npPkjNlqoLxJVPpuysUfO5CPhe-aGkkaBg"
	vectorOrderRef = "d9bdff666c4be3d285486a9cfdbc8914cadc85bfdfed81c61b703f6d76e4e6b0"
)

// vectorNow is the worker's clock at each first create, and vectorLater at
// each repeat.
var (
	vectorNow   = time.Date(2027, 1, 15, 8, 0, 10, 300_000_000, time.UTC)
	vectorLater = vectorNow.Add(20 * time.Second)
)

func seeded(seed byte) ed25519.PrivateKey {
	return ed25519.NewKeyFromSeed(bytes.Repeat([]byte{seed}, ed25519.SeedSize))
}

type vector struct {
	Envelope string `json:"envelope"`
	SHA256   string `json:"sha256"`
}

func vectors(t *testing.T) map[string]vector {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("..", "..", "wire", "placement", "v1", "testdata", "lease.json"))
	if err != nil {
		t.Fatal(err)
	}
	var v map[string]vector
	if err = json.Unmarshal(b, &v); err != nil {
		t.Fatal(err)
	}
	for name, one := range v {
		if got := Reference(one.Envelope); got != one.SHA256 {
			t.Fatalf("Reference of vector %s = %s, the vector says %s", name, got, one.SHA256)
		}
	}
	return v
}

// vectorWorld is one worker of the vectors' cell with a journal on disk.
type vectorWorld struct {
	t      *testing.T
	store  FileStore
	worker string
	team   string
	// at is the worker's clock when made's statements are issued.
	at time.Time
	// rotated also signs leases and orders, beside the vectors' keys.
	rotated ed25519.PrivateKey
}

func newVectorWorld(t *testing.T, worker string) vectorWorld {
	return vectorWorld{t: t, store: FileStore{Path: filepath.Join(t.TempDir(), "worker.json")}, worker: worker, team: vectorTeam, at: vectorNow, rotated: seeded(9)}
}

func public(keys ...ed25519.PrivateKey) []ed25519.PublicKey {
	var out []ed25519.PublicKey
	for _, k := range keys {
		out = append(out, k.Public().(ed25519.PublicKey))
	}
	return out
}

// open is the worker as it starts on its journal.
func (v vectorWorld) open() *Worker {
	v.t.Helper()
	w, err := New(Config{
		Operator: "o", Cell: "c1", Worker: v.worker, Store: v.store, Enforcer: noMachine{}, StatementCreates: true,
		Identity:  func(time.Time) []ed25519.PublicKey { return public(seeded(3)) },
		Placement: func(time.Time) []ed25519.PublicKey { return public(seeded(1), v.rotated) },
	})
	if err != nil {
		v.t.Fatal(err)
	}
	return w
}

func (v vectorWorld) link(w *Worker) *Link {
	v.t.Helper()
	host := seeded(2).Public().(ed25519.PublicKey)
	cert := checktest.Sign(seeded(3), signed.TeamCertificate, TeamCertificate{
		Version: 1, Operator: "o", CellID: "c1", TeamID: v.team, Epoch: 7, PublicKey: placementv1.ControllerName(host),
		IssuedAt: signed.At(vectorNow.Add(-time.Minute)), NotAfter: signed.At(vectorNow.Add(time.Hour)),
	})
	l, _, err := w.OpenLink(cert, host, vectorNow)
	if err != nil {
		v.t.Fatal(err)
	}
	return l
}

func (v vectorWorld) apply(w *Worker, envelope string) error {
	return w.ApplyAssignment(context.Background(), "o", "c1", string(signed.ServeOrder), envelope, public(seeded(3), v.rotated), vectorNow)
}

// order is a serve order assigning the vectors' team to this worker.
func (v vectorWorld) order(key ed25519.PrivateKey, seq int64) string {
	return checktest.Sign(key, signed.ServeOrder, ServeOrder{
		Version: 1, Operator: "o", CellID: "c1", WorkerID: v.worker, TeamID: v.team, Epoch: 7,
		Action: ActionAssign, Address: "controller.example.test:443", Seq: seq, IssuedAt: signed.At(vectorNow.Add(-10 * time.Second)),
	})
}

// serve assigns the team: with the fixed order on w1, where it is for.
func (v vectorWorld) serve(w *Worker) {
	v.t.Helper()
	envelope := vectorOrder
	if v.worker != "w1" || v.team != vectorTeam {
		envelope = v.order(seeded(3), 4)
	}
	if err := v.apply(w, envelope); err != nil {
		v.t.Fatal(err)
	}
}

func (v vectorWorld) lease(key ed25519.PrivateKey, class string, seq int64, workers ...placementv1.LeaseWorker) string {
	v.t.Helper()
	doc, err := placementv1.SignLease(key, placementv1.Lease{
		Version: 1, Cell: "c1", Team: v.team, Epoch: 7, Class: class, Workers: workers, Seq: seq,
		IssuedAt: signed.At(vectorNow.Add(-10 * time.Second)), NotAfter: signed.At(vectorNow.Add(time.Hour)),
	})
	if err != nil {
		v.t.Fatal(err)
	}
	return doc
}

// made is a create statement of the team's controller. Its create id is
// its own: n tells one from another.
func (v vectorWorld) made(under string, seq int64, r Request, generation int64, n int) (doc, id string) {
	v.t.Helper()
	id = fmt.Sprintf("create%010d", n)
	doc, err := placementv1.SignStatement(seeded(2), placementv1.Statement{
		Version: 1, Cell: "c1", Worker: v.worker, Team: v.team, Epoch: 7, Under: under, Seq: seq,
		Session: r.Session, Kind: r.Kind, Class: r.Class, Generation: generation, Shape: r.Shape, EndBy: signed.At(r.EndsAt),
		CreateID: id, IssuedAt: signed.At(v.at.Add(-10 * time.Second)), CreateBy: signed.At(v.at.Add(50 * time.Second)),
	})
	if err != nil {
		v.t.Fatal(err)
	}
	return doc, id
}

func vectorAsk(session, class string) Request {
	return Request{Session: session, Kind: "session", Class: class, Shape: Shape{CPUMillis: 2000, MemoryBytes: 1 << 30}, EndsAt: time.Date(2027, 1, 15, 8, 30, 0, 0, time.UTC)}
}

func wantAdmission(t *testing.T, what string, got Admission, err error, want Admission) {
	t.Helper()
	if err != nil {
		t.Fatalf("%s: %v", what, err)
	}
	if want.CreatedAt.IsZero() {
		want.CreatedAt = signed.Time{Time: time.Date(2027, 1, 15, 8, 0, 10, 0, time.UTC)}
	}
	if got != want {
		t.Fatalf("%s: admitted under %+v, want %+v", what, got, want)
	}
}

func wantRefusal(t *testing.T, what string, err, want error) {
	t.Helper()
	if !errors.Is(err, want) {
		t.Fatalf("%s: got %v, want %v", what, err, want)
	}
}

func TestLeaseVectorsAdmitToEachWorkersOwnEntry(t *testing.T) {
	for _, c := range []struct {
		vector, worker string
		seq, cap       int64
	}{
		{"lease", "w1", 12, 3}, {"lease", "w2", 12, 5},
		{"lease_one_cap", "w1", 13, 4}, {"lease_one_cap", "w2", 13, 4}, {"lease_one_cap", "w3", 13, 4},
	} {
		t.Run(c.vector+"/"+c.worker, func(t *testing.T) {
			lease := vectors(t)[c.vector]
			v := newVectorWorld(t, c.worker)
			w := v.open()
			v.serve(w)
			l := v.link(w)
			create := func(w *Worker, l *Link, n int) (Created, string, error) {
				r := vectorAsk(fmt.Sprintf("r%d", n), "standard")
				made, id := v.made(UnderLease, c.seq, r, 1, n)
				got, err := w.CreateUnderLease(l, lease.Envelope, made, r, vectorNow)
				return got, id, err
			}
			for n := 1; n <= int(c.cap); n++ {
				got, id, err := create(w, l, n)
				wantAdmission(t, fmt.Sprintf("create %d of %d", n, c.cap), got.Admission, err,
					Admission{Under: UnderLease, LeaseID: lease.SHA256, Epoch: 7, Seq: c.seq, CreateID: id})
			}
			_, _, err := create(w, l, int(c.cap)+1)
			wantRefusal(t, "one more than this machine's entry", err, ErrLeaseFull)

			w = v.open()
			l = v.link(w)
			_, _, err = create(w, l, int(c.cap)+2)
			wantRefusal(t, "one more after a restart", err, ErrLeaseFull)
			own, err := w.List(l)
			if err != nil || int64(len(own)) != c.cap {
				t.Fatalf("after a restart the journal has %d (%v), want %d", len(own), err, c.cap)
			}
			for _, r := range own {
				if r.Admission.LeaseID != lease.SHA256 || r.Admission.GrantID != "" {
					t.Fatalf("%s is stored under %+v", r.Session, r.Admission)
				}
			}
		})
	}
}

func TestServeOrderVectorIsWhatItsCreatesAreAdmittedUnder(t *testing.T) {
	if got := Reference(vectorOrder); got != vectorOrderRef {
		t.Fatalf("Reference of the order = %s", got)
	}
	vec := vectors(t)["statement_under_order"]
	v := newVectorWorld(t, "w1")
	w := v.open()
	v.serve(w)
	l := v.link(w)
	first := Admission{Under: UnderOrder, GrantID: vectorOrderRef, Epoch: 7, Seq: 4, CreateID: vectorCreate}
	r := vectorAsk("s1", "standard")

	got, err := w.CreateUnderOrder(l, vec.Envelope, r, vectorNow)
	wantAdmission(t, "the vector statement", got.Admission, err, first)
	if got.Repeat {
		t.Fatal("the first use is no repeat")
	}

	// The same order from a newer signing key is the order held: the
	// reference of the bytes first verified stays.
	sameOrder := v.order(v.rotated, 4)
	if Reference(sameOrder) == vectorOrderRef {
		t.Fatal("the redelivery under another key has the same bytes: it shows nothing")
	}
	if err = v.apply(w, sameOrder); err != nil {
		t.Fatalf("the held order again, signed anew: %v", err)
	}
	r2 := vectorAsk("s2", "standard")
	made, id := v.made(UnderOrder, 4, r2, 1, 2)
	got, err = w.CreateUnderOrder(l, made, r2, vectorNow)
	wantAdmission(t, "a second create under the same order", got.Admission, err,
		Admission{Under: UnderOrder, GrantID: vectorOrderRef, Epoch: 7, Seq: 4, CreateID: id})

	w = v.open()
	l = v.link(w)
	got, err = w.CreateUnderOrder(l, vec.Envelope, r, vectorLater)
	wantAdmission(t, "the vector statement again after a restart", got.Admission, err, first)
	if !got.Repeat {
		t.Fatal("the second use is a repeat")
	}

	// A new order, from the newer key, takes the held one's place.
	next := v.order(v.rotated, 5)
	if err = v.apply(w, next); err != nil {
		t.Fatal(err)
	}
	r3 := vectorAsk("s3", "standard")
	stale, _ := v.made(UnderOrder, 4, r3, 1, 3)
	_, err = w.CreateUnderOrder(l, stale, r3, vectorNow)
	wantRefusal(t, "a new create under the replaced order", err, ErrStale)
	made, id = v.made(UnderOrder, 5, r, 4, 4)
	got, err = w.CreateUnderOrder(l, made, r, vectorNow)
	second := Admission{Under: UnderOrder, GrantID: Reference(next), Epoch: 7, Seq: 5, CreateID: id}
	wantAdmission(t, "the next generation under the new order", got.Admission, err, second)

	w = v.open()
	l = v.link(w)
	got, err = w.CreateUnderOrder(l, vec.Envelope, r, vectorLater)
	wantAdmission(t, "the first create again once its order and generation were replaced", got.Admission, err, first)
	if !got.Repeat {
		t.Fatal("a repeat started something")
	}
	old, err := w.Admitted(l, "s1", 3)
	wantAdmission(t, "the replaced generation", old, err, first)
	now, err := w.Admitted(l, "s1", 4)
	wantAdmission(t, "the standing generation", now, err, second)
}

func TestGrantKeepsItsOwnID(t *testing.T) {
	v := newVectorWorld(t, "w1")
	w := v.open()
	v.serve(w)
	l := v.link(w)
	r := vectorAsk("s1", "standard")
	grant, err := placementv1.Sign(seeded(1), placementv1.Grant{
		Version: 1, Cell: "c1", Worker: "w1", Team: vectorTeam, Controller: l.Controller, Epoch: 7, Session: "s1", Kind: "session", Class: "standard",
		Generation: 1, Shape: r.Shape, EndBy: signed.At(r.EndsAt),
		GrantID: "grant00000000001", IssuedAt: signed.At(vectorNow), CreateBy: signed.At(vectorNow.Add(time.Minute)),
	})
	if err != nil {
		t.Fatal(err)
	}
	want := Admission{Under: string(signed.PlacementGrant), GrantID: "grant00000000001", Epoch: 7}
	got, err := w.Create(l, grant, r, vectorNow)
	wantAdmission(t, "a create with a grant", got.Admission, err, want)

	w = v.open()
	l = v.link(w)
	stored, err := w.Admitted(l, "s1", 1)
	wantAdmission(t, "after a restart", stored, err, want)
	got, err = w.Create(l, grant, r, vectorLater)
	wantAdmission(t, "the grant again", got.Admission, err, want)
	if !got.Repeat {
		t.Fatal("the second use is a repeat")
	}
}

func TestLeaseReplayReissueAndConflict(t *testing.T) {
	vecs := vectors(t)
	lease, one, statement := vecs["lease"], vecs["lease_one_cap"], vecs["statement_under_lease"]
	v := newVectorWorld(t, "w1")
	w := v.open()
	v.serve(w)
	l := v.link(w)
	r := vectorAsk("s1", "standard")
	first := Admission{Under: UnderLease, LeaseID: lease.SHA256, Epoch: 7, Seq: 12, CreateID: vectorCreate}

	got, err := w.CreateUnderLease(l, lease.Envelope, statement.Envelope, r, vectorNow)
	wantAdmission(t, "the vector statement under the vector lease", got.Admission, err, first)

	w = v.open()
	l = v.link(w)
	got, err = w.CreateUnderLease(l, lease.Envelope, statement.Envelope, r, vectorLater)
	wantAdmission(t, "the same again after a restart", got.Admission, err, first)
	if !got.Repeat {
		t.Fatal("the second use is a repeat")
	}
	smaller := r
	smaller.Shape.CPUMillis = 1000
	_, err = w.CreateUnderLease(l, lease.Envelope, statement.Envelope, smaller, vectorNow)
	wantRefusal(t, "the same statement with another request", err, ErrGrantUsed)

	// Other bytes at the held seq are a conflict, whoever signed them.
	r2 := vectorAsk("s2", "standard")
	made, id := v.made(UnderLease, 12, r2, 1, 2)
	pairs := []placementv1.LeaseWorker{{Worker: "w1", Residents: 3}, {Worker: "w2", Residents: 5}}
	for name, other := range map[string]string{
		"with more for this machine": v.lease(seeded(1), "standard", 12, placementv1.LeaseWorker{Worker: "w1", Residents: 9}, pairs[1]),
		"signed by a newer key":      v.lease(v.rotated, "standard", 12, pairs...),
	} {
		_, err = w.CreateUnderLease(l, other, made, r2, vectorNow)
		wantRefusal(t, "a lease at the held seq "+name, err, ErrConflict)
	}
	got, err = w.CreateUnderLease(l, lease.Envelope, made, r2, vectorNow)
	wantAdmission(t, "another create under the held lease", got.Admission, err,
		Admission{Under: UnderLease, LeaseID: lease.SHA256, Epoch: 7, Seq: 12, CreateID: id})

	// A later lease takes its place, and one from a newer key after it.
	r3 := vectorAsk("s3", "standard")
	made, id = v.made(UnderLease, 13, r3, 1, 3)
	got, err = w.CreateUnderLease(l, one.Envelope, made, r3, vectorNow)
	wantAdmission(t, "a create under the later vector lease", got.Admission, err,
		Admission{Under: UnderLease, LeaseID: one.SHA256, Epoch: 7, Seq: 13, CreateID: id})
	r4 := vectorAsk("s4", "standard")
	stale, _ := v.made(UnderLease, 12, r4, 1, 4)
	_, err = w.CreateUnderLease(l, lease.Envelope, stale, r4, vectorNow)
	wantRefusal(t, "a new create under the replaced lease", err, ErrStale)
	reissued := v.lease(v.rotated, "standard", 14, pairs[0], pairs[1], placementv1.LeaseWorker{Worker: "w3", Residents: 4})
	made, id = v.made(UnderLease, 14, r4, 1, 5)
	got, err = w.CreateUnderLease(l, reissued, made, r4, vectorNow)
	wantRefusal(t, "a fourth resident where the reissued lease gives this machine three", err, ErrLeaseFull)
	if err = w.Destroy(l, "s3", 1); err != nil {
		t.Fatal(err)
	}
	got, err = w.CreateUnderLease(l, reissued, made, r4, vectorNow)
	wantAdmission(t, "a create under the lease from the newer key", got.Admission, err,
		Admission{Under: UnderLease, LeaseID: Reference(reissued), Epoch: 7, Seq: 14, CreateID: id})

	w = v.open()
	l = v.link(w)
	got, err = w.CreateUnderLease(l, lease.Envelope, statement.Envelope, r, vectorLater)
	wantAdmission(t, "the first create again after two later leases", got.Admission, err, first)
	if !got.Repeat {
		t.Fatal("a repeat started something")
	}
	for session, want := range map[string]string{"s1": lease.SHA256, "s2": lease.SHA256, "s3": one.SHA256, "s4": Reference(reissued)} {
		generation := int64(1)
		if session == "s1" {
			generation = 3
		}
		a, err := w.Admitted(l, session, generation)
		if err != nil || a.LeaseID != want {
			t.Fatalf("%s is stored under lease %s (%v), want %s", session, a.LeaseID, err, want)
		}
	}
}

func TestOneLeaseSeqAcrossClasses(t *testing.T) {
	vecs := vectors(t)
	lease, statement := vecs["lease"], vecs["statement_under_lease"]
	v := newVectorWorld(t, "w1")
	w := v.open()
	v.serve(w)
	l := v.link(w)
	r := vectorAsk("s1", "standard")
	_, err := w.CreateUnderLease(l, lease.Envelope, statement.Envelope, r, vectorNow)
	if err != nil {
		t.Fatal(err)
	}
	large := v.lease(seeded(1), "large", 14, placementv1.LeaseWorker{Worker: "w1", Residents: 1}, placementv1.LeaseWorker{Worker: "w2", Residents: 1})
	b1 := vectorAsk("b1", "large")
	made, id := v.made(UnderLease, 14, b1, 1, 2)
	got, err := w.CreateUnderLease(l, large, made, b1, vectorNow)
	wantAdmission(t, "a create of the other class under its later lease", got.Admission, err,
		Admission{Under: UnderLease, LeaseID: Reference(large), Epoch: 7, Seq: 14, CreateID: id})

	w = v.open()
	l = v.link(w)
	s2 := vectorAsk("s2", "standard")
	made, _ = v.made(UnderLease, 12, s2, 1, 3)
	_, err = w.CreateUnderLease(l, lease.Envelope, made, s2, vectorNow)
	wantRefusal(t, "a new create under the first class's older lease", err, ErrStale)
	made, _ = v.made(UnderLease, 14, s2, 1, 4)
	_, err = w.CreateUnderLease(l, large, made, s2, vectorNow)
	wantRefusal(t, "a create of one class under the other's lease", err, ErrGrant)
	b2 := vectorAsk("b2", "large")
	made, _ = v.made(UnderLease, 14, b2, 1, 5)
	_, err = w.CreateUnderLease(l, large, made, b2, vectorNow)
	wantRefusal(t, "a second of the class with one place", err, ErrLeaseFull)

	held, err := w.Admitted(l, "s1", 3)
	wantAdmission(t, "what the first class holds", held, err,
		Admission{Under: UnderLease, LeaseID: lease.SHA256, Epoch: 7, Seq: 12, CreateID: vectorCreate})
	got, err = w.CreateUnderLease(l, lease.Envelope, statement.Envelope, r, vectorLater)
	if err != nil || !got.Repeat || got.Admission != held {
		t.Fatalf("the first create again: %+v, %v", got, err)
	}

	later := v.lease(seeded(1), "standard", 15, placementv1.LeaseWorker{Worker: "w1", Residents: 2}, placementv1.LeaseWorker{Worker: "w2", Residents: 2})
	made, id = v.made(UnderLease, 15, s2, 1, 6)
	got, err = w.CreateUnderLease(l, later, made, s2, vectorNow)
	wantAdmission(t, "a create under the first class's next lease", got.Admission, err,
		Admission{Under: UnderLease, LeaseID: Reference(later), Epoch: 7, Seq: 15, CreateID: id})
	s3 := vectorAsk("s3", "standard")
	made, _ = v.made(UnderLease, 15, s3, 1, 7)
	_, err = w.CreateUnderLease(l, later, made, s3, vectorNow)
	wantRefusal(t, "a third where two are let, one held from before", err, ErrLeaseFull)
	made, _ = v.made(UnderLease, 14, b2, 1, 8)
	_, err = w.CreateUnderLease(l, large, made, b2, vectorNow)
	wantRefusal(t, "a new create under the other class's lease, now the older", err, ErrStale)
}

func TestEndedGenerationKeepsWhatItWasAdmittedUnder(t *testing.T) {
	vecs := vectors(t)
	lease, one, statement := vecs["lease"], vecs["lease_one_cap"], vecs["statement_under_lease"]
	v := newVectorWorld(t, "w1")
	w := v.open()
	v.serve(w)
	l := v.link(w)
	r := vectorAsk("s1", "standard")
	first := Admission{Under: UnderLease, LeaseID: lease.SHA256, Epoch: 7, Seq: 12, CreateID: vectorCreate}
	if _, err := w.CreateUnderLease(l, lease.Envelope, statement.Envelope, r, vectorNow); err != nil {
		t.Fatal(err)
	}
	for n := 2; n <= 4; n++ {
		other := vectorAsk(fmt.Sprintf("r%d", n), "standard")
		made, _ := v.made(UnderLease, 13, other, 1, n)
		if _, err := w.CreateUnderLease(l, one.Envelope, made, other, vectorNow); err != nil {
			t.Fatal(err)
		}
	}
	more := vectorAsk("r5", "standard")
	made, _ := v.made(UnderLease, 13, more, 1, 5)
	_, err := w.CreateUnderLease(l, one.Envelope, made, more, vectorNow)
	wantRefusal(t, "a fifth where this machine's entry is four", err, ErrLeaseFull)

	// The next generation of a session held takes no further place.
	made, id := v.made(UnderLease, 13, r, 4, 6)
	got, err := w.CreateUnderLease(l, one.Envelope, made, r, vectorNow)
	second := Admission{Under: UnderLease, LeaseID: one.SHA256, Epoch: 7, Seq: 13, CreateID: id}
	wantAdmission(t, "the next generation at the cap", got.Admission, err, second)
	again, _ := v.made(UnderLease, 13, r, 3, 7)
	_, err = w.CreateUnderLease(l, one.Envelope, again, r, vectorNow)
	wantRefusal(t, "a generation below the one that stands", err, ErrGrant)

	wantRefusal(t, "removing the replaced generation", w.Destroy(l, "s1", 3), ErrGeneration)
	if err = w.Destroy(l, "s1", 4); err != nil {
		t.Fatal(err)
	}

	w = v.open()
	l = v.link(w)
	old, err := w.Admitted(l, "s1", 3)
	wantAdmission(t, "the replaced generation after a restart", old, err, first)
	gone, err := w.Admitted(l, "s1", 4)
	wantAdmission(t, "the destroyed generation after a restart", gone, err, second)
	_, err = w.Admitted(l, "s1", 5)
	wantRefusal(t, "a generation never made", err, ErrNoSuchSession)
	wantRefusal(t, "settling a generation that stands", w.Settle(l, "r2", 1), ErrNoSuchSession)

	if err = w.Settle(l, "s1", 3); err != nil {
		t.Fatal(err)
	}
	_, err = w.Admitted(l, "s1", 3)
	wantRefusal(t, "a settled generation", err, ErrNoSuchSession)
	gone, err = w.Admitted(l, "s1", 4)
	wantAdmission(t, "the generation not yet settled", gone, err, second)
	wantRefusal(t, "settling it twice", w.Settle(l, "s1", 3), ErrNoSuchSession)
}

func TestJournalWithoutAReferenceIsNotFilledIn(t *testing.T) {
	vec := vectors(t)["statement_under_order"]
	v := newVectorWorld(t, "w1")
	w := v.open()
	v.serve(w)
	r := vectorAsk("s1", "standard")
	if _, err := w.CreateUnderOrder(v.link(w), vec.Envelope, r, vectorNow); err != nil {
		t.Fatal(err)
	}

	// The journal as a worker wrote it before it stored admissions.
	b, err := os.ReadFile(v.store.Path)
	if err != nil {
		t.Fatal(err)
	}
	var state map[string]json.RawMessage
	if err = json.Unmarshal(b, &state); err != nil {
		t.Fatal(err)
	}
	if _, ok := state["serve_refs"]; !ok {
		t.Fatal("the journal has no order reference to take out")
	}
	if _, ok := state["generations"]; !ok {
		t.Fatal("the journal has no generations to take out")
	}
	delete(state, "serve_refs")
	delete(state, "generations")
	var vms []map[string]json.RawMessage
	if err = json.Unmarshal(state["vms"], &vms); err != nil || len(vms) != 1 || vms[0]["admission"] == nil {
		t.Fatalf("the journal has no stored admission to take out: %v", err)
	}
	delete(vms[0], "admission")
	if state["vms"], err = json.Marshal(vms); err != nil {
		t.Fatal(err)
	}
	if b, err = json.Marshal(state); err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(v.store.Path, b, 0o600); err != nil {
		t.Fatal(err)
	}

	w = v.open()
	l := v.link(w)
	if err = v.apply(w, vectorOrder); err != nil {
		t.Fatalf("the held order again: %v", err)
	}
	_, err = w.Admitted(l, "s1", 3)
	wantRefusal(t, "a generation stored with no admission", err, ErrNoReference)
	r2 := vectorAsk("s2", "standard")
	made, _ := v.made(UnderOrder, 4, r2, 1, 2)
	_, err = w.CreateUnderOrder(l, made, r2, vectorNow)
	wantRefusal(t, "a new create under an order stored with no reference", err, ErrNoReference)

	next := v.order(seeded(3), 5)
	if err = v.apply(w, next); err != nil {
		t.Fatal(err)
	}
	made, _ = v.made(UnderOrder, 5, r, 3, 4)
	_, err = w.CreateUnderOrder(l, made, r, vectorNow)
	wantRefusal(t, "a new create at the generation that stands", err, ErrGrant)
	made, id := v.made(UnderOrder, 5, r2, 1, 3)
	got, err := w.CreateUnderOrder(l, made, r2, vectorNow)
	wantAdmission(t, "a create under the next order", got.Admission, err,
		Admission{Under: UnderOrder, GrantID: Reference(next), Epoch: 7, Seq: 5, CreateID: id})
	_, err = w.Admitted(l, "s1", 3)
	wantRefusal(t, "the earlier generation once a reference is held again", err, ErrNoReference)
}

func TestEndedGenerationDoesNotComeBack(t *testing.T) {
	for _, settled := range []bool{false, true} {
		t.Run(fmt.Sprintf("settled=%t", settled), func(t *testing.T) {
			v := newVectorWorld(t, "w1")
			w := v.open()
			v.serve(w)
			l := v.link(w)
			r := vectorAsk("s1", "standard")
			original, id := v.made(UnderOrder, 4, r, 3, 1)
			first := Admission{Under: UnderOrder, GrantID: vectorOrderRef, Epoch: 7, Seq: 4, CreateID: id}
			got, err := w.CreateUnderOrder(l, original, r, vectorNow)
			wantAdmission(t, "generation 3", got.Admission, err, first)
			last := vectorAsk("m", "standard")
			final, _ := v.made(UnderOrder, 4, last, math.MaxInt64, 2)
			if _, err = w.CreateUnderOrder(l, final, last, vectorNow); err != nil {
				t.Fatalf("the highest generation there is: %v", err)
			}
			for session, generation := range map[string]int64{"s1": 3, "m": math.MaxInt64} {
				if err = w.Destroy(l, session, generation); err != nil {
					t.Fatal(err)
				}
				if settled {
					if err = w.Settle(l, session, generation); err != nil {
						t.Fatal(err)
					}
				}
			}

			w = v.open()
			l = v.link(w)
			got, err = w.CreateUnderOrder(l, original, r, vectorLater)
			wantAdmission(t, "the same statement again", got.Admission, err, first)
			if !got.Repeat {
				t.Fatal("a repeat started something")
			}
			if got, err = w.CreateUnderOrder(l, final, last, vectorLater); err != nil || !got.Repeat {
				t.Fatalf("the highest generation again: %+v, %v", got, err)
			}
			for n, generation := range []int64{3, 2} {
				fresh, _ := v.made(UnderOrder, 4, r, generation, 3+n)
				_, err = w.CreateUnderOrder(l, fresh, r, vectorNow)
				wantRefusal(t, fmt.Sprintf("a new create at generation %d", generation), err, ErrGrant)
			}
			for n, generation := range []int64{math.MaxInt64, 1} {
				fresh, _ := v.made(UnderOrder, 4, last, generation, 5+n)
				_, err = w.CreateUnderOrder(l, fresh, last, vectorNow)
				wantRefusal(t, fmt.Sprintf("a new create after the highest generation, at %d", generation), err, ErrGrant)
			}
			under, _ := v.made(UnderLease, 12, r, 3, 7)
			_, err = w.CreateUnderLease(l, vectors(t)["lease"].Envelope, under, r, vectorNow)
			wantRefusal(t, "a new create at generation 3 under a lease", err, ErrGrant)
			if !settled {
				var kept Admission
				kept, err = w.Admitted(l, "s1", 3)
				wantAdmission(t, "the ended generation after the refusals", kept, err, first)
			}

			// The same session name of another team is another session.
			other := v
			other.team = "tmnopqrstuvwx"
			other.serve(w)
			lo := other.link(w)
			theirs, id := other.made(UnderOrder, 4, r, 3, 8)
			got, err = w.CreateUnderOrder(lo, theirs, r, vectorNow)
			wantAdmission(t, "another team's session of the same name at generation 3", got.Admission, err,
				Admission{Under: UnderOrder, GrantID: Reference(other.order(seeded(3), 4)), Epoch: 7, Seq: 4, CreateID: id})

			newer, id := v.made(UnderOrder, 4, r, 4, 9)
			got, err = w.CreateUnderOrder(l, newer, r, vectorNow)
			wantAdmission(t, "the next generation", got.Admission, err,
				Admission{Under: UnderOrder, GrantID: vectorOrderRef, Epoch: 7, Seq: 4, CreateID: id})
		})
	}
}

func TestGenerationFloorOutlivesTheJournalEntry(t *testing.T) {
	for _, settled := range []bool{false, true} {
		t.Run(fmt.Sprintf("settled=%t", settled), func(t *testing.T) {
			v := newVectorWorld(t, "w1")
			w := v.open()
			v.serve(w)
			l := v.link(w)
			r := vectorAsk("s1", "standard")
			made, _ := v.made(UnderOrder, 4, r, 3, 1)
			if _, err := w.CreateUnderOrder(l, made, r, vectorNow); err != nil {
				t.Fatal(err)
			}
			if err := w.Destroy(l, "s1", 3); err != nil {
				t.Fatal(err)
			}
			if settled {
				if err := w.Settle(l, "s1", 3); err != nil {
					t.Fatal(err)
				}
			}

			// A create once the first statement's time is over takes
			// its entry out of the journal.
			v.at = vectorNow.Add(3 * time.Minute)
			r2 := vectorAsk("s2", "standard")
			made, kept := v.made(UnderOrder, 4, r2, 1, 2)
			if _, err := w.CreateUnderOrder(l, made, r2, v.at); err != nil {
				t.Fatal(err)
			}
			state, err := v.store.Load()
			if err != nil {
				t.Fatal(err)
			}
			if _, ok := state.Grants[vectorTeam+"/"+kept]; !ok || len(state.Grants) != 1 {
				t.Fatalf("the journal has %d entries, want only %s", len(state.Grants), kept)
			}

			w = v.open()
			l = v.link(w)
			made, _ = v.made(UnderOrder, 4, r, 3, 3)
			_, err = w.CreateUnderOrder(l, made, r, v.at)
			wantRefusal(t, "a new create at the ended generation", err, ErrGrant)
			made, _ = v.made(UnderOrder, 4, r, 4, 4)
			if _, err = w.CreateUnderOrder(l, made, r, v.at); err != nil {
				t.Fatalf("the next generation: %v", err)
			}
		})
	}
}

// The highest lease a team showed at an epoch is held through the team's
// removal and its next assignment at that epoch, and through a restart.
func TestLeaseSeqOutlastsARemovalAtTheSameEpoch(t *testing.T) {
	vecs := vectors(t)
	lease, one := vecs["lease"], vecs["lease_one_cap"]
	for _, restart := range []bool{false, true} {
		t.Run(fmt.Sprintf("restart=%t", restart), func(t *testing.T) {
			v := newVectorWorld(t, "w1")
			w := v.open()
			v.serve(w)
			l := v.link(w)
			r := vectorAsk("s1", "standard")
			made, _ := v.made(UnderLease, 13, r, 1, 1)
			if _, err := w.CreateUnderLease(l, one.Envelope, made, r, vectorNow); err != nil {
				t.Fatal(err)
			}
			if err := w.Destroy(l, "s1", 1); err != nil {
				t.Fatal(err)
			}

			issued := signed.At(vectorNow.Add(-10 * time.Second))
			withdrawal := checktest.Sign(seeded(3), signed.ServeOrder, ServeOrder{
				Version: 1, Operator: "o", CellID: "c1", WorkerID: "w1", TeamID: vectorTeam, Epoch: 7, Action: ActionWithdraw, Seq: 5, IssuedAt: issued,
			})
			if err := v.apply(w, withdrawal); err != nil {
				t.Fatal(err)
			}
			removal := checktest.Sign(seeded(1), signed.MachineOrder, RemoveTeamOrder{
				Version: 1, Operator: "o", CellID: "c1", WorkerID: "w1", OrderID: "remove-1", Action: ActionRemoveTeam, TeamID: vectorTeam, Epoch: 7,
				WithdrawalSeq: 5, IssuedAt: issued, NotAfter: signed.At(vectorNow.Add(time.Hour)),
			})
			if err := w.RemoveTeam(context.Background(), "o", "c1", string(signed.MachineOrder), removal, public(seeded(1)), vectorNow); err != nil {
				t.Fatal(err)
			}
			if err := v.apply(w, v.order(seeded(3), 6)); err != nil {
				t.Fatal(err)
			}
			if restart {
				w = v.open()
			}
			l = v.link(w)

			r2 := vectorAsk("s2", "standard")
			older, _ := v.made(UnderLease, 12, r2, 1, 2)
			_, err := w.CreateUnderLease(l, lease.Envelope, older, r2, vectorNow)
			wantRefusal(t, "a create under a lease below the highest seen at the epoch", err, ErrStale)
			held, id := v.made(UnderLease, 13, r2, 1, 3)
			other := v.lease(v.rotated, "standard", 13, placementv1.LeaseWorker{Worker: "w1", Residents: 9}, placementv1.LeaseWorker{Worker: "w2", Residents: 9})
			_, err = w.CreateUnderLease(l, other, held, r2, vectorNow)
			wantRefusal(t, "another lease at the highest seq seen at the epoch", err, ErrConflict)
			got, err := w.CreateUnderLease(l, one.Envelope, held, r2, vectorNow)
			wantAdmission(t, "a create under the lease seen before the removal", got.Admission, err,
				Admission{Under: UnderLease, LeaseID: one.SHA256, Epoch: 7, Seq: 13, CreateID: id})

			r3 := vectorAsk("s3", "standard")
			next := v.lease(seeded(1), "standard", 14, placementv1.LeaseWorker{Worker: "w1", Residents: 3}, placementv1.LeaseWorker{Worker: "w2", Residents: 3})
			made, id = v.made(UnderLease, 14, r3, 1, 4)
			got, err = w.CreateUnderLease(l, next, made, r3, vectorNow)
			wantAdmission(t, "a create under the next lease at the epoch", got.Admission, err,
				Admission{Under: UnderLease, LeaseID: Reference(next), Epoch: 7, Seq: 14, CreateID: id})
		})
	}
}

// A journal written before generation floors were kept has the standing
// record in their place. Ending that record keeps its generation as the
// session's floor, through Settle and a restart, and lowers no higher floor
// the journal holds.
func TestEndedRecordOfAJournalWithoutFloorsKeepsItsGeneration(t *testing.T) {
	for _, floor := range []int64{0, 9} {
		for _, settled := range []bool{false, true} {
			t.Run(fmt.Sprintf("floor=%d/settled=%t", floor, settled), func(t *testing.T) {
				v := newVectorWorld(t, "w1")
				w := v.open()
				v.serve(w)
				r := vectorAsk("s1", "standard")
				made, _ := v.made(UnderOrder, 4, r, 3, 1)
				if _, err := w.CreateUnderOrder(v.link(w), made, r, vectorNow); err != nil {
					t.Fatal(err)
				}

				// The journal with no floor, or with a higher one than the
				// standing record.
				b, err := os.ReadFile(v.store.Path)
				if err != nil {
					t.Fatal(err)
				}
				var state map[string]json.RawMessage
				if err = json.Unmarshal(b, &state); err != nil {
					t.Fatal(err)
				}
				if _, ok := state["generations"]; !ok {
					t.Fatal("the journal has no generations to take out")
				}
				delete(state, "generations")
				if floor > 0 {
					if state["generations"], err = json.Marshal(map[string]int64{vectorTeam + "/s1": floor}); err != nil {
						t.Fatal(err)
					}
				}
				if b, err = json.Marshal(state); err != nil {
					t.Fatal(err)
				}
				if err = os.WriteFile(v.store.Path, b, 0o600); err != nil {
					t.Fatal(err)
				}

				w = v.open()
				l := v.link(w)
				if err = w.Destroy(l, "s1", 3); err != nil {
					t.Fatal(err)
				}
				if settled {
					if err = w.Settle(l, "s1", 3); err != nil {
						t.Fatal(err)
					}
				}

				w = v.open()
				l = v.link(w)
				least := max(floor, 3)
				for n, generation := range []int64{least, least - 1} {
					fresh, _ := v.made(UnderOrder, 4, r, generation, 2+n)
					_, err = w.CreateUnderOrder(l, fresh, r, vectorNow)
					wantRefusal(t, fmt.Sprintf("a new create at generation %d", generation), err, ErrGrant)
				}
				fresh, id := v.made(UnderOrder, 4, r, least+1, 4)
				got, err := w.CreateUnderOrder(l, fresh, r, vectorNow)
				wantAdmission(t, fmt.Sprintf("generation %d", least+1), got.Admission, err,
					Admission{Under: UnderOrder, GrantID: vectorOrderRef, Epoch: 7, Seq: 4, CreateID: id})
			})
		}
	}
}
