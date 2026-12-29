package inventoryv1

import (
	"bytes"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/wire/signed"
)

// Two teams of the shared cases use the same session id, s1.
const (
	teamA = "taaaaaaaaaaaa"
	teamB = "tbbbbbbbbbbbb"
)

func at(d time.Duration) signed.Time { return signed.At(issued.Add(d)) }

func underLease(id string) Source {
	return Source{Under: UnderLease, Seq: 12, CreateID: id}
}

// testHeader follows snapshot 4, which carried the service to event 90.
func testHeader() Header {
	return Header{
		Version: Version, Op: OpSnapshot, Enrolment: testEnrolment(), Challenge: nonce(0xb1),
		Applied: Applied{Seq: 4, Digest: digest(0xd4), Cursor: 90}, Seq: 5, Cursor: 95, CapturedAt: at(0),
	}
}

// testSnapshot holds, at T: a session first reported ten hours after its
// create, one created under a lease a minute ago, and another team's
// session of the same id, created under its serve order in the very
// second of the capture. Its events carry a lease create that ended
// before any snapshot saw it, a refusal of a generation older than the
// one held, and after it the create of the one held.
func testSnapshot() Snapshot {
	ordered := Identity{Team: teamB, Session: "s1", Generation: 3, Kind: "session", Class: "large", Epoch: 2, Source: Source{Under: UnderOrder, Seq: 4, CreateID: "bbbbbbbbbbbbbbb1"}}
	ended := Identity{Team: teamA, Session: "s9", Generation: 1, Kind: "session", Class: "standard", Epoch: 7, Source: underLease("aaaaaaaaaaaaaaa9")}
	leased := Identity{Team: teamA, Session: "s2", Generation: 1, Kind: "session", Class: "standard", Epoch: 7, Source: underLease("aaaaaaaaaaaaaaa2")}
	return Snapshot{
		Version: Version,
		Links: []Link{
			{Team: teamA, Controller: base64.RawURLEncoding.EncodeToString(pub(testKey(2))), Epoch: 7, State: LinkUp},
			{Team: teamB, Controller: base64.RawURLEncoding.EncodeToString(pub(testKey(5))), Epoch: 2, State: LinkDown},
		},
		Holdings: []Holding{
			{Identity{Team: teamA, Session: "s1", Generation: 3, Kind: "session", Class: "standard", Epoch: 7, Source: Source{GrantID: "0123456789abcdef"}}, at(-10 * time.Hour)},
			{leased, at(-time.Minute)},
			{ordered, at(0)},
		},
		Leases: []LeaseSeen{{Team: teamA, Epoch: 7, Class: "standard", Seq: 12}},
		Events: []Event{
			{91, EventCreate, ended, at(-5 * time.Minute)},
			{92, EventEnd, ended, at(-3 * time.Minute)},
			{93, EventCreate, leased, at(-time.Minute)},
			{94, EventRefuse, Identity{Team: teamB, Session: "s1", Generation: 2, Kind: "session", Class: "large", Epoch: 2, Source: Source{GrantID: "fedcba9876543210"}}, at(-30 * time.Second)},
			{95, EventCreate, ordered, at(0)},
		},
	}
}

// The digest of testHeader once SignSnapshot has filled it in.
const snapshotDigest = "af49b180db9d36347b0aaa9ec69f578b7b7593fd369d290da5d133300a7d3fe7"

func openAll(t *testing.T, bodies []PartBody) []Part {
	t.Helper()
	parts := make([]Part, len(bodies))
	for i, b := range bodies {
		part, err := b.Open(pub(workerKey))
		if err != nil {
			t.Fatal(err)
		}
		parts[i] = part
	}
	return parts
}

