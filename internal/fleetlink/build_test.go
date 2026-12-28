package fleetlink

import (
	"context"
	"errors"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	fleet "github.com/cloudfield-ai/cloudfield/wire/fleet/v1"
)

// The digest a report carries is read when the report is made. When that
// read fails, or gives another build than the fleet's, the report does not
// say ready: it is refused for its build, with what was read.
func TestAReadyReportCarriesTheBuildThatPassed(t *testing.T) {
	other := strings.Repeat("2", 64)
	for name, c := range map[string]struct {
		late   func() (string, error)
		detail string
	}{
		"the binary cannot be read": {func() (string, error) { return "", errors.New("the binary is gone") }, "cannot read this machine's binary: the binary is gone"},
		"another build":             {func() (string, error) { return other, nil }, "this machine runs the binary with SHA-256 " + other + " and must run " + testBuild},
	} {
		t.Run(name, func(t *testing.T) {
			f := newFakeFleet(t)
			dir := joinTest(t, f)
			var reads atomic.Int32
			m := testMachine(t, dir, time.Millisecond)
			// The read for the testing report fails, the self-test's read
			// that follows passes, and every read after that is c.late.
			m.Build = func() (string, error) {
				switch reads.Add(1) {
				case 1:
					return "", errors.New("not read yet")
				case 2:
					return testBuild, nil
				}
				return c.late()
			}
			serveTest(t, dir, m, 0)
			waitFor(t, "three reports", func() bool { return len(f.seen()) >= 3 })
			seen := f.seen()
			if seen[0].State != fleet.StateTesting {
				t.Fatalf("the first report is %s, want testing", seen[0].State)
			}
			for i, r := range seen[1:] {
				if r.State != fleet.StateRefused || r.Reason != fleet.ReasonBuild {
					t.Fatalf("report %d: state %s (%s) with build %q; want refused for its build", i+2, r.State, r.Reason, r.BuildSHA256)
				}
			}
			var s Status
			waitFor(t, "the refusal in the status file", func() bool {
				var err error
				s, err = ReadStatus(dir)
				return err == nil && s.State == fleet.StateRefused
			})
			if !s.Accepted || s.Reason != fleet.ReasonBuild || len(s.Failures) != 1 || s.Failures[0].Code != fleet.ReasonBuild || s.Failures[0].Detail != c.detail {
				t.Fatalf("status = %+v; want the report taken, refused for its build, with %q", s, c.detail)
			}
		})
	}
}

// A worker told to stop makes no further report, also while its state
// changes with every one and it never waits between two.
func TestAStopIsSeenWhileTheStateKeepsChanging(t *testing.T) {
	f := newFakeFleet(t)
	dir := joinTest(t, f)
	shortIntervals(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var reads atomic.Int32
	m := testMachine(t, dir, time.Millisecond)
	// Each report's own read fails and each self-test's passes, so the
	// state alternates. The third read is the second report's. The bound
	// lets a worker that does not stop come to rest.
	m.Build = func() (string, error) {
		n := reads.Add(1)
		if n == 3 {
			cancel()
		}
		if n%2 == 1 && n < 15 {
			return "", errors.New("not read")
		}
		return testBuild, nil
	}
	err := Serve(ctx, dir, Options{
		Machine:  m,
		VMs:      func(context.Context) (int, error) { return 0, nil },
		Released: func() error { return nil },
		Capacity: func() (int, uint64, uint64) { return 96, 768 << 30, 2 << 40 },
	})
	if err != nil {
		t.Fatalf("Serve: %v", err)
	}
	j, err := ReadJoined(dir)
	if err != nil {
		t.Fatal(err)
	}
	if j.Seq != 2 {
		t.Fatalf("the worker signed %d reports; want 2, the one it was making when told to stop being the last", j.Seq)
	}
}
