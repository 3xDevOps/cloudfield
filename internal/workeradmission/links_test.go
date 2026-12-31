package workeradmission

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/hostproto/hostpb"
	"github.com/cloudfield-ai/cloudfield/internal/workercheck"
	fleetv1 "github.com/cloudfield-ai/cloudfield/wire/fleet/v1"
	placementv1 "github.com/cloudfield-ai/cloudfield/wire/placement/v1"
	"github.com/cloudfield-ai/cloudfield/wire/signed"
)

func testKey(seed byte) ed25519.PrivateKey {
	return ed25519.NewKeyFromSeed(bytes.Repeat([]byte{seed}, ed25519.SeedSize))
}

func public(key ed25519.PrivateKey) ed25519.PublicKey { return key.Public().(ed25519.PublicKey) }

func seal(t *testing.T, key ed25519.PrivateKey, kind signed.Kind, payload any) string {
	t.Helper()
	b, err := json.Marshal(payload)
	if err != nil {
		t.Fatal(err)
	}
	doc, err := signed.Seal(key, kind, b)
	if err != nil {
		t.Fatal(err)
	}
	return doc
}

// conn stands in for a worker's connection and counts how often it was
// shut.
type conn struct {
	shuts int
	// sent is each call that went out on the connection.
	sent []string
	// held is how many of the next calls are answered as held.
	held int
}

var errHeld = errors.New("the team's VMs are held")

func (c *conn) answer(req *hostpb.CallRequest) (*hostpb.CallReply, error) {
	if c.held > 0 {
		c.held--
		return nil, errHeld
	}
	return &hostpb.CallReply{OpId: req.GetOpId()}, nil
}

func (c *conn) shut() { c.shuts++ }

func (c *conn) Create(_ context.Context, statement string, req *hostpb.CallRequest) (*hostpb.CallReply, error) {
	c.sent = append(c.sent, "create "+statement)
	return c.answer(req)
}

func (c *conn) FirstBoot(_ context.Context, req *hostpb.CallRequest) (*hostpb.CallReply, error) {
	c.sent = append(c.sent, "boot")
	return c.answer(req)
}

// bench is a Reader with the links of one controller on it. identity signs
// certificates, and a worker's key has its number as seed.
type bench struct {
	*harness
	identity ed25519.PrivateKey
	links    *Links[*conn]
	// scope is what the controller's own certificate says now.
	scope Scope
	// held is what Held answers.
	held bool
}

func newBench(t *testing.T) *bench {
	t.Helper()
	b := &bench{harness: newHarness(t), identity: testKey(1), scope: scope}
	links, err := NewLinks[*conn](LinksConfig{
		Reader:   b.r,
		Identity: func(time.Time) []ed25519.PublicKey { return []ed25519.PublicKey{public(b.identity)} },
		Controller: func(time.Time) (Scope, Validity, error) {
			return b.scope, Validity{NotBefore: t0.Add(-time.Hour), NotAfter: t0.Add(48 * time.Hour)}, nil
		},
		Held: func() bool { return b.held },
		Now:  func() time.Time { return b.now },
	})
	if err != nil {
		t.Fatal(err)
	}
	b.links = links
	return b
}

func (b *bench) machine(signer ed25519.PrivateKey, worker, cell string, key ed25519.PrivateKey, issued time.Time, life time.Duration) string {
	b.t.Helper()
	return seal(b.t, signer, signed.MachineCertificate, fleetv1.MachineCertificate{
		Version: fleetv1.Version, Operator: scope.Operator, CellID: cell, WorkerID: worker,
		PublicKey: placementv1.ControllerName(public(key)), Classes: []string{},
		IssuedAt: signed.At(issued), NotAfter: signed.At(issued.Add(life)),
	})
}

// presents is what worker n's connection brings under its order of number
// seq: its own key and a certificate for it.
func (b *bench) presents(n byte, action Action, seq uint64) Presented {
	b.t.Helper()
	worker := "w" + string(rune('0'+n))
	return Presented{
		PeerKey:            public(testKey(10 + n)),
		MachineCertificate: b.machine(b.identity, worker, scope.Cell, testKey(10+n), t0.Add(-time.Hour), 24*time.Hour),
		OrderAction:        action, OrderRef: ref(worker, action, seq), OrderEpoch: scope.Epoch, OrderSeq: seq,
	}
}

