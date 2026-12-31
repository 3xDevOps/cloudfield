package fleetlink

import (
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"net/http"
	"os"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/hostprobe"

	fleet "github.com/cloudfield-ai/cloudfield/wire/fleet/v1"
	"github.com/cloudfield-ai/cloudfield/wire/signed"
)

func shortIntervals(t *testing.T) {
	t.Helper()
	report, denied := reportInterval, deniedInterval
	reportInterval, deniedInterval = 20*time.Millisecond, 20*time.Millisecond
	t.Cleanup(func() { reportInterval, deniedInterval = report, denied })
}

// unreleased is what Options.Released answers in every serveTest: nil
// unless a test stores an error.
var unreleased atomic.Pointer[error]

// policy is Options.ApplyPolicy in every serveTest: none unless a test
// stores one.
var policy atomic.Pointer[func(operator, cellID, kind, envelope string, keys []ed25519.PublicKey) error]

// serveTest runs Serve until the test ends and returns the VM count it
// reads.

func serveTest(t *testing.T, dir string, m Machine, resident int32) *atomic.Int32 {
	t.Helper()
	shortIntervals(t)
	vms := &atomic.Int32{}
	vms.Store(resident)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	opts := Options{}
	if apply := policy.Load(); apply != nil {
		opts.ApplyPolicy = func(_ context.Context, operator, cellID, kind, envelope string, keys []ed25519.PublicKey, _ time.Time) error {
			return (*apply)(operator, cellID, kind, envelope, keys)
		}
	}
	go func() {
		done <- Serve(ctx, dir, Options{
			ApplyPolicy: opts.ApplyPolicy,
			Machine:     m,
			VMs:         func(context.Context) (int, error) { return int(vms.Load()), nil },
			Released: func() error {
				if err := unreleased.Load(); err != nil {
					return *err
				}
				return nil
			},
			Capacity: func() (int, uint64, uint64) { return 96, 768 << 30, 2 << 40 },
		})
	}()
	t.Cleanup(func() {
		cancel()
		if err := <-done; err != nil {
			t.Errorf("Serve: %v", err)
		}
	})
	return vms
}

func waitFor(t *testing.T, what string, ok func() bool) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for !ok() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func waitReport(t *testing.T, f *fakeFleet, what string, match func(fleet.Report) bool) fleet.Report {
	t.Helper()
	var found fleet.Report
	waitFor(t, what, func() bool {
		for _, r := range f.seen() {
			if match(r) {
				found = r
				return true
			}
		}
		return false
	})
	return found
}

func TestAWorkerReportsTestingThenReady(t *testing.T) {
	f := newFakeFleet(t)
	dir := joinTest(t, f)
	serveTest(t, dir, testMachine(t, dir, 2900*time.Microsecond), 0)
	ready := waitReport(t, f, "a ready report", func(r fleet.Report) bool { return r.State == fleet.StateReady })
	first := f.seen()[0]
	if first.State != fleet.StateTesting || first.Seq != 1 || first.AckSeq != 0 {
		t.Errorf("first report = %+v, want testing with sequence 1", first)
	}
	joined, err := ReadJoined(dir)
	if err != nil {
		t.Fatal(err)
	}
	if ready.Version != 1 || ready.Seq != 2 || ready.AckSeq != 1 || ready.Reason != "" || ready.OrderID != "" || ready.VMs != 0 || ready.MaxRTTMicros != 2900 || ready.Cores != 96 ||
		ready.MemoryBytes != 768<<30 || ready.DiskBytes != 2<<40 || ready.BuildSHA256 != testBuild ||
		ready.WorkerID != testWorker || ready.MachineCertificate != joined.MachineCertificate {
		t.Errorf("ready report = %+v", ready)
	}
	waitFor(t, "the status file", func() bool {
		s, err := ReadStatus(dir)
		return err == nil && s.State == fleet.StateReady && s.Accepted && s.Error == ""
	})
	waitFor(t, "a third report", func() bool { return len(f.seen()) >= 3 })
}

func TestTheRoundTripLimit(t *testing.T) {
	for _, tc := range []struct {
		name          string
		rtt, setting  time.Duration
		state, reason string
		detail        string
	}{
		{"at the limit", 3000 * time.Microsecond, 0, fleet.StateReady, "", ""},
		{"just over", 3001 * time.Microsecond, 0, fleet.StateRefused, fleet.ReasonControllerRTT, "is 3.001 ms, over the limit of 3 ms"},
		{"11 ms away", 11 * time.Millisecond, 0, fleet.StateRefused, fleet.ReasonControllerRTT, "the round trip to controller.test:2222 is 11 ms, over the limit of 3 ms"},
		{"a setting cannot raise the limit", 11 * time.Millisecond, 20 * time.Millisecond, fleet.StateRefused, fleet.ReasonControllerRTT, "over the limit of 3 ms"},
		{"a setting lowers the limit", 2 * time.Millisecond, 1500 * time.Microsecond, fleet.StateRefused, fleet.ReasonControllerRTT, "is 2 ms, over the limit of 1.5 ms"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFakeFleet(t)
			f.settings.MaxRTTMicros = tc.setting.Microseconds()
			host := sharedHost(t, f)
			dir := joinTest(t, f)
			m := testMachine(t, dir, tc.rtt)
			m.Host = host
			serveTest(t, dir, m, 0)
			got := waitReport(t, f, "a verdict", func(r fleet.Report) bool { return r.State != fleet.StateTesting })
			if got.State != tc.state || got.Reason != tc.reason || got.MaxRTTMicros != tc.rtt.Microseconds() {
				t.Fatalf("report = state %q, reason %q, max_rtt_us %d; want %q, %q, %d", got.State, got.Reason, got.MaxRTTMicros, tc.state, tc.reason, tc.rtt.Microseconds())
			}
			if tc.detail == "" {
				return
			}
			waitFor(t, "the status file", func() bool {
				s, err := ReadStatus(dir)
				return err == nil && len(s.Failures) == 1 && s.Failures[0].Code == tc.reason && strings.Contains(s.Failures[0].Detail, tc.detail)
			})
		})
	}
}

func TestTheWorstTargetCounts(t *testing.T) {
	f := newFakeFleet(t)
	f.settings.Targets = []string{"a.test:1", "b.test:1"}
	dir := joinTest(t, f)
	m := testMachine(t, dir, 0)
	m.Dial = func(_ context.Context, target string) (time.Duration, error) {
		if target == "b.test:1" {
			return 3000 * time.Microsecond, nil
		}
		return 2900 * time.Microsecond, nil
	}
	serveTest(t, dir, m, 0)
	got := waitReport(t, f, "a verdict", func(r fleet.Report) bool { return r.State != fleet.StateTesting })
	if got.State != fleet.StateReady || got.MaxRTTMicros != 3000 {
		t.Fatalf("report = %q with max_rtt_us %d, want ready with 3000", got.State, got.MaxRTTMicros)
	}
}

