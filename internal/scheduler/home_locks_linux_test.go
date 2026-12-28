package scheduler

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/runtime"
)

type lockRuntime struct {
	runtime.Runtime
	vms     map[runtime.ID]int
	frozen  []runtime.ID
	unnamed runtime.ID
	// namers and frozenReads count calls to Cgroups and Frozen.
	namers, frozenReads int
}

func (r *lockRuntime) Cgroups(context.Context) func(runtime.ID) (string, error) {
	r.namers++
	return func(id runtime.ID) (string, error) {
		if id == r.unnamed {
			return "", errors.New("the daemon did not answer")
		}
		return "/cloudfield/" + string(id), nil
	}
}

func (r *lockRuntime) InitPID(_ context.Context, id runtime.ID) (int, error)   { return r.vms[id], nil }
func (r *lockRuntime) Saves(id runtime.ID) bool                                { _, ok := r.vms[id]; return ok }
func (r *lockRuntime) Save(context.Context, runtime.ID) error                  { return nil }
func (r *lockRuntime) Restore(context.Context, runtime.ID) error               { return nil }
func (r *lockRuntime) SavedMemory(context.Context, runtime.ID) (uint64, error) { return 0, nil }
func (r *lockRuntime) SetCommand(context.Context, runtime.ID, []string) error {
	return nil
}
func (r *lockRuntime) Freeze(runtime.ID) (bool, error) { return false, nil }
func (r *lockRuntime) Frozen() []runtime.ID            { r.frozenReads++; return r.frozen }
func (r *lockRuntime) Thaw(runtime.ID) error           { return nil }

