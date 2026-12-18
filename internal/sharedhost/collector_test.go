package sharedhost

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/fleetlink"
	"github.com/3xDevOps/cloudfield/wire/signed"
)

const (
	testWorkerID = "worker-test-1"
	// A machine certificate is read here only as the bytes the worker
	// was given: the receiver below knows it by them.
	testCertificate = "bWFkZS11cA.c2lnbmF0dXJl"
)

var testBatchTime = time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)

func batchKey(seed byte) ed25519.PrivateKey {
	return ed25519.NewKeyFromSeed(bytes.Repeat([]byte{seed}, ed25519.SeedSize))
}

type stored struct {
	route, recordsSHA256 string
	records              []byte
}

// receiver is a collector as wire/docs/worker-batches.md describes one,
// for one enrolled worker.
type receiver struct {
	srv *httptest.Server

	mu  sync.Mutex
	now time.Time
	// certificate is the one the worker holds now.
	certificate string
	// answer, when not 0, is the status of every reply, before anything
	// is read.
	answer int
	// loseReply makes the next reply fail after its batch is stored.
	loseReply bool
	// hold, when set, keeps every request until it is closed.
	hold    chan struct{}
	hits    int
	batches map[string]stored
	// order is the batch IDs in the order they were first stored.
	order []string
	last  []byte
}

func newReceiver(t *testing.T) (*receiver, fleetlink.Endpoint) {
	t.Helper()
	r := &receiver{now: testBatchTime, certificate: testCertificate, batches: make(map[string]stored)}
	r.srv = httptest.NewTLSServer(r)
	t.Cleanup(r.srv.Close)
	sum := sha256.Sum256(r.srv.Certificate().RawSubjectPublicKeyInfo)
	return r, fleetlink.Endpoint{URL: r.srv.URL, Pin: "sha256:" + base64.RawURLEncoding.EncodeToString(sum[:])}
}