func TestSnapshotVector(t *testing.T) {
	want, err := os.ReadFile("testdata/snapshot.json")
	if err != nil {
		t.Fatal(err)
	}
	h, bodies, err := SignSnapshot(workerKey, testHeader(), testSnapshot())
	if err != nil {
		t.Fatal(err)
	}
	if len(bodies) != 1 || bodies[0].WorkerID != "w1" || bodies[0].Part != base64.RawURLEncoding.EncodeToString(want) {
		t.Fatalf("the snapshot is not the one part of testdata/snapshot.json: %+v", bodies)
	}
	checkVector(t, vectors(t)["snapshot_part"], bodies[0].Proof)
	if h.Digest() != snapshotDigest {
		t.Fatalf("the header's digest is %s, want %s", h.Digest(), snapshotDigest)
	}
	got, content, err := Assemble(openAll(t, bodies))
	if err != nil || got.Digest() != snapshotDigest || !bytes.Equal(content, want) {
		t.Fatalf("Assemble = %+v, %v", got, err)
	}
	s, err := DecodeSnapshot(got, content)
	if err != nil {
		t.Fatal(err)
	}
	if again, _ := json.Marshal(s); !bytes.Equal(again, want) {
		t.Fatalf("DecodeSnapshot = %s", again)
	}
	// Both teams hold a session s1 of generation 3, and they are not the
	// same thing.
	if s.Holdings[0].Session != s.Holdings[2].Session || s.Holdings[0].Identity == s.Holdings[2].Identity {
		t.Error("two teams' sessions of one id were not kept apart")
	}
	// A reader that replays the example from its predecessor finds the
	// create of every holding made since the first event it carries.
	for _, hold := range s.Holdings {
		if hold.CreatedAt.Before(s.Events[0].At.Time) {
			continue
		}
		if !slices.ContainsFunc(s.Events, func(e Event) bool {
			return e.Type == EventCreate && e.Identity == hold.Identity && e.At.Equal(hold.CreatedAt.Time)
		}) {
			t.Errorf("no event creates the holding of %s for %s", hold.Session, hold.Team)
		}
	}
}

// pattern is n bytes no part of which repeats at a part's boundary.
func pattern(n int) []byte {
	b := make([]byte, n)
	for i := range b {
		b[i] = byte(i % 251)
	}
	return b
}

// The digests of an upload of pattern(MaxBytes) under testHeader: its
// header's, and the SHA-256 of the envelope of its last proof.
const (
	fullDigest    = "eb51fb43e6475d28d391c48a020586f77992687e7a719ec70d287bfa901677d1"
	fullLastProof = "79e896c98d15ce71a8e61462ab1160b0018740365973e05baa0b93e648925af6"
)

func TestParts(t *testing.T) {
	for _, tc := range []struct{ bytes, parts, last int }{
		{1, 1, 1},
		{PartBytes, 1, PartBytes},
		{PartBytes + 1, 2, 1},
		{MaxBytes - 1, MaxParts, PartBytes - 1},
		{MaxBytes, MaxParts, PartBytes},
	} {
		h, bodies, err := seal(workerKey, testHeader(), pattern(tc.bytes))
		if err != nil || h.Parts != tc.parts || h.Bytes != tc.bytes || len(bodies) != tc.parts {
			t.Fatalf("%d bytes: %d parts, %v", tc.bytes, len(bodies), err)
		}
		parts := openAll(t, bodies)
		if got := len(parts[len(parts)-1].Data); got != tc.last {
			t.Errorf("%d bytes: the last part is %d bytes, want %d", tc.bytes, got, tc.last)
		}
		if _, content, err := Assemble(parts); err != nil || !bytes.Equal(content, pattern(tc.bytes)) {
			t.Errorf("%d bytes: Assemble: %v", tc.bytes, err)
		}
		if tc.bytes == MaxBytes {
			sum := sha256.Sum256([]byte(bodies[MaxParts-1].Proof))
			if h.Digest() != fullDigest || hex.EncodeToString(sum[:]) != fullLastProof {
				t.Errorf("a full upload: digest %s, last proof %x", h.Digest(), sum)
			}
		}
	}
	for _, n := range []int{0, MaxBytes + 1} {
		if _, _, err := seal(workerKey, testHeader(), pattern(n)); err == nil || !strings.Contains(err.Error(), "an upload is 1 to") {
			t.Errorf("an upload of %d bytes: %v", n, err)
		}
	}
}

