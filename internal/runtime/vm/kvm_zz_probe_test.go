//go:build kvm

package vm

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/3xDevOps/cloudfield/internal/runtime"
)

// Scratch probe (scratch/lazy-wake-probe); never merged.
func TestKVMZZProbe(t *testing.T) {
	const key = "run-zz-probe"
	e := kvmEngine(t)
	t.Cleanup(func() { _ = e.destroy(t.Context(), key) })
	spec := runtime.Spec{
		Image: "docker.io/library/ubuntu:24.04", CreationKey: key, Command: []string{"/bin/sh", "-c", "exec sleep infinity"},
		Env: map[string]string{"AETHER_RUN_ID": key}, CPULimit: 2, MemoryLimitBytes: 5120 << 20,
	}
	if _, err := e.create(t.Context(), key, spec, options{}); err != nil {
		t.Fatal(err)
	}
	if err := e.start(t.Context(), key); err != nil {
		t.Fatal(err)
	}
	out, _ := vmRun(t, e, key, `dmesg | grep -iE 'auto-init|poison|init_on' ; echo ---; cat /proc/cmdline; echo ---; ls -l /proc/kpageflags; wc -c </proc/kpageflags; echo ---; grep -i 'system ram' /proc/iomem; echo ---; uname -r; grep -E 'MemTotal' /proc/meminfo; dmesg | head -40`)
	t.Logf("ZZ guest:\n%s", out)
	host := func(label string) {
		unit := filepath.Join(e.cgroupRoot, runtime.SessionSlice, unitName(key))
		procs, _ := os.ReadFile(filepath.Join(unit, "cgroup.procs"))
		st, _ := e.units.State(t.Context(), unitName(key))
		t.Logf("ZZ %s unit MainPID=%d procs=%q", label, st.MainPID, procs)
		for pid := range strings.FieldsSeq(string(procs)) {
			comm, _ := os.ReadFile("/proc/" + pid + "/comm")
			stat, _ := os.ReadFile("/proc/" + pid + "/stat")
			exe, _ := os.Readlink("/proc/" + pid + "/exe")
			t.Logf("ZZ %s pid=%s comm=%q exe=%q stat=%.80q", label, pid, comm, exe, stat)
			maps, _ := os.ReadFile("/proc/" + pid + "/maps")
			for line := range strings.SplitSeq(string(maps), "\n") {
				f := strings.Fields(line)
				if len(f) < 5 {
					continue
				}
				var from, to uint64
				_, _ = fmt.Sscanf(f[0], "%x-%x", &from, &to)
				if to-from >= 64<<20 {
					t.Logf("ZZ %s pid=%s map %dMiB: %s", label, pid, (to-from)>>20, line)
				}
			}
		}
	}
	snap := func(label string) {
		dir := e.path(key, snapshotDir)
		entries, _ := os.ReadDir(dir)
		for _, entry := range entries {
			info, _ := os.Stat(filepath.Join(dir, entry.Name()))
			t.Logf("ZZ %s file %s size=%d", label, entry.Name(), info.Size())
		}
		cfg, _ := os.ReadFile(filepath.Join(dir, "config.json"))
		var c map[string]json.RawMessage
		_ = json.Unmarshal(cfg, &c)
		t.Logf("ZZ %s config memory=%s keys=%d", label, c["memory"], len(c))
		state, _ := os.ReadFile(filepath.Join(dir, "state.json"))
		t.Logf("ZZ %s state.json size=%d head=%.600q", label, len(state), state)
		for _, word := range []string{"memory_ranges", "memory-manager", "guest_ram_mappings"} {
			for at, n := 0, 0; n < 3; n++ {
				i := bytes.Index(state[at:], []byte(word))
				if i < 0 {
					break
				}
				i += at
				t.Logf("ZZ %s state.json %q at %d: %q", label, word, i, state[max(0, i-300):min(len(state), i+900)])
				at = i + len(word)
			}
		}
		var tree any
		_ = json.Unmarshal(state, &tree)
		var walk func(path string, v any, depth int)
		walk = func(path string, v any, depth int) {
			x, ok := v.(map[string]any)
			if !ok || depth > 5 {
				return
			}
			for k, child := range x {
				t.Logf("ZZ %s tree %s/%s (%T)", label, path, k, child)
				if !strings.Contains(path, "snapshots") || strings.Contains(path+k, "memory") {
					walk(path+"/"+k, child, depth+1)
				}
			}
		}
		walk("", tree, 0)
		log, _ := os.ReadFile(e.path(key, monitorLog))
		for line := range strings.SplitSeq(string(log), "\n") {
			if line != "" {
				t.Logf("ZZ %s log: %.300s", label, line)
			}
		}
	}
	host("booted")
	if err := e.save(t.Context(), key); err != nil {
		t.Fatal(err)
	}
	snap("first save")
	dir := e.path(key, snapshotDir)
	cfgPath := filepath.Join(dir, "config.json")
	cfg, _ := os.ReadFile(cfgPath)
	t.Logf("ZZ config.json: %s", cfg)
	if !bytes.Contains(cfg, []byte(`"shared":true`)) {
		t.Fatalf("no shared:true in config")
	}
	if err := os.WriteFile(cfgPath, bytes.Replace(cfg, []byte(`"shared":true`), []byte(`"shared":false`), 1), 0o600); err != nil {
		t.Fatal(err)
	}
	zzRestoreOpts = ",memory_restore_mode=copyonwrite"
	if err := e.restore(t.Context(), key); err != nil {
		t.Fatal(err)
	}
	host("woken")
	out, _ = vmRun(t, e, key, `dmesg | tail -5; grep -E 'MemTotal|MemFree' /proc/meminfo`)
	t.Logf("ZZ woken guest:\n%s", out)
	if err := e.save(t.Context(), key); err != nil {
		t.Fatal(err)
	}
	snap("second save")
	if err := e.restore(t.Context(), key); err != nil {
		t.Fatal(err)
	}
	host("woken twice")
}
