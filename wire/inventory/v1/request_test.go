package inventoryv1

import (
	"bytes"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/wire/signed"
)

func testKey(seed byte) ed25519.PrivateKey {
	return ed25519.NewKeyFromSeed(bytes.Repeat([]byte{seed}, ed25519.SeedSize))
}

func pub(key ed25519.PrivateKey) ed25519.PublicKey { return key.Public().(ed25519.PublicKey) }

// The worker of the shared cases holds the key with the seed of 32 bytes
// 0x03. T is its clock.
var (
	workerKey = testKey(3)
	issued    = time.Date(2027, 1, 15, 8, 0, 0, 0, time.UTC)
)

func digest(seed byte) string { return hex.EncodeToString(bytes.Repeat([]byte{seed}, sha256.Size)) }

func nonce(seed byte) string {
	return base64.RawURLEncoding.EncodeToString(bytes.Repeat([]byte{seed}, NonceBytes))
}

func testEnrolment() Enrolment {
	return Enrolment{Operator: "op1", Cell: "c1", Worker: "w1", Certificate: digest(0xc1)}
}

func testRequest(op, use string) Request {
	return Request{Version: Version, Op: op, For: use, Enrolment: testEnrolment(), Nonce: nonce(0xa1), IssuedAt: signed.At(issued)}
}

// vector is one signed document of testdata/vectors.json: its payload,
// its envelope and the envelope's SHA-256.
type vector struct {
	Payload  string `json:"payload"`
	Envelope string `json:"envelope"`
	SHA256   string `json:"sha256"`
}

func vectors(t *testing.T) map[string]vector {
	t.Helper()
	data, err := os.ReadFile("testdata/vectors.json")
	if err != nil {
		t.Fatal(err)
	}
	var v map[string]vector
	if err = json.Unmarshal(data, &v); err != nil {
		t.Fatal(err)
	}
	return v
}

// checkVector fails unless doc is the vector's envelope, over its payload.
func checkVector(t *testing.T, v vector, doc string) {
	t.Helper()
	body, _, _ := strings.Cut(doc, ".")
	got, err := base64.RawURLEncoding.DecodeString(body)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != v.Payload {
		t.Fatalf("the payload is\n%s\nwant\n%s", got, v.Payload)
	}
	if doc != v.Envelope {
		t.Fatalf("the envelope is\n%s\nwant\n%s", doc, v.Envelope)
	}
	if sum := sha256.Sum256([]byte(doc)); hex.EncodeToString(sum[:]) != v.SHA256 {
		t.Fatalf("the envelope's SHA-256 is %x, want %s", sum, v.SHA256)
	}
}

func TestRequestVectors(t *testing.T) {
	for name, r := range map[string]Request{
		"request_cursor":             testRequest(OpCursor, ""),
		"request_challenge_snapshot": testRequest(OpChallenge, OpSnapshot),
		"request_challenge_stage":    testRequest(OpChallenge, OpStage),
	} {
		doc, err := SignRequest(workerKey, r)
		if err != nil {
			t.Fatal(err)
		}
		checkVector(t, vectors(t)[name], doc)
		got, err := OpenRequest(doc, pub(workerKey))
		if err != nil || got != r {
			t.Fatalf("%s: OpenRequest = %+v, %v", name, got, err)
		}
		if err = got.Check(testEnrolment(), r.Op, issued); err != nil {
			t.Errorf("%s: %v", name, err)
		}
		// A retry is the same bytes, so a service can tell it from a new
		// request.
		if again, _ := SignRequest(workerKey, r); again != doc {
			t.Errorf("%s: signing the same request twice gave two envelopes", name)
		}
	}
}

func TestOpenRequestRefuses(t *testing.T) {
	payload := vectors(t)["request_challenge_snapshot"].Payload
	change := func(old, new string) string {
		t.Helper()
		if !strings.Contains(payload, old) {
			t.Fatalf("the payload has no %s", old)
		}
		return strings.Replace(payload, old, new, 1)
	}
	for name, tc := range map[string]struct{ payload, want string }{
		"a field this reader does not know": {change(`"v":1,`, `"v":1,"applied":{},`), "unknown field"},
		"data after the request":            {payload + `{}`, "signer's encoding"},
		"another field order":               {change(`"operator":"op1","cell":"c1"`, `"cell":"c1","operator":"op1"`), "signer's encoding"},
		"a newer version":                   {change(`"v":1,`, `"v":2,`), "version"},
		"an operation it does not know":     {change(`"op":"challenge"`, `"op":"settle"`), "operation"},
		"a proof's operation":               {change(`"op":"challenge"`, `"op":"snapshot"`), "operation"},
		"a challenge for nothing":           {change(`"for":"snapshot"`, `"for":""`), "challenge is for"},
		"a challenge for a cursor":          {change(`"for":"snapshot"`, `"for":"cursor"`), "challenge is for"},
		"a cursor read for a snapshot":      {change(`"op":"challenge"`, `"op":"cursor"`), "for nothing"},
		"no operator":                       {change(`"operator":"op1"`, `"operator":""`), "both set"},
		"no cell":                           {change(`"cell":"c1"`, `"cell":""`), "both set"},
		"a worker id in capitals":           {change(`"worker":"w1"`, `"worker":"W1"`), "worker id"},
		"a worker id of 64 bytes":           {change(`"worker":"w1"`, `"worker":"`+strings.Repeat("w", 64)+`"`), "worker id"},
		"a worker id that starts with -":    {change(`"worker":"w1"`, `"worker":"-w"`), "worker id"},
		"a certificate digest in capitals":  {change(digest(0xc1), strings.ToUpper(digest(0xc1))), "certificate"},
		"a short certificate digest":        {change(digest(0xc1), digest(0xc1)[:62]), "certificate"},
		"a nonce of 31 bytes":               {change(nonce(0xa1), base64.RawURLEncoding.EncodeToString(make([]byte, 31))), "nonce"},
		"a padded nonce":                    {change(nonce(0xa1), nonce(0xa1)+"="), "nonce"},
		"no time":                           {change(`"issued_at":"2027-01-15T08:00:00Z"`, `"issued_at":"0001-01-01T00:00:00Z"`), "issued_at"},
		"not an object":                     {`[]`, "inventory request"},
	} {
		sealed, err := signed.Seal(workerKey, signed.WorkerInventoryRequest, []byte(tc.payload))
		if err != nil {
			t.Fatal(err)
		}
		if _, err = OpenRequest(sealed, pub(workerKey)); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: OpenRequest = %v, want an error with %q", name, err, tc.want)
		}
	}
	doc := vectors(t)["request_challenge_snapshot"].Envelope
	if _, err := OpenRequest(doc, pub(testKey(4))); err == nil {
		t.Error("a request another worker's key signed was taken")
	}
	// The same bytes under the same key as other kinds of document are no
	// request.
	for _, kind := range []signed.Kind{signed.WorkerInventory, signed.UsageRecord, signed.LeaseCreate} {
		other, err := signed.Seal(workerKey, kind, []byte(payload))
		if err != nil {
			t.Fatal(err)
		}
		if _, err = OpenRequest(other, pub(workerKey)); err == nil {
			t.Errorf("a %s was taken as a request", kind)
		}
	}
}

