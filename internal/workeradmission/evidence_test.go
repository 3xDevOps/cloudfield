package workeradmission

import (
	"context"
	"crypto/ed25519"
	"errors"
	"path/filepath"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/hostproto/hostpb"
	"github.com/cloudfield-ai/cloudfield/internal/workercheck"
	fleetv1 "github.com/cloudfield-ai/cloudfield/wire/fleet/v1"
	placementv1 "github.com/cloudfield-ai/cloudfield/wire/placement/v1"
	"github.com/cloudfield-ai/cloudfield/wire/signed"
)

// cell signs the evidence of one synthetic cell: root certifies identity
// keys, and host is the controller's own key.
type cell struct {
	t          *testing.T
	root, host ed25519.PrivateKey
	scope      Scope
	// at is the time its documents are dated around.
	at time.Time
}

func newCell(t *testing.T) *cell {
	host := testKey(3)
	return &cell{t: t, root: testKey(5), host: host, at: t0, scope: Scope{
		Operator: "op", Cell: "cell-1", Team: "taaaaaaaaaaaa", ControllerKey: placementv1.ControllerName(public(host)), Epoch: 3,
	}}
}

func (c *cell) keyCertificate(signer ed25519.PrivateKey, seq uint64, key ed25519.PrivateKey, change func(*fleetv1.KeyCertificate)) string {
	k := fleetv1.KeyCertificate{
		Version: fleetv1.Version, Operator: c.scope.Operator, Purpose: fleetv1.PurposeIdentity, CellID: c.scope.Cell, Seq: seq,
		PublicKey: placementv1.ControllerName(public(key)), IssuedAt: signed.At(c.at.Add(-time.Hour)), NotAfter: signed.At(c.at.Add(48 * time.Hour)),
	}
	if change != nil {
		change(&k)
	}
	return seal(c.t, signer, signed.KeyCertificate, k)
}

func (c *cell) floor(min uint64) string {
	return seal(c.t, c.root, signed.Floor, fleetv1.Floor{
		Version: fleetv1.Version, Operator: c.scope.Operator, Purpose: fleetv1.PurposeIdentity, CellID: c.scope.Cell, MinSeq: min,
	})
}

func (c *cell) team(identity ed25519.PrivateKey, epoch int64) string {
	return seal(c.t, identity, signed.TeamCertificate, workercheck.TeamCertificate{
		Version: workercheck.Version, Operator: c.scope.Operator, CellID: c.scope.Cell, TeamID: c.scope.Team, Epoch: epoch,
		PublicKey: c.scope.ControllerKey, IssuedAt: signed.At(c.at.Add(-time.Hour)), NotAfter: signed.At(c.at.Add(23 * time.Hour)),
	})
}

func (c *cell) deny(identity ed25519.PrivateKey, seq uint64, change func(*fleetv1.DenyList)) string {
	d := fleetv1.DenyList{
		Version: fleetv1.Version, Operator: c.scope.Operator, CellID: c.scope.Cell, Seq: seq, IssuedAt: signed.At(c.at.Add(-time.Minute)),
		Controllers: []string{}, Workers: []string{}, Teams: []string{},
	}
	if change != nil {
		change(&d)
	}
	return seal(c.t, identity, signed.DenyList, d)
}

// evidence is a whole set under identity key number seq, with the floor at
// floor and deny list number deny naming workers.
func (c *cell) evidence(identity ed25519.PrivateKey, seq, floor, deny uint64, workers ...string) Evidence {
	return Evidence{
		KeyCertificate: c.keyCertificate(c.root, seq, identity, nil), Floor: c.floor(floor), TeamCertificate: c.team(identity, 3),
		DenyList: c.deny(identity, deny, func(d *fleetv1.DenyList) { d.Workers = append(d.Workers, workers...) }),
	}
}

// trustStore keeps a TrustState in memory and can fail a write.
type trustStore struct {
	st       TrustState
	found    bool
	failSave bool
}