func TestAMissingSampleIsNotZero(t *testing.T) {
	for name, edit := range map[string]func(*fakeFleet, *Machine){
		"a dial fails": func(_ *fakeFleet, m *Machine) {
			m.Dial = func(context.Context, string) (time.Duration, error) { return 0, errors.New("connection refused") }
		},
		"no target":        func(f *fakeFleet, _ *Machine) { f.settings.Targets = nil },
		"too many targets": func(f *fakeFleet, _ *Machine) { f.settings.Targets = make([]string, maxTargets+1) },
	} {
		t.Run(name, func(t *testing.T) {
			f := newFakeFleet(t)
			m := testMachine(t, "", time.Millisecond)
			m.Host = sharedHost(t, f)
			edit(f, &m)
			dir := joinTest(t, f)
			m.DataDir = dir
			serveTest(t, dir, m, 0)
			got := waitReport(t, f, "a verdict", func(r fleet.Report) bool { return r.State != fleet.StateTesting })
			if got.State != fleet.StateRefused || got.Reason != fleet.ReasonControllerUnreachable {
				t.Fatalf("report = %q, %q; want refused, %s", got.State, got.Reason, fleet.ReasonControllerUnreachable)
			}
		})
	}
}

func TestLocalFailuresRefuseAndStayOnTheMachine(t *testing.T) {
	f := newFakeFleet(t)
	f.settings.Profile = "shared"
	dir := joinTest(t, f)
	m := testMachine(t, dir, time.Millisecond)
	m.KVM = func() error { return errors.New("open /dev/kvm: no such file") }
	m.Clock = func() error { return errors.New("the clock is not synchronized") }
	m.Build = func() (string, error) { return strings.Repeat("2", 64), nil }
	var dialed atomic.Bool
	m.Dial = func(context.Context, string) (time.Duration, error) { dialed.Store(true); return 0, nil }
	serveTest(t, dir, m, 0)
	got := waitReport(t, f, "a verdict", func(r fleet.Report) bool { return r.State != fleet.StateTesting })
	// An empty /sys and /proc fail every host check; the first is reported.
	if got.State != fleet.StateRefused || got.Reason != string(hostprobe.Hyperthreading) {
		t.Fatalf("report = %q, %q; want refused, hyperthreading", got.State, got.Reason)
	}
	var s Status
	waitFor(t, "the status file", func() bool {
		var err error
		s, err = ReadStatus(dir)
		return err == nil && len(s.Failures) > 0
	})
	var codes []string
	for _, failure := range s.Failures {
		codes = append(codes, failure.Code)
	}
	want := "hyperthreading swap mitigations microcode disk-encryption kvm clock build"
	if strings.Join(codes, " ") != want {
		t.Errorf("failures = %v, want %s", codes, want)
	}
	if dialed.Load() {
		t.Error("a machine that failed its own checks measured the round trip")
	}
	for _, r := range f.seen() {
		if strings.ContainsAny(r.Reason, " /:") {
			t.Errorf("report reason %q is not a bare code", r.Reason)
		}
	}
}

func TestASettingWithNoBuildOrAnUnknownProfileFailsClosed(t *testing.T) {
	m := testMachine(t, t.TempDir(), 0)
	if _, failures := m.Local(fleet.Settings{Profile: "own"}); len(failures) != 1 || failures[0].Code != fleet.ReasonBuild {
		t.Errorf("no build named: failures = %+v, want build alone", failures)
	}
	_, failures := m.Local(fleet.Settings{Profile: "lenient", BuildSHA256: testBuild})
	if len(failures) == 0 || failures[0].Code != string(hostprobe.Hyperthreading) {
		t.Errorf("unknown profile: failures = %+v, want the shared profile's", failures)
	}
}

func TestTheSequenceSurvivesARestart(t *testing.T) {
	f := newFakeFleet(t)
	dir := joinTest(t, f)
	m := testMachine(t, dir, time.Millisecond)
	shortIntervals(t)
	run := func() {
		ctx, cancel := context.WithCancel(context.Background())
		done := make(chan error, 1)
		before := len(f.seen())
		go func() {
			done <- Serve(ctx, dir, Options{Machine: m, VMs: func(context.Context) (int, error) { return 0, nil }, Capacity: func() (int, uint64, uint64) { return 1, 1, 1 }})
		}()
		waitFor(t, "two more reports", func() bool { return len(f.seen()) >= before+2 })
		cancel()
		if err := <-done; err != nil {
			t.Fatal(err)
		}
	}
	run()
	run()
	seen := f.seen()
	for i, r := range seen {
		if r.Seq != uint64(i+1) {
			t.Fatalf("report %d has sequence %d: the service saw %d reports, each must be one above the last", i, r.Seq, len(seen))
		}
	}
}

func TestALostReplyIsNotAcknowledged(t *testing.T) {
	f := newFakeFleet(t)
	f.answer = func(r fleet.Report) (int, any) {
		if r.Seq == 2 || r.Seq == 3 {
			return http.StatusServiceUnavailable, fleet.ErrorBody{Error: "retry", Reason: "try again"}
		}
		return http.StatusOK, fleet.ReportReply{}
	}
	dir := joinTest(t, f)
	serveTest(t, dir, testMachine(t, dir, time.Millisecond), 0)
	waitFor(t, "five reports", func() bool { return len(f.seen()) >= 5 })
	for _, r := range f.seen()[:5] {
		want := map[uint64]uint64{1: 0, 2: 1, 3: 1, 4: 1, 5: 4}[r.Seq]
		if r.AckSeq != want {
			t.Errorf("report %d acknowledges %d, want %d", r.Seq, r.AckSeq, want)
		}
	}
}

// TestAcknowledgementAcrossALostReplyAndARestart is the sequence the fleet
// service is tested with: (seq, ack_seq) = (1, 0) with its reply lost,
// (2, 0) with its reply applied, a restart, then (3, 2).
func TestAcknowledgementAcrossALostReplyAndARestart(t *testing.T) {
	f := newFakeFleet(t)
	f.answer = func(r fleet.Report) (int, any) {
		if r.Seq == 1 {
			return http.StatusServiceUnavailable, fleet.ErrorBody{Error: "retry", Reason: "try again"}
		}
		return http.StatusOK, fleet.ReportReply{}
	}
	dir := joinTest(t, f)
	run := func(reports uint64) {
		ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
		defer cancel()
		// Serve takes a census after applying the reply and before reserving the next sequence.
		err := Serve(ctx, dir, Options{
			Machine: testMachine(t, dir, time.Millisecond),
			VMs: func(context.Context) (int, error) {
				j, err := ReadJoined(dir)
				if err != nil {
					t.Fatal(err)
				}
				if j.AckSeq == reports {
					cancel()
				}
				return 0, nil
			},
			Capacity: func() (int, uint64, uint64) { return 1, 1, 1 },
		})
		if err != nil {
			t.Fatal(err)
		}
		if ctx.Err() != context.Canceled || len(f.seen()) != int(reports) {
			t.Fatalf("after Serve: %v, got %d reports, want %d", ctx.Err(), len(f.seen()), reports)
		}
	}
	run(2)
	run(3)
	for i, want := range []uint64{0, 0, 2} {
		if got := f.seen()[i]; got.Seq != uint64(i+1) || got.AckSeq != want {
			t.Errorf("report %d = (seq %d, ack_seq %d), want (%d, %d)", i+1, got.Seq, got.AckSeq, i+1, want)
		}
	}
}

