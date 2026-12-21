package inventoryv1

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"
)

// stageHeader is the header of a batch that carries the service from
// after to through, over the chain it holds.
func stageHeader(e Enrolment, applied Applied, chain Staged, through uint64) Header {
	return Header{
		Version: Version, Op: OpStage, Enrolment: e, Challenge: nonce(0xb4),
		Applied: applied, Staged: chain, Cursor: through, CapturedAt: at(0),
	}
}

// The digests of the two batches of TestBatchVectors: the chain after
// each.
const (
	firstBatchDigest  = "d47c77734401daebe28524781a9834c41f59de8159b3d330908101cf1c850055"
	secondBatchDigest = "0161b573b91818c3dd62a9cdd2d3868c099a78653da57b26ac36b917c4c30b58"
)

func TestBatchVectors(t *testing.T) {
	want, err := os.ReadFile("testdata/batch.json")
	if err != nil {
		t.Fatal(err)
	}
	events := testSnapshot().Events
	applied := testHeader().Applied
	first, bodies, err := SignBatch(workerKey, stageHeader(testEnrolment(), applied, Staged{}, 92), Batch{Version, events[:2]})
	if err != nil {
		t.Fatal(err)
	}
	checkVector(t, vectors(t)["batch_part"], bodies[0].Proof)
	h, content, err := Assemble(openAll(t, bodies))
	if err != nil || !bytes.Equal(content, want) {
		t.Fatalf("Assemble = %s, %v", content, err)
	}
	b, err := DecodeBatch(h, content)
	if err != nil || len(b.Events) != 2 || b.Events[1].N != 92 {
		t.Fatalf("DecodeBatch = %+v, %v", b, err)
	}
	if first.Chained() != (Staged{Through: 92, Digest: firstBatchDigest}) {
		t.Fatalf("the chain after the first batch is %+v", first.Chained())
	}
	second, _, err := SignBatch(workerKey, stageHeader(testEnrolment(), applied, first.Chained(), 95), Batch{Version, events[2:]})
	if err != nil {
		t.Fatal(err)
	}
	if second.Chained() != (Staged{Through: 95, Digest: secondBatchDigest}) {
		t.Fatalf("the chain after the second batch is %+v", second.Chained())
	}
	// The same second batch over another first one is another chain.
	fork := stageHeader(testEnrolment(), applied, Staged{Through: 92, Digest: digest(0xe9)}, 95)
	fork, _, err = SignBatch(workerKey, fork, Batch{Version, events[2:]})
	if err != nil || fork.SHA256 != second.SHA256 || fork.Chained() == second.Chained() {
		t.Errorf("a batch over another chain: %+v, %v", fork.Chained(), err)
	}
	// A snapshot with no event of its own left settles the chain.
	final := testHeader()
	final.Staged = second.Chained()
	s := testSnapshot()
	s.Events = []Event{}
	final, _, err = SignSnapshot(workerKey, final, s)
	if err != nil {
		t.Fatal(err)
	}
	if replay, err := final.Against(testEnrolment(), final.Challenge, applied, second.Chained()); err != nil || replay {
		t.Errorf("the snapshot over the chain: replay %v, %v", replay, err)
	}
	if final.Settled().Cursor != 95 {
		t.Errorf("the snapshot settles through %d", final.Settled().Cursor)
	}
}

