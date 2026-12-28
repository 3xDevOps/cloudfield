package placementv1

import (
	"bytes"
	"crypto/ed25519"
	"encoding/base64"
	"strings"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/wire/signed"
)

func testKey(seed byte) ed25519.PrivateKey {
	return ed25519.NewKeyFromSeed(bytes.Repeat([]byte{seed}, ed25519.SeedSize))
}

func pub(key ed25519.PrivateKey) ed25519.PublicKey { return key.Public().(ed25519.PublicKey) }

// issued is the fixed clock T of the shared placement cases: team
// tabcdefghijkl, worker w1, epoch 7, generation 3.
var issued = time.Date(2027, 1, 15, 8, 0, 0, 0, time.UTC)

func testGrant() Grant {
	return Grant{
		Version: Version, Cell: "c1", Worker: "w1", Team: "tabcdefghijkl", Controller: "ctl1", Epoch: 7,
		Session: "vm1", Kind: KindBare, Class: "standard", Generation: 3,
		Shape: Shape{CPUMillis: 2000, MemoryBytes: 1 << 30}, EndBy: signed.At(issued.Add(time.Hour)),
		LimitsSeq: 4, GrantID: "0123456789abcdef", IssuedAt: signed.At(issued), CreateBy: signed.At(issued.Add(Life)),
	}
}

func testCreate() Create {
	return Create{
		Cell: "c1", Worker: "w1", Team: "tabcdefghijkl", Controller: "ctl1", MinEpoch: 7,
		Session: "vm1", Kind: KindBare, Class: "standard", MinGeneration: 3,
		Shape: Shape{CPUMillis: 1000, MemoryBytes: 512 << 20}, EndsAt: issued.Add(10 * time.Minute),
	}
}

const payload = `{"v":1,"key_id":"34750f98bd59fcfc","cell":"c1","worker":"w1","team":"tabcdefghijkl","controller":"ctl1","epoch":7,"session":"vm1","kind":"bare","class":"standard","generation":3,"shape":{"cpu_millis":2000,"memory_bytes":1073741824},"end_by":"2027-01-15T09:00:00Z","limits_seq":4,"grant_id":"0123456789abcdef","issued_at":"2027-01-15T08:00:00Z","create_by":"2027-01-15T08:01:00Z"}`

// The vector another implementation checks itself against: the payload
// bytes of a grant, signed with the seed of 32 bytes 0x01.
func TestVector(t *testing.T) {
	key := testKey(1)
	doc, err := Sign(key, testGrant())
	if err != nil {
		t.Fatal(err)
	}
	body, _, _ := strings.Cut(doc, ".")
	got, err := base64.RawURLEncoding.DecodeString(body)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != payload {
		t.Fatalf("the payload is\n%s\nwant\n%s", got, payload)
	}
	want, err := signed.Seal(key, signed.PlacementGrant, []byte(payload))
	if err != nil {
		t.Fatal(err)
	}
	if doc != want {
		t.Fatalf("the envelope is\n%s\nwant\n%s", doc, want)
	}
	g, err := Open(doc, pub(testKey(9)), pub(key))
	if err != nil {
		t.Fatal(err)
	}
	if err = g.Check(testCreate(), issued.Add(10*time.Second)); err != nil {
		t.Fatal(err)
	}
}

