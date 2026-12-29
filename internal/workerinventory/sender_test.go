package workerinventory

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"encoding/base64"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/operator"
	"github.com/cloudfield-ai/cloudfield/internal/teamkey"
	"github.com/cloudfield-ai/cloudfield/internal/workercheck"
	"github.com/cloudfield-ai/cloudfield/internal/workercheck/checktest"
	inventoryv1 "github.com/cloudfield-ai/cloudfield/wire/inventory/v1"
	placementv1 "github.com/cloudfield-ai/cloudfield/wire/placement/v1"
	"github.com/cloudfield-ai/cloudfield/wire/signed"
)

const (
	teamA = "tabcdefghijkl"
	teamB = "tmnopqrstuvwx"
)

var start = time.Date(2027, 1, 15, 8, 0, 0, 0, time.UTC)

func seeded(seed byte) ed25519.PrivateKey {
	return ed25519.NewKeyFromSeed(bytes.Repeat([]byte{seed}, ed25519.SeedSize))
}

func public(key ed25519.PrivateKey) ed25519.PublicKey { return key.Public().(ed25519.PublicKey) }

func enrolled() Enrolment {
	return Enrolment{
		Enrolment: inventoryv1.Enrolment{Operator: "o", Cell: "c1", Worker: "w1", Certificate: inventoryv1.CertificateDigest("certificate")},
		Key:       seeded(5),
		NotAfter:  start.Add(48 * time.Hour),
	}
}

type noMachine struct{}

func (noMachine) TeamLimits(context.Context, teamkey.Key, operator.Limits) error { return nil }
func (noMachine) CellSettings(context.Context, workercheck.Settings) error       { return nil }
func (noMachine) TeamRemoved(context.Context, teamkey.Key) error                 { return nil }

// memory is a store for a journal too long to write to a file at every
// event.
type memory struct{ state workercheck.State }

func (m *memory) Load() (workercheck.State, error) { return m.state, nil }
func (m *memory) Save(s workercheck.State) error   { m.state = s; return nil }

func onDisk(t *testing.T) workercheck.Store {
	return workercheck.FileStore{Path: filepath.Join(t.TempDir(), "worker.json")}
}

// flaky fails every Save while failing is true.
type flaky struct {
	workercheck.Store
	failing *bool
}

func (f flaky) Save(s workercheck.State) error {
	if *f.failing {
		return errors.New("disk full")
	}
	return f.Store.Save(s)
}

// world is one worker's journal, its clock and the service it reports to.
type world struct {
	t       *testing.T
	store   workercheck.Store
	clock   time.Time
	failing bool
	made    int
	service *service
}

func newWorld(t *testing.T, store workercheck.Store) *world {
	w := &world{t: t, clock: start}
	w.store = flaky{Store: store, failing: &w.failing}
	w.service = &service{
		t: t, key: public(enrolled().Key), enrolled: enrolled().Enrolment, now: func() time.Time { return w.clock },
		challenge: map[string]string{}, nonces: map[string]bool{},
	}
	return w
}

// boot is the worker as it starts on its journal, with a sender that
// remembers nothing.
func (w *world) boot() (*workercheck.Worker, *Sender) {
	w.t.Helper()
	worker, err := workercheck.New(workercheck.Config{
		Operator: "o", Cell: "c1", Worker: "w1", Store: w.store, Enforcer: noMachine{}, StatementCreates: true,
		Identity:       func(time.Time) []ed25519.PublicKey { return []ed25519.PublicKey{public(seeded(3))} },
		Placement:      func(time.Time) []ed25519.PublicKey { return []ed25519.PublicKey{public(seeded(1))} },
		InventoryClock: func() time.Time { return w.clock },
	})
	if err != nil {
		w.t.Fatal(err)
	}
	return worker, New(worker, w.service, func() time.Time { return w.clock })
}

// link assigns team to the worker and opens its controller's link.
func (w *world) link(worker *workercheck.Worker, team string) *workercheck.Link {
	w.t.Helper()
	identity := seeded(3)
	order := checktest.Sign(identity, signed.ServeOrder, workercheck.ServeOrder{
		Version: 1, Operator: "o", CellID: "c1", WorkerID: "w1", TeamID: team, Epoch: 7,
		Action: workercheck.ActionAssign, Address: "controller.example.test:443", Seq: 4, IssuedAt: signed.At(start.Add(-10 * time.Second)),
	})
	err := worker.ApplyAssignment(context.Background(), "o", "c1", string(signed.ServeOrder), order, []ed25519.PublicKey{public(identity)}, w.clock)
	if err != nil {
		w.t.Fatal(err)
	}
	host := public(seeded(2))
	certificate := checktest.Sign(identity, signed.TeamCertificate, workercheck.TeamCertificate{
		Version: 1, Operator: "o", CellID: "c1", TeamID: team, Epoch: 7, PublicKey: placementv1.ControllerName(host),
		IssuedAt: signed.At(start.Add(-time.Minute)), NotAfter: signed.At(start.Add(23 * time.Hour)),
	})
	l, _, err := worker.OpenLink(certificate, host, w.clock)
	if err != nil {
		w.t.Fatal(err)
	}
	return l
}