func TestSignBatchAndDecodeRefuse(t *testing.T) {
	events := testSnapshot().Events
	applied := testHeader().Applied
	good := stageHeader(testEnrolment(), applied, Staged{}, 92)
	for name, tc := range map[string]struct {
		change func(*Header)
		events []Event
		want   string
	}{
		"a snapshot's operation":       {func(h *Header) { h.Op = OpSnapshot }, events[:2], "operation"},
		"a snapshot number":            {func(h *Header) { h.Seq = 5 }, events[:2], "no snapshot number"},
		"no event":                     {func(h *Header) { h.Cursor = 90 }, []Event{}, "at least one event"},
		"no list":                      {func(*Header) {}, nil, "written []"},
		"an event short of its cursor": {func(*Header) {}, events[:1], "not every one"},
		"an event past its cursor":     {func(*Header) {}, events[:3], "not every one"},
		"events that leave a gap":      {func(*Header) {}, []Event{events[0], events[2]}, "where event 92 belongs"},
		"events the chain already has": {func(h *Header) { h.Staged = Staged{Through: 91, Digest: digest(0xe1)} }, events[:2], "not every one"},
		"a chain behind what is applied": {func(h *Header) {
			h.Staged = Staged{Through: 90, Digest: digest(0xe1)}
		}, events[:2], "past what is applied"},
		"an event after the capture": {func(h *Header) { h.CapturedAt = at(-4 * time.Minute) }, events[:2], "after the capture"},
	} {
		h := good
		tc.change(&h)
		if _, _, err := SignBatch(workerKey, h, Batch{Version, tc.events}); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: SignBatch = %v, want an error with %q", name, err, tc.want)
		}
	}

	h, bodies, err := SignBatch(workerKey, good, Batch{Version, events[:2]})
	if err != nil {
		t.Fatal(err)
	}
	_, content, err := Assemble(openAll(t, bodies))
	if err != nil {
		t.Fatal(err)
	}
	snapshot, snapshotBodies, err := SignSnapshot(workerKey, testHeader(), testSnapshot())
	if err != nil {
		t.Fatal(err)
	}
	_, whole, err := Assemble(openAll(t, snapshotBodies))
	if err != nil {
		t.Fatal(err)
	}
	for name, tc := range map[string]struct {
		h       Header
		content []byte
		want    string
	}{
		"a field this reader does not know": {h, bytes.Replace(content, []byte(`"v":1,`), []byte(`"v":1,"final":true,`), 1), "unknown field"},
		"a snapshot's bytes":                {h, whole, "unknown field"},
		"a snapshot's header":               {snapshot, content, "not a stage"},
		"a newer version":                   {h, bytes.Replace(content, []byte(`"v":1,`), []byte(`"v":2,`), 1), "version"},
		"data after the batch":              {h, append(append([]byte{}, content...), ' '), "signer's encoding"},
	} {
		if _, err := DecodeBatch(tc.h, tc.content); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: DecodeBatch = %v, want an error with %q", name, err, tc.want)
		}
	}
	// A batch settles nothing, so it is no snapshot either.
	if _, err := DecodeSnapshot(h, content); err == nil || !strings.Contains(err.Error(), "not a snapshot") {
		t.Errorf("a batch read as a snapshot: %v", err)
	}
	if _, err := h.Against(testEnrolment(), h.Challenge, applied, Staged{}); err == nil {
		t.Error("a batch was checked as a snapshot")
	}
	if _, err := snapshot.AgainstChain(testEnrolment(), snapshot.Challenge, applied, Staged{}); err == nil {
		t.Error("a snapshot was checked as a batch")
	}
}

