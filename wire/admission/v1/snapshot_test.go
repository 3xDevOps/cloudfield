package admissionv1

import (
	"bytes"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/wire/signed"
)

const (
	hexA = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	hexB = "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
	hexC = "cccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccc"
)

var issued = time.Date(2027, 1, 15, 8, 0, 0, 0, time.UTC)

// testKey is the identity key of the vectors: a seed of 32 bytes of 0x01.
func testKey() ed25519.PrivateKey {
	return ed25519.NewKeyFromSeed(bytes.Repeat([]byte{1}, ed25519.SeedSize))
}

func public(key ed25519.PrivateKey) ed25519.PublicKey { return key.Public().(ed25519.PublicKey) }

// companions are the three documents every vector was issued beside. They
// stand for envelopes: a snapshot names them by their bytes alone.
var companions = [3]string{"key-certificate-envelope", "floor-envelope", "team-certificate-envelope"}

// base is a snapshot of the vectors' scope with nothing denied and no
// status.
func base(seq int64, cursor string) Snapshot {
	controller := ed25519.NewKeyFromSeed(bytes.Repeat([]byte{2}, ed25519.SeedSize))
	return Snapshot{
		Scope: Scope{
			Operator: "example-operator", Cell: "cell-test-1", Team: "tabcdefghijkl",
			ControllerKey: base64.RawURLEncoding.EncodeToString(public(controller)), Epoch: 3,
		},
		Generation: 1, Cursor: cursor, Seq: seq, IssuedAt: signed.At(issued), NotAfter: signed.At(issued.Add(12 * time.Hour)),
		KeyCertificateSHA256: SHA256(companions[0]), FloorSHA256: SHA256(companions[1]), TeamCertificateSHA256: SHA256(companions[2]),
		DeniedWorkers: []string{},
	}
}

// The three snapshots of testdata/snapshot.json: a current one that
// assigns nothing, a superseded one that denies a worker, and a later
// current one that withdraws that worker and still denies it.
func examples() map[string]Snapshot {
	empty := base(1, hexA)
	empty.Status, empty.Revision, empty.Issuance, empty.Workers = StatusCurrent, 1, 1, []Worker{}

	superseded := base(2, hexB)
	superseded.DeniedWorkers = []string{"worker-test-2"}
	superseded.Status, superseded.MinRevision = StatusSuperseded, 2

	withdrawn := base(3, hexC)
	withdrawn.DeniedWorkers = []string{"worker-test-2"}
	withdrawn.Status, withdrawn.Revision, withdrawn.Issuance = StatusCurrent, 2, 2
	withdrawn.Workers = []Worker{
		{Worker: "worker-test-1", Action: ActionAssign, Epoch: 3, Seq: 5, Ref: hexA},
		{Worker: "worker-test-2", Action: ActionWithdraw, Epoch: 3, Seq: 6, Ref: hexB},
	}
	return map[string]Snapshot{"current_empty": empty, "superseded_denied": superseded, "current_withdrawn": withdrawn}
}

func seal(t *testing.T, key ed25519.PrivateKey, s Snapshot) string {
	t.Helper()
	payload, err := json.Marshal(s)
	if err != nil {
		t.Fatal(err)
	}
	doc, err := signed.Seal(key, signed.ControllerSnapshot, payload)
	if err != nil {
		t.Fatal(err)
	}
	return doc
}

// vector is one snapshot of testdata/snapshot.json: its payload, its
// envelope and the envelope's SHA-256.
type vector struct {
	Payload  string `json:"payload"`
	Envelope string `json:"envelope"`
	SHA256   string `json:"sha256"`
}

// Another implementation signs and reads the same bytes: each example
// encodes to its vector's payload, seals to its envelope, and the envelope
// opens to the example.
func TestSnapshotVectors(t *testing.T) {
	data, err := os.ReadFile("testdata/snapshot.json")
	if err != nil {
		t.Fatal(err)
	}
	var vectors map[string]vector
	if err = json.Unmarshal(data, &vectors); err != nil {
		t.Fatal(err)
	}
	all := examples()
	if len(vectors) != len(all) {
		t.Fatalf("%d vectors for %d examples", len(vectors), len(all))
	}
	for name, s := range all {
		v := vectors[name]
		doc := seal(t, testKey(), s)
		body, _, _ := strings.Cut(doc, ".")
		payload, err := base64.RawURLEncoding.DecodeString(body)
		if err != nil {
			t.Fatal(err)
		}
		if string(payload) != v.Payload || doc != v.Envelope || SHA256(doc) != v.SHA256 {
			t.Errorf("%s: payload\n%s\nenvelope\n%s\nSHA-256 %s", name, payload, doc, SHA256(doc))
			continue
		}
		got, err := Open(v.Envelope, public(testKey()))
		if err != nil {
			t.Errorf("%s: %v", name, err)
			continue
		}
		again, err := json.Marshal(got)
		if err != nil || string(again) != v.Payload || !got.Bound(companions[0], companions[1], companions[2]) {
			t.Errorf("%s opened as %s, %v", name, again, err)
		}
	}
}