func (m *trustStore) Load() (TrustState, bool, error) { return m.st, m.found, nil }
func (m *trustStore) Save(st TrustState) error {
	if m.failSave {
		return errors.New("disk write failed")
	}
	m.st, m.found = st, true
	return nil
}

func (c *cell) trust(store TrustStore) *Trust {
	c.t.Helper()
	tr, err := NewTrust(TrustConfig{Anchor: public(c.root), Scope: c.scope, HostKey: public(c.host), Store: store})
	if err != nil {
		c.t.Fatal(err)
	}
	return tr
}

func keys(tr *Trust, now time.Time) int { return len(tr.Identity(now)) }

func TestTrustAnswersOnlyFromVerifiedEvidence(t *testing.T) {
	c := newCell(t)
	identity := testKey(1)
	file := TrustFile{Path: filepath.Join(t.TempDir(), "trust.json")}
	tr := c.trust(file)
	if _, _, err := tr.Controller(t0); keys(tr, t0) != 0 || !tr.Denied("w1") || err == nil {
		t.Fatalf("with no evidence: %d keys, w1 denied %v, controller %v", keys(tr, t0), tr.Denied("w1"), err)
	}

	restricted, err := tr.Apply(c.evidence(identity, 1, 1, 1, "w9"), t0)
	if err != nil || !restricted {
		t.Fatalf("Apply = %v, %v", restricted, err)
	}
	check := func(tr *Trust, when string) {
		t.Helper()
		got := tr.Identity(t0)
		scope, valid, certErr := tr.Controller(t0)
		if len(got) != 1 || !got[0].Equal(public(identity)) || certErr != nil || scope != c.scope || !valid.NotAfter.Equal(t0.Add(23*time.Hour)) {
			t.Fatalf("%s: keys %v, controller %+v %+v, %v", when, got, scope, valid, certErr)
		}
		if tr.Denied("w1") || !tr.Denied("w9") {
			t.Fatalf("%s: w1 denied %v, w9 denied %v", when, tr.Denied("w1"), tr.Denied("w9"))
		}
	}
	check(tr, "after the evidence")
	if restricted, err = tr.Apply(c.evidence(identity, 1, 1, 1, "w9"), t0); err != nil || restricted {
		t.Fatalf("the same evidence again = %v, %v", restricted, err)
	}
	check(c.trust(file), "after a restart")

	// The key answers only inside its certificate's own dates.
	if keys(tr, t0.Add(-time.Hour-time.Second)) != 0 || keys(tr, t0.Add(48*time.Hour)) != 0 || keys(tr, t0.Add(48*time.Hour-time.Second)) != 1 {
		t.Fatal("the identity key answered outside its certificate's dates, or not in its last second")
	}

	// A worker's certificate and this controller's own, checked with what
	// the Trust answers.
	k := c.links(tr)
	links, row := k.links, k.row
	on := &conn{}
	if _, err = links.Open(k.presents(identity, "w1", 11), on, on.shut); err != nil {
		t.Fatal(err)
	}
	_, err = links.Open(k.presents(identity, "w9", 19), on, on.shut)
	wantErr(t, err, ErrDenied)

	// The floor rises with a new identity key, and the view still assigns
	// w1. The link w1 opened under the first key stays for what w1 already
	// holds and takes nothing new.
	second := testKey(2)
	if restricted, err = tr.Apply(c.evidence(second, 2, 2, 2, "w9"), t0); err != nil || !restricted {
		t.Fatalf("Apply = %v, %v", restricted, err)
	}
	links.Review()
	ctx, req := context.Background(), &hostpb.CallRequest{OpId: "op-1"}
	_, err = links.Assigned(c.scope, "w1")
	wantErr(t, err, ErrEvidence)
	_, err = Creates(links, c.scope, row("w1")).Create(ctx, "statement-1", req)
	wantErr(t, err, ErrEvidence)
	_, err = Creates(links, c.scope, row("w1")).FirstBoot(ctx, req)
	wantErr(t, err, ErrEvidence)
	if _, residentOnly, residentErr := links.ForResident(c.scope, "w1"); residentErr != nil || residentOnly || on.shuts != 0 || len(on.sent) != 0 {
		t.Fatalf("the link of before the new key: %v, resident-only %v, shut %d times, sent %q", residentErr, residentOnly, on.shuts, on.sent)
	}

	// A connection certified under the new key takes the link's place and
	// the creates.
	next := &conn{}
	_, err = links.Open(k.presents(identity, "w1", 11), next, next.shut)
	wantErr(t, err, ErrEvidence)
	if _, err = links.Open(k.presents(second, "w1", 11), next, next.shut); err != nil {
		t.Fatal(err)
	}
	e, err := links.Assigned(c.scope, "w1")
	if err != nil || e != row("w1") {
		t.Fatalf("Assigned(w1) on the new link = %+v, %v", e, err)
	}
	if _, err = Creates(links, c.scope, e).Create(ctx, "statement-2", req); err != nil {
		t.Fatal(err)
	}
	if _, err = Creates(links, c.scope, e).FirstBoot(ctx, req); err != nil {
		t.Fatal(err)
	}
	if on.shuts != 1 || len(on.sent) != 0 || len(next.sent) != 2 || next.sent[0] != "create statement-2" {
		t.Fatalf("the first link shut %d times and sent %q; the second sent %q", on.shuts, on.sent, next.sent)
	}

	// A deny list that now names w1 ends its link at the next review.
	if restricted, err = tr.Apply(c.evidence(second, 2, 2, 3, "w1", "w9"), t0); err != nil || !restricted {
		t.Fatalf("Apply = %v, %v", restricted, err)
	}
	links.Review()
	if next.shuts != 1 {
		t.Fatalf("the link of a worker the deny list names was shut %d times", next.shuts)
	}
}