func TestRequestCheckRefuses(t *testing.T) {
	r := testRequest(OpChallenge, OpSnapshot)
	for name, tc := range map[string]struct {
		change func(*Enrolment)
		op     string
		now    time.Time
		want   string
	}{
		"the same worker id under another operator": {func(e *Enrolment) { e.Operator = "op2" }, OpChallenge, issued, "enrolment"},
		"the same worker id in another cell":        {func(e *Enrolment) { e.Cell = "c2" }, OpChallenge, issued, "enrolment"},
		"another worker":                            {func(e *Enrolment) { e.Worker = "w2" }, OpChallenge, issued, "enrolment"},
		"a renewed certificate":                     {func(e *Enrolment) { e.Certificate = digest(0xc2) }, OpChallenge, issued, "enrolment"},
		"a challenge where a cursor is read":        {func(*Enrolment) {}, OpCursor, issued, "asks for"},
		"31 s early":                                {func(*Enrolment) {}, OpChallenge, issued.Add(-31 * time.Second), "not yet valid"},
		"31 s late":                                 {func(*Enrolment) {}, OpChallenge, issued.Add(31 * time.Second), "expired"},
	} {
		want := testEnrolment()
		tc.change(&want)
		if err := r.Check(want, tc.op, tc.now); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: Check = %v, want an error with %q", name, err, tc.want)
		}
	}
	for _, after := range []time.Duration{-30 * time.Second, 0, 30 * time.Second} {
		if err := r.Check(testEnrolment(), OpChallenge, issued.Add(after)); err != nil {
			t.Errorf("Check at T%+v = %v", after, err)
		}
	}
}

func TestReplyCheck(t *testing.T) {
	challenge := testRequest(OpChallenge, OpSnapshot)
	cursor := testRequest(OpCursor, "")
	applied := Applied{Seq: 4, Digest: digest(0xd4), Cursor: 90}
	good := Reply{Nonce: nonce(0xa1), Challenge: nonce(0xb1), Applied: applied, Staged: Staged{Through: 120, Digest: digest(0xe1)}}
	if err := good.Check(challenge); err != nil {
		t.Fatal(err)
	}
	if err := (Reply{Nonce: nonce(0xa1)}).Check(cursor); err != nil {
		t.Errorf("the answer to a first cursor read: %v", err)
	}
	for name, tc := range map[string]struct {
		r      Request
		change func(*Reply)
		want   string
	}{
		"another request's nonce":           {challenge, func(p *Reply) { p.Nonce = nonce(0xa2) }, "another request"},
		"no challenge":                      {challenge, func(p *Reply) { p.Challenge = "" }, "a challenge is"},
		"a short challenge":                 {challenge, func(p *Reply) { p.Challenge = p.Challenge[:40] }, "a challenge is"},
		"a challenge on a cursor read":      {cursor, func(*Reply) {}, "no challenge"},
		"a digest before the first":         {challenge, func(p *Reply) { p.Applied.Seq = 0 }, "nothing is applied"},
		"a cursor before the first":         {challenge, func(p *Reply) { p.Applied = Applied{Cursor: 1}; p.Staged = Staged{} }, "nothing is applied"},
		"a snapshot with no digest":         {challenge, func(p *Reply) { p.Applied.Digest = "" }, "applied digest"},
		"a staged chain with no digest":     {challenge, func(p *Reply) { p.Staged.Digest = "" }, "has a digest"},
		"a staged digest in capitals":       {challenge, func(p *Reply) { p.Staged.Digest = strings.ToUpper(p.Staged.Digest) }, "staged digest"},
		"a staged chain at the applied one": {challenge, func(p *Reply) { p.Staged.Through = 90 }, "past what is applied"},
		"a staged chain behind it":          {challenge, func(p *Reply) { p.Staged.Through = 89 }, "past what is applied"},
	} {
		p := good
		tc.change(&p)
		if err := p.Check(tc.r); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: Check = %v, want an error with %q", name, err, tc.want)
		}
	}
}
