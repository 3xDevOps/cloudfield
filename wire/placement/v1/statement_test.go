package placementv1

import (
	"encoding/base64"
	"strings"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/wire/signed"
)

// The controller of the shared cases holds the key with the seed of 32
// bytes 0x02, at epoch 7 for team tabcdefghijkl.
var controllerKey = testKey(2)

func testStatement(under string, seq int64) Statement {
	return Statement{
		Version: Version, Cell: "c1", Worker: "w1", Team: "tabcdefghijkl", Epoch: 7,
		Under: under, Seq: seq, Session: "s1", Kind: "session", Class: "standard", Generation: 3,
		Shape: Shape{CPUMillis: 2000, MemoryBytes: 1 << 30}, EndBy: signed.At(issued.Add(time.Hour)),
		CreateID: "fedcba9876543210", IssuedAt: signed.At(issued), CreateBy: signed.At(issued.Add(Life)),
	}
}

func testStatementCreate() Create {
	return Create{
		Cell: "c1", Worker: "w1", Team: "tabcdefghijkl", Controller: ControllerName(pub(controllerKey)), MinEpoch: 7,
		Session: "s1", Kind: "session", Class: "standard", MinGeneration: 3,
		Shape: Shape{CPUMillis: 1000, MemoryBytes: 512 << 20}, EndsAt: issued.Add(10 * time.Minute),
	}
}

