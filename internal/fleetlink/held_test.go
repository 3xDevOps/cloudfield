package fleetlink

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	fleet "github.com/cloudfield-ai/cloudfield/wire/fleet/v1"
	"github.com/cloudfield-ai/cloudfield/wire/signed"
)

const (
	testHeldEnvelope  = "a-machine-certificate-envelope.for-tests"
	testHeldChallenge = "00112233445566778899aabbccddeeff00112233445566778899aabbccddeeff"
)

var testHeldWorker = HeldWorker{Operator: testOperator, CellID: testCell, WorkerID: testWorker, MachineCertificate: testHeldEnvelope}

func heldChallengeReply() string {
	return `{"version":1,"challenge":"` + testHeldChallenge + `"}`
}

type heldCall struct {
	path string
	peer ed25519.PublicKey
	body string
}

// heldService is a service that asks every caller for a certificate and
// answers its n-th request, from 0, with what answer returns.
type heldService struct {
	Endpoint
	mu    sync.Mutex
	calls []heldCall
}

func (s *heldService) seen() []heldCall {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]heldCall(nil), s.calls...)
}

func newHeldService(t *testing.T, answer func(n int) (int, string)) *heldService {
	t.Helper()
	s := &heldService{}
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		if err != nil {
			t.Errorf("read the request to %s: %v", r.URL.Path, err)
		}
		peer, _ := r.TLS.PeerCertificates[0].PublicKey.(ed25519.PublicKey)
		s.mu.Lock()
		n := len(s.calls)
		s.calls = append(s.calls, heldCall{r.URL.Path, peer, string(body)})
		s.mu.Unlock()
		status, reply := answer(n)
		w.WriteHeader(status)
		_, _ = io.WriteString(w, reply)
	}))
	srv.TLS = &tls.Config{ClientAuth: tls.RequireAnyClientCert, MinVersion: tls.VersionTLS13}
	srv.StartTLS()
	t.Cleanup(srv.Close)
	sum := sha256.Sum256(srv.Certificate().RawSubjectPublicKeyInfo)
	s.Endpoint = Endpoint{URL: srv.URL, Pin: pinPrefix + base64.RawURLEncoding.EncodeToString(sum[:])}
	return s
}

// heldAccepts answers a challenge request and then a snapshot as a service
// that takes both.
func heldAccepts(n int) (int, string) {
	if n == 0 {
		return http.StatusOK, heldChallengeReply()
	}
	return http.StatusOK, "{}"
}

func heldCertificate(t *testing.T) (tls.Certificate, ed25519.PrivateKey) {
	t.Helper()
	key := testKey(7)
	template := &x509.Certificate{SerialNumber: big.NewInt(1), NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour)}
	der, err := x509.CreateCertificate(rand.Reader, template, template, key.Public(), key)
	if err != nil {
		t.Fatal(err)
	}
	return tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key}, key
}

func heldRecords(n int) []HeldRecord {
	records := make([]HeldRecord, n)
	for i := range records {
		records[i] = HeldRecord{TeamID: "team-1", Session: fmt.Sprintf("session-%d", i), CreateID: fmt.Sprintf("create-%d", i)}
	}
	return records
}

func captures(records []HeldRecord) func(context.Context) ([]HeldRecord, error) {
	return func(context.Context) ([]HeldRecord, error) { return records, nil }
}