// The bounds of what is posted, measured: the JSON around a part's
// fields, the largest body, and the largest proof payload against the
// 6078 bytes an envelope of 8192 holds.
func TestMeasuredBounds(t *testing.T) {
	empty, err := json.Marshal(PartBody{})
	if err != nil || len(empty) != 37 {
		t.Fatalf("the JSON around a part is %d bytes, want 37: %v", len(empty), err)
	}
	if MaxPartBody != 51983 {
		t.Fatalf("MaxPartBody = %d", MaxPartBody)
	}
	h := testHeader()
	long := strings.Repeat("w", 63)
	h.Enrolment = Enrolment{Operator: long, Cell: long, Worker: long, Certificate: digest(0xff)}
	h.Applied = Applied{Seq: 1<<64 - 2, Digest: digest(0xff), Cursor: 1<<64 - 3}
	h.Staged = Staged{Through: 1<<64 - 2, Digest: digest(0xff)}
	h.Seq, h.Cursor = 1<<64-1, 1<<64-1
	_, bodies, err := seal(workerKey, h, pattern(MaxBytes))
	if err != nil {
		t.Fatal(err)
	}
	var largest, proof int
	for _, b := range bodies {
		body, err := json.Marshal(b)
		if err != nil {
			t.Fatal(err)
		}
		largest = max(largest, len(body))
		payload, _, _ := strings.Cut(b.Proof, ".")
		proof = max(proof, base64.RawURLEncoding.DecodedLen(len(payload)))
	}
	// With an operator, a cell and a worker id of 63 bytes each and every
	// number at its largest.
	if proof != 938 {
		t.Errorf("the largest proof payload is %d bytes, measured 938 of the 6078 an envelope holds", proof)
	}
	if largest != 45129 || largest > MaxPartBody {
		t.Errorf("the largest body is %d bytes, measured 45129 of at most %d", largest, MaxPartBody)
	}
}

func TestPartBodyOpenRefuses(t *testing.T) {
	_, bodies, err := seal(workerKey, testHeader(), pattern(PartBytes+100))
	if err != nil {
		t.Fatal(err)
	}
	full, last := bodies[0], bodies[1]
	data := func(n int) string { return base64.RawURLEncoding.EncodeToString(pattern(n)) }
	reseal := func(kind signed.Kind, change func(string) string) string {
		t.Helper()
		body, _, _ := strings.Cut(last.Proof, ".")
		payload, decodeErr := base64.RawURLEncoding.DecodeString(body)
		if decodeErr != nil {
			t.Fatal(decodeErr)
		}
		doc, sealErr := signed.Seal(workerKey, kind, []byte(change(string(payload))))
		if sealErr != nil {
			t.Fatal(sealErr)
		}
		return doc
	}
	same := func(s string) string { return s }
	for name, tc := range map[string]struct {
		body PartBody
		key  ed25519.PublicKey
		want string
	}{
		"another worker's key":           {last, pub(testKey(4)), "signature"},
		"another worker's id beside it":  {PartBody{"w2", last.Proof, last.Part}, pub(workerKey), "another worker's"},
		"a request as a proof":           {PartBody{"w1", reseal(signed.WorkerInventoryRequest, same), last.Part}, pub(workerKey), "signature"},
		"a usage record as a proof":      {PartBody{"w1", reseal(signed.UsageRecord, same), last.Part}, pub(workerKey), "signature"},
		"a field the reader does not":    {PartBody{"w1", reseal(signed.WorkerInventory, func(s string) string { return strings.Replace(s, `"v":1,`, `"v":1,"final":true,`, 1) }), last.Part}, pub(workerKey), "unknown field"},
		"a part past the count":          {PartBody{"w1", reseal(signed.WorkerInventory, func(s string) string { return strings.Replace(s, `"part":1,`, `"part":2,`, 1) }), last.Part}, pub(workerKey), "part 2 of 2"},
		"33 parts":                       {PartBody{"w1", reseal(signed.WorkerInventory, func(s string) string { return strings.Replace(s, `"parts":2,`, `"parts":33,`, 1) }), last.Part}, pub(workerKey), "1 to 32 parts"},
		"a length its parts cannot hold": {PartBody{"w1", reseal(signed.WorkerInventory, func(s string) string { return strings.Replace(s, `"bytes":32868,`, `"bytes":65537,`, 1) }), last.Part}, pub(workerKey), "are not 2 parts"},
		"an operation no proof has":      {PartBody{"w1", reseal(signed.WorkerInventory, func(s string) string { return strings.Replace(s, `"op":"snapshot"`, `"op":"cursor"`, 1) }), last.Part}, pub(workerKey), "operation"},
		"the other part's bytes":         {PartBody{"w1", last.Proof, full.Part}, pub(workerKey), "its proof says 100"},
		"a last part a byte short":       {PartBody{"w1", last.Proof, data(99)}, pub(workerKey), "its proof says 100"},
		"a full part a byte short":       {PartBody{"w1", full.Proof, data(PartBytes - 1)}, pub(workerKey), "its proof says 32768"},
		"a full part a byte over":        {PartBody{"w1", full.Proof, data(PartBytes + 1)}, pub(workerKey), "at most a full part"},
		"other bytes of the same length": {PartBody{"w1", last.Proof, base64.RawURLEncoding.EncodeToString(make([]byte, 100))}, pub(workerKey), "not the bytes"},
		"a padded part":                  {PartBody{"w1", last.Proof, base64.URLEncoding.EncodeToString(pattern(PartBytes + 100)[PartBytes:])}, pub(workerKey), "base64url"},
		"a part in standard base64":      {PartBody{"w1", last.Proof, "+" + last.Part[1:]}, pub(workerKey), "base64url"},
		"a part with a line end":         {PartBody{"w1", last.Proof, last.Part[:8] + "\n" + last.Part[8:]}, pub(workerKey), "base64url"},
	} {
		if _, err := tc.body.Open(tc.key); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: Open = %v, want an error with %q", name, err, tc.want)
		}
	}
}