// trusted is the links of a controller that asks a Trust, on a Reader whose
// installed view assigns w1 and w9. h.now is the clock of both.
type trusted struct {
	c     *cell
	h     *harness
	links *Links[*conn]
	// afterIdentity, when set, runs once, after the Trust named its
	// identity keys and before the links have them.
	afterIdentity func()
}

func (c *cell) links(tr *Trust) *trusted {
	c.t.Helper()
	k := &trusted{c: c, h: newHarness(c.t)}
	cfg := k.h.config(c.scope)
	cfg.Denied = tr.Denied
	r, err := New(cfg)
	if err != nil {
		c.t.Fatal(err)
	}
	k.links, err = NewLinks[*conn](LinksConfig{
		Reader: r,
		Identity: func(now time.Time) []ed25519.PublicKey {
			named := tr.Identity(now)
			if after := k.afterIdentity; after != nil {
				k.afterIdentity = nil
				after()
			}
			return named
		},
		Controller: tr.Controller, Held: func() bool { return false }, Now: func() time.Time { return k.h.now },
	})
	if err != nil {
		c.t.Fatal(err)
	}
	req, err := r.Begin("chan-1")
	if err != nil {
		c.t.Fatal(err)
	}
	v := &View{Scope: c.scope, Head: h712, IssuedAt: t0, ExpiresAt: t0.Add(MaxLife), Complete: true, Workers: []Entry{k.row("w1"), k.row("w9")}}
	if err = r.Apply(Response{Channel: req.Channel, Peer: pinned, Nonce: req.Nonce, Scope: c.scope, Kind: Current, Head: h712, View: v}); err != nil {
		c.t.Fatal(err)
	}
	return k
}

func (k *trusted) row(worker string) Entry {
	return Entry{Worker: worker, Action: Assign, OrderEpoch: k.c.scope.Epoch, OrderSeq: 5, OrderRef: ref(worker, Assign, 5)}
}

