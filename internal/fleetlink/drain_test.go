package fleetlink

import (
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/hostprobe"

	fleet "github.com/3xDevOps/cloudfield/wire/fleet/v1"
	"github.com/3xDevOps/cloudfield/wire/signed"
)

// A drain started or ended on the machine waits for whoever is changing
// the mark, and then acts on the mark as that left it: an order that took
// the drain over meanwhile is neither overwritten nor removed.
func TestLocalDrainChangesWaitForTheMarksLock(t *testing.T) {
	ordered := Drain{Since: time.Now().UTC().Truncate(time.Second), OrderID: "order-1", Deadline: time.Now().Add(time.Hour).UTC().Truncate(time.Second)}
	for name, c := range map[string]struct {
		before *Drain
		change func(dir string) error
	}{
		"cancel": {&Drain{Since: time.Now().UTC()}, func(dir string) error {
			_, err := StopDrain(dir)
			return err
		}},
		"start": {nil, func(dir string) error {
			mark, err := StartDrain(dir, Drain{Since: time.Now().UTC()})
			if err == nil && mark.OrderID != "order-1" {
				return errors.New("StartDrain did not return the order's mark")
			}
			return err
		}},
	} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			if c.before != nil {
				if _, err := StartDrain(dir, *c.before); err != nil {
					t.Fatal(err)
				}
			}
			unlock, err := lockDrain(dir)
			if err != nil {
				t.Fatal(err)
			}
			done := make(chan error, 1)
			go func() { done <- c.change(dir) }()
			select {
			case err = <-done:
				t.Fatalf("the change did not wait for the lock: %v", err)
			case <-time.After(100 * time.Millisecond):
			}
			// What an order does under the lock.
			if err = writeJSON(drainPath(dir), ordered); err != nil {
				t.Fatal(err)
			}
			unlock()
			err = <-done
			if name == "cancel" && !errors.Is(err, ErrOrderedDrain) {
				t.Fatalf("cancel after the order took over = %v", err)
			}
			if name == "start" && err != nil {
				t.Fatal(err)
			}
			if mark, readErr := ReadDrain(dir); readErr != nil || mark == nil || mark.OrderID != "order-1" || !mark.Deadline.Equal(ordered.Deadline) {
				t.Fatalf("mark = %+v, %v; want the order's, with its deadline", mark, readErr)
			}
		})
	}
}

// An order takes over a drain started on the machine, cannot be cancelled
// there, and is taken again after its dates without losing its deadline.
func TestAnOrderedDrainOutlivesACancelAndItsOwnDates(t *testing.T) {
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
	w := &worker{dataDir: dir, joined: joined, key: key}
	local, err := StartDrain(dir, Drain{Since: time.Now().Add(-time.Hour).UTC().Truncate(time.Second)})
	if err != nil {
		t.Fatal(err)
	}
	order := f.drainOrder(f.placement, "order-1", nil)
	take := func(now time.Time) error {
		_, applyErr := w.apply(context.Background(), fleet.ReportReply{Orders: []string{order}}, now)
		return applyErr
	}
	if err = take(time.Now()); err != nil {
		t.Fatal(err)
	}
	if _, err = StopDrain(dir); !errors.Is(err, ErrOrderedDrain) {
		t.Fatalf("cancel after the takeover = %v", err)
	}
	if err = take(time.Now().Add(2 * time.Hour)); err != nil {
		t.Fatalf("the order again after its dates = %v", err)
	}
	mark, err := ReadDrain(dir)
	if err != nil || mark == nil || mark.OrderID != "order-1" || mark.Deadline.IsZero() || !mark.Since.Equal(local.Since) {
		t.Fatalf("mark = %+v, %v; want the order's id and deadline and the local start", mark, err)
	}
}

func TestAStartIsCountedUntilItEndsAndRefusedOnceDraining(t *testing.T) {
	dir := t.TempDir()
	leave, err := Admit(dir, "run-a")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = StartDrain(dir, Drain{Since: time.Now().UTC()}); err != nil {
		t.Fatal(err)
	}
	if runs, listErr := Starting(dir); listErr != nil || !slices.Equal(runs, []string{"run-a"}) {
		t.Fatalf("starting after the drain began = %q, %v; want the start let through before it", runs, listErr)
	}
	if _, err = Admit(dir, "run-b"); err == nil || !strings.Contains(err.Error(), "takes no new session VM") {
		t.Fatalf("a start on a draining machine = %v", err)
	}
	leave()
	if runs, listErr := Starting(dir); listErr != nil || len(runs) != 0 {
		t.Fatalf("starting after the start ended = %q, %v", runs, listErr)
	}
	// A start a stopped process left is forgotten when the next one begins.
	if _, err = StopDrain(dir); err != nil {
		t.Fatal(err)
	}
	if _, err = Admit(dir, "run-c"); err != nil {
		t.Fatal(err)
	}
	if err = ClearStarting(dir); err != nil {
		t.Fatal(err)
	}
	if runs, listErr := Starting(dir); listErr != nil || len(runs) != 0 {
		t.Fatalf("starting after ClearStarting = %q, %v", runs, listErr)
	}
}