// One call asks for a challenge, captures only once it has one, and posts
// every record with that challenge. Both requests show the worker's
// certificate and name the worker and the digest of its machine
// certificate, in the wire's own field names and order.
func TestHeldSnapshotAsCapturesAfterTheChallengeAndPostsEveryRecord(t *testing.T) {
	shown, key := heldCertificate(t)
	s := newHeldService(t, heldAccepts)
	since := signed.At(time.Date(2026, 12, 22, 10, 0, 0, 0, time.UTC))
	records := []HeldRecord{
		{
			TeamID: "team-1", Session: "session-1", Generation: 3, CreateID: "create-1", AdmissionEpoch: 4,
			PriorController: "prior", HeldSince: &since, Epoch: 5, WithdrawalSeq: 6, CurrentController: "current",
			Frozen: true, FrozenKnown: true, LinkedKnown: true, RunningKnown: true, CapacityCounted: true, CapacityCountedKnown: true,
		},
		{TeamID: "team-1", Session: "session-2", CreateID: "create-2"},
	}
	before := time.Now().UTC().Truncate(time.Second)
	requestsAtCapture := -1
	err := s.HeldSnapshotAs(t.Context(), shown, testHeldWorker, func(context.Context) ([]HeldRecord, error) {
		requestsAtCapture = len(s.seen())
		return records, nil
	})
	if err != nil {
		t.Fatalf("a snapshot the service took: %v", err)
	}
	if requestsAtCapture != 1 {
		t.Errorf("the capture ran after %d requests, want after the challenge alone", requestsAtCapture)
	}
	calls := s.seen()
	if len(calls) != 2 {
		t.Fatalf("the service took %d requests, want a challenge and a snapshot", len(calls))
	}
	for i, path := range []string{HeldChallengePath, HeldSnapshotPath} {
		if calls[i].path != path || !calls[i].peer.Equal(key.Public()) {
			t.Errorf("request %d went to %s from the key %x, want %s from the worker's", i, calls[i].path, calls[i].peer, path)
		}
	}

	digest := sha256.Sum256([]byte(testHeldEnvelope))
	named := `"version":1,"operator":"` + testOperator + `","cell_id":"` + testCell + `","worker_id":"` + testWorker +
		`","certificate_sha256":"` + hex.EncodeToString(digest[:]) + `"`
	if want := "{" + named + "}"; calls[0].body != want {
		t.Errorf("the challenge request is\n%s\nwant\n%s", calls[0].body, want)
	}
	rest, ok := strings.CutPrefix(calls[1].body, "{"+named+`,"challenge":"`+testHeldChallenge+`","observed_at":"`)
	const second = "2006-01-02T15:04:05Z"
	if !ok || len(rest) < len(second) {
		t.Fatalf("the snapshot request does not repeat the challenge request and the challenge:\n%s", calls[1].body)
	}
	stamp, rest := rest[:len(second)], rest[len(second):]
	observed, err := time.Parse(second, stamp)
	if err != nil || observed.Before(before) || observed.After(time.Now()) {
		t.Errorf("observed_at is %q (%v), want a UTC second between the call and now", stamp, err)
	}
	want := `","records":[` +
		`{"team_id":"team-1","session":"session-1","generation":3,"create_id":"create-1","admission_epoch":4,` +
		`"prior_controller":"prior","held_since":"2026-12-22T10:00:00Z","epoch":5,"withdrawal_seq":6,"current_controller":"current",` +
		`"frozen":true,"frozen_known":true,"linked":false,"linked_known":true,"running":false,"running_known":true,` +
		`"capacity_counted":true,"capacity_counted_known":true},` +
		`{"team_id":"team-1","session":"session-2","generation":0,"create_id":"create-2","admission_epoch":0,` +
		`"prior_controller":"","held_since":null,"epoch":0,"withdrawal_seq":0,"current_controller":"",` +
		`"frozen":false,"frozen_known":false,"linked":false,"linked_known":false,"running":false,"running_known":false,` +
		`"capacity_counted":false,"capacity_counted_known":false}]}`
	if rest != want {
		t.Errorf("the snapshot's records are\n%s\nwant\n%s", rest, want)
	}
}

// A worker that holds nothing sends an empty array, never null.
func TestHeldSnapshotAsSendsAnEmptyArrayForNothingHeld(t *testing.T) {
	shown, _ := heldCertificate(t)
	for name, records := range map[string][]HeldRecord{"nil": nil, "empty": {}} {
		s := newHeldService(t, heldAccepts)
		if err := s.HeldSnapshotAs(t.Context(), shown, testHeldWorker, captures(records)); err != nil {
			t.Fatalf("%s: a snapshot of nothing held: %v", name, err)
		}
		calls := s.seen()
		if len(calls) != 2 || !strings.HasSuffix(calls[1].body, `,"records":[]}`) {
			t.Errorf("%s: the service took %d requests, the last %q, want a snapshot that ends in an empty records array", name, len(calls), calls[len(calls)-1].body)
		}
	}
}