// presents is what a connection of worker brings: the key of seed and a
// certificate for it that signer signed.
func (k *trusted) presents(signer ed25519.PrivateKey, worker string, seed byte) Presented {
	k.c.t.Helper()
	return Presented{
		PeerKey: public(testKey(seed)),
		MachineCertificate: seal(k.c.t, signer, signed.MachineCertificate, fleetv1.MachineCertificate{
			Version: fleetv1.Version, Operator: k.c.scope.Operator, CellID: k.c.scope.Cell, WorkerID: worker,
			PublicKey: placementv1.ControllerName(public(testKey(seed))), Classes: []string{},
			IssuedAt: signed.At(t0.Add(-time.Hour)), NotAfter: signed.At(t0.Add(23 * time.Hour)),
		}),
		OrderAction: Assign, OrderRef: ref(worker, Assign, 5), OrderEpoch: k.c.scope.Epoch, OrderSeq: 5,
	}
}

// The identity key changes while a link opens, after the worker's
// certificate was read under the first key: the link is not registered and
// its connection carries nothing.
func TestOpenAcrossAnIdentityKeyChange(t *testing.T) {
	c := newCell(t)
	first, second := testKey(1), testKey(2)
	tr := c.trust(&trustStore{})
	if _, err := tr.Apply(c.evidence(first, 1, 1, 1), t0); err != nil {
		t.Fatal(err)
	}
	k := c.links(tr)
	k.afterIdentity = func() {
		if _, err := tr.Apply(c.evidence(second, 2, 2, 2), t0); err != nil {
			t.Error(err)
		}
		k.links.Review()
	}
	on := &conn{}
	_, err := k.links.Open(k.presents(first, "w1", 11), on, on.shut)
	wantErr(t, err, ErrEvidence)
	_, _, err = k.links.ForResident(c.scope, "w1")
	wantErr(t, err, ErrNoLink)
	_, err = Creates(k.links, c.scope, k.row("w1")).Create(context.Background(), "statement-1", &hostpb.CallRequest{})
	wantErr(t, err, ErrNoLink)
	if on.shuts != 0 || len(on.sent) != 0 {
		t.Fatalf("the refused connection was shut %d times and sent %q", on.shuts, on.sent)
	}
	if _, err = k.links.Open(k.presents(second, "w1", 11), on, on.shut); err != nil {
		t.Fatalf("Open under the new key: %v", err)
	}
}

// The identity key's own certificate runs out with nothing read since, no
// denial, no removal and no change of epoch: the link a worker has stays for
// what the worker holds and nothing new starts on it, and a denial read
// afterwards still ends it.
func TestALinkOutlivesTheIdentityKeyCertificate(t *testing.T) {
	c := newCell(t)
	identity := testKey(1)
	tr := c.trust(&trustStore{})
	ends := t0.Add(2 * time.Hour)
	e := c.evidence(identity, 1, 1, 1)
	e.KeyCertificate = c.keyCertificate(c.root, 1, identity, func(k *fleetv1.KeyCertificate) { k.NotAfter = signed.At(ends) })
	if _, err := tr.Apply(e, t0); err != nil {
		t.Fatal(err)
	}
	k := c.links(tr)
	on := &conn{}
	link, err := k.links.Open(k.presents(identity, "w1", 11), on, on.shut)
	if err != nil {
		t.Fatal(err)
	}

	k.h.now = ends
	if keys(tr, k.h.now) != 0 {
		t.Fatal("the identity key answered past its certificate")
	}
	k.links.Review()
	got, residentOnly, err := k.links.ForResident(c.scope, "w1")
	if err != nil || got != link || residentOnly || on.shuts != 0 {
		t.Fatalf("ForResident past the identity key's certificate = %v, %v, %v, shut %d times", got, residentOnly, err, on.shuts)
	}
	other := c.scope
	other.Epoch++
	_, _, err = k.links.ForResident(other, "w1")
	wantErr(t, err, ErrScope)
	_, err = k.links.Assigned(c.scope, "w1")
	wantErr(t, err, ErrEvidence)
	_, err = Creates(k.links, c.scope, k.row("w1")).Create(context.Background(), "statement-1", &hostpb.CallRequest{})
	wantErr(t, err, ErrEvidence)
	again := &conn{}
	_, err = k.links.Open(k.presents(identity, "w1", 11), again, again.shut)
	wantErr(t, err, ErrEvidence)
	if got, _, err = k.links.ForResident(c.scope, "w1"); err != nil || got != link || on.shuts != 0 || len(on.sent) != 0 {
		t.Fatalf("after what was refused: %v, %v, shut %d times, sent %q", got, err, on.shuts, on.sent)
	}

	// The key is certified again and its deny list names w1.
	if restricted, applyErr := tr.Apply(c.evidence(identity, 1, 1, 2, "w1"), k.h.now); applyErr != nil || !restricted {
		t.Fatalf("Apply = %v, %v", restricted, applyErr)
	}
	k.links.Review()
	_, _, err = k.links.ForResident(c.scope, "w1")
	wantErr(t, err, ErrNoLink)
	if on.shuts != 1 {
		t.Fatalf("the link of a denied worker was shut %d times", on.shuts)
	}
}