func TestOpenRefuses(t *testing.T) {
	key := testKey(1)
	doc, err := Sign(key, testGrant())
	if err != nil {
		t.Fatal(err)
	}
	if _, err = Open(doc, pub(testKey(2))); err == nil || !strings.Contains(err.Error(), "no key this machine trusts") {
		t.Errorf("a grant another key signed: %v", err)
	}
	if _, err = Open(doc); err == nil {
		t.Error("a grant with no key to check it against was taken")
	}
	change := func(old, new string) string {
		t.Helper()
		if !strings.Contains(payload, old) {
			t.Fatalf("the payload has no %s", old)
		}
		return strings.Replace(payload, old, new, 1)
	}
	for name, tc := range map[string]struct{ payload, want string }{
		"a field this reader does not know": {change(`"v":1,`, `"v":1,"max_disks":4,`), "unknown field"},
		"data after the grant":              {payload + `{}`, "signer's encoding"},
		"another field order":               {change(`"cell":"c1","worker":"w1"`, `"worker":"w1","cell":"c1"`), "signer's encoding"},
		"a newer version":                   {change(`"v":1,`, `"v":2,`), "newer"},
		"version 0":                         {change(`"v":1,`, `"v":0,`), "older"},
		"another key's id":                  {change(`"key_id":"34750f98bd59fcfc"`, `"key_id":"0000000000000000"`), "key id"},
		"no team":                           {change(`"team":"tabcdefghijkl"`, `"team":""`), "all set"},
		"a window over the life":            {change(`"create_by":"2027-01-15T08:01:00Z"`, `"create_by":"2027-01-15T08:01:01Z"`), "window"},
		"a window that ends before":         {change(`"create_by":"2027-01-15T08:01:00Z"`, `"create_by":"2027-01-15T07:59:59Z"`), "window"},
		"a time in Unix seconds":            {change(`"issued_at":"2027-01-15T08:00:00Z"`, `"issued_at":1800000000`), "time"},
		"no end":                            {change(`"end_by":"2027-01-15T09:00:00Z"`, `"end_by":"0001-01-01T00:00:00Z"`), "end_by"},
		"a short grant id":                  {change(`"grant_id":"0123456789abcdef"`, `"grant_id":"0123"`), "grant id"},
		"no shape":                          {change(`"cpu_millis":2000`, `"cpu_millis":0`), "shape"},
		"not an object":                     {`[]`, "placement grant"},
	} {
		sealed, err := signed.Seal(key, signed.PlacementGrant, []byte(tc.payload))
		if err != nil {
			t.Fatal(err)
		}
		if _, err = Open(sealed, pub(key)); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: Open = %v, want an error with %q", name, err, tc.want)
		}
	}
	// The same bytes under the same key as other kinds of document are no
	// grant.
	for _, kind := range []signed.Kind{signed.PlacementLease, signed.MachineOrder, signed.LeaseCreate, signed.ServeOrder} {
		other, err := signed.Seal(key, kind, []byte(payload))
		if err != nil {
			t.Fatal(err)
		}
		if _, err = Open(other, pub(key)); err == nil {
			t.Errorf("a %s was taken as a grant", kind)
		}
	}
}

func TestCheckRefuses(t *testing.T) {
	g := testGrant()
	at := issued.Add(10 * time.Second)
	for name, tc := range map[string]struct {
		change func(*Create)
		now    time.Time
		want   string
	}{
		"another cell":        {func(c *Create) { c.Cell = "c2" }, at, "another cell"},
		"no cell":             {func(c *Create) { c.Cell = "" }, at, "another cell"},
		"another machine":     {func(c *Create) { c.Worker = "w2" }, at, "another machine"},
		"another team":        {func(c *Create) { c.Team = "tlocal" }, at, "another team"},
		"another controller":  {func(c *Create) { c.Controller = "ctl2" }, at, "another controller"},
		"a stale epoch":       {func(c *Create) { c.MinEpoch = 8 }, at, "epoch"},
		"another id":          {func(c *Create) { c.Session = "vm2" }, at, "something else"},
		"another kind":        {func(c *Create) { c.Kind = "session" }, at, "something else"},
		"another class":       {func(c *Create) { c.Class = "large" }, at, "something else"},
		"an old generation":   {func(c *Create) { c.MinGeneration = 4 }, at, "generation"},
		"more CPU":            {func(c *Create) { c.Shape.CPUMillis = 2001 }, at, "shape"},
		"more memory":         {func(c *Create) { c.Shape.MemoryBytes = 1<<30 + 1 }, at, "shape"},
		"a later end":         {func(c *Create) { c.EndsAt = issued.Add(time.Hour + time.Second) }, at, "outlive"},
		"no end":              {func(c *Create) { c.EndsAt = time.Time{} }, at, "outlive"},
		"before the window":   {func(*Create) {}, issued.Add(-31 * time.Second), "not yet valid"},
		"presented at T+91 s": {func(*Create) {}, issued.Add(91 * time.Second), "expired"},
	} {
		c := testCreate()
		tc.change(&c)
		if err := g.Check(c, tc.now); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: Check = %v, want an error with %q", name, err, tc.want)
		}
	}
	for _, after := range []time.Duration{-30 * time.Second, 0, 90 * time.Second} {
		if err := g.Check(testCreate(), issued.Add(after)); err != nil {
			t.Errorf("Check at T%+v = %v", after, err)
		}
	}
	c := testCreate()
	c.Shape, c.EndsAt = g.Shape, g.EndBy.Time
	if err := g.Check(c, at); err != nil {
		t.Errorf("a create at the grant's ceilings: %v", err)
	}
	// An epoch above the highest seen is taken: the worker then keeps it.
	c = testCreate()
	c.MinEpoch = 6
	if err := g.Check(c, at); err != nil {
		t.Errorf("a grant at a higher epoch: %v", err)
	}
}

func TestSignRefusesAGrantOpenWould(t *testing.T) {
	g := testGrant()
	g.Epoch = 0
	if _, err := Sign(testKey(1), g); err == nil || !strings.Contains(err.Error(), "epoch") {
		t.Errorf("Sign = %v", err)
	}
}