func TestAgainstChainAndStageOutcome(t *testing.T) {
	events := testSnapshot().Events
	applied := testHeader().Applied
	want := testEnrolment()
	first, _, err := SignBatch(workerKey, stageHeader(want, applied, Staged{}, 92), Batch{Version, events[:2]})
	if err != nil {
		t.Fatal(err)
	}
	second, _, err := SignBatch(workerKey, stageHeader(want, applied, first.Chained(), 95), Batch{Version, events[2:]})
	if err != nil {
		t.Fatal(err)
	}
	later := Applied{Seq: 5, Digest: digest(0xd5), Cursor: 95}
	other := Staged{Through: 92, Digest: digest(0xe9)}

	for name, tc := range map[string]struct {
		h         Header
		challenge string
		applied   Applied
		staged    Staged
		replay    bool
		want      error
	}{
		"the first batch":                          {first, first.Challenge, applied, Staged{}, false, nil},
		"the first batch again, its answer lost":   {first, "", applied, first.Chained(), true, nil},
		"the second batch over the first":          {second, second.Challenge, applied, first.Chained(), false, nil},
		"the second batch again":                   {second, "", applied, second.Chained(), true, nil},
		"the first batch again, to start over":     {first, first.Challenge, applied, second.Chained(), false, nil},
		"the second batch, the first one lost":     {second, second.Challenge, applied, Staged{}, false, ErrPredecessor},
		"the second batch over another chain":      {second, second.Challenge, applied, other, false, ErrPredecessor},
		"a batch after its events were settled":    {first, first.Challenge, later, Staged{}, false, ErrPredecessor},
		"a batch once applied, the old chain kept": {first, first.Challenge, later, first.Chained(), false, ErrPredecessor},
		"a batch under a snapshot's challenge":     {first, nonce(0xb1), applied, Staged{}, false, ErrChallenge},
		"a batch with no challenge in force":       {first, "", applied, Staged{}, false, ErrChallenge},
	} {
		replay, err := tc.h.AgainstChain(want, tc.challenge, tc.applied, tc.staged)
		if replay != tc.replay || !errors.Is(err, tc.want) {
			t.Errorf("%s: AgainstChain = replay %v, %v, want %v, %v", name, replay, err, tc.replay, tc.want)
		}
	}
	renewed := want
	renewed.Certificate = digest(0xc2)
	for _, staged := range []Staged{{}, first.Chained()} {
		if _, err := first.AgainstChain(renewed, first.Challenge, applied, staged); !errors.Is(err, ErrEnrolment) {
			t.Errorf("a batch under the certificate before a renewal: %v", err)
		}
	}

	for name, tc := range map[string]struct {
		applied Applied
		staged  Staged
		ok      bool
		want    error
	}{
		"the chain ends with the batch":    {applied, second.Chained(), true, nil},
		"the chain is the one it followed": {applied, first.Chained(), false, nil},
		"no chain, as after a renewal":     {applied, Staged{}, false, ErrDiverged},
		"another chain":                    {applied, other, false, ErrDiverged},
		"something else applied":           {later, Staged{}, false, ErrDiverged},
	} {
		ok, err := second.StageOutcome(tc.applied, tc.staged)
		if ok != tc.ok || !errors.Is(err, tc.want) {
			t.Errorf("%s: StageOutcome = %v, %v, want %v, %v", name, ok, err, tc.ok, tc.want)
		}
	}
	// A chain that ends at or before what is applied is no chain.
	if ok, err := second.StageOutcome(later, first.Chained()); ok || err == nil {
		t.Errorf("a chain behind what is applied: StageOutcome = %v, %v", ok, err)
	}
	// A staged batch never lets the worker forget an event.
	if settled, err := second.Outcome(applied); settled || err != nil {
		t.Errorf("Outcome of a staged batch = settled %v, %v", settled, err)
	}
}

// tail is n events after the one numbered after, each as large as its
// ids allow: a create, the end of what it created, and so on. An odd n
// leaves the last create held.
func tail(after uint64, n int) []Event {
	long := strings.Repeat("s", 60)
	events := make([]Event, n)
	for i := range events {
		number := after + uint64(i) + 1
		created := number - uint64(i%2)
		events[i] = Event{number, []string{EventCreate, EventEnd}[i%2], Identity{
			Team: teamA, Session: fmt.Sprintf("%s%04d", long, created%10000), Generation: 1, Kind: "session", Class: "standard", Epoch: 7,
			Source: Source{Under: UnderLease, Seq: 12, CreateID: fmt.Sprintf("%s%04d", long, created%10000)},
		}, at(-time.Hour)}
	}
	return events
}

