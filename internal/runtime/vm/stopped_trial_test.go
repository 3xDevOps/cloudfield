//go:build inventorytrial

package vm

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/runtime"
	"github.com/3xDevOps/cloudfield/internal/vmimage"
)

// stoppedTrial is team A's session run-a with a state disk and one checkout
// disk, on a host that keeps teams apart.
type stoppedTrial struct {
	h                    *harness
	host                 *Host
	key, state, checkout string
	wake                 uint64
}

// newStoppedTrial boots the session and, with stop, ends Main as a caller's
// stop does: the helper lingers for the checkout.
func newStoppedTrial(t *testing.T, stop bool) *stoppedTrial {
	t.Helper()
	h := newTeamHarness(t)
	s := &stoppedTrial{h: h, host: &Host{e: h.engine}, key: teamA + "-run-a", checkout: filepath.Join(t.TempDir(), "checkout.qcow2")}
	spec := scopedSpec(teamA, "run-a")
	spec.Mounts = []runtime.Mount{{HostPath: t.TempDir(), Subpath: "0", ContainerPath: "/root/.agent/state", Kind: runtime.MountState}}
	s.state = filepath.Join(spec.Mounts[0].HostPath, stateDiskFile)
	h.createStarted(s.key, spec)
	if err := os.WriteFile(s.checkout, []byte("checkout"), 0o600); err != nil {
		t.Fatal(err)
	}
	s.edit(t, func(rec *record) {
		rec.CheckoutDisks = []checkoutDisk{{Target: "/workspace", Disk: vmimage.Disk{Path: s.checkout, Format: vmimage.FormatQcow2}}}
	})
	if stop {
		if err := s.host.Stop(t.Context(), s.key, time.Second); err != nil {
			t.Fatal(err)
		}
		if h.units.vmm(s.key) == nil {
			t.Fatal("the helper of a VM with a checkout disk did not linger after its stop")
		}
	}
	s.wake = s.onDisk(t).WakeCount
	if s.wake == 0 {
		t.Fatal("the boot recorded no wake")
	}
	return s
}

func (s *stoppedTrial) edit(t *testing.T, change func(*record)) {
	t.Helper()
	unlock := s.h.engine.lock(s.key)
	defer unlock()
	rec, err := s.h.engine.load(s.key)
	if err == nil {
		change(rec)
		err = s.h.engine.store(rec)
	}
	if err != nil {
		t.Fatal(err)
	}
}

// onDisk is the record as its file holds it, with nothing load adds.
func (s *stoppedTrial) onDisk(t *testing.T) *record {
	t.Helper()
	data, err := os.ReadFile(s.h.engine.recordPath(s.key))
	if err != nil {
		t.Fatal(err)
	}
	var rec record
	if err = json.Unmarshal(data, &rec); err != nil {
		t.Fatal(err)
	}
	return &rec
}

func (s *stoppedTrial) up() bool { return s.h.units.vmm(s.key) != nil }

// kept fails the test unless the VM still has its record and both disks.
func (s *stoppedTrial) kept(t *testing.T) {
	t.Helper()
	for _, path := range []string{s.h.engine.recordPath(s.key), s.state, s.checkout} {
		if _, err := os.Lstat(path); err != nil {
			t.Errorf("the trial did not keep %s: %v", path, err)
		}
	}
}