func TestTrustNeverGoesBack(t *testing.T) {
	c := newCell(t)
	first, second := testKey(1), testKey(2)
	store := &trustStore{}
	tr := c.trust(store)
	if _, err := tr.Apply(c.evidence(first, 1, 1, 4, "w9"), t0); err != nil {
		t.Fatal(err)
	}

	_, err := tr.Apply(c.evidence(first, 1, 1, 3), t0)
	wantErr(t, err, ErrStale)
	_, err = tr.Apply(c.evidence(first, 1, 1, 4, "w8"), t0)
	wantErr(t, err, ErrConflict)
	if !tr.Denied("w9") || tr.Denied("w8") {
		t.Fatal("an older or another list under the same number replaced the one held")
	}

	// The floor rises with a new key: the first key signs nothing more,
	// here or after a restart on the stored state.
	restricted, err := tr.Apply(c.evidence(second, 2, 2, 5, "w9"), t0)
	if err != nil || !restricted {
		t.Fatalf("Apply = %v, %v", restricted, err)
	}
	for _, old := range []Evidence{c.evidence(first, 1, 1, 6), c.evidence(first, 1, 2, 6), c.evidence(second, 2, 1, 6)} {
		if _, err = tr.Apply(old, t0); !errors.Is(err, ErrStale) {
			t.Errorf("evidence below what is held = %v", err)
		}
	}
	for _, held := range []*Trust{tr, c.trust(store)} {
		got := held.Identity(t0)
		if len(got) != 1 || !got[0].Equal(public(second)) || !held.Denied("w9") || held.Denied("w1") {
			t.Fatalf("keys %v, w9 denied %v", got, held.Denied("w9"))
		}
	}
	if store.st.FloorSeq != 2 || store.st.DenyList.Seq != 5 {
		t.Fatalf("stored floor %d, deny list %d", store.st.FloorSeq, store.st.DenyList.Seq)
	}
}

func TestRestrictionsStayWhenTheRestIsRefused(t *testing.T) {
	c := newCell(t)
	identity := testKey(1)
	store := &trustStore{}
	tr := c.trust(store)
	if _, err := tr.Apply(c.evidence(identity, 1, 1, 1), t0); err != nil {
		t.Fatal(err)
	}

	// A new deny list beside a team certificate of another epoch.
	e := c.evidence(identity, 1, 1, 2, "w1")
	e.TeamCertificate = c.team(identity, 4)
	restricted, err := tr.Apply(e, t0)
	wantErr(t, err, ErrScope)
	if !restricted || !tr.Denied("w1") || store.st.DenyList.Seq != 2 {
		t.Fatalf("the deny list beside a refused team certificate: restricted %v, w1 denied %v, stored %d", restricted, tr.Denied("w1"), store.st.DenyList.Seq)
	}
	if scope, _, certErr := tr.Controller(t0); certErr != nil || scope != c.scope {
		t.Fatalf("the team certificate held before = %+v, %v", scope, certErr)
	}

	// A deny list no identity key signed changes nothing; the floor beside
	// it is taken.
	e = c.evidence(testKey(2), 2, 2, 3)
	e.DenyList = c.deny(testKey(9), 3, nil)
	restricted, err = tr.Apply(e, t0)
	wantErr(t, err, ErrEvidence)
	if !restricted || store.st.FloorSeq != 2 || store.st.DenyList.Seq != 2 || !tr.Denied("w1") {
		t.Fatalf("restricted %v, floor %d, deny list %d", restricted, store.st.FloorSeq, store.st.DenyList.Seq)
	}

	// A list that names this controller, or its team, denies every worker.
	for _, change := range []func(*fleetv1.DenyList){
		func(d *fleetv1.DenyList) { d.Controllers = []string{c.scope.ControllerKey} },
		func(d *fleetv1.DenyList) { d.Teams = []string{c.scope.Team} },
	} {
		tr = c.trust(&trustStore{})
		e = c.evidence(identity, 1, 1, 1)
		e.DenyList = c.deny(identity, 1, change)
		if _, err = tr.Apply(e, t0); err != nil || !tr.Denied("w1") {
			t.Fatalf("a list that names this controller or team: %v, w1 denied %v", err, tr.Denied("w1"))
		}
	}
}

