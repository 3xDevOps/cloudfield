package signed

import (
	"bytes"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"strings"
	"testing"
	"time"
)

func testKey(seed byte) ed25519.PrivateKey {
	return ed25519.NewKeyFromSeed(bytes.Repeat([]byte{seed}, ed25519.SeedSize))
}

func public(key ed25519.PrivateKey) ed25519.PublicKey { return key.Public().(ed25519.PublicKey) }

// The vector another implementation checks itself against: the key is the
// seed of 32 bytes 0x01, and the signature was made by openssl over
// "cloudfield-placement-grant-v1", a NUL byte and the payload.
func TestVector(t *testing.T) {
	const want = "eyJhIjoxfQ.0k8lM-CsN2T4HjKsrUlgm1dKhU99-mOOLDnWiRn9N-QCs3Dr30jvKB3acG2b7Lm047KVfdMxAlRQkcq4I6lqBw"
	key := testKey(1)
	doc, err := Seal(key, PlacementGrant, []byte(`{"a":1}`))
	if err != nil {
		t.Fatal(err)
	}
	if doc != want {
		t.Fatalf("the envelope is\n%s\nwant\n%s", doc, want)
	}
	payload, err := Open(want, PlacementGrant, public(key))
	if err != nil || string(payload) != `{"a":1}` {
		t.Fatalf("Open = %q, %v", payload, err)
	}
}

func TestOpenRefuses(t *testing.T) {
	key := testKey(1)
	pub := public(key)
	doc, err := Seal(key, PlacementGrant, []byte(`{"a":1}`))
	if err != nil {
		t.Fatal(err)
	}
	body, sig, _ := strings.Cut(doc, ".")
	other, err := Seal(key, PlacementGrant, []byte(`{"a":2}`))
	if err != nil {
		t.Fatal(err)
	}
	otherBody, _, _ := strings.Cut(other, ".")
	// The last character of a 64-byte signature holds 2 bits that mean
	// nothing: "x" and "w" differ only there.
	if !strings.HasSuffix(sig, "w") {
		t.Fatalf("the signature ends in %q", sig[len(sig)-1:])
	}
	loose := sig[:len(sig)-1] + "x"
	for name, tc := range map[string]struct {
		doc  string
		kind Kind
		key  ed25519.PublicKey
		want string
	}{
		"another kind":            {doc, PlacementLease, pub, "signature is not"},
		"a kind nobody signs":     {doc, "placement", pub, "not a kind"},
		"no kind":                 {doc, "", pub, "not a kind"},
		"another key":             {doc, PlacementGrant, public(testKey(2)), "signature is not"},
		"another payload":         {otherBody + "." + sig, PlacementGrant, pub, "signature is not"},
		"no dot":                  {body + sig, PlacementGrant, pub, "a dot"},
		"two dots":                {doc + "." + sig, PlacementGrant, pub, "alphabet"},
		"padding":                 {body + "=." + sig, PlacementGrant, pub, "alphabet"},
		"standard base64":         {body + "." + strings.ReplaceAll(strings.ReplaceAll(sig, "-", "+"), "_", "/"), PlacementGrant, pub, "alphabet"},
		"a line end in a part":    {body[:4] + "\n" + body[4:] + "." + sig, PlacementGrant, pub, "alphabet"},
		"a line end after":        {doc + "\r\n", PlacementGrant, pub, "alphabet"},
		"bits past the signature": {body + "." + loose, PlacementGrant, pub, "base64url"},
		"a short signature":       {body + "." + sig[:40], PlacementGrant, pub, "signature"},
		"over the limit":          {strings.Repeat("A", MaxBytes-len(sig)) + "." + sig, PlacementGrant, pub, "over the limit"},
		"a short key":             {doc, PlacementGrant, pub[:31], "public key"},
	} {
		if _, err := Open(tc.doc, tc.kind, tc.key); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: Open = %v, want an error with %q", name, err, tc.want)
		}
	}
}