func TestADenialIsKeptForStatus(t *testing.T) {
	f := newFakeFleet(t)
	f.answer = func(fleet.Report) (int, any) {
		return http.StatusForbidden, fleet.ErrorBody{Error: "denied", Reason: "this worker's certificate was denied"}
	}
	dir := joinTest(t, f)
	serveTest(t, dir, testMachine(t, dir, time.Millisecond), 0)
	waitFor(t, "the denial in the status file", func() bool {
		s, err := ReadStatus(dir)
		return err == nil && !s.Accepted && strings.Contains(s.Error, "HTTP 403 denied: this worker's certificate was denied")
	})
}

func TestADrainOrder(t *testing.T) {
	f := newFakeFleet(t)
	order := f.drainOrder(f.placement, "order-1", nil)
	f.answer = func(fleet.Report) (int, any) { return http.StatusOK, fleet.ReportReply{Orders: []string{order}} }
	dir := joinTest(t, f)
	vms := serveTest(t, dir, testMachine(t, dir, time.Millisecond), 2)
	draining := waitReport(t, f, "a draining report", func(r fleet.Report) bool { return r.State == fleet.StateDraining })
	if draining.Reason != fleet.ReasonSessionsActive || draining.VMs != 2 || draining.OrderID != "order-1" {
		t.Errorf("draining report = %+v, want reason %s, 2 VMs and the order's id", draining, fleet.ReasonSessionsActive)
	}
	mark, err := ReadDrain(dir)
	if err != nil || mark == nil || mark.OrderID != "order-1" || mark.Deadline.IsZero() {
		t.Fatalf("drain mark = %+v, %v", mark, err)
	}
	// A person on the machine cannot end the fleet's drain.
	if _, err = StopDrain(dir); !errors.Is(err, ErrOrderedDrain) {
		t.Fatalf("StopDrain of an ordered drain = %v", err)
	}
	// A mark lost before it reached the disk is written again when the
	// order comes again.
	if err = os.Remove(drainPath(dir)); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "the order sent again to mark the drain again", func() bool {
		again, _ := ReadDrain(dir)
		return again != nil && again.OrderID == "order-1"
	})
	mark, _ = ReadDrain(dir)
	// While VMs remain the worker never reports drained.
	before := len(f.seen())
	waitFor(t, "three more reports", func() bool { return len(f.seen()) >= before+3 })
	for _, r := range f.seen() {
		if r.State == fleet.StateDrained {
			t.Fatal("reported drained with session VMs on the machine")
		}
	}
	// With no VM left, the drain is still not over while the machine
	// cannot show that each one was released.
	held := errors.New("no receipt for run-a")
	unreleased.Store(&held)
	t.Cleanup(func() { unreleased.Store(nil) })
	vms.Store(0)
	waitReport(t, f, "a report that waits for a receipt", func(r fleet.Report) bool {
		return r.State == fleet.StateDraining && r.Reason == fleet.ReasonReceiptMissing && r.VMs == 0
	})
	waitFor(t, "the reason the drain waits in the status file", func() bool {
		s, statusErr := ReadStatus(dir)
		return statusErr == nil && len(s.Failures) == 1 && s.Failures[0].Detail == held.Error()
	})
	for _, r := range f.seen() {
		if r.State == fleet.StateDrained {
			t.Fatal("reported drained before every VM was shown released")
		}
	}
	unreleased.Store(nil)
	drained := waitReport(t, f, "a drained report", func(r fleet.Report) bool { return r.State == fleet.StateDrained })
	if drained.VMs != 0 || drained.OrderID != "order-1" || drained.Reason != "" {
		t.Errorf("drained report = %+v", drained)
	}
	if again, _ := ReadDrain(dir); again == nil || !again.Since.Equal(mark.Since) {
		t.Errorf("the order sent again replaced the drain mark: %+v, was %+v", again, mark)
	}
	if drained.AckSeq == 0 {
		t.Error("replies that repeat an order this machine serves were never acknowledged")
	}
}

func TestAnOrderTakesOverADrainStartedOnTheMachine(t *testing.T) {
	f := newFakeFleet(t)
	dir := joinTest(t, f)
	since := time.Now().Add(-time.Hour).UTC().Truncate(time.Second)
	if _, err := StartDrain(dir, Drain{Since: since}); err != nil {
		t.Fatal(err)
	}
	order := f.drainOrder(f.placement, "order-1", nil)
	f.answer = func(fleet.Report) (int, any) { return http.StatusOK, fleet.ReportReply{Orders: []string{order}} }
	serveTest(t, dir, testMachine(t, dir, time.Millisecond), 1)
	waitReport(t, f, "a report that names the order", func(r fleet.Report) bool { return r.State == fleet.StateDraining && r.OrderID == "order-1" })
	mark, err := ReadDrain(dir)
	if err != nil || mark.OrderID != "order-1" || !mark.Since.Equal(since) || mark.Deadline.IsZero() {
		t.Fatalf("drain mark = %+v, %v; want the order's with the start it had", mark, err)
	}
	if _, err = StopDrain(dir); !errors.Is(err, ErrOrderedDrain) {
		t.Fatalf("StopDrain after the order = %v", err)
	}
}

func TestAnOrderThisMachineServesIsNotHeldToItsDatesAgain(t *testing.T) {
	f := newFakeFleet(t)
	dir := joinTest(t, f)
	if _, err := StartDrain(dir, Drain{Since: time.Now().UTC(), OrderID: "order-1", Deadline: time.Now().Add(time.Hour)}); err != nil {
		t.Fatal(err)
	}
	past := f.drainOrder(f.placement, "order-1", func(o *fleet.MachineOrder) {
		o.IssuedAt, o.NotAfter = signed.At(time.Now().Add(-time.Hour)), signed.At(time.Now().Add(-50*time.Minute))
	})
	f.answer = func(fleet.Report) (int, any) { return http.StatusOK, fleet.ReportReply{Orders: []string{past}} }
	serveTest(t, dir, testMachine(t, dir, time.Millisecond), 1)
	waitReport(t, f, "an acknowledged reply", func(r fleet.Report) bool { return r.AckSeq > 0 })
}

func TestADocumentThisMachineDoesNotReadIsNotAcknowledged(t *testing.T) {
	f := newFakeFleet(t)
	f.answer = func(fleet.Report) (int, any) {
		return http.StatusOK, fleet.ReportReply{Documents: []fleet.Document{{Kind: "limits", Envelope: "not-for-this-reader"}}}
	}
	dir := joinTest(t, f)
	serveTest(t, dir, testMachine(t, dir, time.Millisecond), 0)
	waitFor(t, "the unread document in the status file", func() bool {
		s, err := ReadStatus(dir)
		return err == nil && strings.Contains(s.Unapplied, `kind "limits", which this machine does not read`)
	})
	waitFor(t, "three reports", func() bool { return len(f.seen()) >= 3 })
	for _, r := range f.seen() {
		if r.AckSeq != 0 {
			t.Fatalf("report %+v acknowledged a reply this machine did not apply", r)
		}
	}
}