func (b *bench) open(n byte) (*Link[*conn], *conn) {
	b.t.Helper()
	c := &conn{}
	k, err := b.links.Open(b.presents(n, Assign, 5), c, c.shut)
	if err != nil {
		b.t.Fatalf("Open worker %d: %v", n, err)
	}
	return k, c
}

func TestOpenTakesOnlyTheCertifiedKeyUnderItsOrder(t *testing.T) {
	b := newBench(t)
	good := b.presents(1, Assign, 5)
	c := &conn{}
	_, err := b.links.Open(good, c, c.shut)
	wantErr(t, err, ErrNoLiveRead)
	b.install(v712())

	edit := func(change func(*Presented)) Presented {
		p := good
		change(&p)
		return p
	}
	for _, tc := range []struct {
		name string
		p    Presented
		want error
	}{
		{"a key the certificate does not name", edit(func(p *Presented) { p.PeerKey = public(testKey(12)) }), ErrEvidence},
		{"no proven key", edit(func(p *Presented) { p.PeerKey = nil }), ErrEvidence},
		{"a certificate another key signed", edit(func(p *Presented) {
			p.MachineCertificate = b.machine(testKey(2), "w1", scope.Cell, testKey(11), t0.Add(-time.Hour), 24*time.Hour)
		}), ErrEvidence},
		{"a team certificate in its place", edit(func(p *Presented) {
			p.MachineCertificate = seal(t, b.identity, signed.TeamCertificate, fleetv1.MachineCertificate{Version: fleetv1.Version})
		}), ErrEvidence},
		{"a certificate that lives too long", edit(func(p *Presented) {
			p.MachineCertificate = b.machine(b.identity, "w1", scope.Cell, testKey(11), t0.Add(-time.Hour), 25*time.Hour)
		}), ErrEvidence},
		{"a certificate of another cell", edit(func(p *Presented) {
			p.MachineCertificate = b.machine(b.identity, "w1", "cell-2", testKey(11), t0.Add(-time.Hour), 24*time.Hour)
		}), ErrScope},
		{"a certificate past its dates", edit(func(p *Presented) {
			p.MachineCertificate = b.machine(b.identity, "w1", scope.Cell, testKey(11), t0.Add(-25*time.Hour), 24*time.Hour)
		}), ErrCertificate},
		{"a certificate not yet in its dates", edit(func(p *Presented) {
			p.MachineCertificate = b.machine(b.identity, "w1", scope.Cell, testKey(11), t0.Add(time.Hour), 24*time.Hour)
		}), ErrCertificate},
		{"a worker the view does not name", edit(func(p *Presented) {
			p.MachineCertificate = b.machine(b.identity, "w9", scope.Cell, testKey(11), t0.Add(-time.Hour), 24*time.Hour)
		}), ErrNotAssigned},
		{"another worker's order", edit(func(p *Presented) { p.OrderRef = ref("w2", Assign, 5) }), ErrOrderMismatch},
		{"an older order", edit(func(p *Presented) { p.OrderSeq = 4 }), ErrOrderMismatch},
		{"an order of another epoch", edit(func(p *Presented) { p.OrderEpoch = scope.Epoch + 1 }), ErrOrderMismatch},
		{"a withdrawal the view does not hold", edit(func(p *Presented) { p.OrderAction = Withdraw }), ErrOrderMismatch},
	} {
		_, err = b.links.Open(tc.p, c, c.shut)
		if !errors.Is(err, tc.want) {
			t.Errorf("Open with %s = %v, want %v", tc.name, err, tc.want)
		}
	}
	if _, err = b.links.Open(good, c, nil); err == nil {
		t.Error("Open took a link with nothing to shut its connection")
	}
	if _, _, err = b.links.ForResident(scope, "w1"); !errors.Is(err, ErrNoLink) {
		t.Errorf("a refused connection left a link: %v", err)
	}

	k, err := b.links.Open(good, c, c.shut)
	if err != nil {
		t.Fatal(err)
	}
	if k.Worker != "w1" || k.Conn != c || c.shuts != 0 {
		t.Fatalf("link %+v, shut %d times", k, c.shuts)
	}
}