func TestOpenRefusesWhatIsNoSnapshot(t *testing.T) {
	key := testKey()
	current := examples()["current_withdrawn"]
	if _, err := Open(seal(t, key, current), public(ed25519.NewKeyFromSeed(bytes.Repeat([]byte{9}, ed25519.SeedSize)))); err == nil {
		t.Error("a snapshot opened under a key that did not sign it")
	}
	other, err := signed.Seal(key, signed.DenyList, []byte(`{}`))
	if err != nil {
		t.Fatal(err)
	}
	if _, err = Open(other, public(key)); err == nil {
		t.Error("a document of another kind opened as a snapshot")
	}
	for name, payload := range map[string]string{
		"no workers key on a current snapshot": `"status":"current","revision":1,"issuance":1}`,
		"workers that are null":                `"status":"current","revision":1,"issuance":1,"workers":null}`,
		"a view on a superseded snapshot":      `"status":"superseded","revision":1,"issuance":1,"workers":[],"min_revision":2}`,
		"a field this reader does not know":    `"status":"superseded","min_revision":2,"extra":1}`,
		"fields in another order":              `"status":"superseded","min_revision":2,"revision":0}`,
	} {
		whole, marshalErr := json.Marshal(base(1, hexA))
		if marshalErr != nil {
			t.Fatal(marshalErr)
		}
		// The base ends in its status: the case's own tail takes its place.
		head, _, _ := strings.Cut(string(whole), `"status":`)
		doc, sealErr := signed.Seal(key, signed.ControllerSnapshot, []byte(head+payload))
		if sealErr != nil {
			t.Fatal(sealErr)
		}
		if _, err = Open(doc, public(key)); err == nil {
			t.Errorf("Open took a payload with %s", name)
		}
	}
	for name, edit := range map[string]func(*Snapshot){
		"no cell":                          func(s *Snapshot) { s.Scope.Cell = "" },
		"epoch zero":                       func(s *Snapshot) { s.Scope.Epoch = 0 },
		"generation zero":                  func(s *Snapshot) { s.Generation = 0 },
		"seq zero":                         func(s *Snapshot) { s.Seq = 0 },
		"a short cursor":                   func(s *Snapshot) { s.Cursor = "aa" },
		"an upper-case digest":             func(s *Snapshot) { s.FloorSHA256 = strings.ToUpper(hexA) },
		"a life over a day":                func(s *Snapshot) { s.NotAfter = signed.At(issued.Add(Life + time.Second)) },
		"no life":                          func(s *Snapshot) { s.NotAfter = s.IssuedAt },
		"denied workers that are null":     func(s *Snapshot) { s.DeniedWorkers = nil },
		"denied workers out of order":      func(s *Snapshot) { s.DeniedWorkers = []string{"w2", "w1"} },
		"a denied worker twice":            func(s *Snapshot) { s.DeniedWorkers = []string{"w1", "w1"} },
		"an unknown status":                func(s *Snapshot) { s.Status = "pending" },
		"revision zero":                    func(s *Snapshot) { s.Revision = 0 },
		"issuance zero":                    func(s *Snapshot) { s.Issuance = 0 },
		"a minimum on a current one":       func(s *Snapshot) { s.MinRevision = 1 },
		"workers out of order":             func(s *Snapshot) { s.Workers[0], s.Workers[1] = s.Workers[1], s.Workers[0] },
		"a worker twice":                   func(s *Snapshot) { s.Workers[1].Worker = s.Workers[0].Worker },
		"an unknown action":                func(s *Snapshot) { s.Workers[0].Action = "hold" },
		"an order with no seq":             func(s *Snapshot) { s.Workers[0].Seq = 0 },
		"an order with no reference":       func(s *Snapshot) { s.Workers[0].Ref = "" },
		"residents only on an assigned":    func(s *Snapshot) { s.Workers[0].ResidentOnly = true },
		"a superseded one with no minimum": func(s *Snapshot) { s.Status, s.Revision, s.Issuance, s.Workers = StatusSuperseded, 0, 0, nil },
	} {
		s := examples()["current_withdrawn"]
		edit(&s)
		if _, err = Open(seal(t, key, s), public(key)); err == nil {
			t.Errorf("Open took a snapshot with %s", name)
		}
	}
	bound := examples()["current_empty"]
	if bound.Bound(companions[0], companions[1], "another-team-certificate") || bound.Bound(companions[1], companions[0], companions[2]) {
		t.Error("a snapshot was bound to documents it does not name")
	}
}