func TestTheDenyList(t *testing.T) {
	f := newFakeFleet(t)
	list := func(key ed25519.PrivateKey, seq uint64, cell string, workers ...string) fleet.Document {
		return fleet.Document{Kind: signed.DenyList, Envelope: mustSign(t, key, signed.DenyList, fleet.DenyList{Version: 1, Operator: testOperator, CellID: cell, Seq: seq,
			IssuedAt: signed.At(time.Now()), Controllers: []string{}, Workers: workers, Teams: []string{}})}
	}
	second := list(f.identity, 2, testCell, "worker-a", "worker-b")
	f.answer = func(fleet.Report) (int, any) {
		return http.StatusOK, fleet.ReportReply{Documents: []fleet.Document{second}}
	}
	dir := joinTest(t, f)
	serveTest(t, dir, testMachine(t, dir, time.Millisecond), 0)
	// The list held comes with every reply and is acknowledged each time.
	waitReport(t, f, "the list sent again to be acknowledged", func(r fleet.Report) bool { return r.AckSeq >= 2 })
	joined, err := ReadJoined(dir)
	if err != nil || joined.DenyList == nil || joined.DenyList.Seq != 2 || len(joined.DenyList.Workers) != 2 || joined.DenyListEnvelope != second.Envelope {
		t.Fatalf("deny list = %+v, %v; want number 2 as it was signed", joined.DenyList, err)
	}
	for name, bad := range map[string]fleet.Document{
		"signed by a placement key":          list(f.placement, 3, testCell),
		"for another cell":                   list(f.identity, 3, "cell-other"),
		"older than the one held":            list(f.identity, 1, testCell, "worker-a"),
		"another list under the same number": list(f.identity, 2, testCell, "worker-c"),
	} {
		f.answerWith(func(fleet.Report) (int, any) {
			return http.StatusOK, fleet.ReportReply{Documents: []fleet.Document{bad}}
		})
		waitFor(t, name+": the refusal in the status file", func() bool {
			s, statusErr := ReadStatus(dir)
			return statusErr == nil && s.Unapplied != ""
		})
		refused, readErr := ReadJoined(dir)
		if readErr != nil {
			t.Fatal(readErr)
		}
		f.answerWith(func(fleet.Report) (int, any) { return http.StatusOK, fleet.ReportReply{} })
		waitFor(t, name+": a clean reply", func() bool {
			s, statusErr := ReadStatus(dir)
			return statusErr == nil && s.Unapplied == ""
		})
		if joined, err = ReadJoined(dir); err != nil || joined.DenyListEnvelope != second.Envelope || joined.AckSeq <= refused.AckSeq {
			t.Fatalf("%s: deny list number %d, ack %d (was %d while refused), %v", name, joined.DenyList.Seq, joined.AckSeq, refused.AckSeq, err)
		}
	}
}

// What takes deny lists gets each newer one once the worker holds it on
// disk, and the one held again at each start. Nothing is acknowledged
// while it has not taken the list held.
func TestTheDenyListIsHandedOnAndAgainAfterARestart(t *testing.T) {
	f := newFakeFleet(t)
	dir := joinTest(t, f)
	list := func(seq uint64) string {
		return mustSign(t, f.identity, signed.DenyList, fleet.DenyList{Version: 1, Operator: testOperator, CellID: testCell, Seq: seq,
			IssuedAt: signed.At(time.Now()), Controllers: []string{}, Workers: []string{}, Teams: []string{"tabcdefghijkl"}})
	}
	first, second := list(1), list(2)
	var handed, onDisk []string
	var fail error
	options := Options{ApplyDenyList: func(_ context.Context, operator, cellID, kind, envelope string, keys []ed25519.PublicKey, _ time.Time) error {
		if operator != testOperator || cellID != testCell || kind != string(signed.DenyList) || len(keys) != 1 || encodeKey(keys[0]) != pub(f.identity) {
			t.Errorf("called for operator %q, cell %q, kind %q with %d keys; want this worker's and its identity key", operator, cellID, kind, len(keys))
		}
		stored, err := ReadJoined(dir)
		if err != nil {
			return err
		}
		handed, onDisk = append(handed, envelope), append(onDisk, stored.DenyListEnvelope)
		return fail
	}}
	start := func() *worker {
		t.Helper()
		joined, err := ReadJoined(dir)
		if err != nil {
			t.Fatal(err)
		}
		key, err := loadKey(dir)
		if err != nil {
			t.Fatal(err)
		}
		w := &worker{dataDir: dir, joined: joined, key: key, opts: options}
		w.denyListOwed = joined.DenyListEnvelope != ""
		return w
	}
	take := func(w *worker, lists ...string) error {
		t.Helper()
		var reply fleet.ReportReply
		for _, l := range lists {
			reply.Documents = append(reply.Documents, fleet.Document{Kind: signed.DenyList, Envelope: l})
		}
		_, err := w.apply(context.Background(), reply, time.Now())
		return err
	}

	w := start()
	if err := take(w); err != nil || len(handed) != 0 {
		t.Fatalf("with no list held: %v, handed on %d", err, len(handed))
	}
	if err := take(w, first); err != nil {
		t.Fatal(err)
	}
	if err := take(w, first); err != nil {
		t.Fatalf("the list held, sent again = %v", err)
	}
	if !slices.Equal(handed, []string{first}) || !slices.Equal(onDisk, []string{first}) {
		t.Fatalf("handed on %d lists, want the first once, on disk by then", len(handed))
	}

	// The newer list is not taken: it is held, owed, and no reply is
	// acknowledged, the next one with no list in it included.
	fail = errors.New("the links are still open")
	if err := take(w, second); !errors.Is(err, fail) {
		t.Fatalf("a list that was not taken = %v", err)
	}
	if err := take(w); !errors.Is(err, fail) {
		t.Fatalf("a reply while the list is owed = %v", err)
	}
	if err := take(w, first); err == nil || !strings.Contains(err.Error(), "older than number 2") {
		t.Fatalf("the older list = %v", err)
	}

	// After a restart the list held is handed on before anything is
	// acknowledged, and the older one cannot come back.
	handed, onDisk = nil, nil
	w = start()
	if err := take(w); !errors.Is(err, fail) {
		t.Fatalf("the first reply after a restart, list still not taken = %v", err)
	}
	fail = nil
	if err := take(w); err != nil {
		t.Fatal(err)
	}
	if err := take(w, second); err != nil {
		t.Fatal(err)
	}
	if err := take(w, first); err == nil {
		t.Fatal("the older list was taken after a restart")
	}
	if want := []string{second, second}; !slices.Equal(handed, want) || !slices.Equal(onDisk, want) {
		t.Fatalf("after the restart handed on %d lists, want the second twice and never the first", len(handed))
	}
}