func TestADeniedWorkerOpensNoLinkAndLosesTheOneItHas(t *testing.T) {
	b := newBench(t)
	b.install(v712())
	_, c1 := b.open(1)
	_, c2 := b.open(2)
	b.denied["w1"] = true
	b.links.Review()
	if c1.shuts != 1 || c2.shuts != 0 {
		t.Fatalf("after w1 was denied: w1 shut %d times, w2 %d", c1.shuts, c2.shuts)
	}
	again := &conn{}
	_, err := b.links.Open(b.presents(1, Assign, 5), again, again.shut)
	wantErr(t, err, ErrDenied)
	b.links.Review()
	if c1.shuts != 1 || again.shuts != 0 {
		t.Fatalf("a second review shut w1 %d times, the refused connection %d", c1.shuts, again.shuts)
	}
}

func TestReviewEndsRemovedLinksAndKeepsEachMode(t *testing.T) {
	b := newBench(t)
	b.install(v712())
	k1, c1 := b.open(1)
	_, c2 := b.open(2)

	// w2 leaves the view; w1 is withdrawn with cover for its residents.
	b.install(view(h813, resident("w1", 6)))
	b.links.Review()
	if c1.shuts != 0 || c2.shuts != 1 {
		t.Fatalf("w1 shut %d times, w2 %d", c1.shuts, c2.shuts)
	}
	got, residentOnly, err := b.links.ForResident(scope, "w1")
	if err != nil || got != k1 || !residentOnly {
		t.Fatalf("ForResident(w1) = %v, %v, %v", got, residentOnly, err)
	}
	_, err = b.links.Assigned(scope, "w1")
	wantErr(t, err, ErrNotAssigned)
	_, err = b.links.ForCreate(scope, entry("w1", Assign, 5))
	wantErr(t, err, ErrOrderMismatch)
	_, _, err = b.links.ForResident(scope, "w2")
	wantErr(t, err, ErrNoLink)

	// A link opened under the withdrawal ends when the worker is assigned
	// again; the ordinary link it replaced had ended at the second Open.
	under := &conn{}
	if _, err = b.links.Open(b.presents(1, Withdraw, 6), under, under.shut); err != nil {
		t.Fatal(err)
	}
	if c1.shuts != 1 {
		t.Fatalf("the first link of w1 was shut %d times when its second opened", c1.shuts)
	}
	b.install(view(head(9, 14, 3), entry("w1", Assign, 7)))
	b.links.Review()
	if under.shuts != 1 {
		t.Fatalf("the link opened under a withdrawal was shut %d times at the next assignment", under.shuts)
	}
}

func TestCreateNeedsTheCurrentOrderOnALiveView(t *testing.T) {
	b := newBench(t)
	b.install(v712())
	k, c := b.open(1)

	e, err := b.links.Assigned(scope, "w1")
	if err != nil || e != entry("w1", Assign, 5) {
		t.Fatalf("Assigned(w1) = %+v, %v", e, err)
	}
	got, err := b.links.ForCreate(scope, e)
	if err != nil || got != k {
		t.Fatalf("ForCreate = %v, %v", got, err)
	}

	stale := e
	stale.OrderSeq = 4
	_, err = b.links.ForCreate(scope, stale)
	wantErr(t, err, ErrOrderMismatch)
	other := e
	other.OrderRef = ref("w2", Assign, 5)
	_, err = b.links.ForCreate(scope, other)
	wantErr(t, err, ErrOrderMismatch)
	_, err = b.links.ForCreate(scope, entry("w2", Assign, 5))
	wantErr(t, err, ErrNoLink)

	rekeyed := scope
	rekeyed.ControllerKey = "ctl-key-2"
	_, err = b.links.Assigned(rekeyed, "w1")
	wantErr(t, err, ErrScope)
	_, _, err = b.links.ForResident(rekeyed, "w1")
	wantErr(t, err, ErrScope)

	// The same worker and order at the same epoch under a new number: the
	// link stays and takes creates under the new order only.
	b.install(view(h813, entry("w1", Assign, 6)))
	b.links.Review()
	_, err = b.links.ForCreate(scope, e)
	wantErr(t, err, ErrOrderMismatch)
	if e, err = b.links.Assigned(scope, "w1"); err != nil || e.OrderSeq != 6 {
		t.Fatalf("Assigned(w1) after a new order = %+v, %v", e, err)
	}
	if _, err = b.links.ForCreate(scope, e); err != nil {
		t.Fatal(err)
	}

	// A hold on new admission holds creates and leaves the link.
	if err = b.superseded(9); err != nil {
		t.Fatal(err)
	}
	b.links.Review()
	_, err = b.links.ForCreate(scope, e)
	wantErr(t, err, ErrSuperseded)
	_, err = b.links.Assigned(scope, "w1")
	wantErr(t, err, ErrSuperseded)
	if _, _, err = b.links.ForResident(scope, "w1"); err != nil || c.shuts != 0 {
		t.Fatalf("a hold on new admission ended a link: %v, shut %d times", err, c.shuts)
	}

	// Past the view's life nothing new starts and the link stays.
	short := view(head(9, 14, 3), entry("w1", Assign, 6))
	short.ExpiresAt = t0.Add(2 * time.Hour)
	b.install(short)
	if _, err = b.links.ForCreate(scope, e); err != nil {
		t.Fatal(err)
	}
	b.now = short.ExpiresAt
	_, err = b.links.ForCreate(scope, e)
	wantErr(t, err, ErrExpired)
	if _, _, err = b.links.ForResident(scope, "w1"); err != nil {
		t.Fatal(err)
	}
}

