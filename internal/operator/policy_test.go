package operator

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func TestOperatorReplacements(t *testing.T) {
	dir := t.TempDir()
	src := filepath.Join(dir, "source")
	p, err := Open(src, dir)
	if err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile("testdata/operator.json")
	if err != nil {
		t.Fatal(err)
	}
	audit := map[string]string{}
	record := func(k, v string) error { audit[k] = v; return nil }
	if err = p.apply(data, record); err != nil {
		t.Fatal(err)
	}
	if audit["awake_sessions"] != "0 -> 2" || audit["usage_reads"] != "" {
		t.Fatal(audit)
	}
	if got := p.Lookup(Limits{AwakeSessions: 10, MemoryBytes: 1 << 30}); got != (Limits{AwakeSessions: 2, VCPUs: 2, MemoryBytes: 1 << 30, DiskBytes: 64000000000}) {
		t.Fatal(got)
	}
	if cpu, mem := p.Boot(); cpu != 1 || mem != 4<<30 {
		t.Fatalf("boot %d/%d", cpu, mem)
	}
	active := string(data)
	paused := strings.NewReplacer(`"seq":1`, `"seq":2`, `"compute":"active"`, `"compute":"paused","reason_code":"service"`).Replace(active)
	if err = p.apply([]byte(paused), record); err != nil {
		t.Fatal(err)
	}
	before := p.Current()
	if !before.Managed || !p.Paused() || p.CheckStart() == nil || audit["compute"] != "active -> paused" {
		t.Fatalf("%+v %v", before, audit)
	}
	next := strings.Replace(active, `"seq":1`, `"seq":3`, 1)
	for _, bad := range []string{active, strings.Replace(active, `"seq":1`, `"seq":2`, 1), next + "{}", next[:len(next)-2],
		strings.Replace(next, "tabcdefghijkl", "tbbbbbbbbbbbb", 1),
		strings.Replace(next, "awake_sessions", "AWAKE_SESSIONS", 1),
		strings.Replace(next, `"vcpus":2`, `"vcpus":2,"vcpus":1`, 1),
		strings.Replace(next, `"vcpus":2`, `"vcpus":null`, 1),
		strings.Replace(next, `"vcpus":2`, `"vcpus":999999`, 1),
		strings.Replace(next, `"operator-owns":true,`, "", 1),
		strings.Replace(next, "active", "paused", 1),
		strings.Replace(next, "keys_only", "", 1),
		strings.Replace(next, "boot_memory_bytes", "other", 1),
		strings.Replace(next, `"boot_vcpus":1`, `"boot_vcpus":999999`, 1),
		strings.Replace(next, `"disk_bytes":64000000000`, `"disk_bytes":0`, 1)} {
		if err = p.apply([]byte(bad), record); err == nil || p.Current() != before {
			t.Fatalf("replacement accepted: %s", bad)
		}
	}
	if err = p.apply([]byte(next), func(string, string) error { return errors.New("audit unavailable") }); err == nil {
		t.Fatal("missing audit")
	}
	legacy := strings.Replace(paused, `"added_logins":`, `"account_sharing":"keys_only","added_logins":`, 1)
	if err = os.WriteFile(p.cache, []byte(legacy), 0600); err != nil {
		t.Fatal(err)
	}
	// The recovery digest identifies the original bytes, including retired fields.
	before.Digest = fmt.Sprintf("%x", sha256.Sum256([]byte(legacy)))
	p, err = Open(src, dir)
	if err != nil || p.Current() != before {
		t.Fatalf("restart: %v %+v", err, p.Current())
	}
	if err = p.Reload(record); !errors.Is(err, os.ErrNotExist) || p.Current() != before {
		t.Fatalf("missing source: %v", err)
	}
	if err = os.WriteFile(src, data, 0600); err != nil {
		t.Fatal(err)
	}
	if err = os.Chmod(src, 0666); err != nil {
		t.Fatal(err)
	}
	if err = p.Reload(record); err == nil || !strings.Contains(err.Error(), "owned by root") {
		t.Fatalf("unsafe mode: %v", err)
	}
	if err = p.apply([]byte(next), record); err != nil || p.Paused() {
		t.Fatalf("resume %v", err)
	}
}