// create makes generation of session for l's team under its serve order.
// A generation after the first takes the place of the one before, which
// the journal ends.
func (w *world) create(worker *workercheck.Worker, l *workercheck.Link, session string, generation int64) {
	w.t.Helper()
	w.made++
	r := workercheck.Request{
		Session: session, Kind: "session", Class: "standard",
		Shape: workercheck.Shape{CPUMillis: 1000, MemoryBytes: 1 << 30}, EndsAt: w.clock.Add(time.Hour),
	}
	doc, err := placementv1.SignStatement(seeded(2), placementv1.Statement{
		Version: 1, Cell: "c1", Worker: "w1", Team: l.Team.String(), Epoch: 7, Under: placementv1.UnderOrder, Seq: 4,
		Session: session, Kind: r.Kind, Class: r.Class, Generation: generation, Shape: r.Shape, EndBy: signed.At(r.EndsAt),
		CreateID: fmt.Sprintf("create%010d", w.made), IssuedAt: signed.At(w.clock.Add(-10 * time.Second)), CreateBy: signed.At(w.clock.Add(50 * time.Second)),
	})
	if err != nil {
		w.t.Fatal(err)
	}
	made, err := worker.CreateUnderOrder(l, doc, r, w.clock)
	if err != nil || made.Repeat {
		w.t.Fatalf("create of %.20s generation %d: %+v, %v", session, generation, made, err)
	}
}

// kept is the number of events the journal still holds after the one
// numbered after. It fails the test when the journal has forgotten that
// one.
func (w *world) kept(worker *workercheck.Worker, after uint64) int {
	w.t.Helper()
	c, err := worker.CaptureInventory(after, w.clock)
	if err != nil {
		w.t.Fatalf("the journal no longer answers after event %d: %v", after, err)
	}
	return len(c.Snapshot.Events)
}

// forgot checks the journal holds no event at or before through, and none
// after it.
func (w *world) forgot(worker *workercheck.Worker, through uint64) {
	w.t.Helper()
	if n := w.kept(worker, through); n != 0 {
		w.t.Fatalf("the journal holds %d events after %d", n, through)
	}
	if through == 0 {
		return
	}
	if _, err := worker.CaptureInventory(through-1, w.clock); !errors.Is(err, workercheck.ErrInventory) {
		w.t.Fatalf("the journal still holds event %d: %v", through, err)
	}
}

// journal is what the worker has on disk of its inventory.
func (w *world) journal() workercheck.InventoryJournal {
	w.t.Helper()
	state, err := w.store.Load()
	if err != nil || state.Inventory == nil {
		w.t.Fatalf("no journal is stored: %v", err)
	}
	return *state.Inventory
}

// unanswered publishes over a link that is cut as the last part of the
// snapshot arrives, and returns the header that leaves in the journal.
// applies says whether the service settled the snapshot before the cut.
func (w *world) unanswered(sender *Sender, applies bool) inventoryv1.Header {
	w.t.Helper()
	cut := errors.New("the link is cut")
	w.service.ignore = func(inventoryv1.Header) bool { return !applies }
	w.service.lose = func(inventoryv1.Header) bool { w.service.down = cut; return true }
	if err := sender.Publish(context.Background(), enrolled()); !errors.Is(err, cut) {
		w.t.Fatalf("Publish over a cut link: %v", err)
	}
	w.service.down, w.service.ignore, w.service.lose = nil, nil, nil
	sent := w.journal().Sent
	if sent == nil || len(w.service.asked) != 1 {
		w.t.Fatalf("the journal stores %+v after %v", sent, w.service.asked)
	}
	return *sent
}