// A certificate counts from its own first second to its last, with no
// allowance either way, when a link opens and again when a create is sent.
func TestCertificateDatesAreTakenAsSigned(t *testing.T) {
	b := newBench(t)
	b.install(v712())
	dated := func(issued time.Time) Presented {
		p := b.presents(1, Assign, 5)
		p.MachineCertificate = b.machine(b.identity, "w1", scope.Cell, testKey(11), issued, 24*time.Hour)
		return p
	}
	c := &conn{}
	for name, issued := range map[string]time.Time{
		"issued 2 s ahead":      t0.Add(2 * time.Second),
		"issued 30 s ahead":     t0.Add(30 * time.Second),
		"ended 30 s ago":        t0.Add(-24*time.Hour - 30*time.Second),
		"ending at this second": t0.Add(-24 * time.Hour),
	} {
		if _, err := b.links.Open(dated(issued), c, c.shut); !errors.Is(err, ErrCertificate) {
			t.Errorf("Open with a certificate %s = %v", name, err)
		}
	}
	b.now = t0.Add(2 * time.Second)
	if _, err := b.links.Open(dated(b.now), c, c.shut); err != nil {
		t.Fatalf("Open at a certificate's first second: %v", err)
	}

	// The certificate runs out between the link's opening and a create.
	b.now = t0
	last := &conn{}
	if _, err := b.links.Open(dated(t0.Add(-23*time.Hour)), last, last.shut); err != nil {
		t.Fatal(err)
	}
	e, err := b.links.Assigned(scope, "w1")
	if err != nil {
		t.Fatal(err)
	}
	calls := Creates(b.links, scope, e)
	b.now = t0.Add(time.Hour - time.Second)
	if _, err = calls.Create(context.Background(), "statement-1", &hostpb.CallRequest{}); err != nil {
		t.Fatalf("Create in the certificate's last second: %v", err)
	}
	b.now = t0.Add(time.Hour)
	_, err = calls.Create(context.Background(), "statement-2", &hostpb.CallRequest{})
	wantErr(t, err, ErrCertificate)
	_, err = b.links.Assigned(scope, "w1")
	wantErr(t, err, ErrCertificate)
	if len(last.sent) != 1 {
		t.Fatalf("calls sent: %q", last.sent)
	}
	if _, _, err = b.links.ForResident(scope, "w1"); err != nil || last.shuts != 0 {
		t.Fatalf("an expired certificate ended a link: %v, shut %d times", err, last.shuts)
	}
}