func TestTrustRefusesWhatIsNotThisCellsOrTheAnchors(t *testing.T) {
	c := newCell(t)
	identity := testKey(1)
	good := c.evidence(identity, 1, 1, 1)
	edit := func(change func(*Evidence)) Evidence {
		e := good
		change(&e)
		return e
	}
	for _, tc := range []struct {
		name string
		e    Evidence
		want error
	}{
		{"a key certificate the anchor did not sign", edit(func(e *Evidence) { e.KeyCertificate = c.keyCertificate(testKey(6), 1, identity, nil) }), ErrEvidence},
		{"a placement key", edit(func(e *Evidence) {
			e.KeyCertificate = c.keyCertificate(c.root, 1, identity, func(k *fleetv1.KeyCertificate) { k.Purpose = fleetv1.PurposePlacement })
		}), ErrEvidence},
		{"a key of another cell", edit(func(e *Evidence) {
			e.KeyCertificate = c.keyCertificate(c.root, 1, identity, func(k *fleetv1.KeyCertificate) { k.CellID = "cell-2" })
		}), ErrScope},
		{"a key certificate not yet in its dates", edit(func(e *Evidence) {
			e.KeyCertificate = c.keyCertificate(c.root, 1, identity, func(k *fleetv1.KeyCertificate) { k.IssuedAt = signed.At(t0.Add(time.Second)) })
		}), ErrCertificate},
		{"a key certificate past its dates", edit(func(e *Evidence) {
			e.KeyCertificate = c.keyCertificate(c.root, 1, identity, func(k *fleetv1.KeyCertificate) { k.NotAfter = signed.At(t0) })
		}), ErrCertificate},
		{"a key below the floor beside it", edit(func(e *Evidence) { e.Floor = c.floor(2) }), ErrStale},
		{"no floor", edit(func(e *Evidence) { e.Floor = "" }), ErrEvidence},
		{"a floor an identity key signed", edit(func(e *Evidence) {
			e.Floor = seal(t, identity, signed.Floor, fleetv1.Floor{Version: fleetv1.Version, Operator: "op", Purpose: fleetv1.PurposeIdentity, CellID: "cell-1", MinSeq: 1})
		}), ErrEvidence},
		{"no deny list", edit(func(e *Evidence) { e.DenyList = "" }), ErrEvidence},
		{"a deny list of another cell", edit(func(e *Evidence) { e.DenyList = c.deny(identity, 1, func(d *fleetv1.DenyList) { d.CellID = "cell-2" }) }), ErrScope},
		{"a deny list dated ahead", edit(func(e *Evidence) {
			e.DenyList = c.deny(identity, 1, func(d *fleetv1.DenyList) { d.IssuedAt = signed.At(t0.Add(time.Minute)) })
		}), ErrEvidence},
		{"a team certificate another key signed", edit(func(e *Evidence) { e.TeamCertificate = c.team(testKey(2), 3) }), ErrEvidence},
	} {
		tr := c.trust(&trustStore{})
		if _, err := tr.Apply(tc.e, t0); !errors.Is(err, tc.want) {
			t.Errorf("Apply with %s = %v, want %v", tc.name, err, tc.want)
		}
		// Either part refused keeps a link from opening: the controller
		// has no certificate, or every worker is denied.
		if _, _, err := tr.Controller(t0); err == nil && !tr.Denied("w1") {
			t.Errorf("after %s the controller is certified and w1 is not denied", tc.name)
		}
	}
	if _, err := NewTrust(TrustConfig{Anchor: public(c.root), Scope: c.scope, HostKey: public(c.host)}); err == nil {
		t.Error("NewTrust took a config with no store")
	}
	other := &trustStore{found: true, st: TrustState{Version: stateVersion, KeyCertificate: c.keyCertificate(testKey(6), 1, identity, nil)}}
	if _, err := NewTrust(TrustConfig{Anchor: public(c.root), Scope: c.scope, HostKey: public(c.host), Store: other}); err == nil {
		t.Error("NewTrust started from a stored key another anchor certified")
	}
}