// service is a fleet service for one worker, kept in memory. It reads
// every message with the protocol's own checks and settles a snapshot, or
// stages a batch, whole or not at all.
type service struct {
	t        *testing.T
	key      ed25519.PublicKey
	enrolled inventoryv1.Enrolment
	now      func() time.Time

	applied   inventoryv1.Applied
	staged    inventoryv1.Staged
	challenge map[string]string
	nonces    map[string]bool
	minted    int
	parts     []inventoryv1.Part
	chain     []inventoryv1.Event

	// events are those of every settled snapshot, in the order settled.
	events   []inventoryv1.Event
	holdings []inventoryv1.Holding
	// asked is the op and what it is for of each request answered.
	asked []string
	// posted counts parts whose proof held; snapshots, batches and
	// dropped count uploads settled, staged, and chains given up for a
	// batch that followed none.
	posted, snapshots, batches, dropped int
	inside                              atomic.Int32

	// down, when set, is the answer to everything.
	down error
	// refuse, when it returns an error, is the answer to a request.
	refuse func(inventoryv1.Request) error
	// reply and answer change what the service says.
	reply  func(inventoryv1.Reply) inventoryv1.Reply
	answer func(inventoryv1.Settlement) inventoryv1.Settlement
	// before runs as a part arrives.
	before func(inventoryv1.Proof)
	// ignore has the service take an upload's last part and do nothing
	// with the upload; lose has it do everything and lose the answer.
	ignore, lose func(inventoryv1.Header) bool
}

func (s *service) enter() func() {
	if s.inside.Add(1) != 1 {
		s.t.Error("two messages reached the service at once")
	}
	return func() { s.inside.Add(-1) }
}

func (s *service) Request(_ context.Context, body inventoryv1.RequestBody) (inventoryv1.Reply, error) {
	defer s.enter()()
	if s.down != nil {
		return inventoryv1.Reply{}, s.down
	}
	r, err := inventoryv1.OpenRequest(body.Request, s.key)
	if err != nil {
		return inventoryv1.Reply{}, err
	}
	if err = r.Check(s.enrolled, r.Op, s.now()); err != nil {
		return inventoryv1.Reply{}, err
	}
	if body.WorkerID != s.enrolled.Worker || s.nonces[r.Nonce] {
		s.t.Errorf("request for %q with nonce %s, seen before: %v", body.WorkerID, r.Nonce, s.nonces[r.Nonce])
	}
	s.nonces[r.Nonce] = true
	s.asked = append(s.asked, strings.TrimSpace(r.Op+" "+r.For))
	if s.refuse != nil {
		if err = s.refuse(r); err != nil {
			return inventoryv1.Reply{}, err
		}
	}
	reply := inventoryv1.Reply{Nonce: r.Nonce, Applied: s.applied, Staged: s.staged}
	if r.Op == inventoryv1.OpChallenge {
		s.minted++
		reply.Challenge = base64.RawURLEncoding.EncodeToString(bytes.Repeat([]byte{byte(s.minted)}, inventoryv1.NonceBytes))
		s.challenge[r.For] = reply.Challenge
	}
	if s.reply != nil {
		reply = s.reply(reply)
	}
	return reply, nil
}

func (s *service) Part(_ context.Context, body inventoryv1.PartBody) (inventoryv1.Settlement, error) {
	defer s.enter()()
	if s.down != nil {
		return inventoryv1.Settlement{}, s.down
	}
	part, err := body.Open(s.key)
	if err != nil {
		return inventoryv1.Settlement{}, err
	}
	s.posted++
	if s.before != nil {
		s.before(part.Proof)
	}
	if part.Proof.Part == 0 {
		s.parts = nil
	}
	s.parts = append(s.parts, part)
	if part.Proof.Part < part.Proof.Parts-1 {
		return inventoryv1.Settlement{}, nil
	}
	h, content, err := inventoryv1.Assemble(s.parts)
	s.parts = nil
	if err != nil {
		return inventoryv1.Settlement{}, err
	}
	if s.ignore == nil || !s.ignore(h) {
		if h.Op == inventoryv1.OpStage {
			err = s.stage(h, content)
		} else {
			err = s.settle(h, content)
		}
		if err != nil {
			return inventoryv1.Settlement{}, err
		}
	}
	if s.lose != nil && s.lose(h) {
		return inventoryv1.Settlement{}, errors.New("the answer is lost")
	}
	answer := inventoryv1.Settlement{Worker: s.enrolled.Worker, Applied: s.applied, Staged: s.staged}
	if s.answer != nil {
		answer = s.answer(answer)
	}
	return answer, nil
}

