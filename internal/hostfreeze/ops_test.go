package hostfreeze

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// Decision 22: a freeze waits for a running create, boot, save or restore
// only up to that operation's own bound, then freezes with the operation
// still running.
func TestFreezeWaitsForAnOperationUpToItsBound(t *testing.T) {
	for _, kind := range []string{"create", "boot", "save", "restore"} {
		t.Run(kind, func(t *testing.T) {
			f, h, group := newTestFreezer(t)
			writeFile(t, filepath.Join(group, "cgroup.events"), "populated 1\nfrozen 1\n")
			const bound = 400 * time.Millisecond
			start := time.Now()
			end, err := f.Operation(kind, bound)
			if err != nil {
				t.Fatal(err)
			}
			defer end()
			type frozen struct {
				err  error
				took time.Duration
			}
			done := make(chan frozen, 1)
			go func() {
				err := f.StoppedFreeze(context.Background())
				done <- frozen{err, time.Since(start)}
			}()
			for !h.isFenced() {
				time.Sleep(5 * time.Millisecond)
			}
			if got := readFile(t, filepath.Join(group, "cgroup.freeze")); got != "0" && time.Since(start) < bound {
				t.Fatalf("froze inside the bound: %q", got)
			}
			select {
			case r := <-done:
				if r.err != nil {
					t.Fatal(r.err)
				}
				if r.took < bound {
					t.Fatalf("froze after %s, inside the %s bound", r.took, bound)
				}
			case <-time.After(10 * time.Second):
				t.Fatal("no freeze after the operation's bound")
			}
			if got := readFile(t, filepath.Join(group, "cgroup.freeze")); got != "1" {
				t.Fatalf("not frozen at the bound: %q", got)
			}
			log := readFile(t, filepath.Join(f.hostDir(), "freeze.jsonl"))
			if !strings.Contains(log, `"event":"operation-outlived"`) || !strings.Contains(log, kind+" past its bound") {
				t.Fatalf("the log does not name the %s that outlived its bound:\n%s", kind, log)
			}
		})
	}
}

// An operation whose agent died leaves a file nobody locks: it holds up
// no freeze, and the freeze removes it.
func TestADeadOperationHoldsUpNoFreeze(t *testing.T) {
	f, _, group := newTestFreezer(t)
	writeFile(t, filepath.Join(group, "cgroup.events"), "populated 1\nfrozen 1\n")
	if err := os.MkdirAll(f.opsDir(), 0o700); err != nil {
		t.Fatal(err)
	}
	dead := filepath.Join(f.opsDir(), "1-1.json")
	writeFile(t, dead, `{"kind":"save","until_boottime_ns":9223372036854775807}`)
	end, err := f.Operation("boot", time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	if kinds, due := f.outlived(); due {
		t.Fatalf("a live operation inside its bound read as outlived: %v", kinds)
	}
	end()
	if _, due := f.outlived(); due {
		t.Fatal("no operation runs, yet one outlived")
	}
	if _, err := os.Stat(dead); !os.IsNotExist(err) {
		t.Fatalf("the dead operation's file stayed: %v", err)
	}
	if err := f.StoppedFreeze(t.Context()); err != nil {
		t.Fatal(err)
	}
	if entries, _ := os.ReadDir(f.opsDir()); !slices.Equal(names(entries), nil) {
		t.Fatalf("operation files left: %v", names(entries))
	}
}

func names(entries []os.DirEntry) []string {
	var out []string
	for _, e := range entries {
		out = append(out, e.Name())
	}
	return out
}

// Decision 22: a fence that stands for a freeze not confirmed is recorded
// until a freeze is confirmed or the primary thaws, never silent.
func TestAnUnconfirmedFenceIsRecorded(t *testing.T) {
	f, _, group := newTestFreezer(t)
	vm := filepath.Join(group, "cloudfield-vm-run-a.service")
	if err := os.Mkdir(vm, 0o755); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(vm, "cgroup.events"), "populated 1\nfrozen 0\n")
	if err := f.Freeze(t.Context(), "stopped", true, 0); err == nil {
		t.Fatal("confirmed a freeze a VM did not take")
	}
	if u := Unconfirmed(f.dataDir); !strings.Contains(u, "did not read frozen within") || !strings.HasPrefix(u, "since ") {
		t.Fatalf("recorded %q", u)
	}
	// A later freeze that is confirmed clears it.
	writeFile(t, filepath.Join(vm, "cgroup.events"), "populated 1\nfrozen 1\n")
	if err := f.Freeze(t.Context(), "agent-start", false, 0); err != nil {
		t.Fatal(err)
	}
	if u := Unconfirmed(f.dataDir); u != "" {
		t.Fatalf("still recorded after a confirmed freeze: %q", u)
	}
	writeFile(t, filepath.Join(vm, "cgroup.events"), "populated 1\nfrozen 0\n")
	if err := f.Freeze(t.Context(), "stopped", true, 0); err == nil {
		t.Fatal("confirmed a freeze a VM did not take")
	}
	if err := f.Up(); err != nil {
		t.Fatal(err)
	}
	if _, err := f.Group(t.Context(), f.Link(), OpThaw); err != nil {
		t.Fatal(err)
	}
	if u := Unconfirmed(f.dataDir); u != "" {
		t.Fatalf("still recorded after the thaw: %q", u)
	}
}

// An operation's file is never seen before it is locked: a freeze waiting
// meanwhile skips the unnamed one and never deletes a live operation's.
func TestAnOperationFileIsLockedBeforeItIsNamed(t *testing.T) {
	f, _, _ := newTestFreezer(t)
	if err := os.MkdirAll(f.opsDir(), 0o700); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(f.opsDir(), "7-1.tmp"), "")
	end, err := f.Operation("save", time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	defer end()
	if _, due := f.outlived(); due {
		t.Fatal("a live save inside its bound read as outlived")
	}
	entries, _ := os.ReadDir(f.opsDir())
	if got := names(entries); len(got) != 2 || !slices.Contains(got, "7-1.tmp") {
		t.Fatalf("operation files %v: want the live one and the unnamed one left alone", got)
	}
}

// A freeze whose caller gives up while an operation runs freezes nothing:
// the VMs stay fenced, not frozen in the middle of the operation.
func TestAFreezeGivenUpDuringAnOperationWritesNothing(t *testing.T) {
	f, h, group := newTestFreezer(t)
	end, err := f.Operation("restore", time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	defer end()
	ctx, cancel := context.WithTimeout(t.Context(), 300*time.Millisecond)
	defer cancel()
	if _, err := f.Group(ctx, 0, OpFreeze); err == nil {
		t.Fatal("a freeze given up reported no error")
	}
	if got := readFile(t, filepath.Join(group, "cgroup.freeze")); got != "0" || !h.isFenced() {
		t.Fatalf("after a freeze given up: cgroup.freeze %q, fenced %t", got, h.isFenced())
	}
}