func TestAFailedTrustWriteDeniesEverything(t *testing.T) {
	c := newCell(t)
	identity := testKey(1)
	store := &trustStore{}
	tr := c.trust(store)
	if _, err := tr.Apply(c.evidence(identity, 1, 1, 1), t0); err != nil {
		t.Fatal(err)
	}
	store.failSave = true
	restricted, err := tr.Apply(c.evidence(identity, 1, 1, 2, "w9"), t0)
	if err == nil || !restricted {
		t.Fatalf("Apply with a failing store = %v, %v", restricted, err)
	}
	if _, _, err = tr.Controller(t0); keys(tr, t0) != 0 || !tr.Denied("w1") || err == nil {
		t.Fatalf("after a failed write: %d keys, w1 denied %v, controller %v", keys(tr, t0), tr.Denied("w1"), err)
	}
	// A restart finds the list of before the write, never less.
	if again := c.trust(store); again.Denied("w1") || store.st.DenyList.Seq != 1 {
		t.Fatalf("the stored state after a failed write: deny list %d", store.st.DenyList.Seq)
	}
	store.failSave = false
	if _, err = tr.Apply(c.evidence(identity, 1, 1, 2, "w9"), t0); err != nil {
		t.Fatal(err)
	}
	if keys(tr, t0) != 1 || tr.Denied("w1") || !tr.Denied("w9") {
		t.Fatalf("after the write succeeded: %d keys, w1 denied %v, w9 denied %v", keys(tr, t0), tr.Denied("w1"), tr.Denied("w9"))
	}
}

