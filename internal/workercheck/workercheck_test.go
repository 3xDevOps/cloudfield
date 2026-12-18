package workercheck

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/fleetlink"
	"github.com/3xDevOps/cloudfield/internal/operator"
	"github.com/3xDevOps/cloudfield/internal/teamkey"
	"github.com/3xDevOps/cloudfield/internal/workercheck/checktest"
	limitsv1 "github.com/3xDevOps/cloudfield/wire/limits/v1"
	placementv1 "github.com/3xDevOps/cloudfield/wire/placement/v1"
	"github.com/3xDevOps/cloudfield/wire/signed"
)

var t0 = time.Date(2026, 12, 18, 12, 0, 0, 0, time.UTC)

// controller is the test controller's public key, all zero bytes, as a
// team certificate writes it.
var controller = base64.RawURLEncoding.EncodeToString(make([]byte, ed25519.PublicKeySize))

// A worker's readers are the fleet link's hooks.
var _ = func(w *Worker) fleetlink.Options {
	return fleetlink.Options{
		ApplyPolicy: w.ApplyPolicy, ApplyAssignment: w.ApplyAssignment, RemoveTeam: w.RemoveTeam,
		ApplyDenyList: w.ApplyDenyList, StaleLimits: w.StaleLimits,
	}
}

var _ Enforcer = (*SliceEnforcer)(nil)

type signers struct{ identity, placement ed25519.PrivateKey }

func reopen(t *testing.T, store Store, s signers) *Worker {
	t.Helper()
	w, err := New(s.config(store))
	if err != nil {
		t.Fatal(err)
	}
	return w
}

type noMachine struct{}

func (noMachine) TeamLimits(context.Context, teamkey.Key, operator.Limits) error { return nil }
func (noMachine) CellSettings(context.Context, Settings) error                   { return nil }
func (noMachine) TeamRemoved(context.Context, teamkey.Key) error                 { return nil }

func (s signers) config(store Store) Config {
	only := func(key ed25519.PrivateKey) func(time.Time) []ed25519.PublicKey {
		return func(time.Time) []ed25519.PublicKey { return []ed25519.PublicKey{key.Public().(ed25519.PublicKey)} }
	}
	return Config{
		Operator: "o", Cell: "c", Worker: "w", Store: store, Enforcer: noMachine{},
		Identity: only(s.identity), Placement: only(s.placement),
	}
}

func keys(t *testing.T) signers {
	t.Helper()
	_, identity, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	_, placement, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	return signers{identity, placement}
}

func (s signers) link(t *testing.T, w *Worker) *Link {
	t.Helper()
	cert := checktest.Sign(s.identity, signed.TeamCertificate, TeamCertificate{
		Version: 1, Operator: "o", CellID: "c", TeamID: "taaaaaaaaaaaa", Epoch: 1, PublicKey: controller,
		IssuedAt: signed.At(t0), NotAfter: signed.At(t0.Add(time.Hour)),
	})
	l, _, err := w.OpenLink(cert, make([]byte, ed25519.PublicKeySize), t0)
	if err != nil {
		t.Fatal(err)
	}
	return l
}

func (s signers) grant(t *testing.T, n int, session string) string {
	t.Helper()
	doc, err := placementv1.Sign(s.placement, placementv1.Grant{
		Version: 1, Cell: "c", Worker: "w", Team: "taaaaaaaaaaaa", Controller: controller, Epoch: 1, Session: session, Kind: "session", Generation: 1,
		Shape: Shape{CPUMillis: 1, MemoryBytes: 1}, EndBy: signed.At(t0.Add(time.Hour)),
		GrantID: fmt.Sprintf("grant%011d", n), IssuedAt: signed.At(t0), CreateBy: signed.At(t0.Add(time.Minute)),
	})
	if err != nil {
		t.Fatal(err)
	}
	return doc
}

func ask(session string) Request {
	return Request{Session: session, Kind: "session", Shape: Shape{CPUMillis: 1, MemoryBytes: 1}, EndsAt: t0.Add(time.Hour)}
}