func TestStoppedTrialVisitsUnderTheLockABootAndARestoreTake(t *testing.T) {
	s := newStoppedTrial(t, true)
	other := teamB + "-run-a"
	s.h.createStarted(other, scopedSpec(teamB, "run-a"))
	otherWake := mustLoad(t, s.h.engine, other).WakeCount
	const content = "state at the stop"
	if err := os.WriteFile(s.state, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	restored := make(chan error, 1)
	visits := 0
	err := s.host.WithStoppedTrial(t.Context(), s.key, s.state, s.checkout, s.wake, func(disk *os.File, wake uint64, clean bool) error {
		visits++
		if disk == nil || disk.Name() != s.state || wake != s.wake || !clean {
			t.Fatalf("visited %v at wake %d, clean %t; want %s at wake %d, clean", disk, wake, clean, s.state, s.wake)
		}
		data, readErr := io.ReadAll(disk)
		if readErr != nil || string(data) != content {
			t.Fatalf("the state disk reads %q, %v", data, readErr)
		}
		if _, writeErr := disk.Write([]byte("x")); writeErr == nil {
			t.Fatal("the visit could write the state disk")
		}
		if s.up() {
			t.Fatal("the helper lingers during the visit")
		}
		if rec := s.onDisk(t); !rec.Exited || !rec.CacheSynced || rec.WakeCount != s.wake {
			t.Fatalf("the record during the visit: exited %t, clean %t, wake %d", rec.Exited, rec.CacheSynced, rec.WakeCount)
		}
		if _, freezeErr := s.host.Freeze(s.key); freezeErr == nil || !strings.Contains(freezeErr.Error(), "starting, stopping, saving or restoring") {
			t.Fatalf("a freeze during the visit = %v; want the VM's lock held", freezeErr)
		}
		go func() { restored <- s.host.Restore(context.Background(), s.key) }()
		select {
		case restoreErr := <-restored:
			t.Fatalf("a restore ran during the visit: %v", restoreErr)
		case <-time.After(200 * time.Millisecond):
		}
		return nil
	})
	if err != nil || visits != 1 {
		t.Fatalf("stopped trial = %v after %d visits", err, visits)
	}
	select {
	case err = <-restored:
		if !errors.Is(err, runtime.ErrNotSaved) {
			t.Errorf("the restore that waited for the visit = %v; want %v", err, runtime.ErrNotSaved)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the restore that waited for the visit never got the VM's lock")
	}
	s.kept(t)
	if rec := s.onDisk(t); !rec.Exited || rec.WakeCount != s.wake {
		t.Errorf("the record after the visit: exited %t, wake %d", rec.Exited, rec.WakeCount)
	}
	if s.h.units.vmm(other) == nil {
		t.Error("the other team's VM of the same run was powered off")
	}
	if rec := mustLoad(t, s.h.engine, other); rec.Exited || rec.WakeCount != otherWake {
		t.Errorf("the other team's record: exited %t, wake %d; want it running at wake %d", rec.Exited, rec.WakeCount, otherWake)
	}
}

// The clean bit is the one the power-off wrote, whichever way the VM went
// down, and a VM that is down already is visited as its record says.
func TestStoppedTrialShowsTheCleanBitThePowerOffRecorded(t *testing.T) {
	for name, c := range map[string]struct {
		before func(*testing.T, *stoppedTrial)
		clean  bool
	}{
		"a helper that powers off": {func(*testing.T, *stoppedTrial) {}, true},
		"a helper that no longer answers": {func(_ *testing.T, s *stoppedTrial) {
			s.h.guest(s.key).unresponsive = true
		}, false},
		"a VM powered off before": {func(t *testing.T, s *stoppedTrial) {
			if err := s.h.engine.powerOffExited(t.Context(), s.key); err != nil {
				t.Fatal(err)
			}
		}, true},
		"a VM down with no clean bit": {func(t *testing.T, s *stoppedTrial) {
			if err := s.h.engine.powerOffExited(t.Context(), s.key); err != nil {
				t.Fatal(err)
			}
			s.edit(t, func(rec *record) { rec.CacheSynced = false })
		}, false},
	} {
		t.Run(name, func(t *testing.T) {
			s := newStoppedTrial(t, true)
			c.before(t, s)
			visits := 0
			err := s.host.WithStoppedTrial(t.Context(), s.key, s.state, s.checkout, s.wake, func(disk *os.File, wake uint64, clean bool) error {
				visits++
				if disk == nil || wake != s.wake || clean != c.clean || s.up() {
					t.Errorf("visited %v at wake %d, clean %t, helper up %t; want wake %d, clean %t, down", disk, wake, clean, s.up(), s.wake, c.clean)
				}
				return nil
			})
			if err != nil || visits != 1 {
				t.Fatalf("stopped trial = %v after %d visits", err, visits)
			}
			if rec := s.onDisk(t); rec.CacheSynced != c.clean {
				t.Errorf("the record's clean bit is %t after a visit that was shown %t", rec.CacheSynced, c.clean)
			}
			s.kept(t)
		})
	}
}

func TestStoppedTrialRefuses(t *testing.T) {
	type call struct {
		ctx                  context.Context
		key, state, checkout string
		wake                 uint64
	}
	for name, c := range map[string]struct {
		// live leaves Main running, and down is whether the refusal comes
		// after the helper was powered off.
		live, down bool
		arrange    func(*testing.T, *stoppedTrial, *call)
		is         error
	}{
		"another team's key": {arrange: func(_ *testing.T, _ *stoppedTrial, a *call) { a.key = teamB + "-run-a" }, is: fs.ErrNotExist},
		"a key of no team":   {arrange: func(_ *testing.T, _ *stoppedTrial, a *call) { a.key = "run-a" }},
		"a key that is no VM's name": {arrange: func(_ *testing.T, _ *stoppedTrial, a *call) {
			a.key = teamA + "-../" + teamB + "-run-a"
		}},
		"a session of no team": {arrange: func(t *testing.T, s *stoppedTrial, a *call) {
			s.h.createStarted("run-b", sessionSpec("run-b"))
			a.key = "run-b"
		}},
		"another run's record under the key": {arrange: func(t *testing.T, s *stoppedTrial, _ *call) {
			s.edit(t, func(rec *record) { rec.Env = []string{"AETHER_RUN_ID=run-b"} })
		}},
		"a VM that is no session": {arrange: func(t *testing.T, s *stoppedTrial, _ *call) {
			s.edit(t, func(rec *record) { rec.Kind = "" })
		}},
		"no wake":      {arrange: func(_ *testing.T, _ *stoppedTrial, a *call) { a.wake = 0 }},
		"a later wake": {arrange: func(_ *testing.T, _ *stoppedTrial, a *call) { a.wake++ }},
		"a wake since": {arrange: func(t *testing.T, s *stoppedTrial, _ *call) { s.edit(t, func(rec *record) { rec.WakeCount++ }) }},
		"no wake on disk": {arrange: func(t *testing.T, s *stoppedTrial, a *call) {
			s.edit(t, func(rec *record) { rec.WakeCount = 0 })
			a.wake = 1
		}},
		"another state disk":    {arrange: func(_ *testing.T, _ *stoppedTrial, a *call) { a.state += ".other" }},
		"another checkout disk": {arrange: func(_ *testing.T, _ *stoppedTrial, a *call) { a.checkout += ".other" }},
		"the two disks swapped": {arrange: func(_ *testing.T, _ *stoppedTrial, a *call) { a.state, a.checkout = a.checkout, a.state }},
		"one path for both":     {arrange: func(_ *testing.T, _ *stoppedTrial, a *call) { a.checkout = a.state }},
		"a path that is not whole": {arrange: func(_ *testing.T, _ *stoppedTrial, a *call) {
			a.state = filepath.Dir(a.state) + "/./" + stateDiskFile
		}},
		"a second checkout disk": {arrange: func(t *testing.T, s *stoppedTrial, _ *call) {
			s.edit(t, func(rec *record) {
				rec.CheckoutDisks = append(rec.CheckoutDisks, checkoutDisk{Target: "/extra", Disk: vmimage.Disk{Path: s.checkout + ".extra"}})
			})
		}},
		"a checkout shared from the server": {arrange: func(t *testing.T, s *stoppedTrial, _ *call) {
			s.edit(t, func(rec *record) { rec.Checkouts = []runtime.Mount{{HostPath: t.TempDir(), ContainerPath: "/shared"}} })
		}},
		"no state disk": {arrange: func(t *testing.T, s *stoppedTrial, a *call) {
			s.edit(t, func(rec *record) { rec.State = vmimage.Disk{} })
		}},
		"a state disk that is a link": {arrange: func(t *testing.T, s *stoppedTrial, _ *call) {
			if err := os.Rename(s.state, s.state+".real"); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(s.state+".real", s.state); err != nil {
				t.Fatal(err)
			}
		}},
		"a checkout disk that is a link": {arrange: func(t *testing.T, s *stoppedTrial, _ *call) {
			if err := os.Rename(s.checkout, s.checkout+".real"); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(s.checkout+".real", s.checkout); err != nil {
				t.Fatal(err)
			}
		}},
		"a main process that runs": {live: true, arrange: func(*testing.T, *stoppedTrial, *call) {}},
		"a unit gone with no exit recorded": {live: true, down: true, arrange: func(t *testing.T, s *stoppedTrial, _ *call) {
			if err := s.h.units.Stop(t.Context(), unitName(s.key)); err != nil {
				t.Fatal(err)
			}
		}},
		"a lost VM": {arrange: func(t *testing.T, s *stoppedTrial, _ *call) {
			s.edit(t, func(rec *record) { rec.Lost = true })
		}},
		"a VM that never booted": {arrange: func(t *testing.T, s *stoppedTrial, _ *call) {
			s.edit(t, func(rec *record) { rec.Booted = false })
		}},
		"a boot for a capture": {arrange: func(t *testing.T, s *stoppedTrial, _ *call) {
			s.edit(t, func(rec *record) { rec.CaptureMain = true })
		}},
		"a saved VM": {arrange: func(t *testing.T, s *stoppedTrial, _ *call) {
			s.edit(t, func(rec *record) { rec.Saved = true })
		}},
		"a guest mapped from its saved state": {arrange: func(t *testing.T, s *stoppedTrial, _ *call) {
			s.edit(t, func(rec *record) { rec.Resumed = map[string]int64{stateDiskFile: 1} })
		}},
		"a saved state left in its folder": {arrange: func(t *testing.T, s *stoppedTrial, _ *call) {
			if err := os.Mkdir(s.h.engine.path(s.key, snapshotDir), 0o700); err != nil {
				t.Fatal(err)
			}
		}},
		"a paused session": {arrange: func(t *testing.T, s *stoppedTrial, _ *call) {
			s.edit(t, func(rec *record) { rec.Frozen = true })
		}},
		"a VM that boots": {arrange: func(_ *testing.T, s *stoppedTrial, _ *call) {
			s.h.engine.setFlag(s.h.engine.booting, s.key, true)
		}},
		"a cancelled call": {arrange: func(t *testing.T, _ *stoppedTrial, a *call) {
			ctx, cancel := context.WithCancel(t.Context())
			cancel()
			a.ctx = ctx
		}, is: context.Canceled},
		"a helper that lingers in a frozen slice": {arrange: func(t *testing.T, s *stoppedTrial, _ *call) {
			freezeSlice(t, s.h.units, "1", teamSlices(teamA)[2])
		}, is: ErrGroupFrozen},
		"a helper that lingers in a frozen unit": {arrange: func(t *testing.T, s *stoppedTrial, _ *call) {
			if err := os.WriteFile(s.h.engine.freezeFile(s.key), []byte("1\n"), 0o644); err != nil {
				t.Fatal(err)
			}
		}},
		"a unit that still holds its control group": {down: true, arrange: func(_ *testing.T, s *stoppedTrial, _ *call) {
			s.h.units.lingers = true
		}},
	} {
		t.Run(name, func(t *testing.T) {
			s := newStoppedTrial(t, !c.live)
			args := call{ctx: t.Context(), key: s.key, state: s.state, checkout: s.checkout, wake: s.wake}
			c.arrange(t, s, &args)
			visits := 0
			err := s.host.WithStoppedTrial(args.ctx, args.key, args.state, args.checkout, args.wake, func(*os.File, uint64, bool) error {
				visits++
				return nil
			})
			if err == nil || visits != 0 {
				t.Fatalf("stopped trial = %v after %d visits; want it refused before any", err, visits)
			}
			if c.is != nil && !errors.Is(err, c.is) {
				t.Errorf("stopped trial = %v; want %v", err, c.is)
			}
			if s.up() == c.down {
				t.Errorf("the VM's unit is up %t after the refusal; want %t", s.up(), !c.down)
			}
			if _, statErr := os.Lstat(s.h.engine.recordPath(s.key)); statErr != nil {
				t.Errorf("the refusal did not keep the record: %v", statErr)
			}
			if _, statErr := os.Lstat(s.checkout); statErr != nil {
				t.Errorf("the refusal did not keep the checkout disk: %v", statErr)
			}
		})
	}
}

func TestStoppedTrialRefusesAVMWithNoRecord(t *testing.T) {
	s := newStoppedTrial(t, true)
	if err := os.Remove(s.h.engine.recordPath(s.key)); err != nil {
		t.Fatal(err)
	}
	err := s.host.WithStoppedTrial(t.Context(), s.key, s.state, s.checkout, s.wake, func(*os.File, uint64, bool) error {
		t.Error("visited a VM with no record")
		return nil
	})
	if !errors.Is(err, fs.ErrNotExist) || !s.up() {
		t.Fatalf("stopped trial of a VM with no record = %v, helper up %t; want it refused and left alone", err, s.up())
	}
	if _, err = os.Lstat(s.h.engine.path(s.key, recordFile)); err != nil {
		t.Errorf("the copy of the record in the VM's folder was not left as it was: %v", err)
	}
}

func TestStoppedTrialKeepsWhatTheVisitAnswered(t *testing.T) {
	s := newStoppedTrial(t, true)
	failure := errors.New("store unavailable")
	visits := 0
	err := s.host.WithStoppedTrial(t.Context(), s.key, s.state, s.checkout, s.wake, func(*os.File, uint64, bool) error {
		visits++
		return failure
	})
	if err != failure || visits != 1 {
		t.Fatalf("stopped trial = %v after %d visits; want the visit's own error", err, visits)
	}
	s.kept(t)

	ctx, cancel := context.WithCancel(t.Context())
	err = s.host.WithStoppedTrial(ctx, s.key, s.state, s.checkout, s.wake, func(*os.File, uint64, bool) error {
		visits++
		cancel()
		return nil
	})
	if !errors.Is(err, context.Canceled) || visits != 2 {
		t.Fatalf("stopped trial cancelled during its visit = %v after %d visits", err, visits)
	}

	err = s.host.WithStoppedTrial(t.Context(), s.key, s.state, s.checkout, s.wake, func(*os.File, uint64, bool) error {
		visits++
		s.editLocked(t, func(rec *record) { rec.CacheSynced = !rec.CacheSynced })
		return nil
	})
	if err == nil || visits != 3 {
		t.Fatalf("stopped trial whose record changed during its visit = %v after %d visits", err, visits)
	}
	s.kept(t)
}

// editLocked is edit for a caller that holds the VM's lock, as a visit does.
func (s *stoppedTrial) editLocked(t *testing.T, change func(*record)) {
	t.Helper()
	rec, err := s.h.engine.load(s.key)
	if err == nil {
		change(rec)
		err = s.h.engine.store(rec)
	}
	if err != nil {
		t.Fatal(err)
	}
}