// A report says what is true when it is signed: a drain that began or
// ended while the worker waited is in the next report, not the one after.
func TestTheStateIsReadAgainBeforeEachReport(t *testing.T) {
	shortIntervals(t)
	f := newFakeFleet(t)
	dir := joinTest(t, f)
	var began, ended atomic.Bool
	lastReported := func() (int, string) {
		seen := f.seen()
		if len(seen) == 0 {
			return 0, ""
		}
		return len(seen), seen[len(seen)-1].State
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		done <- Serve(ctx, dir, Options{
			Machine: testMachine(t, dir, time.Millisecond), Released: func() error { return nil },
			Capacity: func() (int, uint64, uint64) { return 1, 1, 1 },
			// The count follows the read of the drain mark, so a change made
			// here is one the state just read does not have: the worker
			// then waits, as it does when nothing changed.
			VMs: func(context.Context) (int, error) {
				n, state := lastReported()
				switch {
				case n == 2 && state == fleet.StateReady && began.CompareAndSwap(false, true):
					if _, err := StartDrain(dir, Drain{Since: time.Now().UTC()}); err != nil {
						t.Error(err)
					}
				case n == 3 && state == fleet.StateDrained && ended.CompareAndSwap(false, true):
					if _, err := StopDrain(dir); err != nil {
						t.Error(err)
					}
				}
				return 0, nil
			},
		})
	}()
	waitFor(t, "four reports", func() bool { return len(f.seen()) >= 4 })
	cancel()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	var states []string
	for _, r := range f.seen()[:4] {
		states = append(states, r.State)
	}
	if want := []string{fleet.StateTesting, fleet.StateReady, fleet.StateDrained, fleet.StateReady}; !slices.Equal(states, want) {
		t.Fatalf("reported %q, want %q", states, want)
	}
}

// A check that takes time ends after the machine has drained: the report
// that follows is signed on what the drain is then, not on the check.
func TestADrainThatEndsDuringASlowCheckIsInTheNextReport(t *testing.T) {
	shortIntervals(t)
	every := rttInterval
	rttInterval = 0
	t.Cleanup(func() { rttInterval = every })
	f := newFakeFleet(t)
	dir := joinTest(t, f)
	var dials, releaseChecks atomic.Int32
	blocked, release := make(chan struct{}), make(chan struct{})
	m := testMachine(t, dir, time.Millisecond)
	m.Dial = func(context.Context, string) (time.Duration, error) {
		// One round of dials follows the testing report and one the ready
		// report; the third is the check made after the wait.
		if dials.Add(1) == 2*rttSamples+1 {
			close(blocked)
			<-release
		}
		return time.Millisecond, nil
	}
	released := func() error {
		releaseChecks.Add(1)
		return nil
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		done <- Serve(ctx, dir, Options{
			Machine: m, Released: released,
			VMs:      func(context.Context) (int, error) { return 0, nil },
			Capacity: func() (int, uint64, uint64) { return 1, 1, 1 },
		})
	}()
	var once sync.Once
	unblock := func() { once.Do(func() { close(release) }) }
	t.Cleanup(func() {
		unblock()
		cancel()
		if err := <-done; err != nil {
			t.Errorf("Serve: %v", err)
		}
	})
	select {
	case <-blocked:
	case <-time.After(10 * time.Second):
		t.Fatal("timed out waiting for the check after the wait")
	}
	before := f.seen()
	if len(before) != 2 || before[1].State != fleet.StateReady {
		t.Fatalf("%d reports before the check after the wait, want testing and ready", len(before))
	}
	if _, err := StartDrain(dir, Drain{Since: time.Now().UTC()}); err != nil {
		t.Fatal(err)
	}
	unblock()
	waitFor(t, "the report after the check", func() bool { return len(f.seen()) > len(before) })
	next := f.seen()[len(before)]
	if next.State != fleet.StateDrained || next.VMs != 0 || releaseChecks.Load() == 0 {
		t.Fatalf("the report after the check: state %s, %d VMs, %d release checks; want drained, no VM and a release check that passed", next.State, next.VMs, releaseChecks.Load())
	}
}