func (s signers) serve(t *testing.T, w *Worker) {
	t.Helper()
	order := checktest.Sign(s.identity, signed.ServeOrder, ServeOrder{
		Version: 1, Operator: "o", CellID: "c", WorkerID: "w", TeamID: "taaaaaaaaaaaa", Epoch: 1, Action: ActionAssign, Address: "a:1", Seq: 1, IssuedAt: signed.At(t0),
	})
	identity := []ed25519.PublicKey{s.identity.Public().(ed25519.PublicKey)}
	if err := w.ApplyAssignment(context.Background(), "o", "c", string(signed.ServeOrder), order, identity, t0); err != nil {
		t.Fatal(err)
	}
}

func TestFileStoreSurvivesRestart(t *testing.T) {
	store := FileStore{Path: filepath.Join(t.TempDir(), "worker.json")}
	s := keys(t)
	w := reopen(t, store, s)
	s.serve(t, w)
	grant := s.grant(t, 1, "s1")
	if _, err := w.Create(s.link(t, w), grant, ask("s1"), t0); err != nil {
		t.Fatal(err)
	}
	_, limitsKey, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	policy := func(w *Worker, kind signed.Kind, doc any) error {
		return w.ApplyPolicy(context.Background(), "o", "c", string(kind), checktest.Sign(limitsKey, kind, doc),
			[]ed25519.PublicKey{limitsKey.Public().(ed25519.PublicKey)}, t0)
	}
	limits := limitsv1.Document{
		Version: 1, MinReader: 1, Operator: "o", TeamID: "taaaaaaaaaaaa", Seq: 4, IssuedAt: signed.At(t0), NotAfter: signed.At(t0.Add(time.Hour)),
		Limits: operator.Limits{VCPUs: 2}, Hold: &limitsv1.Hold{ReasonCode: "review"},
	}
	unload := int64(0)
	settings := SettingsDocument{
		Version: 1, MinReader: 1, Operator: "o", CellID: "c", Seq: 4, IssuedAt: signed.At(t0), NotAfter: signed.At(t0.Add(time.Hour)),
		Settings: Settings{VMUnloadSeconds: &unload},
	}
	if err := errors.Join(policy(w, signed.Limits, limits), policy(w, signed.Settings, settings)); err != nil {
		t.Fatal(err)
	}

	w = reopen(t, store, s)
	l := s.link(t, w)
	// What was read back from the file is the document that was stored:
	// each one again is no conflict, and the serve order again no change.
	s.serve(t, w)
	if err := errors.Join(policy(w, signed.Limits, limits), policy(w, signed.Settings, settings)); err != nil {
		t.Errorf("the stored documents again after a restart: %v", err)
	}
	limits.Limits.VCPUs = 3
	settings.Settings.VMUnloadSeconds = nil
	if err := policy(w, signed.Limits, limits); !errors.Is(err, ErrConflict) {
		t.Errorf("other limits under the stored number: %v", err)
	}
	if err := policy(w, signed.Settings, settings); !errors.Is(err, ErrConflict) {
		t.Errorf("settings without the stored zero under the stored number: %v", err)
	}
	if _, err := w.Create(l, s.grant(t, 2, "s2"), ask("s2"), t0); !errors.Is(err, ErrHeld) {
		t.Errorf("a create under the stored hold: %v", err)
	}
	if rec, err := w.VM(l, "s1"); err != nil || rec.Grant != "grant00000000001" {
		t.Fatalf("the record after a restart: %+v, %v", rec, err)
	}
	if made, err := w.Create(l, grant, ask("s1"), t0); err != nil || !made.Repeat {
		t.Fatalf("the journaled grant after a restart: %+v, %v", made, err)
	}
	if left, _ := filepath.Glob(store.Path + ".*"); len(left) != 0 {
		t.Errorf("temporary files left: %v", left)
	}

	if err := os.WriteFile(store.Path, []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := New(s.config(store)); err == nil {
		t.Error("a worker started on a state file it cannot read")
	}
}

type failingStore struct {
	State
	fail bool
}

func (f *failingStore) Load() (State, error) { return f.State, nil }

func (f *failingStore) Save(s State) error {
	if f.fail {
		return errors.New("disk full")
	}
	f.State = s
	return nil
}

// A create whose journal write fails is refused and leaves no record, so
// the caller never starts a VM the journal does not hold.
func TestCreateNeedsTheJournal(t *testing.T) {
	store := &failingStore{}
	s := keys(t)
	w := reopen(t, store, s)
	s.serve(t, w)
	l := s.link(t, w)
	store.fail = true
	if _, err := w.Create(l, s.grant(t, 1, "s1"), ask("s1"), t0); err == nil {
		t.Fatal("a create went on without its journal entry")
	}
	if _, err := w.VM(l, "s1"); !errors.Is(err, ErrNoSuchSession) {
		t.Errorf("the refused create left a record: %v", err)
	}
	store.fail = false
	if made, err := w.Create(l, s.grant(t, 1, "s1"), ask("s1"), t0); err != nil || made.Repeat {
		t.Errorf("the same grant once the journal works: %+v, %v", made, err)
	}
}

// One grant presented many times at once is journaled by exactly one of
// them.
func TestCreateOnceUnderRace(t *testing.T) {
	s := keys(t)
	w := reopen(t, &failingStore{}, s)
	s.serve(t, w)
	l := s.link(t, w)
	grant := s.grant(t, 1, "s1")
	others := make([]string, 32)
	for i := range others {
		others[i] = s.grant(t, 100+i, fmt.Sprintf("s-%d", i))
	}
	var (
		wg    sync.WaitGroup
		mu    sync.Mutex
		first int
	)
	for i := range 32 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			made, err := w.Create(l, grant, ask("s1"), t0)
			_, _ = w.Create(l, others[i], ask(fmt.Sprintf("s-%d", i)), t0)
			mu.Lock()
			defer mu.Unlock()
			if err == nil && !made.Repeat {
				first++
			}
		}()
	}
	wg.Wait()
	if first != 1 {
		t.Errorf("%d presentations of one grant were told to start a VM, want 1", first)
	}
	if list, _ := w.List(l); len(list) != 33 {
		t.Errorf("%d records, want 33", len(list))
	}
}