func (s *service) settle(h inventoryv1.Header, content []byte) error {
	replay, err := h.Against(s.enrolled, s.challenge[inventoryv1.OpSnapshot], s.applied, s.staged)
	if err != nil || replay {
		return err
	}
	snapshot, err := inventoryv1.DecodeSnapshot(h, content)
	if err != nil {
		return err
	}
	if h.Staged == (inventoryv1.Staged{}) {
		s.chain = nil
	}
	s.events = append(append(s.events, s.chain...), snapshot.Events...)
	s.holdings = snapshot.Holdings
	s.applied, s.staged, s.chain = h.Settled(), inventoryv1.Staged{}, nil
	delete(s.challenge, inventoryv1.OpSnapshot)
	s.snapshots++
	return nil
}

func (s *service) stage(h inventoryv1.Header, content []byte) error {
	replay, err := h.AgainstChain(s.enrolled, s.challenge[inventoryv1.OpStage], s.applied, s.staged)
	if err != nil || replay {
		return err
	}
	batch, err := inventoryv1.DecodeBatch(h, content)
	if err != nil {
		return err
	}
	if h.Staged == (inventoryv1.Staged{}) {
		if s.staged != (inventoryv1.Staged{}) {
			s.dropped++
		}
		s.chain = nil
	}
	s.chain = append(s.chain, batch.Events...)
	s.staged = h.Chained()
	delete(s.challenge, inventoryv1.OpStage)
	s.batches++
	return nil
}

// through checks the service has settled every event from 1 through n,
// each once and in order.
func (s *service) through(n uint64) {
	s.t.Helper()
	if s.applied.Cursor != n || uint64(len(s.events)) != n {
		s.t.Fatalf("the service settled %d events through %d, want every one through %d", len(s.events), s.applied.Cursor, n)
	}
	for i, e := range s.events {
		if e.N != uint64(i)+1 {
			s.t.Fatalf("the service settled event %d where event %d belongs", e.N, i+1)
		}
	}
}

func (s *service) count(asked string) int {
	n := 0
	for _, a := range s.asked {
		if a == asked {
			n++
		}
	}
	return n
}

func TestPublishSettlesWhatTheWorkerHolds(t *testing.T) {
	w := newWorld(t, onDisk(t))
	worker, sender := w.boot()
	a, b := w.link(worker, teamA), w.link(worker, teamB)
	w.create(worker, a, "run-1", 1)
	w.create(worker, b, "run-1", 1)
	w.create(worker, a, "run-2", 1)
	if err := worker.Destroy(a, "run-2", 1); err != nil {
		t.Fatal(err)
	}
	w.service.before = func(p inventoryv1.Proof) {
		state, err := w.store.Load()
		if err != nil || state.Inventory == nil || state.Inventory.Sent == nil || state.Inventory.Sent.Digest() != p.Digest() {
			t.Errorf("part %d arrived before its header was stored: %v", p.Part, err)
		}
	}
	if err := sender.Publish(context.Background(), enrolled()); err != nil {
		t.Fatal(err)
	}
	w.service.through(4)
	w.forgot(worker, 4)
	var held []string
	for _, h := range w.service.holdings {
		held = append(held, fmt.Sprintf("%s/%s/%d", h.Team, h.Session, h.Generation))
	}
	if want := []string{teamA + "/run-1/1", teamB + "/run-1/1"}; fmt.Sprint(held) != fmt.Sprint(want) {
		t.Fatalf("the service holds %v, want %v", held, want)
	}
	if got := fmt.Sprint(w.service.asked); got != "[challenge snapshot]" {
		t.Fatalf("the sender asked %s", got)
	}

	// Only team B's run-1 ends: team A's, of the same name, stays held.
	if err := worker.Destroy(b, "run-1", 1); err != nil {
		t.Fatal(err)
	}
	if err := sender.Publish(context.Background(), enrolled()); err != nil {
		t.Fatal(err)
	}
	w.service.through(5)
	w.forgot(worker, 5)
	if last := w.service.events[4]; last.Type != inventoryv1.EventEnd || last.Team != teamB || last.Session != "run-1" {
		t.Fatalf("event 5 is %+v", last)
	}
	if len(w.service.holdings) != 1 || w.service.holdings[0].Team != teamA || w.service.applied.Seq != 2 {
		t.Fatalf("after snapshot %d the service holds %+v", w.service.applied.Seq, w.service.holdings)
	}
}

