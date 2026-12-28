//go:build kvm

package vm

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/disk"
	"github.com/cloudfield-ai/cloudfield/internal/runtime"
	"github.com/cloudfield-ai/cloudfield/internal/teamkey"
	"github.com/cloudfield-ai/cloudfield/internal/vmkind"
)

func unitProperty(t *testing.T, unit, property string) string {
	t.Helper()
	out, err := exec.CommandContext(t.Context(), "systemctl", "show", "--property="+property, "--value", unit).Output()
	if err != nil {
		t.Fatalf("systemctl show %s of %s: %v", property, unit, err)
	}
	return strings.TrimSpace(string(out))
}

// Two teams run a session of the same name on one machine: each VM boots
// from its team's folder, in a unit in its team's slice, and what is done
// to one leaves the other running.
func TestKVMTwoTeamsRunTheSameSession(t *testing.T) {
	e := kvmEngine(t)
	dataDir := filepath.Dir(e.root)
	slice := func(team teamkey.Key) string { return "cloudfield-t-" + team.String() + ".slice" }
	e.cfg.Teams = &TeamLayout{
		Root:  filepath.Join(dataDir, "teams"),
		Slice: slice,
		Cgroup: func(cgroupRoot string, team teamkey.Key) string {
			return filepath.Join(cgroupRoot, runtime.SessionSlice, "cloudfield-t.slice", slice(team))
		},
		SameFilesystem: disk.SameFilesystem,
	}
	if err := e.cfg.Teams.check(dataDir); err != nil {
		t.Fatal(err)
	}
	const run = "run-vmtest-t"
	teams := []teamkey.Key{"tkvmteamaaaa2", "tkvmteambbbb2"}
	key := func(team teamkey.Key) string { return team.String() + "-" + run }
	for _, team := range teams {
		if !team.Valid() {
			t.Fatalf("%s is no team key", team)
		}
		k := key(team)
		t.Cleanup(func() { _ = e.destroy(context.Background(), k) })
		spec := runtime.Spec{
			Image: "docker.io/library/ubuntu:24.04", CreationKey: k, TTY: true,
			Command:  []string{"/bin/sh", "-c", "exec sleep infinity"},
			Env:      map[string]string{"CLOUDFIELD_RUN_ID": run, "HOME": "/root", "TEAM": team.String()},
			CPULimit: 1, MemoryLimitBytes: 1 << 30, PidsLimit: 512,
		}
		if _, err := e.create(t.Context(), k, spec, options{Kind: vmkind.Session}); err != nil {
			t.Fatalf("create for %s: %v", team, err)
		}
		if err := e.start(t.Context(), k); err != nil {
			t.Fatalf("start for %s: %v", team, err)
		}
	}
	answers := func(team teamkey.Key) {
		t.Helper()
		if out, code := vmRun(t, e, key(team), `printf %s "$TEAM"`); code != 0 || out != team.String() {
			t.Fatalf("the VM of %s answered %q, exit %d", team, out, code)
		}
	}
	ids := map[int]teamkey.Key{}
	for _, team := range teams {
		k, unit := key(team), unitName(key(team))
		answers(team)
		if got := unitProperty(t, unit, "Slice"); got != slice(team) {
			t.Errorf("%s runs in slice %q, want %q", unit, got, slice(team))
		}
		cgroup := "/" + filepath.Join(runtime.SessionSlice, "cloudfield-t.slice", slice(team), unit)
		if got := unitProperty(t, unit, "ControlGroup"); got != cgroup {
			t.Errorf("%s has control group %q, want %q", unit, got, cgroup)
		}
		if e.cgroup(k) != filepath.Join(e.cgroupRoot, cgroup) {
			t.Errorf("the engine reads %s, and the unit is in %s", e.cgroup(k), cgroup)
		}
		if procs, err := os.ReadFile(filepath.Join(e.cgroup(k), "cgroup.procs")); err != nil || len(strings.Fields(string(procs))) == 0 {
			t.Errorf("processes of %s: %q, %v", unit, procs, err)
		}
		if _, err := os.Stat(filepath.Join(e.cgroupRoot, runtime.SessionSlice, unit)); !os.IsNotExist(err) {
			t.Errorf("%s has a control group among the machine's own VMs: %v", unit, err)
		}
		folder := filepath.Join(dataDir, "teams", team.String(), "vm")
		for _, path := range []string{
			filepath.Join(folder, run, recordFile), filepath.Join(folder, run, launchFile),
			filepath.Join(folder, run, apiSocket), filepath.Join(folder, recordsDir, run+".json"),
		} {
			if _, err := os.Stat(path); err != nil {
				t.Errorf("%s: %v", path, err)
			}
		}
		for _, path := range []string{filepath.Join(e.root, k), filepath.Join(e.root, recordsDir, k+".json"), filepath.Join(e.root, run)} {
			if _, err := os.Stat(path); !os.IsNotExist(err) {
				t.Errorf("%s is among the machine's own VMs: %v", path, err)
			}
		}
		rec, err := e.load(k)
		if err != nil {
			t.Fatal(err)
		}
		if other, taken := ids[rec.UnitID]; taken {
			t.Errorf("%s and %s share unit id %d", team, other, rec.UnitID)
		}
		ids[rec.UnitID] = team
		if current, err := os.ReadFile(filepath.Join(e.cgroup(k), "memory.current")); err != nil || strings.TrimSpace(string(current)) == "0" {
			t.Errorf("memory of %s = %q, %v", unit, current, err)
		}
	}

	first, second := teams[0], teams[1]
	if frozen, err := e.freeze(key(first)); err != nil || !frozen {
		t.Fatalf("freeze = %v, %v", frozen, err)
	}
	// A freeze is asked for and not waited for: the kernel reports it in
	// the unit's events once every process has stopped.
	for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		events, err := os.ReadFile(filepath.Join(e.cgroup(key(first)), "cgroup.events"))
		if err != nil {
			t.Fatalf("events of the frozen unit: %v", err)
		}
		if strings.Contains(string(events), "frozen 1") {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("the unit did not read frozen in 10s; its events last read %q", events)
		}
	}
	answers(second)
	if err := e.thaw(key(first)); err != nil {
		t.Fatal(err)
	}
	answers(first)

	if err := e.destroy(t.Context(), key(first)); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dataDir, "teams", first.String(), "vm", run)); !os.IsNotExist(err) {
		t.Errorf("the destroyed VM's folder: %v", err)
	}
	if state, err := e.units.State(t.Context(), unitName(key(first))); err != nil || state.Active {
		t.Errorf("the destroyed VM's unit: %+v, %v", state, err)
	}
	answers(second)
}