// A snapshot larger than any other request may be is sent whole, and one
// over MaxHeldSnapshot is not sent at all. Every other request keeps the
// limit it had.
func TestHeldSnapshotAsSendsALargeCaptureWholeOrNotAtAll(t *testing.T) {
	shown, _ := heldCertificate(t)

	s := newHeldService(t, heldAccepts)
	const many = 1000
	if err := s.HeldSnapshotAs(t.Context(), shown, testHeldWorker, captures(heldRecords(many))); err != nil {
		t.Fatalf("a snapshot of %d sessions: %v", many, err)
	}
	calls := s.seen()
	if len(calls) != 2 {
		t.Fatalf("the service took %d requests, want a challenge and a snapshot", len(calls))
	}
	if len(calls[1].body) <= fleet.MaxRequest || len(calls[1].body) > MaxHeldSnapshot {
		t.Fatalf("the snapshot is %d bytes: this test wants one over %d and within %d", len(calls[1].body), fleet.MaxRequest, MaxHeldSnapshot)
	}
	var got struct {
		Records []HeldRecord `json:"records"`
	}
	if err := json.Unmarshal([]byte(calls[1].body), &got); err != nil {
		t.Fatal(err)
	}
	if len(got.Records) != many || got.Records[many-1].CreateID != fmt.Sprintf("create-%d", many-1) {
		t.Errorf("the service took %d records, want all %d", len(got.Records), many)
	}

	s = newHeldService(t, heldAccepts)
	err := s.HeldSnapshotAs(t.Context(), shown, testHeldWorker, captures(heldRecords(5*many)))
	if err == nil {
		t.Error("a snapshot over the limit was reported as sent")
	}
	if calls = s.seen(); len(calls) != 1 || calls[0].path != HeldChallengePath {
		t.Errorf("the service took %d requests for a snapshot over the limit, want the challenge alone", len(calls))
	}

	s = newHeldService(t, heldAccepts)
	client, err := s.ClientAs(shown)
	if err != nil {
		t.Fatal(err)
	}
	var reply json.RawMessage
	if err = s.post(t.Context(), client, HeldChallengePath, strings.Repeat("a", fleet.MaxRequest), &reply, nil); err == nil {
		t.Errorf("a request over %d bytes that is not a held snapshot was sent", fleet.MaxRequest)
	}
	if calls = s.seen(); len(calls) != 0 {
		t.Errorf("the service took %d requests, want none over the limit", len(calls))
	}
}

// Nothing is posted for a capture that failed or that names one session
// twice, and the challenge is not asked for again.
func TestHeldSnapshotAsPostsNoPartOfACaptureItCannotSendWhole(t *testing.T) {
	shown, _ := heldCertificate(t)
	failed := errors.New("the capture stopped half way")
	twice := append(heldRecords(2), HeldRecord{TeamID: "team-1", Session: "another", CreateID: "create-0"})
	for name, capture := range map[string]func(context.Context) ([]HeldRecord, error){
		"a capture that failed with records": func(context.Context) ([]HeldRecord, error) { return heldRecords(2), failed },
		"a session named twice":              captures(twice),
	} {
		s := newHeldService(t, heldAccepts)
		err := s.HeldSnapshotAs(t.Context(), shown, testHeldWorker, capture)
		if err == nil {
			t.Errorf("%s was reported as sent", name)
		}
		if name == "a capture that failed with records" && !errors.Is(err, failed) {
			t.Errorf("%s: the error is %v, want the capture's own", name, err)
		}
		if calls := s.seen(); len(calls) != 1 || calls[0].path != HeldChallengePath {
			t.Errorf("%s: the service took %d requests, want the challenge alone", name, len(calls))
		}
	}
}

// The capture is given a context that ends 15 seconds after the call
// began, and a capture that returns after its context ended is not posted.
func TestHeldSnapshotAsBoundsTheCaptureAndPostsNothingAfterIt(t *testing.T) {
	shown, _ := heldCertificate(t)
	s := newHeldService(t, heldAccepts)
	earliest := time.Now().Add(15 * time.Second)
	if err := s.HeldSnapshotAs(t.Context(), shown, testHeldWorker, func(ctx context.Context) ([]HeldRecord, error) {
		latest := time.Now().Add(15 * time.Second)
		deadline, bounded := ctx.Deadline()
		if !bounded || deadline.Before(earliest) || deadline.After(latest) {
			t.Errorf("capture deadline %v (bounded %v), want between %v and %v", deadline, bounded, earliest, latest)
		}
		return nil, nil
	}); err != nil {
		t.Fatal(err)
	}

	s = newHeldService(t, heldAccepts)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	err := s.HeldSnapshotAs(ctx, shown, testHeldWorker, func(context.Context) ([]HeldRecord, error) {
		cancel()
		return heldRecords(1), nil
	})
	if !errors.Is(err, context.Canceled) {
		t.Errorf("a capture that returned after its context ended: %v, want that the context ended", err)
	}
	if calls := s.seen(); len(calls) != 1 || calls[0].path != HeldChallengePath {
		t.Errorf("the service took %d requests, want the challenge alone", len(calls))
	}
}

