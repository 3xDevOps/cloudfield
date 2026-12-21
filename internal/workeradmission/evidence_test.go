package workeradmission

import (
	"crypto/ed25519"
	"errors"
	"path/filepath"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/workercheck"
	fleetv1 "github.com/3xDevOps/cloudfield/wire/fleet/v1"
	placementv1 "github.com/3xDevOps/cloudfield/wire/placement/v1"
	"github.com/3xDevOps/cloudfield/wire/signed"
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
	h := newHarness(t)
	cfg := h.config(c.scope)
	cfg.Denied = tr.Denied
	r, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	links, err := NewLinks[*conn](LinksConfig{Reader: r, Identity: tr.Identity, Controller: tr.Controller, Held: func() bool { return false }, Now: func() time.Time { return t0 }})
	if err != nil {
		t.Fatal(err)
	}
	row := func(worker string) Entry {
		return Entry{Worker: worker, Action: Assign, OrderEpoch: c.scope.Epoch, OrderSeq: 5, OrderRef: ref(worker, Assign, 5)}
	}
	req, err := r.Begin("chan-1")
	if err != nil {
		t.Fatal(err)
	}
	v := &View{Scope: c.scope, Head: h712, IssuedAt: t0, ExpiresAt: t0.Add(MaxLife), Complete: true, Workers: []Entry{row("w1"), row("w9")}}
	if err = r.Apply(Response{Channel: req.Channel, Peer: pinned, Nonce: req.Nonce, Scope: c.scope, Kind: Current, Head: h712, View: v}); err != nil {
		t.Fatal(err)
	}
	presents := func(worker string, seed byte) Presented {
		return Presented{
			PeerKey: public(testKey(seed)),
			MachineCertificate: seal(t, identity, signed.MachineCertificate, fleetv1.MachineCertificate{
				Version: fleetv1.Version, Operator: c.scope.Operator, CellID: c.scope.Cell, WorkerID: worker,
				PublicKey: placementv1.ControllerName(public(testKey(seed))), Classes: []string{},
				IssuedAt: signed.At(t0.Add(-time.Hour)), NotAfter: signed.At(t0.Add(23 * time.Hour)),
			}),
			OrderAction: Assign, OrderRef: ref(worker, Assign, 5), OrderEpoch: c.scope.Epoch, OrderSeq: 5,
		}
	}
	on := &conn{}
	if _, err = links.Open(presents("w1", 11), on, on.shut); err != nil {
		t.Fatal(err)
	}
	_, err = links.Open(presents("w9", 19), on, on.shut)
	wantErr(t, err, ErrDenied)

	// A deny list that now names w1 ends its link at the next review.
	if restricted, err = tr.Apply(c.evidence(identity, 1, 1, 2, "w1", "w9"), t0); err != nil || !restricted {
		t.Fatalf("Apply = %v, %v", restricted, err)
	}
	links.Review()
	if on.shuts != 1 {
		t.Fatalf("the link of a worker the deny list names was shut %d times", on.shuts)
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