func TestOperatorSources(t *testing.T) {
	local := Limits{AwakeSessions: 4}
	p, err := Open("", "")
	if err != nil || p != nil || p.Lookup(local) != local || p.CheckStart() != nil {
		t.Fatal("operator enabled by default")
	}
	p = &Policy{Verified: func() (Limits, bool) { return Limits{AwakeSessions: 3}, true }}
	p.current.Store(&Snapshot{limits: Limits{AwakeSessions: 1}})
	if p.Lookup(local).AwakeSessions != 3 {
		t.Fatal("verified limits lost precedence")
	}
	p.VerifiedHold = func() (bool, bool) { return false, true }
	if p.CheckStart() == nil || p.Paused() {
		t.Fatal("unsupported reader must refuse new starts only")
	}
}

func TestOperatorReload(t *testing.T) {
	if os.Geteuid() != 0 {
		t.Skip("requires a root-owned source")
	}
	dir := t.TempDir()
	path := filepath.Join(dir, "source")
	p, err := Open(path, dir)
	if err != nil {
		t.Fatal(err)
	}
	for i := 1; i <= 2; i++ {
		data := fmt.Sprintf(`{"seq":%d,"team_id":"tabcdefghijkl","operator-owns":true,"compute":"active","limits":{"awake_sessions":%d}}`, i, i)
		if err = os.WriteFile(path, []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
		if err = p.Reload(func(string, string) error { return nil }); err != nil || p.Lookup(Limits{}).AwakeSessions != i {
			t.Fatalf("reload %d: %v", i, err)
		}
	}
}

func TestOperatorAdmissionSettings(t *testing.T) {
	data := `{"seq":1,"team_id":"tabcdefghijkl","operator-owns":true,"compute":"active","limits":{},"settings":{"cpu_floor_millicores":500,"host_reserve_millicores":1000,"session_slice_weight":50,"waiting_per_member":8,"wait_seconds":86400,"spares":4,"vm_unload_seconds":3600}}`
	v, err := parse([]byte(data))
	want := Settings{CPUFloorMillicores: 500, HostReserveMillicores: 1000, SessionSliceWeight: 50, WaitingPerMember: 8, WaitSeconds: 86400, Spares: 4, VMUnloadSeconds: Seconds{Value: 3600, Set: true}}
	if err != nil || v.Settings != want {
		t.Fatalf("settings %+v: %v", v.Settings, err)
	}
	for _, bad := range []string{`"spares_per_member":4`, `"spares":0`} {
		if _, err = parse([]byte(strings.Replace(data, `"spares":4`, bad, 1))); err == nil {
			t.Fatalf("accepted %s", bad)
		}
	}
	immediate, err := parse([]byte(strings.Replace(data, "3600", "0", 1)))
	if err != nil || immediate.Settings.VMUnloadSeconds != (Seconds{Set: true}) {
		t.Fatalf("immediate save: %+v %v", immediate.Settings, err)
	}
	if _, err = parse([]byte(strings.Replace(data, "3600", "9999999999999", 1))); err == nil {
		t.Fatal("accepted overflowing duration")
	}
}

// The file of a server whose sessions run on workers is held to the CPUs
// its workers have, whatever this machine has.
func TestOperatorFileIsHeldToTheWorkersCPUs(t *testing.T) {
	workers := runtime.NumCPU() + 1
	dir := t.TempDir()
	open := func() *Policy {
		t.Helper()
		p, err := Open(filepath.Join(dir, "source"), dir)
		if err != nil {
			t.Fatal(err)
		}
		return p
	}
	file := func(seq, vcpus, boot int) []byte {
		return fmt.Appendf(nil, `{"seq":%d,"team_id":"tabcdefghijkl","operator-owns":true,"compute":"active","limits":{"vcpus":%d},"settings":{"boot_vcpus":%d}}`, seq, vcpus, boot)
	}
	audit := func(string, string) error { return nil }

	p := open()
	if err := p.apply(file(1, workers, workers), audit); err == nil || !strings.Contains(err.Error(), "machine") {
		t.Fatalf("a server without workers = %v, want a refusal that names its machine", err)
	}
	if err := p.UseWorkers(0, time.Hour); err == nil {
		t.Fatal("an unset worker CPU count was accepted")
	}
	if err := (*Policy)(nil).UseWorkers(0, time.Hour); err == nil {
		t.Fatal("an unset worker CPU count was accepted without an operator file")
	}
	if err := p.UseWorkers(workers, time.Hour); err != nil {
		t.Fatal(err)
	}
	if err := p.apply(file(1, workers, workers), audit); err != nil {
		t.Fatal(err)
	}
	if got := p.Lookup(Limits{VCPUs: 1}).VCPUs; got != 1 {
		t.Fatalf("a smaller local limit became %d", got)
	}
	for name, bad := range map[string][]byte{"vcpus": file(2, workers+1, 1), "boot_vcpus": file(2, 1, workers+1)} {
		if err := p.apply(bad, audit); err == nil || !strings.Contains(err.Error(), name+" exceeds worker") || p.Current().Seq != 1 {
			t.Errorf("%s above the workers' CPUs = %v, seq %d", name, err, p.Current().Seq)
		}
	}
	restore := func(cpus int) error {
		t.Helper()
		restarted := open()
		if err := restarted.UseWorkers(cpus, time.Hour); err != nil {
			t.Fatal(err)
		}
		return restarted.RestoreForWorkers(audit)
	}
	if err := restore(workers); err != nil {
		t.Fatalf("restart: %v", err)
	}
	if err := restore(workers - 1); err == nil || !strings.Contains(err.Error(), "vcpus exceeds worker") {
		t.Fatalf("a saved file above smaller workers = %v, want a refusal that names vcpus", err)
	}
}

// A file that would leave a controller-only server no time before it unloads
// a VM is refused before it is audited or saved. Another server takes it.
func TestOperatorFileKeepsAControllersUnloadTime(t *testing.T) {
	file := func(seq int, settings string) []byte {
		return fmt.Appendf(nil, `{"seq":%d,"team_id":"tabcdefghijkl","operator-owns":true,"compute":"active","limits":{},"settings":{%s}}`, seq, settings)
	}
	for _, tt := range []struct {
		name     string
		workers  int
		local    time.Duration
		settings string
		refused  bool
	}{
		{"zero", 4, time.Hour, `"vm_unload_seconds":0`, true},
		{"unset over a local zero", 4, 0, `"spares":1`, true},
		{"unset over a local time", 4, time.Hour, `"spares":1`, false},
		{"zero without workers", 0, time.Hour, `"vm_unload_seconds":0`, false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			dir := t.TempDir()
			p, err := Open(filepath.Join(dir, "source"), dir)
			if err != nil {
				t.Fatal(err)
			}
			if tt.workers > 0 {
				if err = p.UseWorkers(tt.workers, tt.local); err != nil {
					t.Fatal(err)
				}
			}
			audits := 0
			audit := func(string, string) error { audits++; return nil }
			first := file(1, `"vm_unload_seconds":60`)
			if err = p.apply(first, audit); err != nil {
				t.Fatal(err)
			}
			before, audited := p.Current(), audits
			err = p.apply(file(2, tt.settings), audit)
			if !tt.refused {
				if err != nil || p.Current().Seq != 2 {
					t.Fatalf("refused: %v, seq %d", err, p.Current().Seq)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), "vm_unload_seconds") || p.Current() != before || audits != audited {
				t.Fatalf("apply = %v, %+v, %d new audit entries; want an unaudited refusal", err, p.Current(), audits-audited)
			}
			if saved, readErr := os.ReadFile(p.cache); readErr != nil || string(saved) != string(first) {
				t.Fatalf("saved copy after the refusal: %s, %v", saved, readErr)
			}
			// The refused file spent no sequence number.
			if err = p.apply(file(2, `"vm_unload_seconds":120`), audit); err != nil {
				t.Fatal(err)
			}
		})
	}
}