// A challenge the service refused, or answered with anything but version 1
// and 64 lowercase hex digits, ends the call before the capture.
func TestHeldSnapshotAsStopsAtAChallengeItCannotUse(t *testing.T) {
	shown, _ := heldCertificate(t)
	for name, reply := range map[string]string{
		"an unknown field":    `{"version":1,"challenge":"` + testHeldChallenge + `","more":true}`,
		"a challenge twice":   `{"version":1,"challenge":"` + testHeldChallenge + `","challenge":"` + testHeldChallenge + `"}`,
		"a version twice":     `{"version":2,"version":1,"challenge":"` + testHeldChallenge + `"}`,
		"another version":     `{"version":2,"challenge":"` + testHeldChallenge + `"}`,
		"a version in quotes": `{"version":"1","challenge":"` + testHeldChallenge + `"}`,
		"no version":          `{"challenge":"` + testHeldChallenge + `"}`,
		"no challenge":        `{"version":1}`,
		"a field in capitals": `{"version":1,"Challenge":"` + testHeldChallenge + `"}`,
		"capital hex digits":  `{"version":1,"challenge":"` + strings.ToUpper(testHeldChallenge) + `"}`,
		"a short challenge":   `{"version":1,"challenge":"` + testHeldChallenge[2:] + `"}`,
		"a long challenge":    `{"version":1,"challenge":"` + testHeldChallenge + `00"}`,
		"a challenge not hex": `{"version":1,"challenge":"` + testHeldChallenge[2:] + `zz"}`,
		"an escaped digit":    `{"version":1,"challenge":"` + testHeldChallenge[1:] + `\u0030"}`,
		"a number":            `{"version":1,"challenge":7}`,
		"an empty object":     `{}`,
		"an array":            `["` + testHeldChallenge + `"]`,
		"null":                `null`,
		"not JSON":            `challenge`,
		"nothing":             ``,
	} {
		s := newHeldService(t, func(int) (int, string) { return http.StatusOK, reply })
		captured := false
		err := s.HeldSnapshotAs(t.Context(), shown, testHeldWorker, func(context.Context) ([]HeldRecord, error) {
			captured = true
			return nil, nil
		})
		if err == nil {
			t.Errorf("%s: the snapshot was reported as sent", name)
		}
		if calls := s.seen(); captured || len(calls) != 1 {
			t.Errorf("%s: captured %v and made %d requests, want no capture and the challenge request alone", name, captured, len(calls))
		}
	}

	s := newHeldService(t, func(int) (int, string) {
		return http.StatusForbidden, `{"error":"forbidden","reason":"held status is off"}`
	})
	captured := false
	err := s.HeldSnapshotAs(t.Context(), shown, testHeldWorker, func(context.Context) ([]HeldRecord, error) {
		captured = true
		return nil, nil
	})
	var refusal *Refusal
	if !errors.As(err, &refusal) || refusal.Status != http.StatusForbidden || refusal.Code != "forbidden" {
		t.Errorf("a refused challenge: %v, want the service's refusal", err)
	}
	if calls := s.seen(); captured || len(calls) != 1 {
		t.Errorf("a refused challenge: captured %v and made %d requests, want no capture and one request", captured, len(calls))
	}
}