// A floor the anchor signed for this cell is taken and kept whatever the
// key certificate beside it is: the key the floor retires signs nothing
// more, here or after a restart, and evidence from before the floor is
// refused. What was denied stays denied. A floor that does not verify
// moves nothing.
func TestAHigherFloorOutlivesARefusedKey(t *testing.T) {
	c := newCell(t)
	first := testKey(1)
	for name, key := range map[string]string{
		"a key certificate another root signed": c.keyCertificate(testKey(6), 2, testKey(2), nil),
		"the key the floor retires":             c.keyCertificate(c.root, 1, first, nil),
		"a key certificate past its dates":      c.keyCertificate(c.root, 2, testKey(2), func(k *fleetv1.KeyCertificate) { k.NotAfter = signed.At(t0) }),
		"no key certificate":                    "",
	} {
		store := &trustStore{}
		tr := c.trust(store)
		if _, err := tr.Apply(c.evidence(first, 1, 1, 1, "w9"), t0); err != nil {
			t.Fatal(err)
		}
		e := c.evidence(testKey(2), 2, 2, 2, "w9")
		e.KeyCertificate = key
		restricted, err := tr.Apply(e, t0)
		if err == nil || !restricted || store.st.FloorSeq != 2 {
			t.Errorf("%s beside a higher floor: restricted %v, stored floor %d, %v", name, restricted, store.st.FloorSeq, err)
		}
		for _, held := range []*Trust{tr, c.trust(store)} {
			if keys(held, t0) != 0 || !held.Denied("w9") || held.st.DenyList == nil || held.st.DenyList.Seq != 1 {
				t.Errorf("%s: %d keys in force, w9 denied %v, list held %+v", name, keys(held, t0), held.Denied("w9"), held.st.DenyList)
			}
			if _, err = held.Apply(c.evidence(first, 1, 1, 1, "w9"), t0); !errors.Is(err, ErrStale) {
				t.Errorf("%s: the evidence of before the floor = %v", name, err)
			}
		}
		// The key at the floor is taken afterwards, with its list.
		if _, err = tr.Apply(c.evidence(testKey(2), 2, 2, 2, "w9"), t0); err != nil || keys(tr, t0) != 1 {
			t.Errorf("%s: the whole evidence at the new floor: %v, %d keys", name, err, keys(tr, t0))
		}
	}

	store := &trustStore{}
	tr := c.trust(store)
	if _, err := tr.Apply(c.evidence(first, 1, 1, 1), t0); err != nil {
		t.Fatal(err)
	}
	for name, floor := range map[string]string{
		"a floor an identity key signed": seal(t, first, signed.Floor, fleetv1.Floor{Version: fleetv1.Version, Operator: "op", Purpose: fleetv1.PurposeIdentity, CellID: "cell-1", MinSeq: 2}),
		"a floor of another cell":        seal(t, c.root, signed.Floor, fleetv1.Floor{Version: fleetv1.Version, Operator: "op", Purpose: fleetv1.PurposeIdentity, CellID: "cell-2", MinSeq: 2}),
		"a floor for placement keys":     seal(t, c.root, signed.Floor, fleetv1.Floor{Version: fleetv1.Version, Operator: "op", Purpose: fleetv1.PurposePlacement, CellID: "cell-1", MinSeq: 2}),
	} {
		e := c.evidence(testKey(2), 2, 2, 2)
		e.Floor = floor
		if restricted, err := tr.Apply(e, t0); err == nil || restricted || store.st.FloorSeq != 1 || keys(tr, t0) != 1 {
			t.Errorf("%s: restricted %v, stored floor %d, %d keys, %v", name, restricted, store.st.FloorSeq, keys(tr, t0), err)
		}
	}
}

// The team certificate a worker is shown is the one that verified, as it
// was signed, and none while no identity key in force signed it.
func TestTheTeamCertificateShownIsTheOneThatVerified(t *testing.T) {
	c := newCell(t)
	identity := testKey(1)
	store := &trustStore{}
	tr := c.trust(store)
	if doc, err := tr.TeamCertificate(t0); doc != "" || err == nil {
		t.Fatalf("with no evidence: %q, %v", doc, err)
	}
	if _, err := tr.Apply(c.evidence(identity, 1, 1, 1), t0); err != nil {
		t.Fatal(err)
	}
	for when, held := range map[string]*Trust{"after the evidence": tr, "after a restart": c.trust(store)} {
		if doc, err := held.TeamCertificate(t0); doc != c.team(identity, 3) || err != nil {
			t.Fatalf("%s: %q, %v", when, doc, err)
		}
	}
	// Past the identity key's own dates nothing is shown.
	doc, err := tr.TeamCertificate(t0.Add(48 * time.Hour))
	wantErr(t, err, ErrEvidence)
	if doc != "" {
		t.Fatalf("a certificate no key in force signed was shown: %q", doc)
	}
	// A floor that retires the key retires the certificate it signed.
	second := testKey(2)
	e := c.evidence(second, 2, 2, 2)
	e.TeamCertificate = c.team(identity, 3)
	_, err = tr.Apply(e, t0)
	wantErr(t, err, ErrEvidence)
	doc, err = tr.TeamCertificate(t0)
	wantErr(t, err, ErrEvidence)
	if doc != "" {
		t.Fatalf("the certificate of a retired key was shown: %q", doc)
	}
}
