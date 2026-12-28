package fleetlink

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	fleet "github.com/cloudfield-ai/cloudfield/wire/fleet/v1"
	resources "github.com/cloudfield-ai/cloudfield/wire/resources/v1"
	"github.com/cloudfield-ai/cloudfield/wire/signed"
)

// fakeViewer is the fleet service's side of resource observations as the
// worker needs it: it checks each proof with the worker's enrolled key,
// writes the demand lines a test hands it and keeps what was posted.
type fakeViewer struct {
	*fakeFleet

	vmu sync.Mutex
	// subscribeStatus and sampleStatus, when set, are answered in place
	// of a stream and of 204.
	subscribeStatus, sampleStatus int
	contentType                   string
	// holdSample keeps each sample request unanswered until the worker
	// gives it up.
	holdSample bool
	subs       []*fakeSubscription
	samples    []postedSample
	gaveUp     int
	strays     int
}

type fakeSubscription struct {
	proof resources.SubscribeProof
	lines chan []byte
	end   chan struct{}
}

type postedSample struct {
	proof  resources.SampleProof
	raw    []byte
	sample resources.Sample
}

func newFakeViewer(t *testing.T) (*fakeViewer, string) {
	t.Helper()
	v := &fakeViewer{contentType: demandMediaType, fakeFleet: testFleet(t)}
	mux := http.NewServeMux()
	mux.HandleFunc(fleet.JoinPath, v.join)
	mux.HandleFunc(fleet.ReportPath, v.report)
	mux.HandleFunc(resources.DemandPath, v.subscribe)
	mux.HandleFunc(resources.SamplePath, v.sample)
	mux.HandleFunc("/", func(http.ResponseWriter, *http.Request) {
		v.vmu.Lock()
		defer v.vmu.Unlock()
		v.strays++
	})
	v.srv = httptest.NewTLSServer(mux)
	t.Cleanup(v.srv.Close)
	return v, joinTest(t, v.fakeFleet)
}