// Serve hands the list held on when it starts, before its first report.
func TestServeHandsTheDenyListOnAtTheStart(t *testing.T) {
	shortIntervals(t)
	f := newFakeFleet(t)
	dir := joinTest(t, f)
	held := mustSign(t, f.identity, signed.DenyList, fleet.DenyList{Version: 1, Operator: testOperator, CellID: testCell, Seq: 4,
		IssuedAt: signed.At(time.Now()), Controllers: []string{}, Workers: []string{}, Teams: []string{}})
	joined, err := ReadJoined(dir)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = joined.addDenyList(held, time.Now()); err != nil {
		t.Fatal(err)
	}
	if err = joined.save(dir); err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	var got string
	reportsThen := -1
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		done <- Serve(ctx, dir, Options{
			Machine: testMachine(t, dir, time.Millisecond), Released: func() error { return nil },
			VMs:      func(context.Context) (int, error) { return 0, nil },
			Capacity: func() (int, uint64, uint64) { return 1, 1, 1 },
			ApplyDenyList: func(_ context.Context, _, _, _, envelope string, _ []ed25519.PublicKey, _ time.Time) error {
				mu.Lock()
				defer mu.Unlock()
				got, reportsThen = envelope, len(f.seen())
				return nil
			},
			StaleLimits: func(time.Time) []string { return []string{"tzyxwvutsrqpo", "tabcdefghijkl", "tzyxwvutsrqpo"} },
		})
	}()
	report := waitReport(t, f, "a report", func(fleet.Report) bool { return true })
	cancel()
	if err = <-done; err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	defer mu.Unlock()
	if got != held || reportsThen != 0 {
		t.Errorf("handed on before report %d: the list held = %v; want it before the first report", reportsThen, got == held)
	}
	if want := []string{"tabcdefghijkl", "tzyxwvutsrqpo"}; !slices.Equal(report.StaleLimits, want) {
		t.Errorf("stale limits in the report = %q, want %q", report.StaleLimits, want)
	}
}

func TestOrdersThisWorkerRefuses(t *testing.T) {
	stranger := testKey(9)
	for name, tc := range map[string]struct {
		order func(f *fakeFleet) string
		want  string
	}{
		"for another worker": {func(f *fakeFleet) string {
			return f.drainOrder(f.placement, "o", func(o *fleet.MachineOrder) { o.WorkerID = "worker-other" })
		}, "not this machine"},
		"for another cell": {func(f *fakeFleet) string {
			return f.drainOrder(f.placement, "o", func(o *fleet.MachineOrder) { o.CellID = "cell-other" })
		}, "not this machine"},
		"signed by an identity key": {func(f *fakeFleet) string { return f.drainOrder(f.identity, "o", nil) }, "signature"},
		"signed by a stranger":      {func(f *fakeFleet) string { return f.drainOrder(stranger, "o", nil) }, "signature"},
		"expired": {func(f *fakeFleet) string {
			return f.drainOrder(f.placement, "o", func(o *fleet.MachineOrder) { o.NotAfter = signed.At(o.IssuedAt.Add(-time.Minute)) })
		}, "expired"},
		"another action": {func(f *fakeFleet) string {
			return f.drainOrder(f.placement, "o", func(o *fleet.MachineOrder) { o.Action = "patch" })
		}, `asks for "patch"`},
		"no deadline": {func(f *fakeFleet) string {
			return f.drainOrder(f.placement, "o", func(o *fleet.MachineOrder) { o.Deadline = signed.Time{} })
		}, "no deadline"},
		"a deadline inside its dates": {func(f *fakeFleet) string {
			return f.drainOrder(f.placement, "o", func(o *fleet.MachineOrder) { o.Deadline = signed.At(o.IssuedAt.Add(time.Second)) })
		}, "deadline is before"},
		"to remove a team from another worker": {func(f *fakeFleet) string {
			return f.removeTeamOrder(func(o *fleet.RemoveTeamOrder) { o.WorkerID = "worker-other" })
		}, "not this machine"},
		"to remove a team with no epoch": {func(f *fakeFleet) string {
			return f.removeTeamOrder(func(o *fleet.RemoveTeamOrder) { o.Epoch = 0 })
		}, "no id, team, epoch or withdrawal number"},
		"to remove a team with a drain's deadline": {func(f *fakeFleet) string {
			return f.drainOrder(f.placement, "o", func(o *fleet.MachineOrder) { o.Action = fleet.ActionRemoveTeam })
		}, "signed:"},
		"to remove a team with nothing to carry it out": {func(f *fakeFleet) string { return f.removeTeamOrder(nil) }, "does not read"},
		"signed under another kind": {func(f *fakeFleet) string {
			now := time.Now()
			return mustSign(f.t, f.placement, signed.MachineCertificate, fleet.MachineOrder{Version: 1, Operator: testOperator, CellID: testCell, WorkerID: testWorker,
				OrderID: "o", Action: fleet.ActionDrain, IssuedAt: signed.At(now), NotAfter: signed.At(now.Add(time.Minute)), Deadline: signed.At(now.Add(time.Hour))})
		}, "signature"},
	} {
		t.Run(name, func(t *testing.T) {
			f := newFakeFleet(t)
			order := tc.order(f)
			f.answer = func(fleet.Report) (int, any) { return http.StatusOK, fleet.ReportReply{Orders: []string{order}} }
			dir := joinTest(t, f)
			serveTest(t, dir, testMachine(t, dir, time.Millisecond), 0)
			waitFor(t, "the refusal in the status file", func() bool {
				s, err := ReadStatus(dir)
				return err == nil && strings.Contains(s.Unapplied, tc.want)
			})
			waitFor(t, "three reports", func() bool { return len(f.seen()) >= 3 })
			if mark, err := ReadDrain(dir); err != nil || mark != nil {
				t.Errorf("a refused order started a drain: %+v, %v", mark, err)
			}
			for _, r := range f.seen() {
				if r.State == fleet.StateDraining || r.State == fleet.StateDrained || r.AckSeq != 0 {
					t.Errorf("report %+v: a refused order must not drain or be acknowledged", r)
				}
			}
		})
	}
}

func TestAFloorRevokesAnOlderKey(t *testing.T) {
	f := newFakeFleet(t)
	newer := testKey(4)
	floor := mustSign(t, f.root, signed.Floor, fleet.Floor{Version: 1, Operator: testOperator, Purpose: fleet.PurposePlacement, CellID: testCell, MinSeq: 2})
	oldOrder := f.drainOrder(f.placement, "old-key-order", nil)
	f.answer = func(r fleet.Report) (int, any) {
		if r.Seq == 1 {
			return http.StatusOK, fleet.ReportReply{Documents: []fleet.Document{
				{Kind: signed.Floor, Envelope: floor},
				{Kind: signed.KeyCertificate, Envelope: f.keyCertificate(fleet.PurposePlacement, 2, newer)},
			}}
		}
		return http.StatusOK, fleet.ReportReply{Orders: []string{oldOrder}}
	}
	dir := joinTest(t, f)
	serveTest(t, dir, testMachine(t, dir, time.Millisecond), 0)
	waitFor(t, "the revoked key's order to be refused", func() bool {
		s, err := ReadStatus(dir)
		return err == nil && strings.Contains(s.Unapplied, "signature")
	})
	if mark, _ := ReadDrain(dir); mark != nil {
		t.Fatal("an order signed by a key below the floor started a drain")
	}
	f.answerWith(func(fleet.Report) (int, any) {
		return http.StatusOK, fleet.ReportReply{Orders: []string{f.drainOrder(newer, "new-key-order", nil)}}
	})
	waitFor(t, "the newer key's order to start a drain", func() bool {
		mark, _ := ReadDrain(dir)
		return mark != nil && mark.OrderID == "new-key-order"
	})
}