func writeTestFile(t *testing.T, path, body string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

// TestHomeLockHoldersFakeProc covers which sessions are named for a lock
// and the state each is reported in; hostproc's own tests cover how a lock
// is placed.
func TestHomeLockHoldersFakeProc(t *testing.T) {
	proc := t.TempDir()
	procRoot = proc
	t.Cleanup(func() { procRoot = isolatedProcRoot })
	f, err := os.Create(filepath.Join(t.TempDir(), "history.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = f.Close() })
	const id = "fe:20:578521"
	writeTestFile(t, filepath.Join(proc, "self", "fdinfo", fmt.Sprint(f.Fd())), "pos:\t0\nflags:\t02\nmnt_id:\t37\nino:\t578521\n")
	writeTestFile(t, filepath.Join(proc, "uptime"), "100000.00 90000.00\n")
	writeTestFile(t, filepath.Join(proc, "self", "mountinfo"), "37 21 254:32 / /home rw - xfs /dev/vdc rw\n")
	// process puts pid in cgroup; its classic lock covers byte pid.
	var lines string
	process := func(pid int, cgroup string) {
		writeTestFile(t, filepath.Join(proc, fmt.Sprint(pid), "cgroup"), "0::"+cgroup+"\n")
		writeTestFile(t, filepath.Join(proc, fmt.Sprint(pid), "stat"), fmt.Sprintf("%d (agent) S 1 1 1 0 -1 0 0 0 0 0 0 0 0 0 20 0 1 0 500 0 0\n", pid))
		line := fmt.Sprintf("POSIX  ADVISORY  WRITE %d %s %d %d\n", pid, id, pid, pid)
		lines += fmt.Sprintf("%d: %s", pid, line)
		writeTestFile(t, filepath.Join(proc, fmt.Sprint(pid), "fdinfo", "3"), "pos:\t0\nflags:\t02\nmnt_id:\t52\nino:\t578521\nlock:\t1: "+line)
		if mkErr := os.MkdirAll(filepath.Join(proc, fmt.Sprint(pid), "fd"), 0o755); mkErr != nil {
			t.Fatal(mkErr)
		}
		if linkErr := os.Symlink("/home/history.db", filepath.Join(proc, fmt.Sprint(pid), "fd", "3")); linkErr != nil {
			t.Fatal(linkErr)
		}
	}

	const ada, bob = domain.MemberID("ada"), domain.MemberID("bob")
	rt := &lockRuntime{vms: map[runtime.ID]int{"vm-frozen": 900, "vm-saving": 901}, frozen: []runtime.ID{"vm-frozen", "vm-saving"}, unnamed: "c-unnamed"}
	runs := map[domain.RunID]*supervised{
		// Halted asleep in memory: an asleep session is paused too.
		"run-asleep": {containerID: "c-asleep", memberID: ada, status: domain.RunRunning, paused: true, asleepSince: time.Now()},
		// The idle sweep marked it, but has not yet stopped it.
		"run-falling": {containerID: "c-falling", memberID: ada, status: domain.RunRunning, sleeping: true, asleepSince: time.Now()},
		"run-paused":  {containerID: "c-paused", memberID: bob, status: domain.RunRunning, paused: true},
		"run-closed":  {containerID: "c-closed", memberID: ada, status: domain.RunMerged, paused: true},
		// Closed while paused, its container not yet stopped.
		"run-closing": {containerID: "c-closing", memberID: ada, status: domain.RunAbandoned, paused: true},
		"run-saving":  {containerID: "vm-saving", memberID: ada, status: domain.RunRunning, frozenSave: true},
		"run-frozen":  {containerID: "vm-frozen", memberID: ada, status: domain.RunNeedsAttention},
		"run-sysbox":  {containerID: "c-sysbox", memberID: ada, status: domain.RunRunning},
		"run-unnamed": {containerID: "c-unnamed", memberID: ada, status: domain.RunRunning},
		"run-pending": {memberID: ada, status: domain.RunProvisioning},
	}
	pid := 100
	for _, cid := range []string{"c-asleep", "c-paused", "c-closed", "vm-saving", "vm-frozen", "c-unnamed", "c-falling", "c-closing"} {
		pid++
		process(pid, "/cloudfield/"+cid)
	}
	// Sysbox runs init in /init.scope and services beside it.
	process(150, "/cloudfield/c-sysbox/system.slice/agent.service")
	// The caller's terminal, and another member's, whose lock is unknown.
	process(160, "/cloudfield/c-t")
	process(161, "/cloudfield/c-bt")
	// The frozen VM's monitor, in its unit, holds an OFD lock for its guest.
	writeTestFile(t, filepath.Join(proc, "900", "cgroup"), "0::/cloudfield/vm-frozen\n")
	writeTestFile(t, filepath.Join(proc, "900", "stat"), "900 (cloudfield-server) S 1 1 1 0 -1 0 0 0 0 0 0 0 0 0 20 0 1 0 500 0 0\n")
	writeTestFile(t, filepath.Join(proc, "900", "fdinfo", "7"), "pos:\t0\nflags:\t02\nmnt_id:\t52\nino:\t578521\nlock:\t1: OFDLCK ADVISORY  READ -1 "+id+" 200 299\n")
	if err = os.MkdirAll(filepath.Join(proc, "900", "fd"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err = os.Symlink("/data/homes/ada/history.db", filepath.Join(proc, "900", "fd", "7")); err != nil {
		t.Fatal(err)
	}
	lines += "1: OFDLCK ADVISORY  READ -1 " + id + " 200 299\n"
	writeTestFile(t, filepath.Join(proc, "locks"), lines)
	for id, e := range runs {
		e.runID = id
	}
	s := &Scheduler{
		cfg:  Config{Runtime: rt},
		runs: runs,
		terminals: map[domain.MemberID]*terminalSupervision{
			ada: {member: ada, containerID: "c-t"},
			bob: {member: bob, containerID: "c-bt"},
		},
	}

	got, unknown, err := s.HomeLockHolders(t.Context(), ada, f)
	if err != nil {
		t.Fatal(err)
	}
	var holders []string
	for _, l := range got {
		holders = append(holders, fmt.Sprintf("%s=%s@%d", l.Run, l.State, l.Start))
	}
	slices.Sort(holders)
	want := []string{
		"=running@160", "run-asleep=asleep@101", "run-closed=merged@103", "run-closing=abandoned@108", "run-falling=running@107",
		"run-frozen=frozen@105", "run-frozen=frozen@200", "run-paused=paused@102", "run-saving=saving@104", "run-sysbox=running@150",
	}
	if !slices.Equal(holders, want) {
		t.Fatalf("holders =\n%v\nwant\n%v", holders, want)
	}
	var starts []int64
	for _, l := range unknown {
		starts = append(starts, l.Start)
	}
	if slices.Sort(starts); !slices.Equal(starts, []int64{106, 161}) {
		t.Fatalf("unknown = %+v, want the unnamed session's and Bob's terminal's", unknown)
	}
	if rt.namers != 1 || rt.frozenReads != 1 {
		t.Fatalf("one lookup made %d cgroup namers and read the frozen VMs %d times, want 1 and 1", rt.namers, rt.frozenReads)
	}

	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, _, err := s.HomeLockHolders(ctx, ada, f); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled lookup = %v, want context.Canceled", err)
	}
}
