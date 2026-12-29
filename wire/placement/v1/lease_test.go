package placementv1

import (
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

// vector is one signed document of testdata/lease.json: its payload, its
// envelope and the envelope's SHA-256.
type vector struct {
	Payload  string `json:"payload"`
	Envelope string `json:"envelope"`
	SHA256   string `json:"sha256"`
}

func vectors(t *testing.T) map[string]vector {
	t.Helper()
	data, err := os.ReadFile("testdata/lease.json")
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

func testLease() Lease {
	return Lease{
		Version: Version, Cell: "c1", Team: "tabcdefghijkl", Epoch: 7, Class: "standard",
		Workers: []LeaseWorker{{"w1", 3}, {"w2", 5}}, Seq: 12,
		IssuedAt: signed.At(issued), NotAfter: signed.At(issued.Add(LeaseLife)),
	}
}

func testHolder() Holder {
	return Holder{Cell: "c1", Worker: "w1", Team: "tabcdefghijkl", Epoch: 7, Class: "standard"}
}

func TestLeaseVector(t *testing.T) {
	key := testKey(1)
	doc, err := SignLease(key, testLease())
	if err != nil {
		t.Fatal(err)
	}
	checkVector(t, vectors(t)["lease"], doc)
	l, err := OpenLease(doc, pub(testKey(9)), pub(key))
	if err != nil {
		t.Fatal(err)
	}
	for worker, want := range map[string]int64{"w1": 3, "w2": 5} {
		h := testHolder()
		h.Worker = worker
		if got, err := l.Check(h, issued.Add(time.Hour)); err != nil || got != want {
			t.Errorf("Check on %s = %d, %v, want %d", worker, got, err, want)
		}
	}
}

// One cap for every machine is the same cap written beside each.
func TestLeaseVectorWithOneCap(t *testing.T) {
	uniform := testLease()
	uniform.Workers, uniform.Seq = []LeaseWorker{{"w1", 4}, {"w2", 4}, {"w3", 4}}, 13
	doc, err := SignLease(testKey(1), uniform)
	if err != nil {
		t.Fatal(err)
	}
	checkVector(t, vectors(t)["lease_one_cap"], doc)
	l, err := OpenLease(doc, pub(testKey(1)))
	if err != nil {
		t.Fatal(err)
	}
	for _, worker := range []string{"w1", "w2", "w3"} {
		h := testHolder()
		h.Worker = worker
		if got, err := l.Check(h, issued.Add(time.Hour)); err != nil || got != 4 {
			t.Errorf("Check on %s = %d, %v, want 4", worker, got, err)
		}
	}
}

func TestOpenLeaseRefuses(t *testing.T) {
	key := testKey(1)
	payload := vectors(t)["lease"].Payload
	doc, err := SignLease(key, testLease())
	if err != nil {
		t.Fatal(err)
	}
	if _, err = OpenLease(doc, pub(testKey(2))); err == nil || !strings.Contains(err.Error(), "no key this machine trusts") {
		t.Errorf("a lease another key signed: %v", err)
	}
	if _, err = OpenLease(doc); err == nil {
		t.Error("a lease with no key to check it against was taken")
	}
	change := func(old, new string) string {
		t.Helper()
		if !strings.Contains(payload, old) {
			t.Fatalf("the payload has no %s", old)
		}
		return strings.Replace(payload, old, new, 1)
	}
	const workers = `"workers":[{"worker":"w1","residents":3},{"worker":"w2","residents":5}]`
	for name, tc := range map[string]struct{ payload, want string }{
		"a field this reader does not know": {change(`"v":1,`, `"v":1,"controller":"ctl1",`), "unknown field"},
		"a field of a machine it does not":  {change(`"residents":3`, `"residents":3,"awake":1`), "unknown field"},
		"one cap for every machine":         {change(workers, `"workers":["w1","w2"],"residents":3`), "placement lease"},
		"data after the lease":              {payload + `{}`, "signer's encoding"},
		"another field order":               {change(`"cell":"c1","team":"tabcdefghijkl"`, `"team":"tabcdefghijkl","cell":"c1"`), "signer's encoding"},
		"a newer version":                   {change(`"v":1,`, `"v":2,`), "newer"},
		"version 0":                         {change(`"v":1,`, `"v":0,`), "older"},
		"another key's id":                  {change(`"key_id":"34750f98bd59fcfc"`, `"key_id":"0000000000000000"`), "key id"},
		"no team":                           {change(`"team":"tabcdefghijkl"`, `"team":""`), "both set"},
		"no class":                          {change(`"class":"standard"`, `"class":""`), "both set"},
		"epoch 0":                           {change(`"epoch":7`, `"epoch":0`), "start at 1"},
		"seq 0":                             {change(`"seq":12`, `"seq":0`), "start at 1"},
		"one machine":                       {change(workers, `"workers":[{"worker":"w1","residents":3}]`), "at least two"},
		"no machines":                       {change(workers, `"workers":null`), "at least two"},
		"machines out of order":             {change(workers, `"workers":[{"worker":"w2","residents":5},{"worker":"w1","residents":3}]`), "ascending"},
		"a machine twice":                   {change(workers, `"workers":[{"worker":"w1","residents":3},{"worker":"w1","residents":5}]`), "ascending"},
		"a machine with no id":              {change(`"worker":"w1"`, `"worker":""`), "cap of at least 1"},
		"a cap of 0":                        {change(`"residents":5`, `"residents":0`), "cap of at least 1"},
		"a negative cap":                    {change(`"residents":5`, `"residents":-1`), "cap of at least 1"},
		"a second over the life":            {change(`"not_after":"2027-01-15T20:00:00Z"`, `"not_after":"2027-01-15T20:00:01Z"`), "lasts"},
		"an end at its start":               {change(`"not_after":"2027-01-15T20:00:00Z"`, `"not_after":"2027-01-15T08:00:00Z"`), "lasts"},
		"no start":                          {change(`"issued_at":"2027-01-15T08:00:00Z"`, `"issued_at":"0001-01-01T00:00:00Z"`), "lasts"},
		"a time with an offset":             {change(`"issued_at":"2027-01-15T08:00:00Z"`, `"issued_at":"2027-01-15T09:00:00+01:00"`), "time"},
		"not an object":                     {`[]`, "placement lease"},
	} {
		var sealed string
		if sealed, err = signed.Seal(key, signed.PlacementLease, []byte(tc.payload)); err != nil {
			t.Fatal(err)
		}
		if _, err = OpenLease(sealed, pub(key)); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: OpenLease = %v, want an error with %q", name, err, tc.want)
		}
	}
	// The same bytes under the same key as other kinds of document are no
	// lease, and a lease is no grant.
	for _, kind := range []signed.Kind{signed.PlacementGrant, signed.MachineOrder, signed.LeaseCreate, signed.ServeOrder} {
		var other string
		if other, err = signed.Seal(key, kind, []byte(payload)); err != nil {
			t.Fatal(err)
		}
		if _, err = OpenLease(other, pub(key)); err == nil {
			t.Errorf("a %s was taken as a lease", kind)
		}
	}
	if _, err = Open(doc, pub(key)); err == nil {
		t.Error("a lease was taken as a grant")
	}
}

func TestLeaseCheckRefuses(t *testing.T) {
	l := testLease()
	at := issued.Add(time.Hour)
	for name, tc := range map[string]struct {
		change func(*Holder)
		now    time.Time
		want   string
	}{
		"another cell":          {func(h *Holder) { h.Cell = "c2" }, at, "another cell"},
		"no cell":               {func(h *Holder) { h.Cell = "" }, at, "another cell"},
		"another team":          {func(h *Holder) { h.Team = "tzzzzzzzzzzzz" }, at, "another team"},
		"a link one epoch on":   {func(h *Holder) { h.Epoch = 8 }, at, "epoch"},
		"a link one epoch back": {func(h *Holder) { h.Epoch = 6 }, at, "epoch"},
		"another class":         {func(h *Holder) { h.Class = "large" }, at, "another class"},
		"a machine not named":   {func(h *Holder) { h.Worker = "w3" }, at, "does not name"},
		"a prefix of a machine": {func(h *Holder) { h.Worker = "w" }, at, "does not name"},
		"31 s before its start": {func(*Holder) {}, issued.Add(-31 * time.Second), "not yet valid"},
		"31 s after its end":    {func(*Holder) {}, issued.Add(LeaseLife + 31*time.Second), "expired"},
	} {
		h := testHolder()
		tc.change(&h)
		if n, err := l.Check(h, tc.now); err == nil || n != 0 || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: Check = %d, %v, want an error with %q", name, n, err, tc.want)
		}
	}
	for _, after := range []time.Duration{-30 * time.Second, 0, LeaseLife, LeaseLife + 30*time.Second} {
		if _, err := l.Check(testHolder(), issued.Add(after)); err != nil {
			t.Errorf("Check at T%+v = %v", after, err)
		}
	}
}

func TestSignLeaseRefuses(t *testing.T) {
	l := testLease()
	l.Workers = l.Workers[:1]
	if _, err := SignLease(testKey(1), l); err == nil || !strings.Contains(err.Error(), "at least two") {
		t.Errorf("SignLease of a lease on one machine = %v", err)
	}
	// The envelope's size bounds how many machines a lease names.
	l = testLease()
	l.Workers = nil
	for i := range 400 {
		l.Workers = append(l.Workers, LeaseWorker{"worker" + string(rune('a'+i/26)) + string(rune('a'+i%26)), 1})
	}
	if _, err := SignLease(testKey(1), l); err == nil || !strings.Contains(err.Error(), "over the limit") {
		t.Errorf("SignLease of a lease over the envelope's size = %v", err)
	}
}