func TestAssembleRefuses(t *testing.T) {
	content := pattern(2*PartBytes + 100)
	_, bodies, err := seal(workerKey, testHeader(), content)
	if err != nil {
		t.Fatal(err)
	}
	parts := openAll(t, bodies)
	other := func(change func(*Header)) []Part {
		t.Helper()
		h := testHeader()
		change(&h)
		_, changed, sealErr := seal(workerKey, h, content)
		if sealErr != nil {
			t.Fatal(sealErr)
		}
		return openAll(t, changed)
	}
	// The same bytes under a header that differs in one field are another
	// upload, and no part of one completes the other.
	conflicts := map[string]func(*Header){
		"another challenge":        func(h *Header) { h.Challenge = nonce(0xb2) },
		"another capture time":     func(h *Header) { h.CapturedAt = at(time.Second) },
		"another cursor":           func(h *Header) { h.Cursor++ },
		"another predecessor":      func(h *Header) { h.Applied.Digest = digest(0xd5) },
		"a chain where none was":   func(h *Header) { h.Staged = Staged{Through: 92, Digest: digest(0xe1)} },
		"a certificate renewed":    func(h *Header) { h.Certificate = digest(0xc2) },
		"the same id, another one": func(h *Header) { h.Cell = "c2" },
	}
	cases := map[string][]Part{
		"no parts":            nil,
		"a part missing":      parts[:2],
		"a part twice":        {parts[0], parts[1], parts[1]},
		"parts out of order":  {parts[1], parts[0], parts[2]},
		"one part too many":   {parts[0], parts[1], parts[2], parts[2]},
		"only the first part": parts[:1],
	}
	for name, change := range conflicts {
		changed := other(change)
		if changed[0].Proof.Digest() == parts[0].Proof.Digest() {
			t.Errorf("%s: the upload kept its digest", name)
		}
		cases[name+", in the last part"] = []Part{parts[0], parts[1], changed[2]}
		cases[name+", in the first part"] = []Part{changed[0], parts[1], parts[2]}
	}
	for name, list := range cases {
		if _, _, err := Assemble(list); err == nil {
			t.Errorf("%s: Assemble took it", name)
		}
	}
	// A part whose own proof held, of bytes the whole does not have.
	forged := parts[2]
	forged.Data = append([]byte{}, forged.Data...)
	forged.Data[0] ^= 1
	if _, _, err := Assemble([]Part{parts[0], parts[1], forged}); err == nil || !strings.Contains(err.Error(), "not the bytes") {
		t.Errorf("a changed part: %v", err)
	}
}

func TestSignSnapshotRefuses(t *testing.T) {
	for name, tc := range map[string]struct {
		change func(*Header)
		want   string
	}{
		"a seq that skips one":          {func(h *Header) { h.Seq = 6 }, "does not follow"},
		"the applied seq again":         {func(h *Header) { h.Seq = 4 }, "does not follow"},
		"a stage":                       {func(h *Header) { h.Op = OpStage }, "operation"},
		"no challenge":                  {func(h *Header) { h.Challenge = "" }, "challenge"},
		"a worker's nonce of 31 bytes":  {func(h *Header) { h.Challenge = base64.RawURLEncoding.EncodeToString(make([]byte, 31)) }, "challenge"},
		"no capture time":               {func(h *Header) { h.CapturedAt = signed.Time{} }, "after the capture"},
		"no certificate":                {func(h *Header) { h.Certificate = "" }, "certificate"},
		"an applied seq with no digest": {func(h *Header) { h.Applied.Digest = "" }, "applied digest"},
		"a chain behind what is applied": {func(h *Header) {
			h.Staged = Staged{Through: 90, Digest: digest(0xe1)}
		}, "past what is applied"},
	} {
		h := testHeader()
		tc.change(&h)
		if _, _, err := SignSnapshot(workerKey, h, testSnapshot()); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: SignSnapshot = %v, want an error with %q", name, err, tc.want)
		}
	}
}