// A reply this machine could not apply is not the service refusing the
// report: the status says the report was taken and why the reply was not.
func TestAnUnappliedReplyIsNotAReportTheServiceRefused(t *testing.T) {
	f := newFakeFleet(t)
	f.answer = func(fleet.Report) (int, any) {
		return http.StatusOK, fleet.ReportReply{Orders: []string{"not-an-order"}}
	}
	dir := joinTest(t, f)
	serveTest(t, dir, testMachine(t, dir, time.Millisecond), 0)
	var s Status
	waitFor(t, "the unapplied reply in the status file", func() bool {
		var err error
		s, err = ReadStatus(dir)
		return err == nil && s.Unapplied != ""
	})
	if !s.Accepted || s.Error != "" || !strings.Contains(s.Unapplied, "machine-order") {
		t.Fatalf("status = %+v; want the report taken, no error from the service and the order's own error", s)
	}
}

func TestStaleLimitsThatDoNotFitAreMarked(t *testing.T) {
	shortIntervals(t)
	for name, c := range map[string]struct {
		teams    []string
		overflow bool
		none     bool
	}{
		"all fit":       {[]string{"tabcdefghijkl"}, false, false},
		"some fit":      {manyTeams(2000), true, false},
		"not one fits":  {[]string{strings.Repeat("t", 9000)}, true, true},
		"none to begin": {nil, false, true},
	} {
		t.Run(name, func(t *testing.T) {
			f := newFakeFleet(t)
			dir := joinTest(t, f)
			ctx, cancel := context.WithCancel(context.Background())
			done := make(chan error, 1)
			go func() {
				done <- Serve(ctx, dir, Options{
					Machine: testMachine(t, dir, time.Millisecond), Released: func() error { return nil },
					VMs:         func(context.Context) (int, error) { return 0, nil },
					Capacity:    func() (int, uint64, uint64) { return 1, 1, 1 },
					StaleLimits: func(time.Time) []string { return c.teams },
				})
			}()
			report := waitReport(t, f, "a report", func(fleet.Report) bool { return true })
			cancel()
			if err := <-done; err != nil {
				t.Fatal(err)
			}
			n := len(report.StaleLimits)
			if report.StaleLimitsOverflow != c.overflow || c.none != (n == 0) || !slices.Equal(report.StaleLimits, c.teams[:n]) {
				t.Fatalf("the report names %d of %d teams, overflow %v; want overflow %v", n, len(c.teams), report.StaleLimitsOverflow, c.overflow)
			}
		})
	}
}

func manyTeams(n int) []string {
	teams := make([]string, n)
	for i := range teams {
		teams[i] = fmt.Sprintf("t%012d", i)
	}
	return teams
}

func TestARoundTripIsRoundedUpToTheMicrosecond(t *testing.T) {
	dir := t.TempDir()
	settings := fleet.Settings{Targets: []string{"controller.test:2222"}}
	for took, want := range map[time.Duration]struct {
		micros int64
		detail string
	}{
		3 * time.Millisecond:                 {3000, ""},
		2999001 * time.Nanosecond:            {3000, ""},
		3000500 * time.Nanosecond:            {3001, "the round trip to controller.test:2222 is 3.001 ms, over the limit of 3 ms"},
		3*time.Millisecond + time.Nanosecond: {3001, "the round trip to controller.test:2222 is 3.001 ms, over the limit of 3 ms"},
		11 * time.Millisecond:                {11000, "the round trip to controller.test:2222 is 11 ms, over the limit of 3 ms"},
	} {
		rtt, failure := testMachine(t, dir, took).RoundTrip(context.Background(), settings)
		detail := ""
		if failure != nil {
			detail = failure.Detail
		}
		if rtt.Microseconds() != want.micros || rtt%time.Microsecond != 0 || detail != want.detail {
			t.Errorf("%s: measured %s, %q; want %d µs, %q", took, rtt, detail, want.micros, want.detail)
		}
	}
}