// A state file written before limits documents came from the wire module
// holds them in the same form: it loads, and is written back unchanged.
func TestFileStoreReadsLimitsStoredBefore(t *testing.T) {
	const before = `{"deny":{"version":0,"operator":"","cell_id":"","seq":0,"issued_at":"0001-01-01T00:00:00Z","controllers":null,"workers":null,"teams":null},` +
		`"limits":{"taaaaaaaaaaaa":{"version":1,"min_reader":1,"operator":"o","team_id":"taaaaaaaaaaaa","seq":4,` +
		`"issued_at":"2026-01-02T03:04:05Z","not_after":"2026-01-02T04:04:05Z","limits":{"vcpus":2,"memory_bytes":4294967296},"hold":{"reason_code":"review"}}}}`
	store := FileStore{Path: filepath.Join(t.TempDir(), "worker.json")}
	if err := os.WriteFile(store.Path, []byte(before), 0o600); err != nil {
		t.Fatal(err)
	}
	state, err := store.Load()
	if err != nil {
		t.Fatal(err)
	}
	doc := state.Limits["taaaaaaaaaaaa"]
	if doc.Seq != 4 || doc.Limits.VCPUs != 2 || doc.Limits.MemoryBytes != 4<<30 || doc.Hold == nil || doc.Hold.ReasonCode != "review" ||
		!doc.NotAfter.Equal(time.Date(2026, 1, 2, 4, 4, 5, 0, time.UTC)) {
		t.Fatalf("limits = %+v", doc)
	}
	if err = store.Save(state); err != nil {
		t.Fatal(err)
	}
	after, err := os.ReadFile(store.Path)
	if err != nil || string(after) != before {
		t.Fatalf("written back as\n%s\nwant\n%s\n%v", after, before, err)
	}
}