func TestSizeLimitsByKind(t *testing.T) {
	key := testKey(1)
	// A payload of n bytes with n%3 == 0 encodes to 4n/3, and the dot and
	// signature add 87.
	fits := make([]byte, (MaxBytes-87)/4*3)
	doc, err := Seal(key, PlacementGrant, fits)
	if err != nil || len(doc) > MaxBytes || len(doc) < MaxBytes-4 {
		t.Fatalf("a grant of %d bytes: %v", len(doc), err)
	}
	if _, err = Open(doc, PlacementGrant, public(key)); err != nil {
		t.Fatal(err)
	}
	over := make([]byte, len(fits)+3)
	if _, err = Seal(key, PlacementGrant, over); err == nil || !strings.Contains(err.Error(), "over the limit") {
		t.Errorf("Seal of a grant over the limit = %v", err)
	}
	for _, kind := range []Kind{Limits, Settings} {
		var large string
		large, err = Seal(key, kind, make([]byte, 40_000))
		if err != nil {
			t.Fatalf("%s: %v", kind, err)
		}
		if _, err = Open(large, kind, public(key)); err != nil {
			t.Errorf("%s: %v", kind, err)
		}
		if _, err = Seal(key, kind, make([]byte, 50_000)); err == nil {
			t.Errorf("%s: a document over %d bytes was sealed", kind, MaxLargeBytes)
		}
	}
	if _, err = Seal(key, "placement", []byte("{}")); err == nil {
		t.Error("Seal took a kind nobody signs")
	}
	if _, err = Seal(key[:10], PlacementGrant, []byte("{}")); err == nil {
		t.Error("Seal took a short key")
	}
}

// Under a small-order key, a signature made of the identity point and zero
// verifies for any payload whose hash the order divides: the key is
// refused before any signature is looked at.
func TestSmallOrderKeysAreRefused(t *testing.T) {
	for _, h := range []string{
		"0100000000000000000000000000000000000000000000000000000000000000",
		"ecffffffffffffffffffffffffffffffffffffffffffffffffffffffffffff7f",
		"0000000000000000000000000000000000000000000000000000000000000000",
		"0000000000000000000000000000000000000000000000000000000000000080",
	} {
		key, err := hex.DecodeString(h)
		if err != nil {
			t.Fatal(err)
		}
		if err = CheckKey(key); err == nil || !strings.Contains(err.Error(), "small order") {
			t.Errorf("CheckKey(%s) = %v", h, err)
		}
	}
	if err := CheckKey(public(testKey(1))); err != nil {
		t.Fatal(err)
	}
}

type document struct {
	Name string `json:"name"`
	Seq  int64  `json:"seq"`
	At   Time   `json:"at"`
}

func TestDecodeTakesOnlyTheSignersEncoding(t *testing.T) {
	const good = `{"name":"a","seq":2,"at":"2027-01-15T08:00:00Z"}`
	var d document
	if err := Decode([]byte(good), &d); err != nil {
		t.Fatal(err)
	}
	if want := time.Date(2027, 1, 15, 8, 0, 0, 0, time.UTC); d.Name != "a" || d.Seq != 2 || !d.At.Equal(want) {
		t.Fatalf("Decode read %+v", d)
	}
	again, err := json.Marshal(document{Name: "a", Seq: 2, At: At(time.Date(2027, 1, 15, 10, 0, 0, 5, time.FixedZone("", 7200)))})
	if err != nil || string(again) != good {
		t.Fatalf("the encoding is %s, %v", again, err)
	}
	for name, payload := range map[string]string{
		"a field it does not know": `{"name":"a","seq":2,"at":"2027-01-15T08:00:00Z","more":1}`,
		"another field order":      `{"seq":2,"name":"a","at":"2027-01-15T08:00:00Z"}`,
		"a field twice":            `{"name":"b","name":"a","seq":2,"at":"2027-01-15T08:00:00Z"}`,
		"space":                    `{"name":"a", "seq":2,"at":"2027-01-15T08:00:00Z"}`,
		"a line end after":         good + "\n",
		"a second value":           good + `{}`,
		"a time with an offset":    `{"name":"a","seq":2,"at":"2027-01-15T10:00:00+02:00"}`,
		"a time with a fraction":   `{"name":"a","seq":2,"at":"2027-01-15T08:00:00.5Z"}`,
		"a time as a number":       `{"name":"a","seq":2,"at":1800000000}`,
		"an escaped letter":        `{"name":"\u0061","seq":2,"at":"2027-01-15T08:00:00Z"}`,
	} {
		var d document
		if err := Decode([]byte(payload), &d); err == nil {
			t.Errorf("%s: Decode took %s", name, payload)
		}
	}
}