// Only HTTP 200 with an empty object says the service took the snapshot.
// Anything else is an error, and the snapshot is not posted again.
func TestHeldSnapshotAsTakesOnlyAnEmptyObjectAsTaken(t *testing.T) {
	shown, _ := heldCertificate(t)
	for name, answer := range map[string]struct {
		status int
		reply  string
	}{
		"a field":            {http.StatusOK, `{"ok":true}`},
		"the challenge back": {http.StatusOK, heldChallengeReply()},
		"an array":           {http.StatusOK, `[]`},
		"null":               {http.StatusOK, `null`},
		"a string":           {http.StatusOK, `"ok"`},
		"nothing":            {http.StatusOK, ``},
		"two objects":        {http.StatusOK, `{}{}`},
		"no content":         {http.StatusNoContent, ``},
		"a conflict":         {http.StatusConflict, `{"error":"stale","reason":"a newer challenge was issued"}`},
		"a server error":     {http.StatusInternalServerError, `{}`},
	} {
		s := newHeldService(t, func(n int) (int, string) {
			if n == 0 {
				return http.StatusOK, heldChallengeReply()
			}
			return answer.status, answer.reply
		})
		err := s.HeldSnapshotAs(t.Context(), shown, testHeldWorker, captures(heldRecords(1)))
		if err == nil {
			t.Errorf("%s: the snapshot was reported as taken", name)
		}
		var refusal *Refusal
		if answer.status != http.StatusOK && (!errors.As(err, &refusal) || refusal.Status != answer.status) {
			t.Errorf("%s: %v, want the service's HTTP %d", name, err, answer.status)
		}
		if calls := s.seen(); len(calls) != 2 {
			t.Errorf("%s: %d requests, want the challenge and one snapshot", name, len(calls))
		}
	}

	s := newHeldService(t, func(n int) (int, string) {
		if n == 0 {
			return http.StatusOK, " " + heldChallengeReply() + "\n"
		}
		return http.StatusOK, " { }\n"
	})
	if err := s.HeldSnapshotAs(t.Context(), shown, testHeldWorker, captures(nil)); err != nil {
		t.Errorf("replies with space around them: %v", err)
	}
}

// No request is made without a certificate and its key, a capture, or any
// part of the worker's name.
func TestHeldSnapshotAsNeedsACertificateAKeyAndTheWorker(t *testing.T) {
	shown, _ := heldCertificate(t)
	s := newHeldService(t, heldAccepts)
	none := captures(nil)
	for name, call := range map[string]func() error{
		"no certificate": func() error { return s.HeldSnapshotAs(t.Context(), tls.Certificate{}, testHeldWorker, none) },
		"no key": func() error {
			return s.HeldSnapshotAs(t.Context(), tls.Certificate{Certificate: shown.Certificate}, testHeldWorker, none)
		},
		"no capture": func() error { return s.HeldSnapshotAs(t.Context(), shown, testHeldWorker, nil) },
		"no operator": func() error {
			w := testHeldWorker
			w.Operator = ""
			return s.HeldSnapshotAs(t.Context(), shown, w, none)
		},
		"no cell": func() error {
			w := testHeldWorker
			w.CellID = ""
			return s.HeldSnapshotAs(t.Context(), shown, w, none)
		},
		"no worker id": func() error {
			w := testHeldWorker
			w.WorkerID = ""
			return s.HeldSnapshotAs(t.Context(), shown, w, none)
		},
		"no machine certificate": func() error {
			w := testHeldWorker
			w.MachineCertificate = ""
			return s.HeldSnapshotAs(t.Context(), shown, w, none)
		},
	} {
		if err := call(); err == nil {
			t.Errorf("%s: a snapshot was reported as sent", name)
		}
	}
	if calls := s.seen(); len(calls) != 0 {
		t.Errorf("the service took %d requests, want none", len(calls))
	}
}

func TestHeldStatusUsesTheAuthenticatedInventoryConnection(t *testing.T) {
	s := newHeldService(t, heldAccepts)
	unbound, err := s.Inventory(InventoryRequestPath, InventoryPartPath)
	if err != nil {
		t.Fatal(err)
	}
	if err = unbound.HeldSnapshot(t.Context(), testHeldWorker, captures(nil)); err == nil || len(s.seen()) != 0 {
		t.Fatalf("held status without a machine certificate: %v", err)
	}
	shown, key := heldCertificate(t)
	bound, err := s.InventoryAs(shown)
	if err != nil {
		t.Fatal(err)
	}
	if err = bound.HeldSnapshot(t.Context(), testHeldWorker, captures(heldRecords(1))); err != nil {
		t.Fatal(err)
	}
	calls := s.seen()
	if len(calls) != 2 || !calls[0].peer.Equal(key.Public()) || !calls[1].peer.Equal(key.Public()) {
		t.Fatal("the challenge and snapshot did not both use the inventory certificate")
	}
}