// A reply answers exactly the request it echoes, on the connection it was
// read from, and carries documents with a snapshot's two statuses alone.
func TestRepliesAnswerTheirOwnRequestOnTheirOwnConnection(t *testing.T) {
	scope := examples()["current_empty"].Scope
	read := CurrentRequest{Scope: scope, Operation: OperationCurrent, Nonce: "00112233445566778899aabbccddeeff", ExpectedCursor: hexA}
	whole := CurrentReply{Request: read, Channel: hexC, Status: StatusCurrent, KeyCertificate: "k", Floor: "f", TeamCertificate: "t", Snapshot: "s"}
	bare := CurrentReply{Request: read, Channel: hexC, Status: StatusChanged}
	for name, r := range map[string]CurrentReply{"a current reply": whole, "a changed reply": bare} {
		if err := r.Check(read, hexC); err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
	for name, edit := range map[string]func(*CurrentReply){
		"another nonce":                 func(r *CurrentReply) { r.Request.Nonce = "ffeeddccbbaa99887766554433221100" },
		"another cursor":                func(r *CurrentReply) { r.Request.ExpectedCursor = hexB },
		"another channel":               func(r *CurrentReply) { r.Channel = hexA },
		"no snapshot":                   func(r *CurrentReply) { r.Snapshot = "" },
		"no floor":                      func(r *CurrentReply) { r.Floor = "" },
		"documents beside changed":      func(r *CurrentReply) { r.Status = StatusChanged },
		"documents beside unconfirmed":  func(r *CurrentReply) { r.Status = StatusRecoveryUnconfirmed },
		"a watch's status":              func(r *CurrentReply) { r.Status = StatusSample },
		"superseded with one document":  func(r *CurrentReply) { *r = bare; r.Status, r.Snapshot = StatusSuperseded, "s" },
		"unconfirmed with one document": func(r *CurrentReply) { *r = bare; r.Status, r.Floor = StatusRecoveryUnconfirmed, "f" },
	} {
		r := whole
		edit(&r)
		if err := r.Check(read, hexC); err == nil {
			t.Errorf("Check took a read's reply with %s", name)
		}
	}

	sample := WatchRequest{Scope: scope, Operation: OperationWatch, Nonce: "00112233445566778899aabbccddeeff"}
	wait := sample
	wait.After = hexA
	for name, c := range map[string]struct {
		req   WatchRequest
		reply WatchReply
		ok    bool
	}{
		"a sample":                        {sample, WatchReply{Status: StatusSample, Cursor: hexA}, true},
		"a wait that ended":               {wait, WatchReply{Status: StatusUnchanged, Cursor: hexA}, true},
		"a change":                        {wait, WatchReply{Status: StatusChanged, Cursor: hexB}, true},
		"no confirmed state":              {wait, WatchReply{Status: StatusRecoveryUnconfirmed}, true},
		"a sample with no cursor":         {sample, WatchReply{Status: StatusSample}, false},
		"a sample answered as a wait":     {sample, WatchReply{Status: StatusUnchanged, Cursor: hexA}, false},
		"a wait answered as a sample":     {wait, WatchReply{Status: StatusSample, Cursor: hexA}, false},
		"unchanged at another cursor":     {wait, WatchReply{Status: StatusUnchanged, Cursor: hexB}, false},
		"changed at the same cursor":      {wait, WatchReply{Status: StatusChanged, Cursor: hexA}, false},
		"a cursor beside unconfirmed":     {wait, WatchReply{Status: StatusRecoveryUnconfirmed, Cursor: hexA}, false},
		"a read's status":                 {wait, WatchReply{Status: StatusCurrent, Cursor: hexA}, false},
		"a cursor that is not 32 bytes":   {sample, WatchReply{Status: StatusSample, Cursor: "aa"}, false},
		"the reply of another request":    {sample, WatchReply{Request: wait, Status: StatusSample, Cursor: hexA}, false},
		"the reply of another connection": {sample, WatchReply{Channel: hexA, Status: StatusSample, Cursor: hexA}, false},
	} {
		r := c.reply
		if r.Request == (WatchRequest{}) {
			r.Request = c.req
		}
		if r.Channel == "" {
			r.Channel = hexC
		}
		if err := r.Check(c.req, hexC); (err == nil) != c.ok {
			t.Errorf("%s: %v", name, err)
		}
	}
}