// A tail of events over what one upload holds is staged in batches cut
// at event boundaries. A stage answer is lost, the worker's certificate
// is renewed mid-way, the final answer is lost while new events arrive,
// and the service stops after it applied the snapshot and before it
// dropped the chain. Nothing is forgotten before the applied tuple names
// the snapshot.
func TestCatchUpOverOneUpload(t *testing.T) {
	applied := testHeader().Applied
	journal := tail(applied.Cursor, 5000)
	if whole, _ := json.Marshal(Batch{Version, journal}); len(whole) <= MaxBytes {
		t.Fatalf("the tail is %d bytes, which one upload holds", len(whole))
	}
	if _, _, err := SignBatch(workerKey, stageHeader(testEnrolment(), applied, Staged{}, journal[len(journal)-1].N), Batch{Version, journal}); err == nil {
		t.Fatal("a batch over the size of an upload was signed")
	}

	// service is what the service holds on disk.
	type service struct {
		enrolment Enrolment
		applied   Applied
		staged    Staged
	}
	// stage sends one batch after the chain the worker believes in and
	// returns its header.
	stage := func(svc *service, e Enrolment, chain Staged, from []Event) (Header, int) {
		t.Helper()
		b, err := Pack(from)
		if err != nil {
			t.Fatal(err)
		}
		h, bodies, err := SignBatch(workerKey, stageHeader(e, applied, chain, b.Events[len(b.Events)-1].N), b)
		if err != nil {
			t.Fatal(err)
		}
		if h.Bytes > MaxBytes || len(bodies) > MaxParts {
			t.Fatalf("a batch of %d bytes in %d parts", h.Bytes, len(bodies))
		}
		got, content, err := Assemble(openAll(t, bodies))
		if err != nil {
			t.Fatal(err)
		}
		if _, err = DecodeBatch(got, content); err != nil {
			t.Fatal(err)
		}
		replay, err := got.AgainstChain(svc.enrolment, got.Challenge, svc.applied, svc.staged)
		if err != nil {
			t.Fatalf("batch through %d: %v", got.Cursor, err)
		}
		if !replay {
			svc.staged = got.Chained()
		}
		return h, len(b.Events)
	}

	svc := &service{enrolment: testEnrolment(), applied: applied}
	first, n := stage(svc, testEnrolment(), Staged{}, journal)
	if n == len(journal) || n == 0 {
		t.Fatalf("the first batch took %d of %d events", n, len(journal))
	}
	// Its answer is lost. The worker sends it again, which stages nothing
	// new, and a cursor read shows it staged.
	if replay, err := first.AgainstChain(svc.enrolment, "", svc.applied, svc.staged); err != nil || !replay {
		t.Fatalf("the first batch again: replay %v, %v", replay, err)
	}
	if ok, err := first.StageOutcome(svc.applied, svc.staged); err != nil || !ok {
		t.Fatalf("the cursor read after the lost answer: %v, %v", ok, err)
	}

	// The certificate is renewed: the service drops the chain and keeps
	// what it applied. The worker's next batch over the old chain is not
	// taken, the cursor read says so, and it starts again after applied.
	renewed := testEnrolment()
	renewed.Certificate = digest(0xc2)
	svc.enrolment, svc.staged = renewed, Staged{}
	stale := stageHeader(testEnrolment(), applied, first.Chained(), journal[n].N)
	if _, err := stale.AgainstChain(svc.enrolment, stale.Challenge, svc.applied, svc.staged); !errors.Is(err, ErrEnrolment) {
		t.Fatalf("a batch under the old certificate: %v", err)
	}
	if _, err := stale.StageOutcome(svc.applied, svc.staged); !errors.Is(err, ErrDiverged) {
		t.Fatalf("the cursor read after the renewal: %v", err)
	}
	var chain Staged
	var last Header
	sent, batches := 0, 0
	for len(journal)-sent > 100 {
		h, took := stage(svc, renewed, chain, journal[sent:])
		last = h
		if ok, err := h.StageOutcome(svc.applied, svc.staged); err != nil || !ok {
			t.Fatalf("batch %d: %v, %v", batches, ok, err)
		}
		if settled, err := h.Outcome(svc.applied); settled || err != nil {
			t.Fatalf("batch %d let the worker forget events: %v, %v", batches, settled, err)
		}
		chain, sent, batches = h.Chained(), sent+took, batches+1
	}
	if batches < 2 || svc.applied != applied {
		t.Fatalf("%d batches staged, applied %+v", batches, svc.applied)
	}

	// New events arrive. The snapshot follows the chain and carries the
	// rest.
	journal = append(journal, tail(journal[len(journal)-1].N, 3)...)
	final := Header{
		Version: Version, Op: OpSnapshot, Enrolment: renewed, Challenge: nonce(0xb5),
		Applied: applied, Staged: chain, Seq: applied.Seq + 1, Cursor: journal[len(journal)-1].N, CapturedAt: at(0),
	}
	held := journal[len(journal)-1]
	cut := Snapshot{Version, []Link{}, []Holding{{held.Identity, held.At}}, []LeaseSeen{}, journal[sent:]}
	// The last of them is a create that nothing ended. A cut without its
	// holding contradicts itself, and neither side takes it.
	bare := cut
	bare.Holdings = []Holding{}
	if _, _, signErr := SignSnapshot(workerKey, final, bare); signErr == nil || !strings.Contains(signErr.Error(), "neither holds nor ends") {
		t.Fatalf("a snapshot without the holding its last event created: SignSnapshot = %v", signErr)
	}
	content, err := json.Marshal(bare)
	if err != nil {
		t.Fatal(err)
	}
	unheld, _, err := seal(workerKey, final, content)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = DecodeSnapshot(unheld, content); err == nil || !strings.Contains(err.Error(), "neither holds nor ends") {
		t.Fatalf("a snapshot without the holding its last event created: DecodeSnapshot = %v", err)
	}
	final, bodies, err := SignSnapshot(workerKey, final, cut)
	if err != nil {
		t.Fatal(err)
	}
	got, content, err := Assemble(openAll(t, bodies))
	if err != nil {
		t.Fatal(err)
	}
	if _, err = DecodeSnapshot(got, content); err != nil {
		t.Fatal(err)
	}
	if replay, err := got.Against(svc.enrolment, got.Challenge, svc.applied, svc.staged); err != nil || replay {
		t.Fatalf("the snapshot over the chain: replay %v, %v", replay, err)
	}
	// The service applies it and stops before it answers or drops the
	// chain. More events arrive at the worker meanwhile.
	svc.applied = got.Settled()
	journal = append(journal, tail(journal[len(journal)-1].N, 2)...)
	if err := (Reply{Nonce: nonce(0xa1), Applied: svc.applied, Staged: svc.staged}).Check(testRequest(OpCursor, "")); err == nil {
		t.Error("a chain from before what is applied was read as a chain")
	}
	if _, err := last.AgainstChain(svc.enrolment, last.Challenge, svc.applied, svc.staged); !errors.Is(err, ErrPredecessor) {
		t.Errorf("the last batch again after the snapshot: %v", err)
	}
	svc.staged = Staged{}
	// The worker sends the snapshot again and reads the cursor: both say
	// applied, once.
	if replay, err := final.Against(svc.enrolment, "", svc.applied, svc.staged); err != nil || !replay {
		t.Fatalf("the snapshot again: replay %v, %v", replay, err)
	}
	if settled, err := final.Outcome(svc.applied); err != nil || !settled {
		t.Fatalf("the cursor read after the lost answer: settled %v, %v", settled, err)
	}
	// The worker forgets through the snapshot's cursor and keeps the two
	// events that came after it.
	if kept := journal[len(journal)-1].N - final.Cursor; kept != 2 {
		t.Errorf("%d events are past the settled cursor, want 2", kept)
	}
}

func TestPack(t *testing.T) {
	events := tail(0, 5000)
	b, err := Pack(events)
	if err != nil {
		t.Fatal(err)
	}
	content, _ := json.Marshal(b)
	more, _ := json.Marshal(Batch{Version, events[:len(b.Events)+1]})
	if len(content) > MaxBytes || len(more) <= MaxBytes {
		t.Errorf("Pack took %d events in %d bytes; one more is %d bytes", len(b.Events), len(content), len(more))
	}
	if b, err = Pack(events[:3]); err != nil || len(b.Events) != 3 {
		t.Errorf("Pack of 3 events = %d, %v", len(b.Events), err)
	}
	huge := events[0]
	huge.Session = strings.Repeat("s", MaxBytes)
	for name, list := range map[string][]Event{"no events": nil, "an event over a whole upload": {huge, events[1]}} {
		if _, err = Pack(list); err == nil || !strings.Contains(err.Error(), "no event that a batch can hold") {
			t.Errorf("%s: Pack = %v", name, err)
		}
	}
}