// The disk that must be encrypted is the one the session VMs are on,
// which may be another than the data directory's.
func TestTheVMStoreIsTheDiskThatIsChecked(t *testing.T) {
	encrypted, plain := "253:0", "8:2"
	for name, c := range map[string]struct {
		store        bool
		data, vm     string
		pass         bool
		checkedStore bool
	}{
		"an encrypted data directory with a plain VM store": {true, encrypted, plain, false, true},
		"a plain data directory with an encrypted VM store": {true, plain, encrypted, true, true},
		"no VM store yet, encrypted data directory":         {false, encrypted, "", true, false},
		"no VM store yet, plain data directory":             {false, plain, "", false, false},
	} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			store := dir + "/vm"
			if c.store {
				if err := os.Mkdir(store, 0o700); err != nil {
					t.Fatal(err)
				}
			}
			root := t.TempDir()
			for _, p := range []string{"sys/dev/block/253:0/dm", "sys/dev/block/8:2"} {
				if err := os.MkdirAll(root+"/"+p, 0o755); err != nil {
					t.Fatal(err)
				}
			}
			if err := os.WriteFile(root+"/sys/dev/block/253:0/dm/uuid", []byte("CRYPT-LUKS2-0123456789abcdef-data\n"), 0o644); err != nil {
				t.Fatal(err)
			}
			m := Machine{DataDir: dir, Host: hostprobe.Host{Root: root, Device: func(path string) (string, error) {
				switch path {
				case dir:
					return c.data, nil
				case store:
					return c.vm, nil
				}
				return "", errors.New("not a directory this test knows: " + path)
			}}}
			if got := VMStore(dir); c.checkedStore != (got == store) || (!c.checkedStore && got != dir) {
				t.Fatalf("VMStore = %s", got)
			}
			for _, finding := range m.Probe(fleet.Settings{Profile: "shared"}) {
				if finding.Check != hostprobe.DiskEncryption {
					continue
				}
				if finding.Pass != c.pass || !strings.Contains(finding.Detail, VMStore(dir)+" is on block device") {
					t.Fatalf("disk encryption = %+v, want pass %v for %s", finding, c.pass, VMStore(dir))
				}
				return
			}
			t.Fatal("no disk encryption finding")
		})
	}
}

// The digest is of the bytes this process runs, also once another build
// is at the path it was started from.
func TestBinarySHA256IsOfTheRunningBinary(t *testing.T) {
	if path := os.Getenv("FLEETLINK_TEST_OWN_BINARY"); path != "" {
		before, err := BinarySHA256()
		if err != nil {
			t.Fatal(err)
		}
		if onDisk := fileSHA256(t, path); onDisk != before {
			t.Fatalf("digest %s, and the binary this process was started from has %s", before, onDisk)
		}
		if err = os.WriteFile(path+".next", []byte("another build"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err = os.Rename(path+".next", path); err != nil {
			t.Fatal(err)
		}
		other := fileSHA256(t, path)
		after, err := BinarySHA256()
		if err != nil || after != before || after == other {
			t.Fatalf("after another build took the path: digest %s, %v; want %s still, not the new file's %s", after, err, before, other)
		}
		m := testMachine(t, t.TempDir(), time.Millisecond)
		m.Build = BinarySHA256
		refusedBuild := func(want string) bool {
			_, failures := m.Local(fleet.Settings{Profile: "own", BuildSHA256: want})
			return slices.ContainsFunc(failures, func(f Failure) bool { return f.Code == fleet.ReasonBuild })
		}
		if !refusedBuild(other) {
			t.Fatal("a machine that still runs the old build passed settings that name the build now at its path")
		}
		if refusedBuild(before) {
			t.Fatal("a machine was refused the build it runs")
		}
		return
	}
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(self)
	if err != nil {
		t.Fatal(err)
	}
	path := t.TempDir() + "/worker"
	if err = os.WriteFile(path, raw, 0o755); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(path, "-test.run=^TestBinarySHA256IsOfTheRunningBinary$", "-test.v")
	cmd.Env = append(os.Environ(), "FLEETLINK_TEST_OWN_BINARY="+path)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
}

func fileSHA256(t *testing.T, path string) string {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

// The service may issue a key's certificate again with later dates: the
// worker then holds that key once, under the certificate that lasts longer.
func TestAKeyCertificateIssuedAgainIsHeldOnce(t *testing.T) {
	f := newFakeFleet(t)
	dir := joinTest(t, f)
	joined, err := ReadJoined(dir)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	certificate := func(seq uint64, key ed25519.PrivateKey, lasts time.Duration) string {
		return mustSign(t, f.root, signed.KeyCertificate, fleet.KeyCertificate{Version: 1, Operator: testOperator, Purpose: fleet.PurposeLimits, Seq: seq,
			PublicKey: pub(key), IssuedAt: signed.At(now.Add(-time.Minute)), NotAfter: signed.At(now.Add(lasts))})
	}
	first, other := testKey(11), testKey(12)
	for _, token := range []string{certificate(1, first, time.Hour), certificate(1, first, 3*time.Hour), certificate(1, first, 2*time.Hour), certificate(2, other, time.Hour)} {
		if err = joined.addKeyCertificate(token); err != nil {
			t.Fatal(err)
		}
	}
	keys := joined.keys(fleet.PurposeLimits, now)
	if len(keys) != 2 || keys[0].PublicKey != pub(first) || keys[1].PublicKey != pub(other) || !keys[0].NotAfter.Equal(now.Add(3*time.Hour).Truncate(time.Second)) {
		t.Fatalf("limits keys held: %+v; want each key once, the first under the certificate that lasts 3 hours", keys)
	}
}