func TestStatementVectors(t *testing.T) {
	at := issued.Add(10 * time.Second)
	for name, tc := range map[string]struct {
		under string
		seq   int64
	}{
		"statement_under_lease": {UnderLease, 12},
		"statement_under_order": {UnderOrder, 4},
	} {
		doc, err := SignStatement(controllerKey, testStatement(tc.under, tc.seq))
		if err != nil {
			t.Fatal(err)
		}
		checkVector(t, vectors(t)[name], doc)
		s, err := OpenStatement(doc, pub(controllerKey))
		if err != nil {
			t.Fatal(err)
		}
		if err = s.Check(testStatementCreate(), tc.under, tc.seq, at); err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
}

// A create under a lease: the worker opens the lease with its placement
// key, takes its own cap from it, and checks the statement against the
// lease's seq.
func TestCreateUnderLease(t *testing.T) {
	v := vectors(t)
	at := issued.Add(10 * time.Second)
	lease, err := OpenLease(v["lease"].Envelope, pub(testKey(1)))
	if err != nil {
		t.Fatal(err)
	}
	n, err := lease.Check(testHolder(), at)
	if err != nil || n != 3 {
		t.Fatalf("Check = %d, %v", n, err)
	}
	s, err := OpenStatement(v["statement_under_lease"].Envelope, pub(controllerKey))
	if err != nil {
		t.Fatal(err)
	}
	if err = s.Check(testStatementCreate(), UnderLease, lease.Seq, at); err != nil {
		t.Fatal(err)
	}
	// A statement under a serve order is none under a lease of the same
	// seq, nor the other way.
	order, err := OpenStatement(v["statement_under_order"].Envelope, pub(controllerKey))
	if err != nil {
		t.Fatal(err)
	}
	if err = order.Check(testStatementCreate(), UnderLease, order.Seq, at); err == nil || !strings.Contains(err.Error(), "under a serve-order") {
		t.Errorf("a statement under a serve order, on a lease: %v", err)
	}
	if err = s.Check(testStatementCreate(), UnderOrder, s.Seq, at); err == nil || !strings.Contains(err.Error(), "under a placement-lease") {
		t.Errorf("a statement under a lease, on a serve order: %v", err)
	}
	// The placement key makes no statement and a controller no lease.
	if _, err = OpenStatement(v["statement_under_lease"].Envelope, pub(testKey(1))); err == nil {
		t.Error("a statement was taken under the placement key")
	}
	forged, err := SignLease(controllerKey, testLease())
	if err != nil {
		t.Fatal(err)
	}
	if _, err = OpenLease(forged, pub(testKey(1))); err == nil {
		t.Error("a lease a controller signed was taken")
	}
}

func TestOpenStatementRefuses(t *testing.T) {
	payload := vectors(t)["statement_under_lease"].Payload
	name := ControllerName(pub(controllerKey))
	change := func(old, new string) string {
		t.Helper()
		if !strings.Contains(payload, old) {
			t.Fatalf("the payload has no %s", old)
		}
		return strings.Replace(payload, old, new, 1)
	}
	controller := func(new string) string { return change(`"controller":"`+name+`"`, `"controller":"`+new+`"`) }
	for name, tc := range map[string]struct{ payload, want string }{
		"a field this reader does not know": {change(`"v":1,`, `"v":1,"limits_seq":4,`), "unknown field"},
		"data after the statement":          {payload + `{}`, "signer's encoding"},
		"another field order":               {change(`"cell":"c1","worker":"w1"`, `"worker":"w1","cell":"c1"`), "signer's encoding"},
		"a newer version":                   {change(`"v":1,`, `"v":2,`), "newer"},
		"version 0":                         {change(`"v":1,`, `"v":0,`), "older"},
		"another key as controller":         {controller(ControllerName(pub(testKey(3)))), "does not name"},
		"the key with padding":              {controller(name + "="), "does not name"},
		"the key in standard base64":        {controller(base64.StdEncoding.EncodeToString(pub(controllerKey))), "does not name"},
		"the key in hex":                    {controller(KeyID(pub(controllerKey))), "does not name"},
		"a server id as controller":         {controller("srv1"), "does not name"},
		"no controller":                     {controller(""), "does not name"},
		"no worker":                         {change(`"worker":"w1"`, `"worker":""`), "all set"},
		"no team":                           {change(`"team":"tabcdefghijkl"`, `"team":""`), "all set"},
		"no session":                        {change(`"session":"s1"`, `"session":""`), "all set"},
		"under a grant":                     {change(`"under":"placement-lease"`, `"under":"placement-grant"`), "under a"},
		"under nothing":                     {change(`"under":"placement-lease"`, `"under":""`), "under a"},
		"epoch 0":                           {change(`"epoch":7`, `"epoch":0`), "start at 1"},
		"seq 0":                             {change(`"seq":12`, `"seq":0`), "start at 1"},
		"generation 0":                      {change(`"generation":3`, `"generation":0`), "start at 1"},
		"no shape":                          {change(`"memory_bytes":1073741824`, `"memory_bytes":0`), "shape"},
		"no end":                            {change(`"end_by":"2027-01-15T09:00:00Z"`, `"end_by":"0001-01-01T00:00:00Z"`), "end_by"},
		"a short create id":                 {change(`"create_id":"fedcba9876543210"`, `"create_id":"fedc"`), "create id"},
		"a create id in capitals":           {change(`"create_id":"fedcba9876543210"`, `"create_id":"FEDCBA9876543210"`), "create id"},
		"a second over the window":          {change(`"create_by":"2027-01-15T08:01:00Z"`, `"create_by":"2027-01-15T08:01:01Z"`), "window"},
		"a window that ends before":         {change(`"create_by":"2027-01-15T08:01:00Z"`, `"create_by":"2027-01-15T07:59:59Z"`), "window"},
		"a time in Unix seconds":            {change(`"issued_at":"2027-01-15T08:00:00Z"`, `"issued_at":1800000000`), "time"},
		"not an object":                     {`[]`, "create statement"},
	} {
		sealed, err := signed.Seal(controllerKey, signed.LeaseCreate, []byte(tc.payload))
		if err != nil {
			t.Fatal(err)
		}
		if _, err = OpenStatement(sealed, pub(controllerKey)); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: OpenStatement = %v, want an error with %q", name, err, tc.want)
		}
	}
	// Another team's controller cannot stand in, whatever its statement
	// names.
	other, err := signed.Seal(testKey(3), signed.LeaseCreate, []byte(payload))
	if err != nil {
		t.Fatal(err)
	}
	for _, key := range [][]byte{pub(controllerKey), pub(testKey(3))} {
		if _, err = OpenStatement(other, key); err == nil {
			t.Error("a statement another controller's key signed was taken")
		}
	}
	// The same bytes under the same key as other kinds of document are no
	// statement, and a statement is neither a grant nor a lease.
	for _, kind := range []signed.Kind{signed.PlacementGrant, signed.PlacementLease, signed.MachineOrder, signed.ServeOrder, signed.UsageRecord} {
		var sealed string
		if sealed, err = signed.Seal(controllerKey, kind, []byte(payload)); err != nil {
			t.Fatal(err)
		}
		if _, err = OpenStatement(sealed, pub(controllerKey)); err == nil {
			t.Errorf("a %s was taken as a statement", kind)
		}
	}
	doc := vectors(t)["statement_under_lease"].Envelope
	if _, err = Open(doc, pub(controllerKey)); err == nil {
		t.Error("a statement was taken as a grant")
	}
	if _, err = OpenLease(doc, pub(controllerKey)); err == nil {
		t.Error("a statement was taken as a lease")
	}
}