// A worker's second link takes the first's place only once it is admitted,
// and closing the first afterwards leaves the second.
func TestASecondLinkReplacesTheFirstOnlyOnceAdmitted(t *testing.T) {
	b := newBench(t)
	b.install(v712())
	k1, c1 := b.open(1)
	refused := &conn{}
	_, err := b.links.Open(b.presents(1, Assign, 4), refused, refused.shut)
	wantErr(t, err, ErrOrderMismatch)
	got, _, err := b.links.ForResident(scope, "w1")
	if err != nil || got != k1 || c1.shuts != 0 {
		t.Fatalf("a refused second connection touched the first link: %v, %v, shut %d times", got, err, c1.shuts)
	}

	k2, c2 := b.open(1)
	if c1.shuts != 1 {
		t.Fatalf("the first link was shut %d times", c1.shuts)
	}
	b.links.Close(k1)
	got, _, err = b.links.ForResident(scope, "w1")
	if err != nil || got != k2 || c1.shuts != 1 || c2.shuts != 0 {
		t.Fatalf("closing the replaced link: %v, %v, first shut %d times, second %d", got, err, c1.shuts, c2.shuts)
	}
	b.links.Close(k2)
	b.links.Close(k2)
	if _, _, err = b.links.ForResident(scope, "w1"); !errors.Is(err, ErrNoLink) || c2.shuts != 1 {
		t.Fatalf("after Close: %v, shut %d times", err, c2.shuts)
	}
}

// A signalled change holds new links and creates and nothing else.
func TestASignalledChangeHoldsNewLinksAndCreates(t *testing.T) {
	b := newBench(t)
	b.install(v712())
	_, c1 := b.open(1)
	e, err := b.links.Assigned(scope, "w1")
	if err != nil {
		t.Fatal(err)
	}

	b.held = true
	c2 := &conn{}
	_, err = b.links.Open(b.presents(2, Assign, 5), c2, c2.shut)
	wantErr(t, err, ErrChangePending)
	_, err = b.links.Assigned(scope, "w1")
	wantErr(t, err, ErrChangePending)
	_, err = Creates(b.links, scope, e).Create(context.Background(), "statement-1", &hostpb.CallRequest{})
	wantErr(t, err, ErrChangePending)
	b.links.Review()
	if _, _, err = b.links.ForResident(scope, "w1"); err != nil || c1.shuts != 0 || len(c1.sent) != 0 {
		t.Fatalf("a signalled change touched an open link: %v, shut %d times, sent %q", err, c1.shuts, c1.sent)
	}
	_, _, err = b.links.ForResident(scope, "w2")
	wantErr(t, err, ErrNoLink)

	b.held = false
	if _, err = b.links.Open(b.presents(2, Assign, 5), c2, c2.shut); err != nil {
		t.Fatal(err)
	}
	if _, err = Creates(b.links, scope, e).Create(context.Background(), "statement-2", &hostpb.CallRequest{}); err != nil {
		t.Fatal(err)
	}
}

// A Reader that takes another's place, as after a restart, knows nothing of
// the links the first admitted: they end, and the next opens only after a
// current read.
func TestReplacingTheReaderEndsEveryLink(t *testing.T) {
	b := newBench(t)
	b.install(v712())
	_, c1 := b.open(1)
	_, c2 := b.open(2)

	b.restart()
	b.links.Replace(b.r)
	if c1.shuts != 1 || c2.shuts != 1 {
		t.Fatalf("after the Reader was replaced: w1 shut %d times, w2 %d", c1.shuts, c2.shuts)
	}
	_, _, err := b.links.ForResident(scope, "w1")
	wantErr(t, err, ErrNoLink)
	again := &conn{}
	_, err = b.links.Open(b.presents(1, Assign, 5), again, again.shut)
	wantErr(t, err, ErrNoLiveRead)
	b.install(v712())
	if _, err = b.links.Open(b.presents(1, Assign, 5), again, again.shut); err != nil {
		t.Fatal(err)
	}
	b.links.Review()
	if c1.shuts != 1 || again.shuts != 0 {
		t.Fatalf("after a new link: the old one shut %d times, the new %d", c1.shuts, again.shuts)
	}
}