func (v *fakeViewer) subscribe(w http.ResponseWriter, r *http.Request) {
	raw, _ := io.ReadAll(io.LimitReader(r.Body, resources.MaxSubscribeRequest+1))
	var req resources.SubscribeRequest
	var proof resources.SubscribeProof
	if err := signed.Decode(raw, &req); err != nil || req.WorkerID != testWorker {
		v.t.Errorf("a subscription was not the protocol's: %v", err)
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	if err := open(v.worker, signed.WorkerResourceSubscribe, req.Proof, &proof); err != nil {
		v.t.Errorf("a subscription's proof did not verify: %v", err)
		w.WriteHeader(http.StatusForbidden)
		return
	}
	v.vmu.Lock()
	sub := &fakeSubscription{proof: proof, lines: make(chan []byte, 8), end: make(chan struct{})}
	v.subs = append(v.subs, sub)
	status, contentType := v.subscribeStatus, v.contentType
	v.vmu.Unlock()
	if status != 0 {
		if status == http.StatusTemporaryRedirect {
			w.Header().Set("Location", v.srv.URL+"/elsewhere")
		}
		// A demand in an answer that is not 200 is not one.
		now := time.Now()
		line, _ := json.Marshal(resources.Demand{Version: resources.Version, WorkerID: testWorker, SubscriptionID: proof.SubscriptionID, DemandID: testID('a'),
			Challenge: testID(1), IssuedAt: signed.At(now), NotAfter: signed.At(now.Add(maxChallengeLife))})
		w.Header().Set("Content-Type", contentType)
		w.WriteHeader(status)
		_, _ = w.Write(append(line, '\n'))
		return
	}
	w.Header().Set("Content-Type", contentType)
	w.WriteHeader(http.StatusOK)
	w.(http.Flusher).Flush()
	for {
		select {
		case <-r.Context().Done():
			return
		case <-sub.end:
			return
		case line := <-sub.lines:
			_, _ = w.Write(line)
			w.(http.Flusher).Flush()
		}
	}
}

func (v *fakeViewer) sample(w http.ResponseWriter, r *http.Request) {
	raw, _ := io.ReadAll(io.LimitReader(r.Body, resources.MaxSampleRequest+1))
	var req resources.SampleRequest
	var posted postedSample
	if err := signed.Decode(raw, &req); err != nil || req.WorkerID != testWorker {
		v.t.Errorf("a sample request was not the protocol's: %v", err)
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	if err := open(v.worker, signed.WorkerResourceSample, req.Proof, &posted.proof); err != nil {
		v.t.Errorf("a sample's proof did not verify: %v", err)
		w.WriteHeader(http.StatusForbidden)
		return
	}
	posted.raw = req.Sample
	if err := signed.Decode(req.Sample, &posted.sample); err != nil {
		v.t.Errorf("a sample was not in the protocol's encoding: %v", err)
	}
	v.vmu.Lock()
	hold, status := v.holdSample, v.sampleStatus
	v.vmu.Unlock()
	if hold {
		<-r.Context().Done()
		v.vmu.Lock()
		v.gaveUp++
		v.vmu.Unlock()
		return
	}
	v.vmu.Lock()
	v.samples = append(v.samples, posted)
	v.vmu.Unlock()
	if status == 0 {
		status = http.StatusNoContent
	}
	w.WriteHeader(status)
}

func (v *fakeViewer) set(edit func(*fakeViewer)) {
	v.vmu.Lock()
	defer v.vmu.Unlock()
	edit(v)
}

func (v *fakeViewer) count() (subs, samples, gaveUp, strays int) {
	v.vmu.Lock()
	defer v.vmu.Unlock()
	return len(v.subs), len(v.samples), v.gaveUp, v.strays
}

// subscription waits for the worker's nth subscription.
func (v *fakeViewer) subscription(n int) *fakeSubscription {
	v.t.Helper()
	waitFor(v.t, "a subscription", func() bool { subs, _, _, _ := v.count(); return subs > n })
	v.vmu.Lock()
	defer v.vmu.Unlock()
	return v.subs[n]
}

func (v *fakeViewer) posted(n int) postedSample {
	v.t.Helper()
	waitFor(v.t, "a sample", func() bool { _, samples, _, _ := v.count(); return samples > n })
	v.vmu.Lock()
	defer v.vmu.Unlock()
	return v.samples[n]
}

func testID(b byte) string { return encodeKey(bytes.Repeat([]byte{b}, 32)) }

// demand writes one demand of period, with a challenge of its own, to the
// subscription, and returns it.
func (s *fakeSubscription) demand(t *testing.T, period, challenge byte, edit func(*resources.Demand)) resources.Demand {
	t.Helper()
	now := time.Now()
	d := resources.Demand{Version: resources.Version, WorkerID: testWorker, SubscriptionID: s.proof.SubscriptionID, DemandID: testID(period),
		Challenge: testID(challenge), IssuedAt: signed.At(now), NotAfter: signed.At(now.Add(maxChallengeLife))}
	if edit != nil {
		edit(&d)
	}
	line, err := json.Marshal(d)
	if err != nil {
		t.Fatal(err)
	}
	s.lines <- append(line, '\n')
	return d
}

// fakeObserver records what the worker asks of it, in order.
type fakeObserver struct {
	mu     sync.Mutex
	events []string
	read   func(ctx context.Context) (resources.Sample, error)
}

func (o *fakeObserver) Observe(ctx context.Context) (resources.Sample, error) {
	o.mu.Lock()
	o.events = append(o.events, "observe")
	read := o.read
	o.mu.Unlock()
	if read != nil {
		return read(ctx)
	}
	return testSample(), nil
}

func (o *fakeObserver) Reset() {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.events = append(o.events, "reset")
}

func (o *fakeObserver) seen() []string {
	o.mu.Lock()
	defer o.mu.Unlock()
	return slices.Clone(o.events)
}

func (o *fakeObserver) observed() int {
	n := 0
	for _, e := range o.seen() {
		if e == "observe" {
			n++
		}
	}
	return n
}

func (o *fakeObserver) reads(read func(ctx context.Context) (resources.Sample, error)) {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.read = read
}

func testSample() resources.Sample {
	zero, cpu, helpers := uint64(0), uint64(1500), uint64(2)
	return resources.Sample{Version: resources.Version, WorkerID: testWorker, SampledAt: signed.At(time.Now()), CPUWindowMS: resources.CPUWindowMS,
		Machine: resources.Amount{CPUMillicores: &cpu}, Teams: []resources.Team{
			{TeamID: "tk4m2q7x3n5ra", Slice: resources.Amount{MemoryBytes: &zero}, VMs: []resources.VM{{VMID: "r7k2m9q4x1c8d5f0", State: "paused", Helpers: &helpers}}},
			{TeamID: "tb7n3c5w2j6hz", VMs: []resources.VM{}},
		}}
}

func shortResources(t *testing.T) {
	t.Helper()
	lo, hi, denied, idle, gap := resourceRetryMin, resourceRetryMax, resourceDenied, resourceIdle, resourceGap
	resourceRetryMin, resourceRetryMax, resourceDenied, resourceIdle, resourceGap = 5*time.Millisecond, 20*time.Millisecond, time.Hour, time.Hour, 0
	t.Cleanup(func() {
		resourceRetryMin, resourceRetryMax, resourceDenied, resourceIdle, resourceGap = lo, hi, denied, idle, gap
	})
}

// serveResources runs ServeResources until the test ends.
func serveResources(t *testing.T, dir string) *fakeObserver {
	t.Helper()
	o := &fakeObserver{}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- ServeResources(ctx, dir, o) }()
	t.Cleanup(func() {
		cancel()
		select {
		case err := <-done:
			if err != nil {
				t.Errorf("ServeResources: %v", err)
			}
		case <-time.After(10 * time.Second):
			t.Error("ServeResources did not return when its context ended")
		}
	})
	return o
}

func digestOf(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

func TestADemandIsAnsweredWithOneSignedObservation(t *testing.T) {
	shortResources(t)
	v, dir := newFakeViewer(t)
	o := serveResources(t, dir)
	sub := v.subscription(0)
	joined, err := ReadJoined(dir)
	if err != nil {
		t.Fatal(err)
	}
	want := resources.SubscribeProof{Version: 1, Operator: testOperator, CellID: testCell, WorkerID: testWorker,
		CertificateSHA256: digestOf([]byte(joined.MachineCertificate)), SubscriptionID: sub.proof.SubscriptionID, IssuedAt: sub.proof.IssuedAt}
	if sub.proof != want || !isResourceID(sub.proof.SubscriptionID) || time.Since(sub.proof.IssuedAt.Time).Abs() > signed.ClockTolerance {
		t.Fatalf("the subscription's proof is %+v, want %+v", sub.proof, want)
	}

	// Nothing is read of the machine while nobody asks.
	time.Sleep(150 * time.Millisecond)
	if n := o.observed(); n != 0 {
		t.Fatalf("the worker observed %d times with no demand", n)
	}

	d := sub.demand(t, 'a', 1, nil)
	got := v.posted(0)
	wantProof := resources.SampleProof{Version: 1, Operator: testOperator, CellID: testCell, WorkerID: testWorker, CertificateSHA256: want.CertificateSHA256,
		SubscriptionID: sub.proof.SubscriptionID, DemandID: d.DemandID, Challenge: d.Challenge, SampleSHA256: digestOf(got.raw), IssuedAt: got.proof.IssuedAt}
	if got.proof != wantProof {
		t.Fatalf("the sample's proof is %+v, want %+v", got.proof, wantProof)
	}
	raw := string(got.raw)
	for _, part := range []string{`"teams":[{"team_id":"tk4m2q7x3n5ra","slice":{"memory_bytes":0},"vms":[{"vm_id":"r7k2m9q4x1c8d5f0","state":"paused","helpers":2,"use":{}}]},{"team_id":"tb7n3c5w2j6hz","slice":{},"vms":[]}]`, `"reserve":{}`} {
		if !strings.Contains(raw, part) {
			t.Errorf("the sample %s lacks %s", raw, part)
		}
	}
	if events := o.seen(); !slices.Equal(events, []string{"reset", "observe"}) {
		t.Errorf("the observer was asked %v, want one reset then one observation", events)
	}
	time.Sleep(150 * time.Millisecond)
	if subs, samples, _, strays := v.count(); subs != 1 || samples != 1 || strays != 0 || o.observed() != 1 {
		t.Errorf("after one demand: %d subscriptions, %d samples, %d other requests, %d observations", subs, samples, strays, o.observed())
	}
}

func TestAResourceProofIsNoOtherKindOfDocument(t *testing.T) {
	shortResources(t)
	v, dir := newFakeViewer(t)
	serveResources(t, dir)
	key, err := loadKey(dir)
	if err != nil {
		t.Fatal(err)
	}
	sub := v.subscription(0)
	sub.demand(t, 'a', 1, nil)
	sample := v.posted(0)
	proofs := map[signed.Kind]string{
		signed.WorkerResourceSubscribe: mustSign(t, key, signed.WorkerResourceSubscribe, sub.proof),
		signed.WorkerResourceSample:    mustSign(t, key, signed.WorkerResourceSample, sample.proof),
	}
	public := key.Public().(ed25519.PublicKey)
	for kind, token := range proofs {
		if _, err := signed.Open(token, kind, public); err != nil {
			t.Fatalf("%s under its own kind: %v", kind, err)
		}
		for _, other := range []signed.Kind{signed.WorkerResourceSubscribe, signed.WorkerResourceSample, signed.WorkerJoin, signed.WorkerReport, signed.UsageRecord} {
			if other == kind {
				continue
			}
			if _, err := signed.Open(token, other, public); err == nil {
				t.Errorf("a %s proof opened as a %s", kind, other)
			}
		}
	}
}

func TestResetsFollowDemandPeriodsAndIdleness(t *testing.T) {
	shortResources(t)
	resourceIdle = 300 * time.Millisecond
	v, dir := newFakeViewer(t)
	o := serveResources(t, dir)
	sub := v.subscription(0)
	sub.demand(t, 'a', 1, nil)
	v.posted(0)
	sub.demand(t, 'a', 2, nil)
	v.posted(1)
	sub.demand(t, 'b', 3, nil)
	v.posted(2)
	want := []string{"reset", "observe", "observe", "reset", "observe"}
	if events := o.seen(); !slices.Equal(events, want) {
		t.Fatalf("the observer was asked %v, want %v", events, want)
	}
	want = append(want, "reset")
	waitFor(t, "a reset once demand stopped", func() bool { return len(o.seen()) == len(want) })
	time.Sleep(2 * resourceIdle)
	if events := o.seen(); !slices.Equal(events, want) {
		t.Fatalf("the observer was asked %v while idle, want %v", events, want)
	}
	sub.demand(t, 'b', 4, nil)
	v.posted(3)
	want = append(want, "reset", "observe")
	if events := o.seen(); !slices.Equal(events, want) {
		t.Fatalf("the observer was asked %v, want %v", events, want)
	}
}

func TestDemandsCloserThanTheGapAreNotObserved(t *testing.T) {
	shortResources(t)
	resourceGap = time.Hour
	v, dir := newFakeViewer(t)
	o := serveResources(t, dir)
	sub := v.subscription(0)
	sub.demand(t, 'a', 1, nil)
	v.posted(0)
	for challenge := byte(2); challenge < 6; challenge++ {
		sub.demand(t, 'a', challenge, nil)
	}
	time.Sleep(200 * time.Millisecond)
	if _, samples, _, _ := v.count(); samples != 1 || o.observed() != 1 {
		t.Fatalf("%d samples and %d observations for demands inside the gap, want 1 and 1", samples, o.observed())
	}
}

func TestAnObservationThatFailedOrIsNotTheProtocolsIsNotSent(t *testing.T) {
	shortResources(t)
	v, dir := newFakeViewer(t)
	o := serveResources(t, dir)
	sub := v.subscription(0)
	edits := map[string]func(*resources.Sample){
		"another version":       func(s *resources.Sample) { s.Version = 2 },
		"another worker":        func(s *resources.Sample) { s.WorkerID = "worker-other" },
		"another window":        func(s *resources.Sample) { s.CPUWindowMS = 1000 },
		"no time":               func(s *resources.Sample) { s.SampledAt = signed.Time{} },
		"a null team list":      func(s *resources.Sample) { s.Teams = nil },
		"a null VM list":        func(s *resources.Sample) { s.Teams[1].VMs = nil },
		"a team with no id":     func(s *resources.Sample) { s.Teams[0].TeamID = "" },
		"a VM with no id":       func(s *resources.Sample) { s.Teams[0].VMs[0].VMID = "" },
		"an unknown state":      func(s *resources.Sample) { s.Teams[0].VMs[0].State = "running" },
		"the self-hosted team":  func(s *resources.Sample) { s.Teams[1].TeamID = "tlocal" },
		"a team that is a path": func(s *resources.Sample) { s.Teams[1].TeamID = "t/../../etc/x" },
		"a team in upper case":  func(s *resources.Sample) { s.Teams[1].TeamID = "TB7N3C5W2J6HZ" },
		"a team twice":          func(s *resources.Sample) { s.Teams[1].TeamID = s.Teams[0].TeamID },
		"a VM that is a path":   func(s *resources.Sample) { s.Teams[0].VMs[0].VMID = "../r7k2m9q4x1c8d5f0" },
		"a VM with a dash":      func(s *resources.Sample) { s.Teams[0].VMs[0].VMID = "run-7k2m9q4x1c8d" },
		"a VM id too long":      func(s *resources.Sample) { s.Teams[0].VMs[0].VMID = strings.Repeat("r", 33) },
		"a VM twice in a team": func(s *resources.Sample) {
			s.Teams[0].VMs = append(s.Teams[0].VMs, resources.VM{VMID: s.Teams[0].VMs[0].VMID, State: "awake"})
		},
		"over the size limit": func(s *resources.Sample) {
			for i := range resources.MaxSampleRequest / 64 {
				s.Teams[1].VMs = append(s.Teams[1].VMs, resources.VM{VMID: fmt.Sprintf("%032d", i), State: "stopped"})
			}
		},
	}
	challenge := byte(0)
	observe := func(read func(context.Context) (resources.Sample, error)) {
		t.Helper()
		before := o.observed()
		o.reads(read)
		challenge++
		sub.demand(t, 'a', challenge, nil)
		waitFor(t, "an observation", func() bool { return o.observed() > before })
	}
	observe(func(context.Context) (resources.Sample, error) {
		return testSample(), errors.New("read /var/lib/example/secret-path: permission denied")
	})
	for _, edit := range edits {
		observe(func(context.Context) (resources.Sample, error) {
			s := testSample()
			edit(&s)
			return s, nil
		})
	}
	// The next good reading is the first thing the service receives, on
	// the same subscription.
	observe(nil)
	got, want := v.posted(0).sample, testSample()
	want.SampledAt = got.SampledAt
	if got.SampledAt.IsZero() || !reflect.DeepEqual(got, want) {
		t.Fatalf("the service received %+v, want %+v", got, want)
	}
	time.Sleep(200 * time.Millisecond)
	if subs, samples, _, strays := v.count(); subs != 1 || samples != 1 || strays != 0 {
		t.Fatalf("%d subscriptions, %d samples and %d other requests, want 1, 1 and 0", subs, samples, strays)
	}
}

func TestADemandThatIsNotThisSubscriptionsEndsIt(t *testing.T) {
	shortResources(t)
	v, dir := newFakeViewer(t)
	o := serveResources(t, dir)
	raw := func(line string) func(*fakeSubscription) {
		return func(s *fakeSubscription) { s.lines <- []byte(line) }
	}
	edited := func(edit func(*resources.Demand)) func(*fakeSubscription) {
		return func(s *fakeSubscription) { s.demand(t, 'a', 1, edit) }
	}
	valid, err := json.Marshal(resources.Demand{Version: 1, WorkerID: testWorker, DemandID: testID('a'), Challenge: testID(1)})
	if err != nil {
		t.Fatal(err)
	}
	cases := map[string]func(*fakeSubscription){
		"another version":      edited(func(d *resources.Demand) { d.Version = 2 }),
		"another worker":       edited(func(d *resources.Demand) { d.WorkerID = "worker-other" }),
		"another subscription": edited(func(d *resources.Demand) { d.SubscriptionID = testID('z') }),
		"a short demand id":    edited(func(d *resources.Demand) { d.DemandID = d.DemandID[:42] }),
		"a padded challenge":   edited(func(d *resources.Demand) { d.Challenge = d.Challenge[:42] + "=" }),
		"an empty challenge":   edited(func(d *resources.Demand) { d.Challenge = "" }),
		"no life":              edited(func(d *resources.Demand) { d.NotAfter = d.IssuedAt }),
		"a long life":          edited(func(d *resources.Demand) { d.NotAfter = signed.At(d.IssuedAt.Add(maxChallengeLife + time.Second)) }),
		"issued in the future": edited(func(d *resources.Demand) {
			d.IssuedAt = signed.At(time.Now().Add(signed.ClockTolerance + 10*time.Second))
			d.NotAfter = signed.At(d.IssuedAt.Add(maxChallengeLife))
		}),
		"an unknown field":    raw(strings.Replace(string(valid), `{`, `{"note":"x",`, 1) + "\n"),
		"a null":              raw(strings.Replace(string(valid), `"version":1`, `"version":null`, 1) + "\n"),
		"spaces":              raw(strings.Replace(string(valid), `:`, `: `, 1) + "\n"),
		"not JSON":            raw("demand\n"),
		"an empty line":       raw("\n"),
		"over the line limit": raw(strings.Repeat("x", resources.MaxDemandLine+1)),
	}
	n := 0
	seen := map[string]bool{}
	for name, send := range cases {
		sub := v.subscription(n)
		if seen[sub.proof.SubscriptionID] {
			t.Fatalf("%s: subscription id %q was used before", name, sub.proof.SubscriptionID)
		}
		seen[sub.proof.SubscriptionID] = true
		send(sub)
		n++
		v.subscription(n)
		if _, samples, _, _ := v.count(); samples != 0 || o.observed() != 0 {
			t.Fatalf("%s: %d samples and %d observations", name, samples, o.observed())
		}
	}
	// The subscription after the last of them is answered as any other.
	sub := v.subscription(n)
	d := sub.demand(t, 'a', 1, nil)
	if got := v.posted(0); got.proof.Challenge != d.Challenge || got.proof.SubscriptionID != sub.proof.SubscriptionID {
		t.Fatalf("the sample answers %+v, not %+v", got.proof, d)
	}
}

func TestAStreamThatEndsCancelsTheObservationUnderWay(t *testing.T) {
	shortResources(t)
	v, dir := newFakeViewer(t)
	o := serveResources(t, dir)
	cancelled := make(chan time.Duration, 1)
	o.reads(func(ctx context.Context) (resources.Sample, error) {
		start := time.Now()
		<-ctx.Done()
		cancelled <- time.Since(start)
		return testSample(), nil
	})
	sub := v.subscription(0)
	sub.demand(t, 'a', 1, nil)
	waitFor(t, "the observation to start", func() bool { return o.observed() == 1 })
	close(sub.end)
	select {
	case took := <-cancelled:
		if took > 2*time.Second {
			t.Fatalf("the observation was cancelled after %s, at the end of its challenge and not of its stream", took)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the observation outlived its stream")
	}
	o.reads(nil)
	next := v.subscription(1)
	if events := o.seen(); !slices.Equal(events, []string{"reset", "observe", "reset"}) {
		t.Errorf("the observer was asked %v, want a reset once the stream ended", events)
	}
	if _, samples, _, _ := v.count(); samples != 0 {
		t.Fatalf("%d samples were sent for a stream that ended", samples)
	}
	if next.proof.SubscriptionID == sub.proof.SubscriptionID {
		t.Fatal("the next subscription reused the id of the one that ended")
	}
}

func observationDuration(t *testing.T, o *fakeObserver, cancelled <-chan time.Duration) time.Duration {
	t.Helper()
	select {
	case took := <-cancelled:
		return took
	case <-time.After(10 * time.Second):
		if o.observed() == 0 {
			t.Fatal("the challenge expired before the observation started")
		}
		t.Fatal("the observation did not stop when the challenge expired")
		return 0
	}
}

func TestAnObservationAndItsPostEndWithTheChallenge(t *testing.T) {
	shortResources(t)
	v, dir := newFakeViewer(t)
	o := serveResources(t, dir)
	sub := v.subscription(0)
	// Times are whole seconds, so this challenge lasts one to two.
	short := func(d *resources.Demand) { d.NotAfter = signed.At(d.IssuedAt.Add(2 * time.Second)) }

	cancelled := make(chan time.Duration, 1)
	o.reads(func(ctx context.Context) (resources.Sample, error) {
		start := time.Now()
		<-ctx.Done()
		cancelled <- time.Since(start)
		return testSample(), nil
	})
	sub.demand(t, 'a', 1, short)
	if took := observationDuration(t, o, cancelled); took > 3*time.Second {
		t.Fatalf("a slow observation ran %s under a challenge of two seconds", took)
	}

	o.reads(nil)
	v.set(func(v *fakeViewer) { v.holdSample = true })
	start := time.Now()
	sub.demand(t, 'a', 2, short)
	waitFor(t, "the worker to give up a post the service holds", func() bool { _, _, gaveUp, _ := v.count(); return gaveUp == 1 })
	if took := time.Since(start); took > 3*time.Second {
		t.Fatalf("a post the service held ran %s under a challenge of two seconds", took)
	}

	v.set(func(v *fakeViewer) { v.holdSample = false })
	d := sub.demand(t, 'a', 3, nil)
	if got := v.posted(0); got.proof.Challenge != d.Challenge {
		t.Fatalf("the sample answers challenge %q, not %q", got.proof.Challenge, d.Challenge)
	}
	if subs, samples, _, _ := v.count(); subs != 1 || samples != 1 {
		t.Fatalf("%d subscriptions and %d samples, want 1 and 1", subs, samples)
	}
}

func TestAChallengeThatEndedIsNotObservedFor(t *testing.T) {
	shortResources(t)
	v, dir := newFakeViewer(t)
	o := serveResources(t, dir)
	sub := v.subscription(0)

	// One that ended before it arrived.
	sub.demand(t, 'a', 1, func(d *resources.Demand) {
		d.IssuedAt, d.NotAfter = signed.At(time.Now().Add(-10*time.Second)), signed.At(time.Now().Add(-5*time.Second))
	})
	time.Sleep(200 * time.Millisecond)
	if n := o.observed(); n != 0 {
		t.Fatalf("the worker observed %d times for a challenge that had ended", n)
	}

	// One that arrived late ends at its own time, not its length after
	// it arrived: one to two seconds from now, of five.
	cancelled := make(chan time.Duration, 1)
	o.reads(func(ctx context.Context) (resources.Sample, error) {
		start := time.Now()
		<-ctx.Done()
		cancelled <- time.Since(start)
		return testSample(), nil
	})
	sub.demand(t, 'a', 2, func(d *resources.Demand) {
		d.IssuedAt = signed.At(time.Now().Add(-3 * time.Second))
		d.NotAfter = signed.At(d.IssuedAt.Add(maxChallengeLife))
	})
	if took := observationDuration(t, o, cancelled); took > 3500*time.Millisecond {
		t.Fatalf("the observation for a late demand ran %s, past the end of its challenge", took)
	}

	// One that ended while it waited behind another.
	release := make(chan struct{})
	o.reads(func(ctx context.Context) (resources.Sample, error) {
		select {
		case <-release:
		case <-ctx.Done():
		}
		return testSample(), nil
	})
	first := sub.demand(t, 'a', 3, nil)
	waitFor(t, "the observation to start", func() bool { return o.observed() == 2 })
	sub.demand(t, 'a', 4, func(d *resources.Demand) { d.NotAfter = signed.At(d.IssuedAt.Add(time.Second)) })
	time.Sleep(1100 * time.Millisecond)
	close(release)
	if got := v.posted(0); got.proof.Challenge != first.Challenge {
		t.Fatalf("the sample answers challenge %q, not %q", got.proof.Challenge, first.Challenge)
	}
	time.Sleep(200 * time.Millisecond)
	if subs, samples, _, _ := v.count(); subs != 1 || samples != 1 || o.observed() != 2 {
		t.Fatalf("%d subscriptions, %d samples and %d observations, want 1, 1 and 2", subs, samples, o.observed())
	}
}

func TestACertificateRenewedDuringAnObservationIsNotAnsweredUnder(t *testing.T) {
	shortResources(t)
	v, dir := newFakeViewer(t)
	o := serveResources(t, dir)
	sub := v.subscription(0)
	key, err := loadKey(dir)
	if err != nil {
		t.Fatal(err)
	}
	joined, err := ReadJoined(dir)
	if err != nil {
		t.Fatal(err)
	}
	joined.MachineCertificate = v.machineCertificate(pub(key), func(c *fleet.MachineCertificate) { c.NotAfter = signed.At(time.Now().Add(48 * time.Hour)) })
	o.reads(func(context.Context) (resources.Sample, error) {
		return testSample(), joined.save(dir)
	})
	sub.demand(t, 'a', 1, nil)
	next := v.subscription(1)
	if next.proof.CertificateSHA256 != digestOf([]byte(joined.MachineCertificate)) {
		t.Fatalf("the new subscription is for certificate %s, not the renewed one", next.proof.CertificateSHA256)
	}
	if _, samples, _, _ := v.count(); samples != 0 || o.observed() != 1 {
		t.Fatalf("%d samples and %d observations: the reading taken across the renewal was sent", samples, o.observed())
	}
	d := next.demand(t, 'a', 2, nil)
	if got := v.posted(0); got.proof.CertificateSHA256 != next.proof.CertificateSHA256 || got.proof.Challenge != d.Challenge {
		t.Fatalf("the sample's proof is %+v", got.proof)
	}
}

func TestARenewedCertificateStartsANewSubscription(t *testing.T) {
	shortResources(t)
	resourceIdle = 100 * time.Millisecond
	v, dir := newFakeViewer(t)
	o := serveResources(t, dir)
	sub := v.subscription(0)
	sub.demand(t, 'a', 1, nil)
	v.posted(0)

	key, err := loadKey(dir)
	if err != nil {
		t.Fatal(err)
	}
	joined, err := ReadJoined(dir)
	if err != nil {
		t.Fatal(err)
	}
	joined.MachineCertificate = v.machineCertificate(pub(key), func(c *fleet.MachineCertificate) { c.NotAfter = signed.At(time.Now().Add(48 * time.Hour)) })
	if err = joined.save(dir); err != nil {
		t.Fatal(err)
	}
	// The service sends no further demands on the old subscription.
	next := v.subscription(1)
	if next.proof.CertificateSHA256 != digestOf([]byte(joined.MachineCertificate)) || next.proof.CertificateSHA256 == sub.proof.CertificateSHA256 ||
		next.proof.SubscriptionID == sub.proof.SubscriptionID {
		t.Fatalf("the new subscription's proof is %+v after %+v", next.proof, sub.proof)
	}
	if _, samples, _, _ := v.count(); samples != 1 || o.observed() != 1 {
		t.Fatalf("%d samples and %d observations, want the one before the renewal", samples, o.observed())
	}
	d := next.demand(t, 'a', 3, nil)
	if got := v.posted(1); got.proof.CertificateSHA256 != next.proof.CertificateSHA256 || got.proof.SubscriptionID != next.proof.SubscriptionID || got.proof.Challenge != d.Challenge {
		t.Fatalf("the sample's proof is %+v", got.proof)
	}
}

func TestACertificateThisMachineCannotCheckIsNotSubscribedWith(t *testing.T) {
	shortResources(t)
	v, dir := newFakeViewer(t)
	key, err := loadKey(dir)
	if err != nil {
		t.Fatal(err)
	}
	joined, err := ReadJoined(dir)
	if err != nil {
		t.Fatal(err)
	}
	good := joined.MachineCertificate
	joined.MachineCertificate = v.machineCertificate(pub(key), func(c *fleet.MachineCertificate) {
		c.IssuedAt, c.NotAfter = signed.At(time.Now().Add(-2*time.Hour)), signed.At(time.Now().Add(-time.Hour))
	})
	if err = joined.save(dir); err != nil {
		t.Fatal(err)
	}
	o := serveResources(t, dir)
	time.Sleep(200 * time.Millisecond)
	if subs, _, _, strays := v.count(); subs != 0 || strays != 0 {
		t.Fatalf("%d subscriptions and %d other requests with an expired certificate", subs, strays)
	}
	joined.MachineCertificate = good
	if err = joined.save(dir); err != nil {
		t.Fatal(err)
	}
	sub := v.subscription(0)

	// A certificate that stops being this worker's ends the subscription
	// before anything is read.
	joined.MachineCertificate = v.machineCertificate(pub(testKey(9)), nil)
	if err = joined.save(dir); err != nil {
		t.Fatal(err)
	}
	sub.demand(t, 'a', 1, nil)
	time.Sleep(200 * time.Millisecond)
	if subs, samples, _, _ := v.count(); subs != 1 || samples != 0 || o.observed() != 0 {
		t.Fatalf("%d subscriptions, %d samples and %d observations with another machine's certificate", subs, samples, o.observed())
	}
}

func TestRefusalsOfASubscription(t *testing.T) {
	for name, tc := range map[string]struct {
		edit  func(*fakeViewer)
		again bool
	}{
		"denied":               {func(v *fakeViewer) { v.subscribeStatus = http.StatusForbidden }, false},
		"unavailable":          {func(v *fakeViewer) { v.subscribeStatus = http.StatusServiceUnavailable }, true},
		"a redirect":           {func(v *fakeViewer) { v.subscribeStatus = http.StatusTemporaryRedirect }, true},
		"another content type": {func(v *fakeViewer) { v.contentType = "application/json" }, true},
	} {
		t.Run(name, func(t *testing.T) {
			shortResources(t)
			v, dir := newFakeViewer(t)
			v.set(tc.edit)
			o := serveResources(t, dir)
			sub := v.subscription(0)
			sub.demand(t, 'a', 1, nil)
			if tc.again {
				v.subscription(2)
			} else {
				time.Sleep(200 * time.Millisecond)
			}
			subs, samples, _, strays := v.count()
			if (subs > 1) != tc.again || samples != 0 || strays != 0 || o.observed() != 0 {
				t.Fatalf("%d subscriptions, %d samples, %d other requests and %d observations", subs, samples, strays, o.observed())
			}
		})
	}
}

func TestADeniedSampleEndsTheSubscription(t *testing.T) {
	shortResources(t)
	v, dir := newFakeViewer(t)
	o := serveResources(t, dir)
	sub := v.subscription(0)
	v.set(func(v *fakeViewer) { v.sampleStatus = http.StatusConflict })
	sub.demand(t, 'a', 1, nil)
	v.posted(0)
	v.set(func(v *fakeViewer) { v.sampleStatus = http.StatusForbidden })
	sub.demand(t, 'a', 2, nil)
	v.posted(1)
	waitFor(t, "a reset once the subscription ended", func() bool { return len(o.seen()) == 4 })
	sub.demand(t, 'a', 3, nil)
	time.Sleep(200 * time.Millisecond)
	if subs, samples, _, _ := v.count(); subs != 1 || samples != 2 || o.observed() != 2 {
		t.Fatalf("%d subscriptions, %d samples and %d observations: a conflict keeps the subscription, and a denial ends it for %s", subs, samples, o.observed(), resourceDenied)
	}
}

func TestATeamOnTheDenyListIsLeftOutOfTheSignedObservation(t *testing.T) {
	shortResources(t)
	v, dir := newFakeViewer(t)
	o := serveResources(t, dir)
	sub := v.subscription(0)
	joined, err := ReadJoined(dir)
	if err != nil {
		t.Fatal(err)
	}
	shared := testSample()
	denied, allowed := shared.Teams[0].TeamID, shared.Teams[1].TeamID
	deny := func(seq uint64, teams ...string) {
		t.Helper()
		list := mustSign(t, v.identity, signed.DenyList, fleet.DenyList{Version: 1, Operator: testOperator, CellID: testCell, Seq: seq,
			IssuedAt: signed.At(time.Now()), Controllers: []string{}, Workers: []string{}, Teams: teams})
		if _, denyErr := joined.addDenyList(list, time.Now()); denyErr != nil {
			t.Fatal(denyErr)
		}
	}
	// The list reaches this machine while the reading is taken.
	o.reads(func(context.Context) (resources.Sample, error) {
		return shared, joined.save(dir)
	})

	deny(1, denied)
	d := sub.demand(t, 'a', 1, nil)
	got := v.posted(0)
	if len(got.sample.Teams) != 1 || got.sample.Teams[0].TeamID != allowed || bytes.Contains(got.raw, []byte(denied)) {
		t.Fatalf("the sample is %s, want team %s alone", got.raw, allowed)
	}
	if got.proof.Challenge != d.Challenge || got.proof.SampleSHA256 != digestOf(got.raw) {
		t.Fatalf("the sample's proof is %+v, want challenge %s over the sample sent", got.proof, d.Challenge)
	}

	deny(2, denied, allowed)
	d = sub.demand(t, 'a', 2, nil)
	got = v.posted(1)
	if !bytes.Contains(got.raw, []byte(`"teams":[]`)) || got.proof.Challenge != d.Challenge || got.proof.SampleSHA256 != digestOf(got.raw) {
		t.Fatalf("the sample is %s with proof %+v, want an empty list of teams", got.raw, got.proof)
	}

	if len(shared.Teams) != 2 || shared.Teams[0].TeamID != denied || shared.Teams[1].TeamID != allowed {
		t.Errorf("the observer's own list of teams is now %+v", shared.Teams)
	}
	if subs, samples, _, strays := v.count(); subs != 1 || samples != 2 || strays != 0 {
		t.Errorf("%d subscriptions, %d samples and %d other requests, want 1, 2 and 0", subs, samples, strays)
	}
}

func TestServeDoesNotSubscribeWithoutAnObserver(t *testing.T) {
	v, dir := newFakeViewer(t)
	serveTest(t, dir, testMachine(t, dir, time.Millisecond), 0)
	waitReport(t, v.fakeFleet, "a ready report", func(r fleet.Report) bool { return r.State == fleet.StateReady })
	if subs, _, _, _ := v.count(); subs != 0 {
		t.Fatalf("got %d resource subscriptions without an observer", subs)
	}
}

func TestServeKeepsReportingAndHoldsTheLockUntilTheObserverStops(t *testing.T) {
	shortIntervals(t)
	v, dir := newFakeViewer(t)
	o := &fakeObserver{}
	stopping, release := make(chan struct{}), make(chan struct{})
	unblock := sync.OnceFunc(func() { close(release) })
	o.reads(func(ctx context.Context) (resources.Sample, error) {
		<-ctx.Done()
		close(stopping)
		<-release
		return resources.Sample{}, ctx.Err()
	})
	opts := Options{
		Machine:  testMachine(t, dir, time.Millisecond),
		VMs:      func(context.Context) (int, error) { return 1, nil },
		Released: func() error { return nil },
		Capacity: func() (int, uint64, uint64) { return 96, 768 << 30, 2 << 40 },
		Observer: o,
	}
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() {
		defer close(done)
		if err := Serve(ctx, dir, opts); err != nil {
			t.Errorf("Serve: %v", err)
		}
	}()
	t.Cleanup(func() {
		cancel()
		unblock()
		<-done
	})
	v.subscription(0).demand(t, 'a', 1, nil)
	waitFor(t, "an observation", func() bool { return o.observed() == 1 })
	order := v.drainOrder(v.placement, "order-1", nil)
	v.answerWith(func(fleet.Report) (int, any) {
		return http.StatusOK, fleet.ReportReply{Orders: []string{order}}
	})
	waitReport(t, v.fakeFleet, "drain during observation", func(r fleet.Report) bool {
		return r.State == fleet.StateDraining && r.OrderID == "order-1"
	})
	cancel()
	select {
	case <-stopping:
	case <-time.After(5 * time.Second):
		t.Fatal("Serve did not cancel the observation")
	}
	second, stop := context.WithTimeout(t.Context(), time.Second)
	defer stop()
	if err := Serve(second, dir, opts); err == nil || !strings.Contains(err.Error(), "another process serves this machine") {
		t.Fatalf("second Serve while the reader stops = %v", err)
	}
	unblock()
	<-done
	if got := o.seen(); !slices.Equal(got, []string{"reset", "observe", "reset"}) {
		t.Errorf("observer events at shutdown = %v", got)
	}
	if subs, samples, _, _ := v.count(); subs != 1 || samples != 0 {
		t.Errorf("got %d subscriptions and %d samples, want 1 and 0", subs, samples)
	}
}

func TestResourcesNeedAFleetJoin(t *testing.T) {
	if err := ServeResources(context.Background(), t.TempDir(), &fakeObserver{}); !errors.Is(err, ErrNotJoined) {
		t.Fatalf("ServeResources on a machine that joined no fleet: %v", err)
	}
}
