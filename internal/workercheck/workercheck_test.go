package workercheck

import (
	"crypto/ed25519"
	"crypto/rand"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/workercheck/checktest"
	placementv1 "github.com/3xDevOps/cloudfield/wire/placement/v1"
	"github.com/3xDevOps/cloudfield/wire/signed"
)

var t0 = time.Date(2026, 12, 18, 12, 0, 0, 0, time.UTC)

type signers struct{ identity, placement ed25519.PrivateKey }

func reopen(t *testing.T, store Store, s signers) *Worker {
	t.Helper()
	w, err := New(Config{
		Cell: "c", Worker: "w", Store: store,
		Identity: s.identity.Public().(ed25519.PublicKey), Placement: s.placement.Public().(ed25519.PublicKey),
	})
	if err != nil {
		t.Fatal(err)
	}
	return w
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
		Version: 1, Cell: "c", Team: "taaaaaaaaaaaa", Controller: "ctl", HostKey: []byte("k"), Epoch: 1,
		IssuedAt: signed.At(t0), NotAfter: signed.At(t0.Add(time.Hour)),
	})
	l, _, err := w.OpenLink(cert, []byte("k"), t0)
	if err != nil {
		t.Fatal(err)
	}
	return l
}

func (s signers) grant(t *testing.T, n int, session string) string {
	t.Helper()
	doc, err := placementv1.Sign(s.placement, placementv1.Grant{
		Version: 1, Cell: "c", Worker: "w", Team: "taaaaaaaaaaaa", Controller: "ctl", Epoch: 1, Session: session, Kind: "session", Generation: 1,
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
	order := checktest.Sign(s.identity, signed.ServeOrder, ServeOrder{Version: 1, Cell: "c", Worker: "w", Team: "taaaaaaaaaaaa", Epoch: 1, Seq: 1})
	if _, err := w.ServeOrder(SourceFleet, order); err != nil {
		t.Fatal(err)
	}
}

func TestFileStoreSurvivesRestart(t *testing.T) {
	store := FileStore{Path: filepath.Join(t.TempDir(), "worker.json")}
	s := keys(t)
	w := reopen(t, store, s)
	s.serve(t, w)
	grant := s.grant(t, 1, "s1")
	if _, err := w.Create(s.link(t, w), grant, ask("s1"), Shape{}, t0); err != nil {
		t.Fatal(err)
	}

	w = reopen(t, store, s)
	l := s.link(t, w)
	if rec, err := w.VM(l, "s1"); err != nil || rec.Grant != "grant00000000001" {
		t.Fatalf("the record after a restart: %+v, %v", rec, err)
	}
	if made, err := w.Create(l, grant, ask("s1"), Shape{}, t0); err != nil || !made.Repeat {
		t.Fatalf("the journaled grant after a restart: %+v, %v", made, err)
	}
	if left, _ := filepath.Glob(store.Path + ".*"); len(left) != 0 {
		t.Errorf("temporary files left: %v", left)
	}

	if err := os.WriteFile(store.Path, []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := New(Config{Cell: "c", Worker: "w", Store: store,
		Identity: s.identity.Public().(ed25519.PublicKey), Placement: s.placement.Public().(ed25519.PublicKey)}); err == nil {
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
	if _, err := w.Create(l, s.grant(t, 1, "s1"), ask("s1"), Shape{}, t0); err == nil {
		t.Fatal("a create went on without its journal entry")
	}
	if _, err := w.VM(l, "s1"); !errors.Is(err, ErrNoSuchSession) {
		t.Errorf("the refused create left a record: %v", err)
	}
	store.fail = false
	if made, err := w.Create(l, s.grant(t, 1, "s1"), ask("s1"), Shape{}, t0); err != nil || made.Repeat {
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
			made, err := w.Create(l, grant, ask("s1"), Shape{}, t0)
			_, _ = w.Create(l, others[i], ask(fmt.Sprintf("s-%d", i)), Shape{}, t0)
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