func (r *receiver) ServeHTTP(w http.ResponseWriter, req *http.Request) {
	r.mu.Lock()
	hold := r.hold
	r.hits++
	r.mu.Unlock()
	if hold != nil {
		<-hold
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.answer != 0 {
		if r.answer == http.StatusFound {
			w.Header().Set("Location", EventsPath)
		}
		w.WriteHeader(r.answer)
		return
	}
	status := r.take(req)
	if status == http.StatusNoContent && r.loseReply {
		r.loseReply = false
		panic(http.ErrAbortHandler)
	}
	w.WriteHeader(status)
}

// take checks one request and stores its batch. The caller holds mu.
func (r *receiver) take(req *http.Request) int {
	body, err := io.ReadAll(io.LimitReader(req.Body, MaxBatchRequest+1))
	if err != nil || len(body) > MaxBatchRequest || req.Method != http.MethodPost {
		return http.StatusBadRequest
	}
	r.last = body
	var msg struct {
		MachineCertificate string          `json:"machine_certificate"`
		Batch              string          `json:"batch"`
		Records            json.RawMessage `json:"records"`
	}
	dec := json.NewDecoder(bytes.NewReader(body))
	dec.DisallowUnknownFields()
	if dec.Decode(&msg) != nil {
		return http.StatusBadRequest
	}
	if msg.MachineCertificate != r.certificate {
		return http.StatusForbidden
	}
	payload, err := signed.Open(msg.Batch, signed.WorkerBatch, batchKey(7).Public().(ed25519.PublicKey))
	if err != nil {
		return http.StatusForbidden
	}
	var p batchPayload
	if err := signed.Decode(payload, &p); err != nil {
		return http.StatusBadRequest
	}
	skew := r.now.Sub(p.IssuedAt.Time)
	if p.Version != 1 || p.WorkerID != testWorkerID || p.CertificateSHA256 != sha256Hex([]byte(msg.MachineCertificate)) ||
		p.Route != req.URL.Path || skew > signed.ClockTolerance || skew < -signed.ClockTolerance {
		return http.StatusForbidden
	}
	var records []json.RawMessage
	if json.Unmarshal(msg.Records, &records) != nil || len(records) == 0 || len(records) > BatchRecords ||
		p.RecordsSHA256 != sha256Hex(msg.Records) || len(p.BatchID) != 32 {
		return http.StatusBadRequest
	}
	if was, ok := r.batches[p.BatchID]; ok {
		if was.route != p.Route || was.recordsSHA256 != p.RecordsSHA256 {
			return http.StatusConflict
		}
		return http.StatusNoContent
	}
	r.batches[p.BatchID] = stored{p.Route, p.RecordsSHA256, msg.Records}
	r.order = append(r.order, p.BatchID)
	return http.StatusNoContent
}

func (r *receiver) set(change func(*receiver)) {
	r.mu.Lock()
	defer r.mu.Unlock()
	change(r)
}

func testCollector(t *testing.T) (*Collector, *receiver) {
	t.Helper()
	r, endpoint := newReceiver(t)
	c, err := NewCollector(endpoint, testWorkerID, func() (Identity, error) {
		return Identity{WorkerID: testWorkerID, MachineCertificate: testCertificate, Key: batchKey(7)}, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	c.now = func() time.Time {
		r.mu.Lock()
		defer r.mu.Unlock()
		return r.now
	}
	return c, r
}

func collectorOutbox(t *testing.T) (*Outbox, *receiver) {
	t.Helper()
	c, r := testCollector(t)
	o, _, _ := testOutbox(t, func(cfg *OutboxConfig) { cfg.Sink = c })
	return o, r
}

func TestCollectorTakesBothKinds(t *testing.T) {
	o, r := collectorOutbox(t)
	o.Record(flow(teamA, "s1", "203.0.113.1", 1))
	o.Record(flow(teamB, "s1", "203.0.113.2", 2))
	o.Dropped("aether-vm net.flood ", "aethervm1")
	if err := o.Flush(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(r.batches) != 2 {
		t.Fatalf("%d batches stored", len(r.batches))
	}
	for _, b := range r.batches {
		switch b.route {
		case FlowsPath:
			var got []FlowRecord
			if err := json.Unmarshal(b.records, &got); err != nil || len(got) != 2 || got[0].Team != teamA || got[1].DstPort != 2 {
				t.Fatalf("flows = %s, %v", b.records, err)
			}
		case EventsPath:
			if !strings.HasPrefix(string(b.records), `[{"kind":"net.flood","team":"taaaaaaaaaaaa","session":"s1","at":"`) {
				t.Fatalf("events = %s", b.records)
			}
		default:
			t.Fatalf("a batch for %s", b.route)
		}
	}
}

// A batch the collector stored, whose reply was lost, is sent again as
// the same batch, signed at the later time, and stored once. What came in
// meanwhile is another batch.
func TestCollectorRetryAfterALostReplyHasOneEffect(t *testing.T) {
	o, r := collectorOutbox(t)
	r.loseReply = true
	o.Record(flow(teamA, "s1", "203.0.113.1", 1))
	if err := o.Flush(context.Background()); err == nil {
		t.Fatal("a lost reply: no error")
	}
	if len(r.order) != 1 {
		t.Fatalf("%d batches stored before the reply was lost", len(r.order))
	}
	first := r.batches[r.order[0]]
	o.Record(flow(teamA, "s1", "203.0.113.1", 2))
	r.set(func(r *receiver) { r.now = r.now.Add(time.Hour) })
	if err := o.Flush(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(r.order) != 2 || r.hits != 3 {
		t.Fatalf("%d batches stored by %d requests", len(r.order), r.hits)
	}
	if again := r.batches[r.order[0]]; !bytes.Equal(again.records, first.records) || strings.Contains(string(first.records), `"dst_port":2`) {
		t.Fatalf("the first batch = %s", again.records)
	}
	if second := r.batches[r.order[1]]; !strings.Contains(string(second.records), `"dst_port":2`) || strings.Contains(string(second.records), `"dst_port":1`) {
		t.Fatalf("the second batch = %s", second.records)
	}
	if records, _ := o.Lost(); records != 0 {
		t.Fatalf("%d records lost", records)
	}
}

// identities makes a Collector for the test worker whose identity the
// test changes, with an Outbox of its own.
func identities(t *testing.T) (*Outbox, *receiver, *Identity) {
	t.Helper()
	r, endpoint := newReceiver(t)
	id := &Identity{WorkerID: testWorkerID, MachineCertificate: testCertificate, Key: batchKey(7)}
	c, err := NewCollector(endpoint, testWorkerID, func() (Identity, error) { return *id, nil })
	if err != nil {
		t.Fatal(err)
	}
	c.now = func() time.Time { return testBatchTime }
	o, _, _ := testOutbox(t, func(cfg *OutboxConfig) { cfg.Sink = c })
	return o, r, id
}

// What one worker queued does not leave under the name of the worker the
// machine became, from the first send on.
func TestCollectorRefusesAnotherWorkersName(t *testing.T) {
	o, r, id := identities(t)
	o.Record(flow(teamA, "s1", "203.0.113.1", 1))
	id.WorkerID = "worker-test-2"
	err := o.Flush(context.Background())
	if err == nil || errors.Is(err, ErrRejected) || !strings.Contains(err.Error(), `worker "worker-test-2" now`) {
		t.Fatalf("Flush as another worker = %v", err)
	}
	if r.hits != 0 {
		t.Fatalf("%d requests as another worker", r.hits)
	}
	if records, _ := o.Lost(); records != 0 {
		t.Fatalf("%d records counted lost", records)
	}
}

// A batch whose reply was lost is not sent again once the machine is
// another worker: the collector would store it a second time under the
// new name.
func TestCollectorSendsNoRetryAsANewWorker(t *testing.T) {
	o, r, id := identities(t)
	r.loseReply = true
	o.Record(flow(teamA, "s1", "203.0.113.1", 1))
	if err := o.Flush(context.Background()); err == nil {
		t.Fatal("a lost reply: no error")
	}
	id.WorkerID = "worker-test-2"
	if err := o.Flush(context.Background()); err == nil {
		t.Fatal("a retry as another worker: no error")
	}
	if r.hits != 1 || len(r.order) != 1 {
		t.Fatalf("%d requests, %d batches stored", r.hits, len(r.order))
	}
}

// A renewed certificate under the same worker ID carries the retry: the
// same batch ID, stored once.
func TestCollectorRetriesAcrossARenewal(t *testing.T) {
	o, r, id := identities(t)
	r.loseReply = true
	o.Record(flow(teamA, "s1", "203.0.113.1", 1))
	if err := o.Flush(context.Background()); err == nil {
		t.Fatal("a lost reply: no error")
	}
	const renewed = "cmVuZXdlZA.c2lnbmF0dXJl"
	id.MachineCertificate = renewed
	r.set(func(r *receiver) { r.certificate = renewed })
	if err := o.Flush(context.Background()); err != nil {
		t.Fatal(err)
	}
	if r.hits != 2 || len(r.order) != 1 || !strings.Contains(string(r.last), renewed) {
		t.Fatalf("%d requests, %d batches stored, last %s", r.hits, len(r.order), r.last)
	}
}

// A request is good for its own route, certificate and records only.
func TestCollectorBindsRouteCertificateAndRecords(t *testing.T) {
	c, r := testCollector(t)
	ctx := context.Background()
	records := []byte(`[{"flow_id":"0123456789abcdef0123456789abcdef"}]`)
	id := strings.Repeat("0a", 16)
	if err := c.Flows(ctx, Batch{ID: id, Body: records, Count: 1}); err != nil {
		t.Fatal(err)
	}
	sent := string(r.last)
	post := func(route, body string) int {
		t.Helper()
		resp, err := r.srv.Client().Post(r.srv.URL+route, "application/json", strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		_ = resp.Body.Close()
		return resp.StatusCode
	}
	if got := post(FlowsPath, sent); got != http.StatusNoContent {
		t.Fatalf("the same request again = %d", got)
	}
	for name, tc := range map[string]struct {
		route, body string
		want        int
	}{
		"another route":       {EventsPath, sent, http.StatusForbidden},
		"other records":       {FlowsPath, strings.Replace(sent, "0123456789abcdef0123", "f123456789abcdef0123", 1), http.StatusBadRequest},
		"another certificate": {FlowsPath, strings.Replace(sent, testCertificate, "b3RoZXI.c2lnbmF0dXJl", 1), http.StatusForbidden},
		"a field more":        {FlowsPath, strings.Replace(sent, `{"machine_certificate"`, `{"x":1,"machine_certificate"`, 1), http.StatusBadRequest},
	} {
		if tc.body == sent && tc.route == FlowsPath {
			t.Fatalf("%s: the request was not changed", name)
		}
		if got := post(tc.route, tc.body); got != tc.want {
			t.Errorf("%s: HTTP %d, want %d", name, got, tc.want)
		}
	}
	other, err := NewCollector(fleetlink.Endpoint{URL: c.origin, Pin: "sha256:" + base64.RawURLEncoding.EncodeToString(make([]byte, 32))}, testWorkerID, func() (Identity, error) {
		return Identity{WorkerID: testWorkerID, MachineCertificate: testCertificate, Key: batchKey(8)}, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	other.now = c.now
	forged, err := other.request(FlowsPath, Batch{ID: strings.Repeat("0b", 16), Body: records, Count: 1})
	if err != nil {
		t.Fatal(err)
	}
	if got := post(FlowsPath, string(forged)); got != http.StatusForbidden {
		t.Errorf("another key: HTTP %d", got)
	}
	if len(r.batches) != 1 {
		t.Fatalf("%d batches stored", len(r.batches))
	}

	// The same ID with other records, or for the other route, is a
	// conflict, which no later try mends.
	err = c.Flows(ctx, Batch{ID: id, Body: []byte(`[{"flow_id":"ffffffffffffffffffffffffffffffff"}]`), Count: 1})
	if !errors.Is(err, ErrRejected) || !strings.Contains(err.Error(), "409") {
		t.Fatalf("the ID again with other records = %v", err)
	}
	if err := c.Events(ctx, Batch{ID: id, Body: records, Count: 1}); !errors.Is(err, ErrRejected) {
		t.Fatalf("the ID again for the other route = %v", err)
	}
}

func TestOutboxDropsWhatTheCollectorRejects(t *testing.T) {
	o, r := collectorOutbox(t)
	r.answer = http.StatusServiceUnavailable
	o.Record(flow(teamA, "s1", "203.0.113.1", 1))
	o.Record(flow(teamA, "s1", "203.0.113.1", 2))
	o.Dropped("aether-vm net.flood ", "aethervm1")
	err := o.Flush(context.Background())
	if err == nil || errors.Is(err, ErrRejected) || !strings.Contains(err.Error(), "503") {
		t.Fatalf("Flush with the collector away = %v", err)
	}
	if records, events := o.Lost(); records != 0 || events != 0 {
		t.Fatalf("lost %d records and %d events to a 503", records, events)
	}
	r.set(func(r *receiver) { r.answer = http.StatusBadRequest })
	if err := o.Flush(context.Background()); !errors.Is(err, ErrRejected) {
		t.Fatalf("Flush with the batch rejected = %v", err)
	}
	if records, events := o.Lost(); records != 2 || events != 1 {
		t.Fatalf("lost %d records and %d events, want 2 and 1", records, events)
	}
	r.set(func(r *receiver) { r.answer, r.hits = 0, 0 })
	if err := o.Flush(context.Background()); err != nil || r.hits != 0 {
		t.Fatalf("Flush after the drop: %v, %d requests", err, r.hits)
	}
}

func TestCollectorFollowsNoRedirect(t *testing.T) {
	c, r := testCollector(t)
	r.answer = http.StatusFound
	err := c.Flows(context.Background(), Batch{ID: strings.Repeat("0a", 16), Body: []byte(`[{}]`), Count: 1})
	if err == nil || errors.Is(err, ErrRejected) || !strings.Contains(err.Error(), "302") {
		t.Fatalf("Flows = %v", err)
	}
	if r.hits != 1 {
		t.Fatalf("%d requests after a redirect", r.hits)
	}
}

// A request ends with the time its flush has left, whatever the client's
// own limit is.
func TestCollectorKeepsToItsDeadline(t *testing.T) {
	c, r := testCollector(t)
	r.hold = make(chan struct{})
	defer close(r.hold)
	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	start := time.Now()
	err := c.Flows(ctx, Batch{ID: strings.Repeat("0a", 16), Body: []byte(`[{}]`), Count: 1})
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("Flows = %v", err)
	}
	if took := time.Since(start); took > 5*time.Second {
		t.Fatalf("Flows took %s", took)
	}
}

func TestCollectorReachesOnlyItsPinnedOrigin(t *testing.T) {
	r, endpoint := newReceiver(t)
	identity := func() (Identity, error) {
		return Identity{WorkerID: testWorkerID, MachineCertificate: testCertificate, Key: batchKey(7)}, nil
	}
	for name, e := range map[string]fleetlink.Endpoint{
		"no TLS":     {URL: strings.Replace(endpoint.URL, "https://", "http://", 1), Pin: endpoint.Pin},
		"a path":     {URL: endpoint.URL + "/v1/other", Pin: endpoint.Pin},
		"no pin":     {URL: endpoint.URL},
		"a bad pin":  {URL: endpoint.URL, Pin: "sha256:AAAA"},
		"no address": {Pin: endpoint.Pin},
	} {
		if _, err := NewCollector(e, testWorkerID, identity); err == nil {
			t.Errorf("%s: no error", name)
		}
	}
	if _, err := NewCollector(endpoint, "", identity); err == nil {
		t.Error("no worker ID: no error")
	}
	wrong := sha256.Sum256([]byte("another key"))
	c, err := NewCollector(fleetlink.Endpoint{URL: endpoint.URL, Pin: "sha256:" + base64.RawURLEncoding.EncodeToString(wrong[:])}, testWorkerID, identity)
	if err != nil {
		t.Fatal(err)
	}
	if err := c.Flows(context.Background(), Batch{ID: strings.Repeat("0a", 16), Body: []byte(`[{}]`), Count: 1}); err == nil || !strings.Contains(err.Error(), "pin") {
		t.Fatalf("Flows to a machine with another key = %v", err)
	}
	if r.hits != 0 {
		t.Fatalf("%d requests reached a machine with another key", r.hits)
	}
}

func TestCollectorRejectsWhatCannotBeSent(t *testing.T) {
	c, r := testCollector(t)
	big := Batch{ID: strings.Repeat("0a", 16), Body: bytes.Repeat([]byte{'1'}, MaxBatchRequest), Count: 1}
	if err := c.Flows(context.Background(), big); !errors.Is(err, ErrRejected) || r.hits != 0 {
		t.Fatalf("a request over the limit = %v, %d requests", err, r.hits)
	}
	c.identity = func() (Identity, error) { return Identity{}, errors.New("no certificate yet") }
	err := c.Flows(context.Background(), Batch{ID: strings.Repeat("0a", 16), Body: []byte(`[{}]`), Count: 1})
	if err == nil || errors.Is(err, ErrRejected) || !strings.Contains(err.Error(), "no certificate yet") || r.hits != 0 {
		t.Fatalf("with no identity = %v, %d requests", err, r.hits)
	}
}

// The request is, byte for byte, the one of the vector a collector checks
// itself against.
func TestCollectorRequestIsTheVector(t *testing.T) {
	raw, err := os.ReadFile("../../wire/signed/testdata/worker-batch.json")
	if err != nil {
		t.Fatal(err)
	}
	var v struct {
		Seed    string `json:"seed"`
		Batches []struct {
			Route              string `json:"route"`
			MachineCertificate string `json:"machine_certificate"`
			Records            string `json:"records"`
			Payload            string `json:"payload"`
			Request            string `json:"request"`
		} `json:"batches"`
	}
	if err = json.Unmarshal(raw, &v); err != nil {
		t.Fatal(err)
	}
	seed, err := hex.DecodeString(v.Seed)
	if err != nil {
		t.Fatal(err)
	}
	routes := map[string]bool{}
	for _, b := range v.Batches {
		var p batchPayload
		if err := signed.Decode([]byte(b.Payload), &p); err != nil {
			t.Fatal(err)
		}
		c := &Collector{
			workerID: p.WorkerID,
			identity: func() (Identity, error) {
				return Identity{WorkerID: p.WorkerID, MachineCertificate: b.MachineCertificate, Key: ed25519.NewKeyFromSeed(seed)}, nil
			},
			now: func() time.Time { return p.IssuedAt.Time },
		}
		got, err := c.request(b.Route, Batch{ID: p.BatchID, Body: []byte(b.Records)})
		if err != nil || string(got) != b.Request {
			t.Fatalf("%s: the request is\n%s\nwant\n%s\n%v", b.Route, got, b.Request, err)
		}
		// These are the digests of bodies made and signed apart from
		// this code, from the same values.
		if want := map[string]string{
			FlowsPath:  "49fad70edac4abc6ce6f9c8c9cbb91aafd8ac8dd221288fca5ae42c3808a5a6d",
			EventsPath: "8e555c89a721d2ed0f5c6f89ba6fda238f6f8a7a242be2593afa6311ecd97dfa",
		}[b.Route]; sha256Hex(got) != want {
			t.Fatalf("%s: the request's SHA-256 is %s, want %s", b.Route, sha256Hex(got), want)
		}
		routes[b.Route] = true
	}
	if !routes[FlowsPath] || !routes[EventsPath] || len(routes) != 2 {
		t.Fatalf("the vector's routes = %v", routes)
	}
}