func TestPublishReadsTheCursorAfterALostAnswer(t *testing.T) {
	w := newWorld(t, onDisk(t))
	worker, sender := w.boot()
	w.create(worker, w.link(worker, teamA), "run-1", 1)
	w.service.lose = func(inventoryv1.Header) bool { return w.service.snapshots == 1 && w.service.count("cursor") == 0 }
	if err := sender.Publish(context.Background(), enrolled()); err != nil {
		t.Fatal(err)
	}
	if w.service.snapshots != 1 || fmt.Sprint(w.service.asked) != "[challenge snapshot cursor]" {
		t.Fatalf("%d snapshots settled after %v", w.service.snapshots, w.service.asked)
	}
	w.service.through(1)
	w.forgot(worker, 1)
}

func TestPublishForgetsNothingTheServiceHasNotSettled(t *testing.T) {
	forged := inventoryv1.Applied{Seq: 1, Digest: inventoryv1.CertificateDigest("another snapshot"), Cursor: 1}
	for name, spoil := range map[string]func(*service){
		"an answer to another request": func(s *service) {
			s.reply = func(r inventoryv1.Reply) inventoryv1.Reply { r.Nonce = r.Challenge; return r }
		},
		"a snapshot the service did not settle": func(s *service) {
			s.ignore = func(inventoryv1.Header) bool { return true }
		},
		"a settlement of another snapshot": func(s *service) {
			s.ignore = func(inventoryv1.Header) bool { return true }
			s.answer = func(a inventoryv1.Settlement) inventoryv1.Settlement { a.Applied = forged; return a }
		},
		"a settlement for another worker": func(s *service) {
			s.ignore = func(inventoryv1.Header) bool { return true }
			s.answer = func(a inventoryv1.Settlement) inventoryv1.Settlement { a.Worker, a.Applied = "w2", forged; return a }
		},
		"a refused snapshot": func(s *service) {
			s.before = func(inventoryv1.Proof) { delete(s.challenge, inventoryv1.OpSnapshot) }
		},
	} {
		t.Run(name, func(t *testing.T) {
			w := newWorld(t, onDisk(t))
			worker, sender := w.boot()
			w.create(worker, w.link(worker, teamA), "run-1", 1)
			spoil(w.service)
			if err := sender.Publish(context.Background(), enrolled()); err == nil {
				t.Fatal("Publish reported a snapshot the service did not settle")
			}
			if n := w.kept(worker, 0); n != 1 || w.service.snapshots != 0 {
				t.Fatalf("the journal keeps %d events, the service settled %d snapshots", n, w.service.snapshots)
			}
			w.service.reply, w.service.answer, w.service.before, w.service.ignore = nil, nil, nil, nil
			if err := sender.Publish(context.Background(), enrolled()); err != nil {
				t.Fatal(err)
			}
			w.service.through(1)
			w.forgot(worker, 1)
		})
	}
}

func TestPublishStartsAgainWhenItsChallengeIsNoLongerInForce(t *testing.T) {
	w := newWorld(t, onDisk(t))
	worker, sender := w.boot()
	w.create(worker, w.link(worker, teamA), "run-1", 1)
	w.service.before = func(inventoryv1.Proof) {
		if w.service.count("challenge snapshot") == 1 {
			delete(w.service.challenge, inventoryv1.OpSnapshot)
		}
	}
	if err := sender.Publish(context.Background(), enrolled()); err != nil {
		t.Fatal(err)
	}
	if got := fmt.Sprint(w.service.asked); got != "[challenge snapshot cursor challenge snapshot]" || w.service.snapshots != 1 {
		t.Fatalf("%d snapshots settled after %s", w.service.snapshots, got)
	}
	w.service.through(1)
	w.forgot(worker, 1)
}

func TestPublishResumesAfterARestart(t *testing.T) {
	for name, restart := range map[string]bool{"on a new sender": true, "on the sender the link was cut under": false} {
		t.Run(name, func(t *testing.T) {
			w := newWorld(t, onDisk(t))
			worker, sender := w.boot()
			w.create(worker, w.link(worker, teamA), "run-1", 1)
			w.unanswered(sender, true)
			if n := w.kept(worker, 0); n != 1 || w.service.snapshots != 1 {
				t.Fatalf("the journal keeps %d events, the service settled %d snapshots", n, w.service.snapshots)
			}

			if restart {
				worker, sender = w.boot()
			}
			w.create(worker, w.link(worker, teamB), "run-1", 1)
			// The cursor read forgets event 1 on disk before the header of
			// the next snapshot takes the place of the one it settled.
			w.service.before = func(p inventoryv1.Proof) {
				j := w.journal()
				if j.Sent == nil || j.Sent.Digest() != p.Digest() || len(j.Events) != 1 || j.Events[0].N != 2 {
					t.Errorf("as snapshot %d arrived the journal stored %+v and the events %+v", p.Seq, j.Sent, j.Events)
				}
			}
			if err := sender.Publish(context.Background(), enrolled()); err != nil {
				t.Fatal(err)
			}
			if got := fmt.Sprint(w.service.asked[1:]); got != "[cursor challenge snapshot]" || w.service.snapshots != 2 {
				t.Fatalf("%d snapshots settled after %s", w.service.snapshots, got)
			}
			w.service.through(2)
			w.forgot(worker, 2)

			// With no snapshot left unanswered there is no cursor to read.
			w.service.before = nil
			_, sender = w.boot()
			if err := sender.Publish(context.Background(), enrolled()); err != nil {
				t.Fatal(err)
			}
			if got := fmt.Sprint(w.service.asked[3:]); got != "[challenge snapshot]" {
				t.Fatalf("with nothing unanswered the sender asked %s", got)
			}
		})
	}
}