func TestDecodeSnapshotRefuses(t *testing.T) {
	h, bodies, err := SignSnapshot(workerKey, testHeader(), testSnapshot())
	if err != nil {
		t.Fatal(err)
	}
	_, good, err := Assemble(openAll(t, bodies))
	if err != nil {
		t.Fatal(err)
	}
	change := func(old, new string) []byte {
		t.Helper()
		if !bytes.Contains(good, []byte(old)) {
			t.Fatalf("the snapshot has no %s", old)
		}
		return bytes.Replace(good, []byte(old), []byte(new), 1)
	}
	edit := func(f func(*Snapshot)) []byte {
		t.Helper()
		s := testSnapshot()
		f(&s)
		content, marshalErr := json.Marshal(s)
		if marshalErr != nil {
			t.Fatal(marshalErr)
		}
		return content
	}
	for name, tc := range map[string]struct {
		content []byte
		want    string
	}{
		"a field this reader does not know": {change(`"v":1,`, `"v":1,"vms":3,`), "unknown field"},
		"a field of a holding it does not":  {change(`"created_at":"2027-01-14T22:00:00Z"`, `"created_at":"2027-01-14T22:00:00Z","state":"awake"`), "unknown field"},
		"data after the snapshot":           {append(append([]byte{}, good...), "{}"...), "signer's encoding"},
		"space between tokens":              {change(`"v":1,`, `"v": 1,`), "signer's encoding"},
		"a newer version":                   {change(`"v":1,`, `"v":2,`), "version"},
		"no list of leases":                 {edit(func(s *Snapshot) { s.Leases = nil }), "written []"},
		"no list of events":                 {edit(func(s *Snapshot) { s.Events = nil }), "written []"},
		"no list of links":                  {edit(func(s *Snapshot) { s.Links = nil }), "written []"},
		"links out of order":                {edit(func(s *Snapshot) { s.Links[0], s.Links[1] = s.Links[1], s.Links[0] }), "ascending order of team"},
		"a team's link twice":               {edit(func(s *Snapshot) { s.Links[1].Team = teamA }), "ascending order of team"},
		"a link in a state it does not":     {edit(func(s *Snapshot) { s.Links[0].State = "ready" }), "a link is"},
		"a link with no controller":         {edit(func(s *Snapshot) { s.Links[0].Controller = "" }), "a link has"},
		"holdings out of order":             {edit(func(s *Snapshot) { s.Holdings[0], s.Holdings[1] = s.Holdings[1], s.Holdings[0] }), "then session"},
		"a session held twice":              {edit(func(s *Snapshot) { s.Holdings[1].Session = "s1" }), "then session"},
		"a holding with no create time":     {edit(func(s *Snapshot) { s.Holdings[0].CreatedAt = signed.Time{} }), "time of its create"},
		"a holding a second after the cut":  {edit(func(s *Snapshot) { s.Holdings[2].CreatedAt = at(time.Second) }), "after the capture"},
		"a holding of generation 0":         {edit(func(s *Snapshot) { s.Holdings[0].Generation = 0 }), "start at 1"},
		"a holding with no team":            {edit(func(s *Snapshot) { s.Holdings[0].Team = "" }), "all set"},
		"a holding under nothing":           {edit(func(s *Snapshot) { s.Holdings[0].Source = Source{} }), "under a grant"},
		"a holding under both":              {edit(func(s *Snapshot) { s.Holdings[1].GrantID = "0123456789abcdef" }), "not both"},
		"a holding under a machine order":   {edit(func(s *Snapshot) { s.Holdings[1].Under = "machine-order" }), "under a grant"},
		"a statement with no seq":           {edit(func(s *Snapshot) { s.Holdings[2].Seq = 0 }), "starts at 1"},
		"a statement with no create id":     {edit(func(s *Snapshot) { s.Holdings[2].CreateID = "" }), "create id"},
		"a short grant id":                  {edit(func(s *Snapshot) { s.Holdings[0].GrantID = "0123" }), "grant id"},
		"two leases seen for a team and epoch": {edit(func(s *Snapshot) {
			s.Leases = append(s.Leases, LeaseSeen{Team: teamA, Epoch: 7, Class: "large", Seq: 13})
		}), "one per pair"},
		"a lease seen with no class": {edit(func(s *Snapshot) { s.Leases[0].Class = "" }), "a lease seen has"},
		"a lease seen at seq 0":      {edit(func(s *Snapshot) { s.Leases[0].Seq = 0 }), "a lease seen has"},
		"an event missing":           {edit(func(s *Snapshot) { s.Events = append(s.Events[:1], s.Events[2:]...) }), "not every one"},
		"the last event missing":     {edit(func(s *Snapshot) { s.Events = s.Events[:4] }), "not every one"},
		"an event the service has": {edit(func(s *Snapshot) {
			s.Events = append([]Event{{90, EventEnd, s.Events[0].Identity, at(-time.Hour)}}, s.Events...)
		}), "not every one"},
		"an event twice":                             {edit(func(s *Snapshot) { s.Events[1] = s.Events[0] }), "where event 92 belongs"},
		"events out of order":                        {edit(func(s *Snapshot) { s.Events[0], s.Events[1] = s.Events[1], s.Events[0] }), "where event 91 belongs"},
		"an event of no known type":                  {edit(func(s *Snapshot) { s.Events[3].Type = "move" }), "an event is"},
		"an event with no time":                      {edit(func(s *Snapshot) { s.Events[3].At = signed.Time{} }), "has a time"},
		"an event after the capture":                 {edit(func(s *Snapshot) { s.Events[3].At = at(time.Second) }), "after the capture"},
		"a create at another time than its holding":  {edit(func(s *Snapshot) { s.Events[2].At = at(-2 * time.Minute) }), "disagree"},
		"a create under another id than its holding": {edit(func(s *Snapshot) { s.Events[2].CreateID = "aaaaaaaaaaaaaaa3" }), "disagree"},
		"a create at another epoch than its holding": {edit(func(s *Snapshot) { s.Events[2].Epoch = 6 }), "disagree"},
		"an end of a generation still held": {edit(func(s *Snapshot) {
			s.Events[3] = Event{94, EventEnd, s.Holdings[0].Identity, at(0)}
		}), "still holds"},
		// A create the snapshot carries and does not hold is answered only
		// by the end of that very identity, after it.
		"a create neither held nor ended": {edit(func(s *Snapshot) {
			s.Holdings = append(s.Holdings[:1], s.Holdings[2:]...)
		}), "neither holds nor ends"},
		"a create whose end came before it": {edit(func(s *Snapshot) {
			s.Events[0].Type, s.Events[1].Type = EventEnd, EventCreate
		}), "neither holds nor ends"},
		"a create refused after it, not ended":       {edit(func(s *Snapshot) { s.Events[1].Type = EventRefuse }), "neither holds nor ends"},
		"a create ended under another create id":     {edit(func(s *Snapshot) { s.Events[1].CreateID = "aaaaaaaaaaaaaaa8" }), "neither holds nor ends"},
		"a create ended under a grant":               {edit(func(s *Snapshot) { s.Events[1].Source = Source{GrantID: "0123456789abcdef"} }), "neither holds nor ends"},
		"a create ended for another team":            {edit(func(s *Snapshot) { s.Events[1].Team = teamB }), "neither holds nor ends"},
		"a create ended at another generation":       {edit(func(s *Snapshot) { s.Events[1].Generation = 2 }), "neither holds nor ends"},
		"a create ended at another controller epoch": {edit(func(s *Snapshot) { s.Events[1].Epoch = 6 }), "neither holds nor ends"},
	} {
		if _, err := DecodeSnapshot(h, tc.content); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: DecodeSnapshot = %v, want an error with %q", name, err, tc.want)
		}
	}
	// The exact boundary: a create in the second of the capture is in,
	// and the same events under a header one cursor short are not.
	short := h
	short.Cursor--
	if _, err := DecodeSnapshot(short, good); err == nil {
		t.Error("a snapshot with an event past its header's cursor was taken")
	}
	// The other team's end of its own s1 at generation 3 says nothing of
	// this team's s1 at generation 3, which the snapshot still holds.
	twin := edit(func(s *Snapshot) {
		s.Events[3] = Event{94, EventEnd, Identity{Team: "tcccccccccccc", Session: "s1", Generation: 3, Kind: "session", Class: "standard", Epoch: 1, Source: Source{GrantID: "cccccccccccccccc"}}, at(0)}
	})
	if _, err := DecodeSnapshot(h, twin); err != nil {
		t.Errorf("an end of another team's session of the same id and generation: %v", err)
	}
}