func TestACertificateIsRenewedFromAReply(t *testing.T) {
	f := newFakeFleet(t)
	dir := joinTest(t, f)
	first, err := ReadJoined(dir)
	if err != nil {
		t.Fatal(err)
	}
	stranger := testKey(9)
	bad := f.machineCertificate(pub(stranger), nil)
	renewed := f.machineCertificate(encodeKey(f.worker), func(c *fleet.MachineCertificate) { c.NotAfter = signed.At(c.NotAfter.Add(12 * time.Hour)) })
	f.answer = func(r fleet.Report) (int, any) {
		if r.Seq == 1 {
			return http.StatusOK, fleet.ReportReply{MachineCertificate: bad}
		}
		return http.StatusOK, fleet.ReportReply{MachineCertificate: renewed}
	}
	serveTest(t, dir, testMachine(t, dir, time.Millisecond), 0)
	second := waitReport(t, f, "the second report", func(r fleet.Report) bool { return r.Seq == 2 })
	if second.MachineCertificate != first.MachineCertificate || second.AckSeq != 0 {
		t.Errorf("a certificate for another key was taken or acknowledged: %+v", second)
	}
	waitReport(t, f, "a report under the renewed certificate", func(r fleet.Report) bool { return r.MachineCertificate == renewed })
}

func TestLimitsAndSettingsGoToThePolicyCheckWithTheKeysInForce(t *testing.T) {
	f := newFakeFleet(t)
	everyCell, revoked := testKey(11), testKey(13)
	certify := func(cell string, seq uint64, key ed25519.PrivateKey) fleet.Document {
		now := time.Now()
		return fleet.Document{Kind: signed.KeyCertificate, Envelope: mustSign(t, f.root, signed.KeyCertificate, fleet.KeyCertificate{Version: 1, Operator: testOperator,
			Purpose: fleet.PurposeLimits, CellID: cell, Seq: seq, PublicKey: pub(key), IssuedAt: signed.At(now.Add(-time.Hour)), NotAfter: signed.At(now.Add(time.Hour))})}
	}
	floor := fleet.Document{Kind: signed.Floor, Envelope: mustSign(t, f.root, signed.Floor,
		fleet.Floor{Version: 1, Operator: testOperator, Purpose: fleet.PurposeLimits, CellID: "", MinSeq: 2})}
	limits := fleet.Document{Kind: signed.Limits, Envelope: "limits-envelope"}
	settings := fleet.Document{Kind: signed.Settings, Envelope: "settings-envelope"}

	type call struct {
		operator, cell, kind, envelope string
		keys                           []string
	}
	var mu sync.Mutex
	var calls []call
	var refuse error
	apply := func(operator, cellID, kind, envelope string, keys []ed25519.PublicKey) error {
		mu.Lock()
		defer mu.Unlock()
		c := call{operator: operator, cell: cellID, kind: kind, envelope: envelope}
		for _, k := range keys {
			c.keys = append(c.keys, encodeKey(k))
		}
		calls = append(calls, c)
		return refuse
	}
	policy.Store(&apply)
	t.Cleanup(func() { policy.Store(nil) })

	// No limits key yet: the document reaches no check and is not
	// acknowledged.
	f.answer = func(fleet.Report) (int, any) {
		return http.StatusOK, fleet.ReportReply{Documents: []fleet.Document{limits}}
	}
	dir := joinTest(t, f)
	serveTest(t, dir, testMachine(t, dir, time.Millisecond), 0)
	waitFor(t, "the missing key in the status file", func() bool {
		s, err := ReadStatus(dir)
		return err == nil && strings.Contains(s.Unapplied, "no usable limits key")
	})
	mu.Lock()
	if len(calls) != 0 {
		t.Fatalf("the policy check was called with no key in force: %+v", calls)
	}
	// The check refuses: still not acknowledged.
	refuse = errors.New("the limits are older than the ones in force")
	mu.Unlock()
	f.answerWith(func(fleet.Report) (int, any) {
		return http.StatusOK, fleet.ReportReply{Documents: []fleet.Document{
			limits, certify("", 1, revoked), certify("", 2, everyCell), floor, settings,
		}}
	})
	waitFor(t, "the check's refusal in the status file", func() bool {
		s, err := ReadStatus(dir)
		return err == nil && strings.Contains(s.Unapplied, "older than the ones in force")
	})
	for _, r := range f.seen() {
		if r.AckSeq != 0 {
			t.Fatalf("report %+v acknowledged a reply whose policy document was not applied", r)
		}
	}
	mu.Lock()
	refuse, calls = nil, nil
	mu.Unlock()
	waitReport(t, f, "an acknowledged reply", func(r fleet.Report) bool { return r.AckSeq > 0 })
	mu.Lock()
	defer mu.Unlock()
	want := []string{pub(everyCell)}
	for _, c := range calls[:2] {
		if c.operator != testOperator || c.cell != testCell || !slices.Equal(c.keys, want) {
			t.Errorf("policy check called with %+v; want this operator and cell, and the one key at or above the floor", c)
		}
	}
	if calls[0].kind != "settings" || calls[0].envelope != "settings-envelope" || calls[1].kind != "limits" || calls[1].envelope != "limits-envelope" {
		t.Errorf("policy check calls = %+v", calls[:2])
	}
}

// A limits key or floor names no cell, one of any other purpose names the
// worker's, and all are the worker's operator's: anything else is refused
// when a join returns it, when a reply carries it and when it is read back
// from disk.
func TestKeyCertificatesAndFloorsOutOfScopeAreRefused(t *testing.T) {
	now := time.Now()
	certificate := func(f *fakeFleet, purpose, operator, cell string) string {
		return mustSign(t, f.root, signed.KeyCertificate, fleet.KeyCertificate{Version: 1, Operator: operator, Purpose: purpose, CellID: cell, Seq: 5,
			PublicKey: pub(testKey(11)), IssuedAt: signed.At(now.Add(-time.Minute)), NotAfter: signed.At(now.Add(time.Hour))})
	}
	for name, c := range map[string]struct {
		purpose, operator, cell string
		ok                      bool
	}{
		"limits, no cell":                   {fleet.PurposeLimits, testOperator, "", true},
		"limits, this cell":                 {fleet.PurposeLimits, testOperator, testCell, false},
		"limits, another operator":          {fleet.PurposeLimits, "another-operator", "", false},
		"identity, this cell":               {fleet.PurposeIdentity, testOperator, testCell, true},
		"identity, no cell":                 {fleet.PurposeIdentity, testOperator, "", false},
		"identity, another cell":            {fleet.PurposeIdentity, testOperator, "cell-other", false},
		"placement, no cell":                {fleet.PurposePlacement, testOperator, "", false},
		"placement, another cell":           {fleet.PurposePlacement, testOperator, "cell-other", false},
		"placement, another operator":       {fleet.PurposePlacement, "another-operator", testCell, false},
		"a purpose this machine cannot use": {"audit", testOperator, testCell, false},
	} {
		t.Run(name, func(t *testing.T) {
			// At the join.
			f := newFakeFleet(t)
			token := certificate(f, c.purpose, c.operator, c.cell)
			f.joinReply = func(r *fleet.JoinReply) { r.KeyCertificates = append(r.KeyCertificates, token) }
			dir := t.TempDir()
			_, err := Join(context.Background(), dir, f.endpoint(), Credential{Token: "token"}, now)
			if c.ok != (err == nil) {
				t.Fatalf("join = %v", err)
			}
			if _, readErr := ReadJoined(dir); !c.ok && !errors.Is(readErr, ErrNotJoined) {
				t.Fatalf("a refused join left state behind: %v", readErr)
			}

			// In a reply, and a floor of the same scope with it.
			f = newFakeFleet(t)
			token = certificate(f, c.purpose, c.operator, c.cell)
			floor := mustSign(t, f.root, signed.Floor, fleet.Floor{Version: 1, Operator: c.operator, Purpose: c.purpose, CellID: c.cell, MinSeq: 2})
			dir = joinTest(t, f)
			joined, err := ReadJoined(dir)
			if err != nil {
				t.Fatal(err)
			}
			if err = joined.addKeyCertificate(token); c.ok != (err == nil) {
				t.Errorf("the certificate in a reply = %v", err)
			}
			if err = joined.addFloor(floor); c.ok != (err == nil) {
				t.Errorf("the floor in a reply = %v", err)
			}

			// Read back from disk.
			joined, _ = ReadJoined(dir)
			joined.KeyCertificates = append(joined.KeyCertificates, token)
			if err = joined.save(dir); err != nil {
				t.Fatal(err)
			}
			if _, err = ReadJoined(dir); c.ok != (err == nil) {
				t.Errorf("state that holds the certificate = %v", err)
			}
		})
	}
}