func TestPublishForgetsNothingForAnUnansweredSnapshotNotSettled(t *testing.T) {
	forged := inventoryv1.Applied{Seq: 1, Digest: inventoryv1.CertificateDigest("another snapshot"), Cursor: 1}
	for name, read := range map[string]func(inventoryv1.Reply) inventoryv1.Reply{
		"the service still holds what it followed": func(r inventoryv1.Reply) inventoryv1.Reply { return r },
		"the service holds something else": func(r inventoryv1.Reply) inventoryv1.Reply {
			if r.Challenge == "" {
				r.Applied = forged
			}
			return r
		},
	} {
		t.Run(name, func(t *testing.T) {
			w := newWorld(t, onDisk(t))
			worker, sender := w.boot()
			w.create(worker, w.link(worker, teamA), "run-1", 1)
			w.unanswered(sender, false)

			worker, sender = w.boot()
			w.service.reply = read
			w.service.before = func(p inventoryv1.Proof) {
				if j := w.journal(); len(j.Events) != 1 || j.Events[0].N != 1 {
					t.Errorf("as snapshot %d arrived the journal stored the events %+v", p.Seq, j.Events)
				}
			}
			if err := sender.Publish(context.Background(), enrolled()); err != nil {
				t.Fatal(err)
			}
			if got := fmt.Sprint(w.service.asked[1:]); got != "[cursor challenge snapshot]" || w.service.snapshots != 1 {
				t.Fatalf("%d snapshots settled after %s", w.service.snapshots, got)
			}
			w.service.through(1)
			w.forgot(worker, 1)
		})
	}
}

func TestPublishStopsWhenAnUnansweredSnapshotCannotBeSettled(t *testing.T) {
	for name, fail := range map[string]func(*world){
		"the cursor read gets no answer": func(w *world) {
			w.service.refuse = func(r inventoryv1.Request) error {
				if r.Op == inventoryv1.OpCursor {
					return errors.New("the answer is lost")
				}
				return nil
			}
		},
		"the journal cannot be written": func(w *world) {
			w.service.reply = func(r inventoryv1.Reply) inventoryv1.Reply { w.failing = r.Challenge == ""; return r }
		},
	} {
		t.Run(name, func(t *testing.T) {
			w := newWorld(t, onDisk(t))
			worker, sender := w.boot()
			w.create(worker, w.link(worker, teamA), "run-1", 1)
			pending := w.unanswered(sender, true)

			worker, sender = w.boot()
			w.create(worker, w.link(worker, teamB), "run-1", 1)
			posted := w.service.posted
			fail(w)
			if err := sender.Publish(context.Background(), enrolled()); err == nil {
				t.Fatal("Publish went on past a snapshot it could not settle")
			}
			w.failing, w.service.refuse, w.service.reply = false, nil, nil
			if got := fmt.Sprint(w.service.asked[1:]); got != "[cursor]" || w.service.posted != posted || w.service.snapshots != 1 {
				t.Fatalf("%d parts posted and %d snapshots settled after %s", w.service.posted-posted, w.service.snapshots, got)
			}
			if j := w.journal(); j.Sent == nil || j.Sent.Digest() != pending.Digest() || len(j.Events) != 2 {
				t.Fatalf("the journal stores %+v and %d events", j.Sent, len(j.Events))
			}

			if err := sender.Publish(context.Background(), enrolled()); err != nil {
				t.Fatal(err)
			}
			if got := fmt.Sprint(w.service.asked[2:]); got != "[cursor challenge snapshot]" || w.service.snapshots != 2 {
				t.Fatalf("%d snapshots settled after %s", w.service.snapshots, got)
			}
			w.service.through(2)
			w.forgot(worker, 2)
		})
	}
}

