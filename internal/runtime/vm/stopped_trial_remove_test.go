//go:build inventorytrial

package vm

import (
	"context"
	"errors"
	"io"
	"io/fs"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/vmimage"
)

// newDownTrial is newStoppedTrial after its helper powered off: the VM is
// down, with the clean bit the power-off recorded.
func newDownTrial(t *testing.T) *stoppedTrial {
	t.Helper()
	s := newStoppedTrial(t, true)
	if err := s.h.engine.powerOffExited(t.Context(), s.key); err != nil {
		t.Fatal(err)
	}
	if s.up() {
		t.Fatal("the helper lingers after its power-off")
	}
	return s
}

// whole fails the test unless the VM still has its folder and both disks.
func (s *stoppedTrial) whole(t *testing.T) {
	t.Helper()
	for _, path := range []string{s.h.engine.dir(s.key), s.state, s.checkout} {
		if _, err := os.Lstat(path); err != nil {
			t.Errorf("the refused removal did not keep %s: %v", path, err)
		}
	}
}

// gone fails the test unless the VM's folder and record are removed and both
// disks, which are not the VM engine's to remove, are kept.
func (s *stoppedTrial) gone(t *testing.T) {
	t.Helper()
	for _, path := range []string{s.h.engine.dir(s.key), s.h.engine.recordPath(s.key)} {
		if _, err := os.Lstat(path); !errors.Is(err, fs.ErrNotExist) {
			t.Errorf("the removal left %s: %v", path, err)
		}
	}
	for _, path := range []string{s.state, s.checkout} {
		if _, err := os.Lstat(path); err != nil {
			t.Errorf("the VM's removal did not keep the disk %s: %v", path, err)
		}
	}
}