func TestStoredStateWithAFloorOfAnUnknownPurposeIsRefused(t *testing.T) {
	f := newFakeFleet(t)
	dir := joinTest(t, f)
	joined, err := ReadJoined(dir)
	if err != nil {
		t.Fatal(err)
	}
	joined.Floors = map[string]uint64{"limits/every-cell": 2}
	if err = joined.save(dir); err != nil {
		t.Fatal(err)
	}
	if _, err = ReadJoined(dir); err == nil || !strings.Contains(err.Error(), "floor for purpose") {
		t.Fatalf("ReadJoined = %v", err)
	}
}

func TestAssignmentsLimitsAndRemovalsAreAppliedInOrderAndAgainAfterARestart(t *testing.T) {
	shortIntervals(t)
	f := newFakeFleet(t)
	limitsKey := testKey(12)
	now := time.Now()
	certificate := fleet.Document{Kind: signed.KeyCertificate, Envelope: mustSign(t, f.root, signed.KeyCertificate, fleet.KeyCertificate{Version: 1, Operator: testOperator,
		Purpose: fleet.PurposeLimits, CellID: "", Seq: 1, PublicKey: pub(limitsKey), IssuedAt: signed.At(now.Add(-time.Hour)), NotAfter: signed.At(now.Add(time.Hour))})}
	remove := f.removeTeamOrder(nil)
	// The reply lists them in another order than the one they are applied in.
	f.answer = func(fleet.Report) (int, any) {
		return http.StatusOK, fleet.ReportReply{
			Orders: []string{remove},
			Documents: []fleet.Document{
				{Kind: signed.Limits, Envelope: "limits-envelope"},
				{Kind: signed.ServeOrder, Envelope: "serve-order-envelope"},
				{Kind: signed.Settings, Envelope: "settings-envelope"},
				certificate,
			},
		}
	}
	dir := joinTest(t, f)

	var mu sync.Mutex
	var calls []string
	var cleanup error
	check := func(name string, purposeKey ed25519.PrivateKey, fail *error) Check {
		return func(_ context.Context, operator, cellID, kind, envelope string, keys []ed25519.PublicKey, _ time.Time) error {
			mu.Lock()
			defer mu.Unlock()
			if operator != testOperator || cellID != testCell || len(keys) != 1 || encodeKey(keys[0]) != pub(purposeKey) {
				t.Errorf("%s: called for operator %q, cell %q with %d keys; want this worker's and the one key of its purpose", name, operator, cellID, len(keys))
			}
			calls = append(calls, name+" "+kind+" "+envelope)
			if fail != nil {
				return *fail
			}
			return nil
		}
	}
	serve := func(opts Options, until func() bool) {
		t.Helper()
		opts.Machine, opts.Released = testMachine(t, dir, time.Millisecond), func() error { return nil }
		opts.VMs = func(context.Context) (int, error) { return 0, nil }
		opts.Capacity = func() (int, uint64, uint64) { return 1, 1, 1 }
		ctx, cancel := context.WithCancel(context.Background())
		done := make(chan error, 1)
		go func() { done <- Serve(ctx, dir, opts) }()
		waitFor(t, "the worker to get that far", until)
		cancel()
		if err := <-done; err != nil {
			t.Fatal(err)
		}
	}
	acked := func() bool {
		j, err := ReadJoined(dir)
		return err == nil && j.AckSeq > 0
	}
	statusHas := func(text string) func() bool {
		return func() bool {
			s, err := ReadStatus(dir)
			return err == nil && strings.Contains(s.Unapplied, text)
		}
	}
	want := []string{
		"policy settings settings-envelope",
		"assignment serve-order serve-order-envelope",
		"policy limits limits-envelope",
		"remove machine-order " + remove,
	}

	// Nothing takes assignments: the reply is not applied.
	serve(Options{ApplyPolicy: check("policy", limitsKey, nil), RemoveTeam: check("remove", f.placement, nil)}, statusHas(`kind "serve-order", which this machine does not read`))
	if acked() {
		t.Fatal("a reply with a serve order nothing took was acknowledged")
	}
	mu.Lock()
	if slices.Contains(calls, want[3]) {
		t.Fatalf("the team was removed in a reply whose serve order was not applied: %q", calls)
	}
	mu.Unlock()

	// The removal cannot finish yet: every document before it is applied,
	// in order, and the reply stays unacknowledged.
	cleanup = errors.New("the team's VMs are not gone yet")
	mu.Lock()
	calls = nil
	mu.Unlock()
	all := Options{ApplyPolicy: check("policy", limitsKey, nil), ApplyAssignment: check("assignment", f.identity, nil), RemoveTeam: check("remove", f.placement, &cleanup)}
	serve(all, statusHas("the team's VMs are not gone yet"))
	mu.Lock()
	if len(calls) < 4 || !slices.Equal(calls[:4], want) {
		t.Fatalf("applied %q, want %q", calls, want)
	}
	mu.Unlock()
	if acked() {
		t.Fatal("a reply whose removal failed was acknowledged")
	}

	// After a restart the same reply is applied again, whole, and then
	// acknowledged.
	mu.Lock()
	cleanup, calls = nil, nil
	mu.Unlock()
	serve(all, acked)
	mu.Lock()
	defer mu.Unlock()
	if len(calls) < 4 || !slices.Equal(calls[:4], want) {
		t.Fatalf("after the restart applied %q, want %q", calls, want)
	}
}