func TestPublishKeepsEveryEventWhenAWriteFails(t *testing.T) {
	w := newWorld(t, onDisk(t))
	worker, sender := w.boot()
	w.create(worker, w.link(worker, teamA), "run-1", 1)

	w.failing = true
	if err := sender.Publish(context.Background(), enrolled()); err == nil || w.service.posted != 0 {
		t.Fatalf("with no header stored %d parts were posted: %v", w.service.posted, err)
	}

	w.failing = false
	w.service.answer = func(a inventoryv1.Settlement) inventoryv1.Settlement { w.failing = true; return a }
	if err := sender.Publish(context.Background(), enrolled()); err == nil {
		t.Fatal("Publish reported events forgotten that are still on disk")
	}
	w.failing, w.service.answer = false, nil
	if n := w.kept(worker, 0); n != 1 || w.service.snapshots != 1 {
		t.Fatalf("the journal keeps %d events, the service settled %d snapshots", n, w.service.snapshots)
	}

	if err := sender.Publish(context.Background(), enrolled()); err != nil {
		t.Fatal(err)
	}
	w.service.through(1)
	w.forgot(worker, 1)
}

func TestPublishSignsNothingAfterTheCertificateEnds(t *testing.T) {
	w := newWorld(t, onDisk(t))
	worker, sender := w.boot()
	w.create(worker, w.link(worker, teamA), "run-1", 1)
	e := enrolled()
	e.NotAfter = w.clock
	if err := sender.Publish(context.Background(), e); !errors.Is(err, ErrExpired) || len(w.service.asked) != 0 {
		t.Fatalf("Publish under an ended certificate asked %v: %v", w.service.asked, err)
	}
}

func TestPublishTakesOneAtATime(t *testing.T) {
	w := newWorld(t, onDisk(t))
	worker, sender := w.boot()
	w.create(worker, w.link(worker, teamA), "run-1", 1)
	arrived, release := make(chan struct{}), make(chan struct{})
	w.service.before = func(inventoryv1.Proof) {
		close(arrived)
		<-release
	}
	first := make(chan error, 1)
	go func() { first <- sender.Publish(context.Background(), enrolled()) }()
	<-arrived

	stopped, stop := context.WithCancel(context.Background())
	stop()
	if err := sender.Publish(stopped, enrolled()); !errors.Is(err, context.Canceled) {
		t.Fatalf("a Publish that could not start: %v", err)
	}
	w.service.before = nil
	close(release)
	if err := <-first; err != nil {
		t.Fatal(err)
	}
	if got := fmt.Sprint(w.service.asked); got != "[challenge snapshot]" {
		t.Fatalf("the service was asked %s", got)
	}

	second := make(chan error, 2)
	for range 2 {
		go func() { second <- sender.Publish(context.Background(), enrolled()) }()
	}
	for range 2 {
		if err := <-second; err != nil {
			t.Fatal(err)
		}
	}
	if w.service.applied.Seq != 3 {
		t.Fatalf("the service applied snapshot %d", w.service.applied.Seq)
	}
	w.service.through(1)
}

// long makes an event some 3 KiB, so a few hundred do not fit in one
// upload.
var long = strings.Repeat("x", 3000)

// backlog replaces one session of team A often enough that its events
// fill more than two batches, and returns the number of the last one.
func (w *world) backlog(worker *workercheck.Worker) uint64 {
	w.t.Helper()
	l := w.link(worker, teamA)
	const generations = 340
	for g := int64(1); g <= generations; g++ {
		// Past the window of the statement before, so the worker forgets it.
		w.clock = w.clock.Add(2 * time.Minute)
		w.create(worker, l, "run-"+long, g)
	}
	return 2*generations - 1
}