// Use the same key and payload throughout so only the kind distinguishes the proofs.
func TestWorkerKinds(t *testing.T) {
	key := testKey(1)
	kinds := []Kind{WorkerJoin, WorkerReport, WorkerBatch, WorkerResourceSubscribe, WorkerResourceSample, UsageRecord}
	for i, kind := range kinds {
		doc, err := Seal(key, kind, []byte(`{"version":1}`))
		if err != nil {
			t.Fatalf("%s: %v", kind, err)
		}
		for j, expected := range kinds {
			_, openErr := Open(doc, expected, public(key))
			if (openErr == nil) != (i == j) {
				t.Errorf("open %s as %s: %v", kind, expected, openErr)
			}
		}
		if limit(kind) != MaxBytes {
			t.Errorf("%s: want an envelope limit of %d", kind, MaxBytes)
		}
		if _, err = Seal(key, kind, make([]byte, MaxBytes)); err == nil {
			t.Errorf("%s: a document over %d bytes was sealed", kind, MaxBytes)
		}
	}
}

// testdata/worker-batch.json is the vector a collector checks itself
// against: one request for each route, signed with the key of the seed in
// the file. docs/worker-batches.md describes each part.
func TestWorkerBatchVector(t *testing.T) {
	raw, err := os.ReadFile("testdata/worker-batch.json")
	if err != nil {
		t.Fatal(err)
	}
	var v struct {
		Seed      string `json:"seed"`
		PublicKey string `json:"public_key"`
		Context   string `json:"context"`
		Batches   []struct {
			Route              string `json:"route"`
			MachineCertificate string `json:"machine_certificate"`
			Records            string `json:"records"`
			Payload            string `json:"payload"`
			Batch              string `json:"batch"`
			Request            string `json:"request"`
			RequestSHA256      string `json:"request_sha256"`
		} `json:"batches"`
	}
	if err = json.Unmarshal(raw, &v); err != nil {
		t.Fatal(err)
	}
	seed, err := hex.DecodeString(v.Seed)
	if err != nil || len(seed) != ed25519.SeedSize {
		t.Fatalf("seed %q: %v", v.Seed, err)
	}
	key := ed25519.NewKeyFromSeed(seed)
	if got := encoding.EncodeToString(public(key)); got != v.PublicKey {
		t.Fatalf("the public key is %s", got)
	}
	if got := hex.EncodeToString(message(WorkerBatch, nil)); got != v.Context {
		t.Fatalf("the context is %s", got)
	}
	if len(v.Batches) != 2 {
		t.Fatalf("%d batches", len(v.Batches))
	}
	sum := func(s string) string {
		h := sha256.Sum256([]byte(s))
		return hex.EncodeToString(h[:])
	}
	for _, b := range v.Batches {
		doc, err := Seal(key, WorkerBatch, []byte(b.Payload))
		if err != nil || doc != b.Batch {
			t.Fatalf("%s: Seal = %s, %v", b.Route, doc, err)
		}
		payload, err := Open(b.Batch, WorkerBatch, public(key))
		if err != nil || string(payload) != b.Payload {
			t.Fatalf("%s: Open = %q, %v", b.Route, payload, err)
		}
		if _, err := Open(b.Batch, WorkerReport, public(key)); err == nil {
			t.Fatalf("%s: a batch opens as a report", b.Route)
		}
		for name, want := range map[string]string{
			"certificate_sha256": sum(b.MachineCertificate), "records_sha256": sum(b.Records), "route": b.Route,
		} {
			if !strings.Contains(b.Payload, `"`+name+`":"`+want+`"`) {
				t.Errorf("%s: the payload's %s is not %s", b.Route, name, want)
			}
		}
		if want := `{"machine_certificate":"` + b.MachineCertificate + `","batch":"` + b.Batch + `","records":` + b.Records + `}`; b.Request != want {
			t.Errorf("%s: the request is not its three parts in order", b.Route)
		}
		if got := sum(b.Request); got != b.RequestSHA256 {
			t.Errorf("%s: the request's SHA-256 is %s", b.Route, got)
		}
	}
}