// An order id names one signed order, whatever the order asks for, and
// keeps doing so across a restart: the same order again is taken as it
// was, and another one under its id does nothing and is not acknowledged.
func TestAnOrderIDNamesOneSignedOrder(t *testing.T) {
	f := newFakeFleet(t)
	dir := joinTest(t, f)
	var removed []string
	restart := func() *worker {
		t.Helper()
		joined, err := ReadJoined(dir)
		if err != nil {
			t.Fatal(err)
		}
		key, err := loadKey(dir)
		if err != nil {
			t.Fatal(err)
		}
		return &worker{dataDir: dir, joined: joined, key: key, opts: Options{
			RemoveTeam: func(_ context.Context, _, _, _, envelope string, _ []ed25519.PublicKey, _ time.Time) error {
				removed = append(removed, envelope)
				return nil
			},
		}}
	}
	take := func(w *worker, order string) error {
		t.Helper()
		_, err := w.apply(context.Background(), fleet.ReportReply{Orders: []string{order}}, time.Now())
		return err
	}
	refused := func(what string, err error) {
		t.Helper()
		if err == nil || !strings.Contains(err.Error(), "came before as another signed order") {
			t.Fatalf("%s = %v, want it refused as another order under a known id", what, err)
		}
	}
	deadline := func(d time.Duration) func(*fleet.MachineOrder) {
		return func(o *fleet.MachineOrder) { o.Deadline = signed.At(time.Now().Add(d)) }
	}
	remove := f.removeTeamOrder(func(o *fleet.RemoveTeamOrder) { o.OrderID = "order-1" })
	otherRemove := f.removeTeamOrder(func(o *fleet.RemoveTeamOrder) { o.OrderID, o.TeamID = "order-1", "tzyxwvutsrqpo" })
	drain := f.drainOrder(f.placement, "order-2", deadline(4*time.Hour))
	otherDrain := f.drainOrder(f.placement, "order-2", deadline(time.Hour))

	w := restart()
	if err := take(w, remove); err != nil {
		t.Fatal(err)
	}
	if err := take(w, remove); err != nil {
		t.Fatalf("the same removal again = %v", err)
	}
	refused("another removal under the id", take(w, otherRemove))
	refused("a drain under a removal's id", take(w, f.drainOrder(f.placement, "order-1", nil)))
	if mark, err := ReadDrain(dir); err != nil || mark != nil {
		t.Fatalf("a refused drain order left the mark %+v, %v", mark, err)
	}

	if err := take(w, drain); err != nil {
		t.Fatal(err)
	}
	refused("another drain under the id", take(w, otherDrain))
	refused("a removal under a drain's id", take(w, f.removeTeamOrder(func(o *fleet.RemoveTeamOrder) { o.OrderID = "order-2" })))

	w = restart()
	refused("another removal under the id, after a restart", take(w, otherRemove))
	refused("another drain under the id, after a restart", take(w, otherDrain))
	// The mark is gone, as after a crash, and the id is still the first
	// order's.
	if err := os.Remove(drainPath(dir)); err != nil {
		t.Fatal(err)
	}
	refused("another drain under the id, with no mark", take(w, otherDrain))
	if mark, err := ReadDrain(dir); err != nil || mark != nil {
		t.Fatalf("a refused drain order left the mark %+v, %v", mark, err)
	}
	if err := take(w, drain); err != nil {
		t.Fatalf("the same drain order after a restart = %v", err)
	}
	if err := take(w, remove); err != nil {
		t.Fatalf("the same removal after a restart = %v", err)
	}
	mark, err := ReadDrain(dir)
	if err != nil || mark == nil || mark.OrderID != "order-2" || time.Until(mark.Deadline) < 3*time.Hour {
		t.Fatalf("drain mark = %+v, %v; want the first order's", mark, err)
	}
	if want := []string{remove, remove, remove}; !slices.Equal(removed, want) {
		t.Fatalf("removals handed on: %d, want the first order three times and no other", len(removed))
	}
}

// The id is on disk before the order is handed on, so an order that came
// before a crash is still the only one its id names.
func TestAnOrderIDIsRecordedBeforeTheOrderIsHandedOn(t *testing.T) {
	f := newFakeFleet(t)
	dir := joinTest(t, f)
	joined, err := ReadJoined(dir)
	if err != nil {
		t.Fatal(err)
	}
	key, err := loadKey(dir)
	if err != nil {
		t.Fatal(err)
	}
	remove := f.removeTeamOrder(nil)
	var onDisk string
	w := &worker{dataDir: dir, joined: joined, key: key, opts: Options{
		RemoveTeam: func(context.Context, string, string, string, string, []ed25519.PublicKey, time.Time) error {
			stored, readErr := ReadJoined(dir)
			if readErr != nil {
				return readErr
			}
			onDisk = stored.Orders["remove-1"]
			return errors.New("the machine stopped here")
		},
	}}
	if _, err = w.apply(context.Background(), fleet.ReportReply{Orders: []string{remove}}, time.Now()); err == nil {
		t.Fatal("apply passed a removal that failed")
	}
	sum := sha256.Sum256([]byte(remove))
	if onDisk != hex.EncodeToString(sum[:]) {
		t.Fatalf("on disk when the order was handed on: %q, want the SHA-256 of the signed order", onDisk)
	}
}

func TestOneProcessServesAMachine(t *testing.T) {
	f := newFakeFleet(t)
	dir := joinTest(t, f)
	serveTest(t, dir, testMachine(t, dir, time.Millisecond), 0)
	waitReport(t, f, "a report", func(fleet.Report) bool { return true })
	err := Serve(context.Background(), dir, Options{})
	if err == nil || !strings.Contains(err.Error(), "another process serves this machine") {
		t.Fatalf("a second Serve = %v", err)
	}
}

func TestStatusCensusRetry(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		dir := t.TempDir()
		released := false
		w := worker{dataDir: dir, joined: &Joined{Settings: fleet.Settings{Profile: "own", BuildSHA256: testBuild}}, opts: Options{
			Machine:  testMachine(t, dir, time.Millisecond),
			Released: func() error { released = true; return nil },
			VMs: func(ctx context.Context) (int, error) {
				if _, ok := ctx.Deadline(); !ok {
					t.Fatal("missing census deadline")
				}
				<-ctx.Done()
				return 0, nil
			},
		}}
		start := time.Now()
		if s := w.assess(t.Context()); s.State != fleet.StateRefused || time.Since(start) != reportInterval {
			t.Fatalf("assessment after %s = %+v", time.Since(start), s)
		}
		if _, err := StartDrain(dir, Drain{Since: time.Now().UTC()}); err != nil {
			t.Fatal(err)
		}
		ctx, cancel := context.WithTimeout(t.Context(), time.Second)
		defer cancel()
		start = time.Now()
		if s := w.assess(ctx); s.State != fleet.StateDraining || released || time.Since(start) != time.Second {
			t.Fatalf("drain after %s = %+v, released %t", time.Since(start), s, released)
		}
		parent, stop := context.WithCancel(t.Context())
		stop()
		if s := w.assess(parent); s.State != fleet.StateDraining || released || len(s.Failures) != 1 || !strings.Contains(s.Failures[0].Detail, context.Canceled.Error()) {
			t.Fatalf("canceled drain = %+v, released %t", s, released)
		}
		w.opts.VMs = func(context.Context) (int, error) { return 0, nil }
		if s := w.assess(t.Context()); s.State != fleet.StateDrained || !released {
			t.Fatalf("retry = %+v, released %t", s, released)
		}
	})
}