func TestHeldStatusPrecedesTheFinalDrainCheck(t *testing.T) {
	f := newFakeFleet(t)
	dir := joinTest(t, f)
	joined, err := ReadJoined(dir)
	if err != nil {
		t.Fatal(err)
	}
	want := HeldWorker{Operator: joined.Operator, CellID: joined.CellID, WorkerID: joined.WorkerID, MachineCertificate: joined.MachineCertificate}
	var attempts int
	stop := serveKeys(t, dir, Options{ReportHeld: func(_ context.Context, got HeldWorker) error {
		attempts++
		if got != want || len(f.seen()) == 0 {
			t.Error("held status ran without a previous report or named another worker")
		}
		if attempts == 1 {
			if _, err := StartDrain(dir, Drain{Since: time.Now().UTC()}); err != nil {
				t.Error(err)
			}
		}
		return errors.New("capture unavailable")
	}})
	waitFor(t, "three worker reports", func() bool { return len(f.seen()) >= 3 })
	if err := stop(); err != nil {
		t.Fatal(err)
	}
	if reports := f.seen(); attempts < 2 || reports[1].State != fleet.StateDrained || reports[1].AckSeq != reports[0].Seq {
		t.Fatalf("after %d captures the next report was %s with ack %d", attempts, reports[1].State, reports[1].AckSeq)
	}
}

func TestServeCountsHeldSnapshotTimeTowardTheNextReport(t *testing.T) {
	shortIntervals(t)
	const interval = 2 * time.Second
	reportInterval = interval
	f := newFakeFleet(t)
	dir := joinTest(t, f)
	shown, _ := heldCertificate(t)
	s := newHeldService(t, func(n int) (int, string) {
		if n == 1 {
			time.Sleep(interval)
		}
		return heldAccepts(n % 2)
	})
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	f.mu.Lock()
	f.answer = func(r fleet.Report) (int, any) {
		if r.Seq == 3 {
			cancel()
		}
		return http.StatusOK, fleet.ReportReply{}
	}
	f.mu.Unlock()
	var firstDone time.Time
	err := Serve(ctx, dir, Options{
		Machine:  testMachine(t, dir, time.Millisecond),
		VMs:      func(context.Context) (int, error) { return 0, nil },
		Released: func() error { return nil },
		Capacity: func() (int, uint64, uint64) { return 1, 1, 1 },
		ReportHeld: func(ctx context.Context, worker HeldWorker) error {
			if !firstDone.IsZero() {
				if gap := time.Since(firstDone); gap >= interval {
					t.Errorf("next observation started %v after a full interval spent posting", gap)
				}
			}
			if err := s.HeldSnapshotAs(ctx, shown, worker, captures(nil)); err != nil {
				t.Fatal(err)
			}
			if firstDone.IsZero() {
				firstDone = time.Now()
			}
			return nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	reports, calls := f.seen(), s.seen()
	if len(reports) != 3 || len(calls) != 4 || calls[1].path != HeldSnapshotPath || calls[3].path != HeldSnapshotPath {
		t.Fatalf("got %d reports and %d held requests, want three reports and two challenge/snapshot pairs", len(reports), len(calls))
	}
	if reports[1].IssuedAt.Before(firstDone.Truncate(time.Second)) || reports[2].AckSeq != reports[1].Seq {
		t.Fatal("expected a fresh report after the slow snapshot and its acknowledgement in the next report")
	}
}

func TestReportIntervalWithSlowHeldStatus(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var w worker
		check := func(slow, want time.Duration) {
			t.Helper()
			started := time.Now()
			time.Sleep(slow)
			if !w.waitForReport(t.Context(), started) {
				t.Fatal("unexpected cancellation")
			}
			if got := time.Since(started); got != want {
				t.Fatalf("report after %v of work took %v, want %v", slow, got, want)
			}
		}
		check(reportInterval/2, reportInterval)
		check(reportInterval, reportInterval)
		check(2*reportInterval, 2*reportInterval)
		w.denied = true
		check(reportInterval, reportInterval+deniedInterval)
		w.opts.Dialer = &linkDialer{}
		check(reportInterval, 2*reportInterval)

		w.denied = false
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		started := time.Now()
		time.AfterFunc(reportInterval/2, cancel)
		if w.waitForReport(ctx, started) || time.Since(started) != reportInterval/2 {
			t.Fatal("wait continued after cancellation")
		}
	})
}