// A create goes out only on the link admitted now under exactly its order,
// and is asked for again at each call.
func TestCreatesAskAgainAtEachCall(t *testing.T) {
	b := newBench(t)
	b.install(v712())
	_, c := b.open(1)
	e, err := b.links.Assigned(scope, "w1")
	if err != nil {
		t.Fatal(err)
	}
	calls := Creates(b.links, scope, e)
	ctx, req := context.Background(), &hostpb.CallRequest{OpId: "op-1"}
	reply, err := calls.Create(ctx, "statement-1", req)
	if err != nil || reply.GetOpId() != "op-1" {
		t.Fatalf("Create = %v, %v", reply, err)
	}
	if _, err = calls.FirstBoot(ctx, req); err != nil {
		t.Fatal(err)
	}

	// The worker is withdrawn with cover for its residents: the link stays
	// and carries no create.
	b.install(view(h813, resident("w1", 6)))
	b.links.Review()
	_, err = calls.Create(ctx, "statement-2", req)
	wantErr(t, err, ErrOrderMismatch)
	_, err = calls.FirstBoot(ctx, req)
	wantErr(t, err, ErrOrderMismatch)
	_, residentOnly, err := b.links.ForResident(scope, "w1")
	if err != nil || !residentOnly {
		t.Fatalf("ForResident = %v, %v", residentOnly, err)
	}

	// Assigned again under a new order, the calls of the old order stay
	// refused and those of the new go out on the worker's new link.
	b.install(view(head(9, 14, 3), entry("w1", Assign, 7)))
	b.links.Review()
	_, err = calls.Create(ctx, "statement-3", req)
	wantErr(t, err, ErrOrderMismatch)
	next := &conn{}
	if _, err = b.links.Open(b.presents(1, Assign, 7), next, next.shut); err != nil {
		t.Fatal(err)
	}
	if e, err = b.links.Assigned(scope, "w1"); err != nil {
		t.Fatal(err)
	}
	if _, err = Creates(b.links, scope, e).Create(ctx, "statement-4", req); err != nil {
		t.Fatal(err)
	}
	if got := append(c.sent, next.sent...); len(got) != 3 || got[0] != "create statement-1" || got[1] != "boot" || got[2] != "create statement-4" {
		t.Fatalf("calls sent: %q", got)
	}
}

