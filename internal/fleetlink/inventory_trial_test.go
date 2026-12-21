//go:build inventorytrial

package fleetlink

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	fleet "github.com/3xDevOps/cloudfield/wire/fleet/v1"
	inventoryv1 "github.com/3xDevOps/cloudfield/wire/inventory/v1"
	"github.com/3xDevOps/cloudfield/wire/signed"
)

// trialService is a fleet service that also takes a worker's inventory as
// a service must: every request and proof is checked under the enrolled
// worker's key, and an upload is settled only when it follows what the
// service holds, under the challenge in force.
type trialService struct {
	t    *testing.T
	f    *fakeFleet
	want inventoryv1.Enrolment

	mu        sync.Mutex
	applied   inventoryv1.Applied
	staged    inventoryv1.Staged
	challenge string
	requests  []inventoryv1.Request
	parts     []inventoryv1.Part
	// posted counts the parts posted, taken or not.
	posted   int
	snapshot *inventoryv1.Snapshot

	// editReply changes the answer to a request, and editFinal the
	// answer to an upload's last part.
	editReply func(*inventoryv1.Reply)
	editFinal func(*inventoryv1.Settlement)
	// refuse is the status every part is answered with, when set.
	refuse int
	// keep is a service whose write failed: it applies nothing.
	keep bool
	// early answers a part that is not the last as if it were.
	early bool
	// lose names the answers that never reach the worker, and slow how
	// long each waits: "challenge", "cursor", "part" or "final".
	lose map[string]bool
	slow map[string]time.Duration
}

// newTrialService starts the service and joins a worker to it, whose
// data directory it returns.
func newTrialService(t *testing.T) (*trialService, string) {
	t.Helper()
	f := newFakeFleet(t)
	s := &trialService{t: t, f: f, lose: map[string]bool{}, slow: map[string]time.Duration{}}
	mux := http.NewServeMux()
	mux.HandleFunc(fleet.JoinPath, f.join)
	mux.HandleFunc(inventoryRequestPath, s.request)
	mux.HandleFunc(inventoryPartPath, s.part)
	f.srv.Close()
	f.srv = httptest.NewTLSServer(mux)
	t.Cleanup(f.srv.Close)
	dir := joinTest(t, f)
	j, err := ReadJoined(dir)
	if err != nil {
		t.Fatal(err)
	}
	s.want = inventoryv1.Enrolment{Operator: testOperator, Cell: testCell, Worker: testWorker, Certificate: inventoryv1.CertificateDigest(j.MachineCertificate)}
	return s, dir
}

// answer writes v after the wait set for what, or takes the call and
// lets its answer be lost.
func (s *trialService) answer(w http.ResponseWriter, what string, v any) {
	if s.lose[what] {
		conn, _, err := w.(http.Hijacker).Hijack()
		if err != nil {
			s.t.Error(err)
			return
		}
		_ = conn.Close()
		return
	}
	time.Sleep(s.slow[what])
	_ = json.NewEncoder(w).Encode(v)
}

func (s *trialService) request(w http.ResponseWriter, r *http.Request) {
	var body inventoryv1.RequestBody
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		fail(w, http.StatusBadRequest, "malformed", "the request is not JSON")
		return
	}
	s.f.mu.Lock()
	key := s.f.worker
	s.f.mu.Unlock()
	s.mu.Lock()
	defer s.mu.Unlock()
	req, err := inventoryv1.OpenRequest(body.Request, key)
	if err == nil {
		err = req.Check(s.want, req.Op, time.Now())
	}
	if err == nil && (body.WorkerID != testWorker || req.Op == inventoryv1.OpChallenge && req.For != inventoryv1.OpSnapshot) {
		err = errors.New("it is not this worker's request for a cursor or a snapshot challenge")
	}
	if err != nil {
		s.t.Errorf("an inventory request did not verify: %v", err)
		fail(w, http.StatusForbidden, "denied", "bad request")
		return
	}
	s.requests = append(s.requests, req)
	reply := inventoryv1.Reply{Nonce: req.Nonce, Applied: s.applied, Staged: s.staged}
	if req.Op == inventoryv1.OpChallenge {
		s.challenge = base64.RawURLEncoding.EncodeToString(bytes.Repeat([]byte{byte(len(s.requests))}, inventoryv1.NonceBytes))
		reply.Challenge = s.challenge
	}
	if s.editReply != nil {
		s.editReply(&reply)
	}
	s.answer(w, req.Op, reply)
}