func TestStatementCheckRefuses(t *testing.T) {
	s := testStatement(UnderLease, 12)
	s.Controller = ControllerName(pub(controllerKey))
	at := issued.Add(10 * time.Second)
	for name, tc := range map[string]struct {
		change func(*Create)
		under  string
		seq    int64
		now    time.Time
		want   string
	}{
		"another cell":            {func(c *Create) { c.Cell = "c2" }, UnderLease, 12, at, "another cell"},
		"another machine":         {func(c *Create) { c.Worker = "w2" }, UnderLease, 12, at, "another machine"},
		"another team":            {func(c *Create) { c.Team = "tzzzzzzzzzzzz" }, UnderLease, 12, at, "another team"},
		"another controller":      {func(c *Create) { c.Controller = ControllerName(pub(testKey(3))) }, UnderLease, 12, at, "another controller"},
		"a server id on the link": {func(c *Create) { c.Controller = "srv1" }, UnderLease, 12, at, "another controller"},
		"a link one epoch on":     {func(c *Create) { c.MinEpoch = 8 }, UnderLease, 12, at, "epoch"},
		"a link one epoch back":   {func(c *Create) { c.MinEpoch = 6 }, UnderLease, 12, at, "epoch"},
		"a serve order":           {func(*Create) {}, UnderOrder, 12, at, "under a placement-lease"},
		"a later lease":           {func(*Create) {}, UnderLease, 13, at, "seq"},
		"an earlier lease":        {func(*Create) {}, UnderLease, 11, at, "seq"},
		"another session":         {func(c *Create) { c.Session = "s2" }, UnderLease, 12, at, "something else"},
		"another kind":            {func(c *Create) { c.Kind = KindBare }, UnderLease, 12, at, "something else"},
		"another class":           {func(c *Create) { c.Class = "large" }, UnderLease, 12, at, "something else"},
		"an old generation":       {func(c *Create) { c.MinGeneration = 4 }, UnderLease, 12, at, "generation"},
		"more CPU":                {func(c *Create) { c.Shape.CPUMillis = 2001 }, UnderLease, 12, at, "shape"},
		"more memory":             {func(c *Create) { c.Shape.MemoryBytes = 1<<30 + 1 }, UnderLease, 12, at, "shape"},
		"a later end":             {func(c *Create) { c.EndsAt = issued.Add(time.Hour + time.Second) }, UnderLease, 12, at, "outlive"},
		"no end":                  {func(c *Create) { c.EndsAt = time.Time{} }, UnderLease, 12, at, "outlive"},
		"before the window":       {func(*Create) {}, UnderLease, 12, issued.Add(-31 * time.Second), "not yet valid"},
		"presented at T+91 s":     {func(*Create) {}, UnderLease, 12, issued.Add(91 * time.Second), "expired"},
	} {
		c := testStatementCreate()
		tc.change(&c)
		if err := s.Check(c, tc.under, tc.seq, tc.now); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: Check = %v, want an error with %q", name, err, tc.want)
		}
	}
	for _, after := range []time.Duration{-30 * time.Second, 0, 90 * time.Second} {
		if err := s.Check(testStatementCreate(), UnderLease, 12, issued.Add(after)); err != nil {
			t.Errorf("Check at T%+v = %v", after, err)
		}
	}
	c := testStatementCreate()
	c.Shape, c.EndsAt = s.Shape, s.EndBy.Time
	if err := s.Check(c, UnderLease, 12, at); err != nil {
		t.Errorf("a create at the statement's ceilings: %v", err)
	}
}

func TestSignStatementSetsItsController(t *testing.T) {
	s := testStatement(UnderOrder, 4)
	s.Controller = "srv1"
	doc, err := SignStatement(controllerKey, s)
	if err != nil {
		t.Fatal(err)
	}
	got, err := OpenStatement(doc, pub(controllerKey))
	if err != nil || got.Controller != ControllerName(pub(controllerKey)) {
		t.Errorf("OpenStatement = %+v, %v", got, err)
	}
	s.Seq = 0
	if _, err = SignStatement(controllerKey, s); err == nil || !strings.Contains(err.Error(), "start at 1") {
		t.Errorf("SignStatement = %v", err)
	}
}