func TestRemoveStoppedTrialRemovesOnlyItsVMUnderTheLock(t *testing.T) {
	s := newDownTrial(t)
	other := teamA + "-run-stop"
	s.h.createStarted(other, scopedSpec(teamA, "run-stop"))
	otherWake := mustLoad(t, s.h.engine, other).WakeCount
	const content = "state at the stop"
	if err := os.WriteFile(s.state, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	destroyed := make(chan error, 1)
	waits := func(step string) {
		t.Helper()
		select {
		case err := <-destroyed:
			t.Fatalf("a destroy ran during the %s: %v", step, err)
		case <-time.After(200 * time.Millisecond):
		}
	}
	verifies, finishes := 0, 0
	err := s.host.RemoveStoppedTrial(t.Context(), s.key, s.state, s.checkout, s.wake, func(disk *os.File, wake uint64, clean bool) error {
		verifies++
		if disk == nil || disk.Name() != s.state || wake != s.wake || !clean {
			t.Fatalf("verified %v at wake %d, clean %t; want %s at wake %d, clean", disk, wake, clean, s.state, s.wake)
		}
		data, readErr := io.ReadAll(disk)
		if readErr != nil || string(data) != content {
			t.Fatalf("the state disk reads %q, %v", data, readErr)
		}
		if _, writeErr := disk.Write([]byte("x")); writeErr == nil {
			t.Fatal("the verification could write the state disk")
		}
		s.kept(t)
		s.whole(t)
		if _, freezeErr := s.host.Freeze(s.key); freezeErr == nil || !strings.Contains(freezeErr.Error(), "starting, stopping, saving or restoring") {
			t.Fatalf("a freeze during the verification = %v; want the VM's lock held", freezeErr)
		}
		go func() { destroyed <- s.host.Destroy(context.Background(), s.key) }()
		waits("verification")
		return nil
	}, func() error {
		finishes++
		if verifies != 1 {
			t.Fatalf("finish ran after %d verifications", verifies)
		}
		s.gone(t)
		waits("finish")
		return nil
	})
	if err != nil || verifies != 1 || finishes != 1 {
		t.Fatalf("removal = %v after %d verifications and %d finishes", err, verifies, finishes)
	}
	select {
	case err = <-destroyed:
		if err != nil {
			t.Errorf("the destroy that waited for the removal = %v", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the destroy that waited for the removal never got the VM's lock")
	}
	s.gone(t)
	if s.h.units.vmm(other) == nil {
		t.Error("the other team's VM of the same run was powered off")
	}
	if rec := mustLoad(t, s.h.engine, other); rec.Exited || rec.WakeCount != otherWake {
		t.Errorf("the other team's record: exited %t, wake %d; want it running at wake %d", rec.Exited, rec.WakeCount, otherWake)
	}
	if _, err = os.Lstat(s.h.engine.path(other, recordFile)); err != nil {
		t.Errorf("the other team's VM lost its folder: %v", err)
	}
}

func TestRemoveStoppedTrialRefuses(t *testing.T) {
	type call struct {
		ctx                  context.Context
		key, state, checkout string
		wake                 uint64
	}
	for name, c := range map[string]struct {
		// live leaves Main running and lingering its helper: neither is
		// powered off by the refusal.
		live, lingering bool
		arrange         func(*testing.T, *stoppedTrial, *call)
		is              error
	}{
		"another team's key": {arrange: func(_ *testing.T, _ *stoppedTrial, a *call) { a.key = teamA + "-run-stop" }, is: fs.ErrNotExist},
		"a key of no team":   {arrange: func(_ *testing.T, _ *stoppedTrial, a *call) { a.key = "run-stop" }},
		"no wake":            {arrange: func(_ *testing.T, _ *stoppedTrial, a *call) { a.wake = 0 }},
		"a later wake":       {arrange: func(_ *testing.T, _ *stoppedTrial, a *call) { a.wake++ }},
		"an earlier wake":    {arrange: func(t *testing.T, s *stoppedTrial, _ *call) { s.edit(t, func(rec *record) { rec.WakeCount++ }) }},
		"no wake on disk": {arrange: func(t *testing.T, s *stoppedTrial, a *call) {
			s.edit(t, func(rec *record) { rec.WakeCount = 0 })
			a.wake = 1
		}},
		"another state disk":    {arrange: func(_ *testing.T, _ *stoppedTrial, a *call) { a.state += ".other" }},
		"another checkout disk": {arrange: func(_ *testing.T, _ *stoppedTrial, a *call) { a.checkout += ".other" }},
		"the two disks swapped": {arrange: func(_ *testing.T, _ *stoppedTrial, a *call) { a.state, a.checkout = a.checkout, a.state }},
		"one path for both":     {arrange: func(_ *testing.T, _ *stoppedTrial, a *call) { a.checkout = a.state }},
		"two names of one file": {arrange: func(t *testing.T, s *stoppedTrial, _ *call) {
			if err := os.Remove(s.checkout); err != nil {
				t.Fatal(err)
			}
			if err := os.Link(s.state, s.checkout); err != nil {
				t.Fatal(err)
			}
		}},
		"a state disk that is a link": {arrange: func(t *testing.T, s *stoppedTrial, _ *call) {
			if err := os.Rename(s.state, s.state+".real"); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(s.state+".real", s.state); err != nil {
				t.Fatal(err)
			}
		}},
		"a second checkout disk": {arrange: func(t *testing.T, s *stoppedTrial, _ *call) {
			s.edit(t, func(rec *record) {
				rec.CheckoutDisks = append(rec.CheckoutDisks, checkoutDisk{Target: "/extra", Disk: vmimage.Disk{Path: s.checkout + ".extra"}})
			})
		}},
		"a main process that runs": {live: true, arrange: func(*testing.T, *stoppedTrial, *call) {}},
		"a helper that lingers":    {lingering: true, arrange: func(*testing.T, *stoppedTrial, *call) {}},
		"a unit that still holds its control group": {lingering: true, arrange: func(t *testing.T, s *stoppedTrial, _ *call) {
			s.h.units.lingers = true
			// Whether the power-off itself reports the control group is not
			// this test's: the removal must refuse what it left.
			_ = s.h.engine.powerOffExited(t.Context(), s.key)
			if _, err := os.Stat(s.h.engine.cgroup(s.key)); err != nil || s.up() {
				t.Fatalf("the unit is up %t with its control group %v; want it down and its group left", s.up(), err)
			}
		}},
		"a VM in a frozen slice": {arrange: func(t *testing.T, s *stoppedTrial, _ *call) {
			freezeSlice(t, s.h.units, "1", teamSlices(teamB)[2])
		}, is: ErrGroupFrozen},
		"a lost VM": {arrange: func(t *testing.T, s *stoppedTrial, _ *call) {
			s.edit(t, func(rec *record) { rec.Lost = true })
		}},
		"a VM that never booted": {arrange: func(t *testing.T, s *stoppedTrial, _ *call) {
			s.edit(t, func(rec *record) { rec.Booted = false })
		}},
		"a saved VM": {arrange: func(t *testing.T, s *stoppedTrial, _ *call) {
			s.edit(t, func(rec *record) { rec.Saved = true })
		}},
		"a paused session": {arrange: func(t *testing.T, s *stoppedTrial, _ *call) {
			s.edit(t, func(rec *record) { rec.Frozen = true })
		}},
		"a VM that boots": {arrange: func(_ *testing.T, s *stoppedTrial, _ *call) {
			s.h.engine.setFlag(s.h.engine.booting, s.key, true)
		}},
		"a VM with no record": {arrange: func(t *testing.T, s *stoppedTrial, _ *call) {
			if err := os.Remove(s.h.engine.recordPath(s.key)); err != nil {
				t.Fatal(err)
			}
		}, is: fs.ErrNotExist},
		"a folder a removal cut short": {arrange: func(t *testing.T, s *stoppedTrial, _ *call) {
			if err := os.Remove(s.h.engine.path(s.key, recordFile)); err != nil {
				t.Fatal(err)
			}
		}, is: fs.ErrNotExist},
		"a cancelled call": {arrange: func(t *testing.T, _ *stoppedTrial, a *call) {
			ctx, cancel := context.WithCancel(t.Context())
			cancel()
			a.ctx = ctx
		}, is: context.Canceled},
	} {
		t.Run(name, func(t *testing.T) {
			var s *stoppedTrial
			if c.live || c.lingering {
				s = newStoppedTrial(t, !c.live)
			} else {
				s = newDownTrial(t)
			}
			args := call{ctx: t.Context(), key: s.key, state: s.state, checkout: s.checkout, wake: s.wake}
			c.arrange(t, s, &args)
			up, calls := s.up(), 0
			err := s.host.RemoveStoppedTrial(args.ctx, args.key, args.state, args.checkout, args.wake, func(*os.File, uint64, bool) error {
				calls++
				return nil
			}, func() error {
				calls++
				return nil
			})
			if err == nil || calls != 0 {
				t.Fatalf("removal = %v after %d calls back; want it refused before any", err, calls)
			}
			if c.is != nil && !errors.Is(err, c.is) {
				t.Errorf("removal = %v; want %v", err, c.is)
			}
			if s.up() != up {
				t.Errorf("the VM's unit is up %t after the refusal; it was up %t before", s.up(), up)
			}
			s.whole(t)
		})
	}
}

func TestRemoveStoppedTrialNeedsBothCallbacks(t *testing.T) {
	s := newDownTrial(t)
	calls := 0
	verify := func(*os.File, uint64, bool) error {
		calls++
		return nil
	}
	finish := func() error {
		calls++
		return nil
	}
	if err := s.host.RemoveStoppedTrial(t.Context(), s.key, s.state, s.checkout, s.wake, nil, finish); err == nil {
		t.Error("a removal with no verification was not refused")
	}
	if err := s.host.RemoveStoppedTrial(t.Context(), s.key, s.state, s.checkout, s.wake, verify, nil); err == nil {
		t.Error("a removal with no finish was not refused")
	}
	if calls != 0 {
		t.Errorf("a refused removal called back %d times", calls)
	}
	s.kept(t)
	s.whole(t)
}

func TestRemoveStoppedTrialKeepsTheVMUnlessTheVerificationHolds(t *testing.T) {
	failure := errors.New("the receipt is not this state's")
	for name, c := range map[string]struct {
		during func(*testing.T, *stoppedTrial, context.CancelFunc) error
		is     error
	}{
		"a verification that refuses": {during: func(*testing.T, *stoppedTrial, context.CancelFunc) error { return failure }, is: failure},
		"a call cancelled meanwhile": {during: func(_ *testing.T, _ *stoppedTrial, cancel context.CancelFunc) error {
			cancel()
			return nil
		}, is: context.Canceled},
		"a record that changed meanwhile": {during: func(t *testing.T, s *stoppedTrial, _ context.CancelFunc) error {
			s.editLocked(t, func(rec *record) { rec.CacheSynced = !rec.CacheSynced })
			return nil
		}},
		"a wake meanwhile": {during: func(t *testing.T, s *stoppedTrial, _ context.CancelFunc) error {
			s.editLocked(t, func(rec *record) { rec.WakeCount++ })
			return nil
		}},
		"a checkout disk written meanwhile": {during: func(t *testing.T, s *stoppedTrial, _ context.CancelFunc) error {
			if err := os.WriteFile(s.checkout, []byte("a checkout written since"), 0o600); err != nil {
				t.Fatal(err)
			}
			return nil
		}},
		"a state disk replaced meanwhile": {during: func(t *testing.T, s *stoppedTrial, _ context.CancelFunc) error {
			if err := os.WriteFile(s.state+".next", []byte("another state"), 0o600); err != nil {
				t.Fatal(err)
			}
			if err := os.Rename(s.state+".next", s.state); err != nil {
				t.Fatal(err)
			}
			return nil
		}},
	} {
		t.Run(name, func(t *testing.T) {
			s := newDownTrial(t)
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			verifies := 0
			err := s.host.RemoveStoppedTrial(ctx, s.key, s.state, s.checkout, s.wake, func(*os.File, uint64, bool) error {
				verifies++
				return c.during(t, s, cancel)
			}, func() error {
				t.Error("finish ran after a verification that did not hold")
				return nil
			})
			if err == nil || verifies != 1 {
				t.Fatalf("removal = %v after %d verifications; want it refused after one", err, verifies)
			}
			if c.is != nil && !errors.Is(err, c.is) {
				t.Errorf("removal = %v; want %v", err, c.is)
			}
			if s.up() {
				t.Error("the refusal started the VM's unit")
			}
			s.kept(t)
			s.whole(t)
		})
	}
}

func TestRemoveStoppedTrialExcludesASecondRemoval(t *testing.T) {
	s := newDownTrial(t)
	entered, release := make(chan struct{}), make(chan struct{})
	first := make(chan error, 1)
	go func() {
		first <- s.host.RemoveStoppedTrial(context.Background(), s.key, s.state, s.checkout, s.wake, func(*os.File, uint64, bool) error {
			close(entered)
			<-release
			return nil
		}, func() error { return nil })
	}()
	select {
	case <-entered:
	case <-time.After(10 * time.Second):
		t.Fatal("the first removal never reached its verification")
	}
	second := make(chan error, 1)
	go func() {
		second <- s.host.RemoveStoppedTrial(context.Background(), s.key, s.state, s.checkout, s.wake, func(*os.File, uint64, bool) error {
			t.Error("a second removal verified the VM the first removes")
			return nil
		}, func() error {
			t.Error("a second removal finished the VM the first removed")
			return nil
		})
	}()
	select {
	case err := <-second:
		t.Fatalf("a second removal returned during the first's verification: %v", err)
	case <-time.After(200 * time.Millisecond):
	}
	close(release)
	for name, done := range map[string]chan error{"first": first, "second": second} {
		select {
		case err := <-done:
			if name == "first" && err != nil {
				t.Errorf("the first removal = %v", err)
			}
			if name == "second" && !errors.Is(err, fs.ErrNotExist) {
				t.Errorf("the second removal = %v; want it refused, the VM having no record", err)
			}
		case <-time.After(10 * time.Second):
			t.Fatalf("the %s removal never returned", name)
		}
	}
	s.gone(t)
}

func TestRemoveStoppedTrialClaimsNothingAfterAFailure(t *testing.T) {
	verify := func(*os.File, uint64, bool) error { return nil }

	t.Run("a teardown cut short", func(t *testing.T) {
		s := newDownTrial(t)
		remove := removeAll
		removeAll = func(string) error { return errors.New("the server stopped") }
		t.Cleanup(func() { removeAll = remove })
		err := s.host.RemoveStoppedTrial(t.Context(), s.key, s.state, s.checkout, s.wake, verify, func() error {
			t.Error("finish ran though the VM's folder is left")
			return nil
		})
		removeAll = remove
		if err == nil || !strings.Contains(err.Error(), "the server stopped") {
			t.Fatalf("a removal whose teardown was cut short = %v", err)
		}
		s.whole(t)
	})

	t.Run("a finish that fails", func(t *testing.T) {
		s := newDownTrial(t)
		failure := errors.New("the journal is closed")
		finishes := 0
		err := s.host.RemoveStoppedTrial(t.Context(), s.key, s.state, s.checkout, s.wake, verify, func() error {
			finishes++
			return failure
		})
		if !errors.Is(err, failure) || finishes != 1 {
			t.Fatalf("a removal whose finish failed = %v after %d finishes", err, finishes)
		}
		s.gone(t)
		// The VM is gone, so nothing vouches for a second finish.
		err = s.host.RemoveStoppedTrial(t.Context(), s.key, s.state, s.checkout, s.wake, func(*os.File, uint64, bool) error {
			t.Error("a removed VM was verified")
			return nil
		}, func() error {
			finishes++
			return nil
		})
		if !errors.Is(err, fs.ErrNotExist) || finishes != 1 {
			t.Fatalf("a second removal = %v after %d finishes; want it refused", err, finishes)
		}
	})
}