func (s *trialService) part(w http.ResponseWriter, r *http.Request) {
	var body inventoryv1.PartBody
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		fail(w, http.StatusBadRequest, "malformed", "the part is not JSON")
		return
	}
	s.f.mu.Lock()
	key := s.f.worker
	s.f.mu.Unlock()
	s.mu.Lock()
	defer s.mu.Unlock()
	s.posted++
	if s.refuse != 0 {
		fail(w, s.refuse, "conflict", "the upload does not follow what the service holds")
		return
	}
	part, err := body.Open(key)
	if err != nil {
		s.t.Errorf("a part's proof did not verify: %v", err)
		fail(w, http.StatusForbidden, "denied", "bad proof")
		return
	}
	s.parts = append(s.parts, part)
	if part.Proof.Part < part.Proof.Parts-1 {
		if s.early {
			s.answer(w, "part", inventoryv1.Settlement{Worker: testWorker, Applied: part.Proof.Settled()})
			return
		}
		s.answer(w, "part", struct{}{})
		return
	}
	h, content, err := inventoryv1.Assemble(s.parts)
	if err == nil {
		_, err = h.Against(s.want, s.challenge, s.applied, s.staged)
	}
	var snapshot inventoryv1.Snapshot
	if err == nil {
		snapshot, err = inventoryv1.DecodeSnapshot(h, content)
	}
	if err != nil {
		s.t.Errorf("an upload is not one a service settles: %v", err)
		fail(w, http.StatusConflict, "conflict", "the upload is not taken")
		return
	}
	if !s.keep {
		s.applied, s.snapshot = h.Settled(), &snapshot
	}
	settlement := inventoryv1.Settlement{Worker: h.Worker, Applied: s.applied, Staged: s.staged}
	if s.editFinal != nil {
		s.editFinal(&settlement)
	}
	s.answer(w, "final", settlement)
}

// seen is the requests the service took, how many parts were posted to
// it and what it has applied.
func (s *trialService) seen() (requests []inventoryv1.Request, posted int, applied inventoryv1.Applied) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]inventoryv1.Request(nil), s.requests...), s.posted, s.applied
}

// trialSnapshot is what a worker that has never held anything holds: its
// one link, up.
func trialSnapshot() inventoryv1.Snapshot {
	return inventoryv1.Snapshot{
		Version:  inventoryv1.Version,
		Links:    []inventoryv1.Link{{Team: "tabcdefghijkl", Controller: "controller-test-1", Epoch: 1, State: inventoryv1.LinkUp}},
		Holdings: []inventoryv1.Holding{}, Leases: []inventoryv1.LeaseSeen{}, Events: []inventoryv1.Event{},
	}
}

type trialCapture = func(context.Context, inventoryv1.Enrolment) (inventoryv1.Snapshot, time.Time, uint64, error)

// capturing counts its calls and captures snapshot now, at cursor 0.
func capturing(calls *atomic.Int32, snapshot inventoryv1.Snapshot) trialCapture {
	return func(context.Context, inventoryv1.Enrolment) (inventoryv1.Snapshot, time.Time, uint64, error) {
		calls.Add(1)
		return snapshot, time.Now(), 0, nil
	}
}

// trialRecord is the header dataDir holds of a first inventory, or nil.
func trialRecord(t *testing.T, dataDir string) *firstInventory {
	t.Helper()
	raw, err := os.ReadFile(firstInventoryPath(dataDir))
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		t.Fatal(err)
	}
	var record firstInventory
	if err = json.Unmarshal(raw, &record); err != nil {
		t.Fatal(err)
	}
	return &record
}

// notCredited fails the test unless a call returned an error and no
// applied tuple, and left its header, when it wrote one, unsettled.
func notCredited(t *testing.T, dataDir string, applied inventoryv1.Applied, err error) {
	t.Helper()
	if err == nil || applied != (inventoryv1.Applied{}) {
		t.Fatalf("SendFirstInventory = %+v, %v; want an error and nothing applied", applied, err)
	}
	if record := trialRecord(t, dataDir); record != nil && record.Settled {
		t.Fatalf("the header on disk says settled after: %v", err)
	}
}

func shortBudget(t *testing.T, d time.Duration) {
	t.Helper()
	old := firstInventoryBudget
	firstInventoryBudget = d
	t.Cleanup(func() { firstInventoryBudget = old })
}