func TestPublishStagesEventsThatDoNotFit(t *testing.T) {
	w := newWorld(t, &memory{})
	worker, sender := w.boot()
	last := w.backlog(worker)

	// The first batch is staged, its answer is lost and so is the link.
	cut := errors.New("the link is cut")
	w.service.lose = func(h inventoryv1.Header) bool {
		w.service.down = cut
		return h.Op == inventoryv1.OpStage
	}
	if err := sender.Publish(context.Background(), enrolled()); !errors.Is(err, cut) {
		t.Fatalf("Publish over a cut link: %v", err)
	}
	if n := w.kept(worker, 0); uint64(n) != last || w.service.batches != 1 || w.service.snapshots != 0 {
		t.Fatalf("the journal keeps %d of %d events after %d batches and %d snapshots", n, last, w.service.batches, w.service.snapshots)
	}

	// The same sender goes on from the batch it knows it sent.
	w.service.down, w.service.lose = nil, nil
	if err := sender.Publish(context.Background(), enrolled()); err != nil {
		t.Fatal(err)
	}
	if w.service.batches < 2 || w.service.dropped != 0 || w.service.snapshots != 1 {
		t.Fatalf("%d batches staged, %d chains dropped, %d snapshots settled", w.service.batches, w.service.dropped, w.service.snapshots)
	}
	if got, want := w.service.count("challenge stage"), w.service.batches; got != want {
		t.Fatalf("%d stage challenges for %d batches", got, want)
	}
	w.service.through(last)
	w.forgot(worker, last)
}

func TestPublishStagesAgainAfterARestart(t *testing.T) {
	w := newWorld(t, &memory{})
	worker, sender := w.boot()
	last := w.backlog(worker)
	cut := errors.New("the link is cut")
	w.service.lose = func(inventoryv1.Header) bool { w.service.down = cut; return true }
	if err := sender.Publish(context.Background(), enrolled()); !errors.Is(err, cut) {
		t.Fatalf("Publish over a cut link: %v", err)
	}

	// A sender that has not seen the chain the service holds follows none.
	w.service.down, w.service.lose = nil, nil
	worker, sender = w.boot()
	if err := sender.Publish(context.Background(), enrolled()); err != nil {
		t.Fatal(err)
	}
	if w.service.dropped != 1 || w.service.snapshots != 1 {
		t.Fatalf("%d chains dropped, %d snapshots settled", w.service.dropped, w.service.snapshots)
	}
	w.service.through(last)
	w.forgot(worker, last)
}

func TestPublishRefusesHoldingsThatDoNotFit(t *testing.T) {
	w := newWorld(t, &memory{})
	worker, sender := w.boot()
	l := w.link(worker, teamA)
	const sessions = 340
	for i := range sessions {
		w.clock = w.clock.Add(2 * time.Minute)
		w.create(worker, l, fmt.Sprintf("run-%04d%s", i, long), 1)
	}
	if err := sender.Publish(context.Background(), enrolled()); !errors.Is(err, ErrTooLarge) {
		t.Fatalf("Publish of holdings past the largest snapshot: %v", err)
	}
	if n := w.kept(worker, 0); n != sessions || w.service.snapshots != 0 {
		t.Fatalf("the journal keeps %d events, the service settled %d snapshots", n, w.service.snapshots)
	}
}

func TestFollow(t *testing.T) {
	e := enrolled()
	applied := inventoryv1.Applied{Seq: 3, Digest: inventoryv1.CertificateDigest("snapshot 3"), Cursor: 40}
	before := inventoryv1.Staged{Through: 50, Digest: inventoryv1.CertificateDigest("batch 1")}
	sent := inventoryv1.Header{Version: inventoryv1.Version, Op: inventoryv1.OpStage, Enrolment: e.Enrolment, Applied: applied, Staged: before, Cursor: 60}
	renewed := e
	renewed.Certificate = inventoryv1.CertificateDigest("renewed")
	for name, c := range map[string]struct {
		last    *inventoryv1.Header
		as      Enrolment
		applied inventoryv1.Applied
		staged  inventoryv1.Staged
		want    inventoryv1.Staged
		kept    bool
	}{
		"a chain it never sent":             {nil, e, applied, before, inventoryv1.Staged{}, false},
		"its batch is staged":               {&sent, e, applied, sent.Chained(), sent.Chained(), true},
		"its batch is not staged":           {&sent, e, applied, before, before, true},
		"the service holds another chain":   {&sent, e, applied, inventoryv1.Staged{Through: 55, Digest: applied.Digest}, inventoryv1.Staged{}, false},
		"the service applied a snapshot":    {&sent, e, inventoryv1.Applied{Seq: 4, Digest: before.Digest, Cursor: 60}, inventoryv1.Staged{}, inventoryv1.Staged{}, false},
		"the certificate was renewed since": {&sent, renewed, applied, sent.Chained(), inventoryv1.Staged{}, false},
	} {
		t.Run(name, func(t *testing.T) {
			s := &Sender{last: c.last}
			if got := s.follow(c.as, c.applied, c.staged); got != c.want || (s.last != nil) != c.kept {
				t.Fatalf("follows %+v and keeps its batch %v, want %+v and %v", got, s.last != nil, c.want, c.kept)
			}
		})
	}
}