// An update that lands between a link's admission and its registration
// still ends the link: the review that follows the update waits for the
// registration.
func TestALinkAdmittedAcrossAnUpdateIsReviewed(t *testing.T) {
	b := newBench(t)
	b.install(v712())
	req := b.begin()
	done := make(chan error, 1)
	started := false
	b.r.cfg.Denied = func(string) bool {
		if !started {
			started = true
			go func() {
				resp := answer(req, Current)
				resp.Head, resp.View = h813, v813()
				err := b.r.Apply(resp)
				b.links.Review()
				done <- err
			}()
		}
		return false
	}

	c := &conn{}
	if _, err := b.links.Open(b.presents(2, Assign, 5), c, c.shut); err != nil {
		t.Fatal(err)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if _, _, err := b.links.ForResident(scope, "w2"); !errors.Is(err, ErrNoLink) || c.shuts != 1 {
		t.Fatalf("w2 left the view while its link opened: %v, shut %d times", err, c.shuts)
	}
}

func TestControllerCertificate(t *testing.T) {
	identity, host := testKey(1), testKey(3)
	keys := []ed25519.PublicKey{public(identity)}
	const team = "taaaaaaaaaaaa"
	certificate := func(signer ed25519.PrivateKey, change func(*workercheck.TeamCertificate)) string {
		c := workercheck.TeamCertificate{
			Version: workercheck.Version, Operator: "op", CellID: "cell-1", TeamID: team, Epoch: 3,
			PublicKey: placementv1.ControllerName(public(host)),
			IssuedAt:  signed.At(t0), NotAfter: signed.At(t0.Add(24 * time.Hour)),
		}
		change(&c)
		return seal(t, signer, signed.TeamCertificate, c)
	}
	same := func(*workercheck.TeamCertificate) {}

	got, valid, err := ControllerCertificate(certificate(identity, same), public(host), keys)
	want := Scope{Operator: "op", Cell: "cell-1", Team: team, ControllerKey: placementv1.ControllerName(public(host)), Epoch: 3}
	if err != nil || got != want {
		t.Fatalf("ControllerCertificate = %+v, %v", got, err)
	}
	if !valid.NotBefore.Equal(t0) || !valid.NotAfter.Equal(t0.Add(24*time.Hour)) {
		t.Fatalf("validity %+v is not the certificate's own dates", valid)
	}

	for name, doc := range map[string]string{
		"another signer":    certificate(testKey(2), same),
		"no epoch":          certificate(identity, func(c *workercheck.TeamCertificate) { c.Epoch = 0 }),
		"a malformed team":  certificate(identity, func(c *workercheck.TeamCertificate) { c.TeamID = "team-a" }),
		"another key":       certificate(identity, func(c *workercheck.TeamCertificate) { c.PublicKey = placementv1.ControllerName(public(testKey(4))) }),
		"a longer life":     certificate(identity, func(c *workercheck.TeamCertificate) { c.NotAfter = signed.At(t0.Add(25 * time.Hour)) }),
		"no cell":           certificate(identity, func(c *workercheck.TeamCertificate) { c.CellID = "" }),
		"a later version":   certificate(identity, func(c *workercheck.TeamCertificate) { c.Version = 2 }),
		"not a certificate": "AAAA.AAAA",
	} {
		if _, _, err = ControllerCertificate(doc, public(host), keys); !errors.Is(err, ErrEvidence) {
			t.Errorf("ControllerCertificate with %s = %v", name, err)
		}
	}
	if _, _, err = ControllerCertificate(certificate(identity, same), public(host), nil); !errors.Is(err, ErrEvidence) {
		t.Errorf("ControllerCertificate with no key in force = %v", err)
	}
}

// A create or first boot a worker answers as held is thawed on the
// connection that answered and sent there once more, unchanged. A second
// held answer, and a thaw that fails, leave the call unanswered.
func TestAHeldCreateIsThawedAndSentOnceMore(t *testing.T) {
	b := newBench(t)
	b.install(v712())
	_, c := b.open(1)
	e, err := b.links.Assigned(scope, "w1")
	if err != nil {
		t.Fatal(err)
	}
	calls := Creates(b.links, scope, e)
	ctx, req := context.Background(), &hostpb.CallRequest{OpId: "op-1"}

	c.held = 1
	_, err = calls.Create(ctx, "statement-1", req)
	wantErr(t, err, errHeld)
	if len(c.sent) != 1 {
		t.Fatalf("with nothing to thaw with, a held create was sent %d times", len(c.sent))
	}

	var thaws int
	var failing error
	b.links.OnHeld(func(err error) bool { return errors.Is(err, errHeld) }, func(_ context.Context, on *conn) error {
		if on != c {
			t.Error("the thaw went to another connection than the one that answered")
		}
		thaws++
		return failing
	})
	c.held, c.sent = 1, nil
	if reply, createErr := calls.Create(ctx, "statement-1", req); createErr != nil || reply.GetOpId() != "op-1" {
		t.Fatalf("a held create after its thaw = %v, %v", reply, createErr)
	}
	if thaws != 1 || len(c.sent) != 2 || c.sent[0] != c.sent[1] {
		t.Fatalf("thawed %d times, sent %q", thaws, c.sent)
	}

	c.held, c.sent = 2, nil
	_, err = calls.FirstBoot(ctx, req)
	wantErr(t, err, errHeld)
	if thaws != 2 || len(c.sent) != 2 {
		t.Fatalf("held twice: thawed %d times, sent %q", thaws, c.sent)
	}

	c.held, c.sent, failing = 1, nil, errors.New("the link is cut")
	_, err = calls.Create(ctx, "statement-1", req)
	wantErr(t, err, errHeld)
	if thaws != 3 || len(c.sent) != 1 {
		t.Fatalf("a failed thaw: thawed %d times, sent %q", thaws, c.sent)
	}
	c.held, c.sent, failing = 1, nil, nil
	expired := errors.New("grant expired")
	calls = CheckedCreates(b.links, scope, e, func(context.Context, *hostpb.CallRequest) error {
		if thaws > 3 {
			return expired
		}
		return nil
	})
	_, err = calls.FirstBoot(ctx, req)
	wantErr(t, err, expired)
	if thaws != 4 || len(c.sent) != 1 {
		t.Fatalf("after a change during thaw, sent %q", c.sent)
	}
}