func TestTheFirstInventoryIsSettledByItsOwnTuple(t *testing.T) {
	s, dir := newTrialService(t)
	var calls atomic.Int32
	var got inventoryv1.Enrolment
	started := time.Now()
	applied, err := SendFirstInventory(context.Background(), dir, func(_ context.Context, e inventoryv1.Enrolment) (inventoryv1.Snapshot, time.Time, uint64, error) {
		calls.Add(1)
		got = e
		// The header is not on disk before there is a snapshot to name.
		if trialRecord(t, dir) != nil {
			t.Error("a header was written before the capture")
		}
		return trialSnapshot(), time.Now(), 0, nil
	})
	if err != nil {
		t.Fatalf("SendFirstInventory: %v", err)
	}
	record := trialRecord(t, dir)
	if record == nil || !record.Settled {
		t.Fatalf("the header on disk = %+v; want it written and settled", record)
	}
	h := record.Header
	if applied != h.Settled() || applied.Seq != 1 || applied.Cursor != 0 || applied.Digest != h.Digest() {
		t.Fatalf("applied = %+v; want the tuple of the header on disk, %+v", applied, h.Settled())
	}
	if h.Enrolment != s.want || h.Op != inventoryv1.OpSnapshot || h.Applied != (inventoryv1.Applied{}) || h.Staged != (inventoryv1.Staged{}) || h.Parts != 1 ||
		h.CapturedAt.Before(signed.At(started).Time) || h.CapturedAt.After(time.Now()) {
		t.Fatalf("the header = %+v; want a first snapshot of this enrolment, captured during the call", h)
	}
	if calls.Load() != 1 || got != s.want {
		t.Fatalf("capture ran %d times for %+v; want once for %+v", calls.Load(), got, s.want)
	}
	requests, posted, held := s.seen()
	if len(requests) != 1 || requests[0].Op != inventoryv1.OpChallenge || requests[0].For != inventoryv1.OpSnapshot || posted != 1 {
		t.Fatalf("the service took %d requests (%+v) and %d parts; want one snapshot challenge and one part", len(requests), requests, posted)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if held != applied || h.Challenge != s.challenge {
		t.Fatalf("the service applied %+v under challenge %q; the worker was told %+v under %q", held, s.challenge, applied, h.Challenge)
	}
	if kept := s.snapshot; kept == nil || len(kept.Links) != 1 || kept.Links[0] != trialSnapshot().Links[0] || kept.Holdings == nil || kept.Leases == nil || kept.Events == nil ||
		len(kept.Holdings)+len(kept.Leases)+len(kept.Events) != 0 {
		t.Fatalf("the service settled %+v; want the one link, up, and three empty lists", kept)
	}
}

func TestAFirstInventoryInSeveralParts(t *testing.T) {
	long := trialSnapshot()
	long.Links[0].Controller = strings.Repeat("c", inventoryv1.PartBytes)

	t.Run("each part before the last is answered with nothing", func(t *testing.T) {
		s, dir := newTrialService(t)
		var calls atomic.Int32
		applied, err := SendFirstInventory(context.Background(), dir, capturing(&calls, long))
		if err != nil {
			t.Fatalf("SendFirstInventory: %v", err)
		}
		record := trialRecord(t, dir)
		_, posted, held := s.seen()
		if record == nil || !record.Settled || record.Header.Parts != 2 || posted != 2 || applied != held || applied != record.Header.Settled() {
			t.Fatalf("applied %+v from %d parts, header %+v, the service holds %+v; want two parts settled as the header's tuple", applied, posted, record, held)
		}
	})

	t.Run("a settlement before the last part counts for nothing", func(t *testing.T) {
		s, dir := newTrialService(t)
		s.early = true
		var calls atomic.Int32
		applied, err := SendFirstInventory(context.Background(), dir, capturing(&calls, long))
		notCredited(t, dir, applied, err)
		if _, posted, held := s.seen(); posted != 1 || held != (inventoryv1.Applied{}) {
			t.Fatalf("%d parts posted and %+v applied; want the upload ended at its first part", posted, held)
		}
	})
}

// The service must hold nothing for the worker: a first inventory follows
// no snapshot and no staged events.
func TestAFirstInventoryFollowsNothing(t *testing.T) {
	for name, hold := range map[string]func(*trialService){
		"a snapshot is applied": func(s *trialService) {
			s.applied = inventoryv1.Applied{Seq: 4, Digest: strings.Repeat("c", 64), Cursor: 90}
		},
		"events are staged": func(s *trialService) {
			s.staged = inventoryv1.Staged{Through: 3, Digest: strings.Repeat("d", 64)}
		},
	} {
		t.Run(name, func(t *testing.T) {
			s, dir := newTrialService(t)
			hold(s)
			var calls atomic.Int32
			applied, err := SendFirstInventory(context.Background(), dir, capturing(&calls, trialSnapshot()))
			notCredited(t, dir, applied, err)
			if !strings.Contains(err.Error(), "this is not its first") {
				t.Fatalf("err = %v; want the refusal of a worker the service already holds an inventory for", err)
			}
			if _, posted, _ := s.seen(); calls.Load() != 0 || posted != 0 || trialRecord(t, dir) != nil {
				t.Fatalf("capture ran %d times, %d parts were posted, header %+v; want nothing captured, written or sent", calls.Load(), posted, trialRecord(t, dir))
			}
		})
	}
}

func TestAnAnswerToAnotherRequestIsRefused(t *testing.T) {
	for name, edit := range map[string]func(*inventoryv1.Reply){
		"another nonce": func(r *inventoryv1.Reply) {
			r.Nonce = base64.RawURLEncoding.EncodeToString(bytes.Repeat([]byte{9}, inventoryv1.NonceBytes))
		},
		"no nonce":          func(r *inventoryv1.Reply) { r.Nonce = "" },
		"no challenge":      func(r *inventoryv1.Reply) { r.Challenge = "" },
		"a short challenge": func(r *inventoryv1.Reply) { r.Challenge = "c2hvcnQ" },
		"an applied tuple with no digest": func(r *inventoryv1.Reply) {
			r.Applied = inventoryv1.Applied{Seq: 1}
		},
	} {
		t.Run(name, func(t *testing.T) {
			s, dir := newTrialService(t)
			s.editReply = edit
			var calls atomic.Int32
			applied, err := SendFirstInventory(context.Background(), dir, capturing(&calls, trialSnapshot()))
			notCredited(t, dir, applied, err)
			if requests, posted, _ := s.seen(); calls.Load() != 0 || len(requests) != 1 || posted != 0 || trialRecord(t, dir) != nil {
				t.Fatalf("capture ran %d times after %d requests, %d parts were posted; want one request and nothing captured, written or sent", calls.Load(), len(requests), posted)
			}
		})
	}
}

// Only the snapshot of a worker that holds nothing is sent, as capture
// gave it: a list capture left out is not written as empty for it.
func TestOnlyAWholeEmptySnapshotIsSent(t *testing.T) {
	type captured struct {
		snapshot inventoryv1.Snapshot
		at       time.Time
		cursor   uint64
		err      error
	}
	identity := inventoryv1.Identity{Team: "tabcdefghijkl", Session: "session-1", Generation: 1, Kind: "vm", Class: "standard", Epoch: 1,
		Source: inventoryv1.Source{GrantID: "0123456789abcdef"}}
	for name, edit := range map[string]func(*captured){
		"the capture failed":     func(c *captured) { c.err = errors.New("the journal is locked") },
		"no holdings list":       func(c *captured) { c.snapshot.Holdings = nil },
		"no leases list":         func(c *captured) { c.snapshot.Leases = nil },
		"no events list":         func(c *captured) { c.snapshot.Events = nil },
		"no links list":          func(c *captured) { c.snapshot.Links = nil },
		"no link":                func(c *captured) { c.snapshot.Links = []inventoryv1.Link{} },
		"a link that is down":    func(c *captured) { c.snapshot.Links[0].State = inventoryv1.LinkDown },
		"a link in no state":     func(c *captured) { c.snapshot.Links[0].State = "" },
		"a link with no team":    func(c *captured) { c.snapshot.Links[0].Team = "" },
		"another version":        func(c *captured) { c.snapshot.Version = 2 },
		"a cursor past zero":     func(c *captured) { c.cursor = 1 },
		"captured too early":     func(c *captured) { c.at = c.at.Add(-2 * time.Second) },
		"captured in the future": func(c *captured) { c.at = c.at.Add(2 * time.Second) },
		"no capture time":        func(c *captured) { c.at = time.Time{} },
		"two links": func(c *captured) {
			c.snapshot.Links = append(c.snapshot.Links, inventoryv1.Link{Team: "tbcdefghijklm", Controller: "controller-test-2", Epoch: 1, State: inventoryv1.LinkUp})
		},
		"a holding": func(c *captured) {
			c.snapshot.Holdings = []inventoryv1.Holding{{Identity: identity, CreatedAt: signed.At(c.at)}}
		},
		"a lease": func(c *captured) {
			c.snapshot.Leases = []inventoryv1.LeaseSeen{{Team: "tabcdefghijkl", Epoch: 1, Class: "standard", Seq: 1}}
		},
		"an event": func(c *captured) {
			c.snapshot.Events = []inventoryv1.Event{{N: 1, Type: inventoryv1.EventRefuse, Identity: identity, At: signed.At(c.at)}}
			c.cursor = 1
		},
	} {
		t.Run(name, func(t *testing.T) {
			s, dir := newTrialService(t)
			applied, err := SendFirstInventory(context.Background(), dir, func(context.Context, inventoryv1.Enrolment) (inventoryv1.Snapshot, time.Time, uint64, error) {
				c := captured{snapshot: trialSnapshot(), at: time.Now()}
				edit(&c)
				return c.snapshot, c.at, c.cursor, c.err
			})
			notCredited(t, dir, applied, err)
			if _, posted, held := s.seen(); posted != 0 || held != (inventoryv1.Applied{}) || trialRecord(t, dir) != nil {
				t.Fatalf("%d parts posted, %+v applied, header %+v; want nothing written or sent", posted, held, trialRecord(t, dir))
			}
		})
	}
}

// A refusal ends the attempt, and the header it wrote ends every later
// one: the data directory sends no second first snapshot.
func TestARefusedFirstInventoryIsNotSentAgain(t *testing.T) {
	s, dir := newTrialService(t)
	s.refuse = http.StatusConflict
	var calls atomic.Int32
	applied, err := SendFirstInventory(context.Background(), dir, capturing(&calls, trialSnapshot()))
	notCredited(t, dir, applied, err)
	var refusal *Refusal
	if !errors.As(err, &refusal) || refusal.Status != http.StatusConflict || refusal.Code != "conflict" {
		t.Fatalf("err = %v; want the service's refusal as sent", err)
	}
	first := trialRecord(t, dir)
	if first == nil {
		t.Fatal("no header on disk after a part was posted")
	}

	s.mu.Lock()
	s.refuse = 0
	s.mu.Unlock()
	applied, err = SendFirstInventory(context.Background(), dir, capturing(&calls, trialSnapshot()))
	notCredited(t, dir, applied, err)
	if !strings.Contains(err.Error(), "is not known to have applied") {
		t.Fatalf("err = %v; want the refusal of a data directory that holds an unsettled header", err)
	}
	requests, posted, held := s.seen()
	if again := trialRecord(t, dir); calls.Load() != 1 || len(requests) != 1 || posted != 1 || held != (inventoryv1.Applied{}) || again == nil || again.Header != first.Header {
		t.Fatalf("capture ran %d times, %d requests, %d parts, %+v applied; want the second call to ask, capture and send nothing", calls.Load(), len(requests), posted, held)
	}
}

func TestAHeaderThatDoesNotReadEndsTheAttempt(t *testing.T) {
	s, dir := newTrialService(t)
	if err := os.WriteFile(firstInventoryPath(dir), []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	var calls atomic.Int32
	applied, err := SendFirstInventory(context.Background(), dir, capturing(&calls, trialSnapshot()))
	if err == nil || applied != (inventoryv1.Applied{}) {
		t.Fatalf("SendFirstInventory = %+v, %v; want an error and nothing applied", applied, err)
	}
	if requests, posted, _ := s.seen(); calls.Load() != 0 || len(requests) != 0 || posted != 0 {
		t.Fatalf("capture ran %d times, %d requests, %d parts; want nothing asked, captured or sent", calls.Load(), len(requests), posted)
	}
}

// The answer to the last part counts only when it names this worker, the
// header's own seq, digest and cursor, and nothing staged.
func TestOnlyTheExactFinalAnswerSettles(t *testing.T) {
	for name, edit := range map[string]func(*inventoryv1.Settlement){
		"another worker":   func(a *inventoryv1.Settlement) { a.Worker = "worker-test-2" },
		"no worker":        func(a *inventoryv1.Settlement) { a.Worker = "" },
		"another digest":   func(a *inventoryv1.Settlement) { a.Applied.Digest = strings.Repeat("a", 64) },
		"another cursor":   func(a *inventoryv1.Settlement) { a.Applied.Cursor = 1 },
		"a later snapshot": func(a *inventoryv1.Settlement) { a.Applied.Seq = 2 },
		"nothing applied":  func(a *inventoryv1.Settlement) { a.Applied = inventoryv1.Applied{} },
		"an empty answer":  func(a *inventoryv1.Settlement) { *a = inventoryv1.Settlement{} },
		"events staged": func(a *inventoryv1.Settlement) {
			a.Staged = inventoryv1.Staged{Through: 5, Digest: strings.Repeat("b", 64)}
		},
		"a staged chain with no digest": func(a *inventoryv1.Settlement) { a.Staged = inventoryv1.Staged{Through: 5} },
	} {
		t.Run(name, func(t *testing.T) {
			s, dir := newTrialService(t)
			s.editFinal = edit
			var calls atomic.Int32
			applied, err := SendFirstInventory(context.Background(), dir, capturing(&calls, trialSnapshot()))
			notCredited(t, dir, applied, err)
			requests, posted, _ := s.seen()
			if trialRecord(t, dir) == nil || calls.Load() != 1 || len(requests) != 1 || posted != 1 {
				t.Fatalf("capture ran %d times, %d requests, %d parts; want one of each, no cursor read and the header kept", calls.Load(), len(requests), posted)
			}
		})
	}
}

// When the answer to the last part is lost, one cursor read stands in for
// it, under the same rule: only the tuple of the header on disk settles.
func TestALostFinalAnswerIsReadFromTheCursor(t *testing.T) {
	cursorOnly := func(edit func(*inventoryv1.Reply)) func(*inventoryv1.Reply) {
		return func(r *inventoryv1.Reply) {
			if r.Challenge == "" {
				edit(r)
			}
		}
	}
	for name, c := range map[string]struct {
		set     func(*trialService)
		settled bool
	}{
		"the service applied the snapshot": {func(*trialService) {}, true},
		"the service applied nothing":      {func(s *trialService) { s.keep = true }, false},
		"the cursor's answer is lost too":  {func(s *trialService) { s.lose[inventoryv1.OpCursor] = true }, false},
		"the service holds another digest": {func(s *trialService) {
			s.editReply = cursorOnly(func(r *inventoryv1.Reply) { r.Applied.Digest = strings.Repeat("a", 64) })
		}, false},
		"the service holds another cursor": {func(s *trialService) {
			s.editReply = cursorOnly(func(r *inventoryv1.Reply) { r.Applied.Cursor = 1 })
		}, false},
		"the service holds staged events": {func(s *trialService) {
			s.editReply = cursorOnly(func(r *inventoryv1.Reply) { r.Staged = inventoryv1.Staged{Through: 5, Digest: strings.Repeat("b", 64)} })
		}, false},
		"the cursor read answers another request": {func(s *trialService) {
			s.editReply = cursorOnly(func(r *inventoryv1.Reply) {
				r.Nonce = base64.RawURLEncoding.EncodeToString(bytes.Repeat([]byte{9}, inventoryv1.NonceBytes))
			})
		}, false},
		"the cursor read answers with a challenge": {func(s *trialService) {
			s.editReply = cursorOnly(func(r *inventoryv1.Reply) {
				r.Challenge = base64.RawURLEncoding.EncodeToString(bytes.Repeat([]byte{7}, inventoryv1.NonceBytes))
			})
		}, false},
	} {
		t.Run(name, func(t *testing.T) {
			s, dir := newTrialService(t)
			s.lose["final"] = true
			c.set(s)
			var calls atomic.Int32
			applied, err := SendFirstInventory(context.Background(), dir, capturing(&calls, trialSnapshot()))
			record := trialRecord(t, dir)
			if record == nil {
				t.Fatal("no header on disk after the last part was posted")
			}
			if c.settled {
				if err != nil || !record.Settled || applied != record.Header.Settled() {
					t.Fatalf("SendFirstInventory = %+v, %v, header %+v; want the header's tuple, read from the cursor", applied, err, record)
				}
			} else {
				notCredited(t, dir, applied, err)
			}
			requests, posted, _ := s.seen()
			if calls.Load() != 1 || posted != 1 {
				t.Fatalf("capture ran %d times and %d parts were posted; want one snapshot, posted once", calls.Load(), posted)
			}
			if s.lose[inventoryv1.OpCursor] {
				return
			}
			if len(requests) != 2 || requests[1].Op != inventoryv1.OpCursor || requests[1].Nonce == requests[0].Nonce || requests[1].Enrolment != requests[0].Enrolment {
				t.Fatalf("requests = %+v; want the challenge, then one cursor read with a nonce of its own", requests)
			}
		})
	}
}

func TestALostChallengeIsNotAskedForAgain(t *testing.T) {
	s, dir := newTrialService(t)
	s.lose[inventoryv1.OpChallenge] = true
	var calls atomic.Int32
	applied, err := SendFirstInventory(context.Background(), dir, capturing(&calls, trialSnapshot()))
	notCredited(t, dir, applied, err)
	if requests, posted, _ := s.seen(); calls.Load() != 0 || len(requests) != 1 || posted != 0 || trialRecord(t, dir) != nil {
		t.Fatalf("capture ran %d times, %d requests, %d parts; want one request and nothing captured, written or sent", calls.Load(), len(requests), posted)
	}
}

// The time runs from the start of the call. What ends after it counts for
// nothing, whatever the service did.
func TestNothingIsCreditedAfterTheTimeEnds(t *testing.T) {
	t.Run("the last answer comes late", func(t *testing.T) {
		shortBudget(t, 2*time.Second)
		s, dir := newTrialService(t)
		s.slow["final"] = 2 * firstInventoryBudget
		var calls atomic.Int32
		started := time.Now()
		applied, err := SendFirstInventory(context.Background(), dir, capturing(&calls, trialSnapshot()))
		took := time.Since(started)
		notCredited(t, dir, applied, err)
		if !errors.Is(err, context.DeadlineExceeded) || took >= 2*firstInventoryBudget {
			t.Fatalf("err = %v after %s; want the end of the time, at the time", err, took)
		}
		requests, posted, held := s.seen()
		if record := trialRecord(t, dir); record == nil || held != record.Header.Settled() || len(requests) != 1 || posted != 1 {
			t.Fatalf("header %+v, the service applied %+v after %d requests; want the snapshot applied there, not credited here and no cursor read", record, held, len(requests))
		}
		// The time of a later call does not reach back for it.
		applied, err = SendFirstInventory(context.Background(), dir, capturing(&calls, trialSnapshot()))
		notCredited(t, dir, applied, err)
		if requests, posted, _ = s.seen(); calls.Load() != 1 || len(requests) != 1 || posted != 1 {
			t.Fatalf("capture ran %d times, %d requests, %d parts; want the second call to ask, capture and send nothing", calls.Load(), len(requests), posted)
		}
	})

	t.Run("the challenge comes late", func(t *testing.T) {
		shortBudget(t, 200*time.Millisecond)
		s, dir := newTrialService(t)
		s.slow[inventoryv1.OpChallenge] = 2 * firstInventoryBudget
		var calls atomic.Int32
		applied, err := SendFirstInventory(context.Background(), dir, capturing(&calls, trialSnapshot()))
		notCredited(t, dir, applied, err)
		if _, posted, _ := s.seen(); !errors.Is(err, context.DeadlineExceeded) || calls.Load() != 0 || posted != 0 || trialRecord(t, dir) != nil {
			t.Fatalf("err = %v, capture ran %d times, %d parts; want the end of the time and nothing captured, written or sent", err, calls.Load(), posted)
		}
	})

	t.Run("the capture ends late", func(t *testing.T) {
		shortBudget(t, 2*time.Second)
		s, dir := newTrialService(t)
		applied, err := SendFirstInventory(context.Background(), dir, func(ctx context.Context, _ inventoryv1.Enrolment) (inventoryv1.Snapshot, time.Time, uint64, error) {
			at := time.Now()
			<-ctx.Done()
			return trialSnapshot(), at, 0, nil
		})
		notCredited(t, dir, applied, err)
		if _, posted, _ := s.seen(); !errors.Is(err, context.DeadlineExceeded) || posted != 0 || trialRecord(t, dir) != nil {
			t.Fatalf("err = %v, %d parts; want the end of the time and nothing written or sent", err, posted)
		}
	})
}

func TestACancelledFirstInventorySendsNothing(t *testing.T) {
	t.Run("before the call", func(t *testing.T) {
		s, dir := newTrialService(t)
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		var calls atomic.Int32
		applied, err := SendFirstInventory(ctx, dir, capturing(&calls, trialSnapshot()))
		notCredited(t, dir, applied, err)
		if _, posted, _ := s.seen(); !errors.Is(err, context.Canceled) || calls.Load() != 0 || posted != 0 || trialRecord(t, dir) != nil {
			t.Fatalf("err = %v, capture ran %d times, %d parts; want the cancellation and nothing captured, written or sent", err, calls.Load(), posted)
		}
	})

	t.Run("during the capture", func(t *testing.T) {
		s, dir := newTrialService(t)
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		applied, err := SendFirstInventory(ctx, dir, func(context.Context, inventoryv1.Enrolment) (inventoryv1.Snapshot, time.Time, uint64, error) {
			cancel()
			return trialSnapshot(), time.Now(), 0, nil
		})
		notCredited(t, dir, applied, err)
		if _, posted, _ := s.seen(); !errors.Is(err, context.Canceled) || posted != 0 || trialRecord(t, dir) != nil {
			t.Fatalf("err = %v, %d parts; want the cancellation and nothing written or sent", err, posted)
		}
	})
}

func TestOneFirstInventoryPerDataDirectory(t *testing.T) {
	s, dir := newTrialService(t)
	var calls atomic.Int32
	entered, release, done := make(chan struct{}), make(chan struct{}), make(chan error, 1)
	go func() {
		_, err := SendFirstInventory(context.Background(), dir, func(context.Context, inventoryv1.Enrolment) (inventoryv1.Snapshot, time.Time, uint64, error) {
			close(entered)
			<-release
			return trialSnapshot(), time.Now(), 0, nil
		})
		done <- err
	}()
	select {
	case <-entered:
	case err := <-done:
		t.Fatalf("the first call ended before its capture: %v", err)
	}
	applied, err := SendFirstInventory(context.Background(), dir, capturing(&calls, trialSnapshot()))
	if err == nil || applied != (inventoryv1.Applied{}) || !strings.Contains(err.Error(), "another first inventory of this machine is running") {
		t.Fatalf("a call beside another = %+v, %v; want it refused", applied, err)
	}
	close(release)
	if err = <-done; err != nil {
		t.Fatalf("the first call: %v", err)
	}
	applied, err = SendFirstInventory(context.Background(), dir, capturing(&calls, trialSnapshot()))
	if err == nil || applied != (inventoryv1.Applied{}) || !strings.Contains(err.Error(), "already sent its first inventory") {
		t.Fatalf("a call after a settled one = %+v, %v; want it refused", applied, err)
	}
	requests, posted, held := s.seen()
	if record := trialRecord(t, dir); calls.Load() != 0 || len(requests) != 1 || posted != 1 || record == nil || !record.Settled || held != record.Header.Settled() {
		t.Fatalf("capture ran %d more times, %d requests, %d parts; want one snapshot sent and settled in all", calls.Load(), len(requests), posted)
	}
}

func TestAFirstInventoryNeedsACurrentEnrolment(t *testing.T) {
	// certify gives the worker in dir another certificate for its key.
	certify := func(t *testing.T, s *trialService, dir string, edit func(*fleet.MachineCertificate)) {
		t.Helper()
		j, err := ReadJoined(dir)
		if err != nil {
			t.Fatal(err)
		}
		key, err := loadKey(dir)
		if err != nil {
			t.Fatal(err)
		}
		j.MachineCertificate = s.f.machineCertificate(pub(key), edit)
		if err = j.save(dir); err != nil {
			t.Fatal(err)
		}
	}

	t.Run("a machine that joined nothing", func(t *testing.T) {
		var calls atomic.Int32
		applied, err := SendFirstInventory(context.Background(), t.TempDir(), capturing(&calls, trialSnapshot()))
		if !errors.Is(err, ErrNotJoined) || applied != (inventoryv1.Applied{}) || calls.Load() != 0 {
			t.Fatalf("SendFirstInventory = %+v, %v; want ErrNotJoined", applied, err)
		}
	})

	for name, edit := range map[string]func(*fleet.MachineCertificate){
		"an expired certificate": func(c *fleet.MachineCertificate) {
			c.IssuedAt, c.NotAfter = signed.At(time.Now().Add(-48*time.Hour)), signed.At(time.Now().Add(-24*time.Hour))
		},
		"a certificate for another worker": func(c *fleet.MachineCertificate) { c.WorkerID = "worker-test-2" },
		"a certificate for another cell":   func(c *fleet.MachineCertificate) { c.CellID = "cell-test-2" },
	} {
		t.Run(name, func(t *testing.T) {
			s, dir := newTrialService(t)
			certify(t, s, dir, edit)
			var calls atomic.Int32
			applied, err := SendFirstInventory(context.Background(), dir, capturing(&calls, trialSnapshot()))
			notCredited(t, dir, applied, err)
			if requests, posted, _ := s.seen(); calls.Load() != 0 || len(requests) != 0 || posted != 0 || trialRecord(t, dir) != nil {
				t.Fatalf("capture ran %d times, %d requests, %d parts; want nothing asked, captured, written or sent", calls.Load(), len(requests), posted)
			}
		})
	}

	t.Run("a certificate renewed during the capture", func(t *testing.T) {
		s, dir := newTrialService(t)
		applied, err := SendFirstInventory(context.Background(), dir, func(context.Context, inventoryv1.Enrolment) (inventoryv1.Snapshot, time.Time, uint64, error) {
			certify(t, s, dir, func(c *fleet.MachineCertificate) { c.NotAfter = signed.At(time.Now().Add(48 * time.Hour)) })
			return trialSnapshot(), time.Now(), 0, nil
		})
		notCredited(t, dir, applied, err)
		if _, posted, _ := s.seen(); !strings.Contains(err.Error(), "enrolment changed") || posted != 0 || trialRecord(t, dir) != nil {
			t.Fatalf("err = %v, %d parts; want the changed enrolment refused and nothing written or sent", err, posted)
		}
	})
}
