package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/fleetlink"
	"github.com/cloudfield-ai/cloudfield/internal/hostlink"
	"github.com/cloudfield-ai/cloudfield/internal/hostprobe"

	fleet "github.com/cloudfield-ai/cloudfield/wire/fleet/v1"
)

func writeHostFile(t *testing.T, dir, name string, v any) {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	if err = os.MkdirAll(filepath.Join(dir, "host"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(dir, "host", name), b, 0o600); err != nil {
		t.Fatal(err)
	}
}

// admits says whether a session VM may start on the machine now.
func admits(dir string) error {
	leave, err := fleetlink.Admit(dir, "run-new")
	if err == nil {
		leave()
	}
	return err
}

func fleetWorker(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	writeHostFile(t, dir, "fleet.json", map[string]any{
		"url": "https://fleet.example:8443", "pin": "sha256:test", "worker_id": "worker-1", "cell_id": "cell-1",
		"settings": map[string]any{"profile": "shared"},
	})
	return dir
}

type fixtureIdentity struct {
	reads int
	err   error
}

func (*fixtureIdentity) Name() string { return "fixture" }

func (f *fixtureIdentity) Read(context.Context) ([]byte, []byte, error) {
	f.reads++
	return []byte("host-a\n"), []byte{0, 1, 2}, f.err
}

func TestFleetJoinCredential(t *testing.T) {
	source := &fixtureIdentity{}
	cfg := fleetConfig{Identity: source.Name()}
	stdin := strings.NewReader("  sample\n")
	cred, err := cfg.credential(t.Context(), stdin, "fleet.json", "", source)
	if err != nil || cred.Token != "" || string(cred.IdentityDocument) != "host-a\n" || !bytes.Equal(cred.IdentitySignature, []byte{0, 1, 2}) {
		t.Fatalf("read identity: %v", err)
	}
	source.err = errors.New("identity unavailable")
	cred, err = cfg.credential(t.Context(), stdin, "fleet.json", "", source)
	if !errors.Is(err, source.err) || cred.Token != "" || cred.IdentityDocument != nil || cred.IdentitySignature != nil {
		t.Fatalf("failed read: %v", err)
	}
	if _, err = cfg.credential(t.Context(), stdin, "fleet.json", "token-file", source); err == nil {
		t.Fatal("accepted identity with a token file")
	}
	if _, err = cfg.credential(t.Context(), stdin, "fleet.json", "", fleetlink.AWSIdentity{}); err == nil || !strings.Contains(err.Error(), `want identity "aws"`) {
		t.Fatalf("unconfigured identity: %v", err)
	}
	cfg.Identity = ""
	file := filepath.Join(t.TempDir(), "join")
	if err = os.WriteFile(file, []byte("  from-file\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	cred, err = cfg.credential(t.Context(), stdin, "fleet.json", file, source)
	if err != nil || cred.Token != "from-file" {
		t.Fatalf("file token: %v", err)
	}
	cred, err = cfg.credential(t.Context(), stdin, "fleet.json", "", source)
	if err != nil || cred.Token != "sample" || source.reads != 2 {
		t.Fatalf("stdin token: %v after %d identity reads", err, source.reads)
	}
}

func TestFleetStatus(t *testing.T) {
	t.Parallel()
	now := time.Now()
	dir := fleetWorker(t)
	for _, c := range []struct {
		name   string
		status *fleetlink.Status
		ok     bool
		want   []string
	}{
		{"no status yet", nil, false, []string{"fleet: https://fleet.example:8443, worker worker-1, cell cell-1", "state: host serve has not reported yet"}},
		{"ready", &fleetlink.Status{State: fleet.StateReady, Accepted: true, AcceptedAt: now, UpdatedAt: now}, true, []string{"state: ready, reported"}},
		{"refused", &fleetlink.Status{State: fleet.StateRefused, Reason: fleet.ReasonControllerRTT, Accepted: true, AcceptedAt: now, UpdatedAt: now,
			Failures: []fleetlink.Failure{{Code: fleet.ReasonControllerRTT, Detail: "the round trip to 192.0.2.10:8443 is 11 ms, over the limit of 3 ms"}}},
			true, []string{"state: refused (controller_rtt)", "  controller_rtt: the round trip to 192.0.2.10:8443 is 11 ms, over the limit of 3 ms"}},
		{"report not taken", &fleetlink.Status{State: fleet.StateReady, UpdatedAt: now, Error: "dial tcp: connection refused"},
			false, []string{"the fleet service did not take the last report: dial tcp: connection refused"}},
		{"reply not applied", &fleetlink.Status{State: fleet.StateReady, Accepted: true, AcceptedAt: now, UpdatedAt: now, Unapplied: "the machine order has no id or no deadline"},
			true, []string{"the fleet service took the last report, and this machine did not apply its reply: the machine order has no id or no deadline"}},
		{"stale", &fleetlink.Status{State: fleet.StateReady, Accepted: true, AcceptedAt: now.Add(-2 * time.Minute), UpdatedAt: now.Add(-2 * time.Minute)}, false, []string{"state: ready"}},
	} {
		if c.status != nil {
			writeHostFile(t, dir, "fleet-status.json", c.status)
		}
		var out bytes.Buffer
		err := hostStatus(&out, dir, now)
		if c.ok != (err == nil) || (err != nil && !errors.Is(err, errFleetNotReporting)) {
			t.Errorf("%s: %v\n%s", c.name, err, out.String())
		}
		for _, want := range c.want {
			if !strings.Contains(out.String(), want) {
				t.Errorf("%s: no %q in\n%s", c.name, want, out.String())
			}
		}
	}
}

func TestHostDrain(t *testing.T) {
	t.Parallel()
	now := time.Now()
	if err := hostDrain(&bytes.Buffer{}, t.TempDir(), now); err == nil || !strings.Contains(err.Error(), "nothing to drain") {
		t.Fatalf("drain before a join = %v", err)
	}
	dir := t.TempDir()
	writeHostFile(t, dir, "link.json", hostlink.Link{Primary: "server.example:2222", ServerID: "sid", HostID: "host-1"})
	if err := admits(dir); err != nil {
		t.Fatalf("gate before a drain = %v", err)
	}
	for _, run := range []string{"run-a", "run-b"} {
		if err := os.MkdirAll(filepath.Join(dir, "vm", run), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	var out bytes.Buffer
	if err := hostDrain(&out, dir, now); err != nil || !strings.Contains(out.String(), "2 session VMs still on it") {
		t.Fatalf("drain = %v\n%s", err, out.String())
	}
	if err := admits(dir); err == nil || !strings.Contains(err.Error(), "takes no new session VM") {
		t.Fatalf("gate while draining = %v", err)
	}
	// A second drain keeps the first one's start.
	if err := hostDrain(&bytes.Buffer{}, dir, now.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	if mark, err := fleetlink.ReadDrain(dir); err != nil || !mark.Since.Equal(now.UTC().Truncate(time.Second)) {
		t.Fatalf("mark after a second drain = %+v, %v", mark, err)
	}
	out.Reset()
	if err := hostStatus(&out, dir, now); !errors.Is(err, errHostNotLinked) || !strings.Contains(out.String(), "2 session VMs left") {
		t.Fatalf("status while draining = %v\n%s", err, out.String())
	}
	out.Reset()
	if err := hostDrainCancel(&out, dir); err != nil || !strings.Contains(out.String(), "no longer draining") {
		t.Fatalf("cancel = %v\n%s", err, out.String())
	}
	if err := admits(dir); err != nil {
		t.Fatalf("gate after the cancel = %v", err)
	}
	out.Reset()
	if err := hostDrainCancel(&out, dir); err != nil || !strings.Contains(out.String(), "is not draining") {
		t.Fatalf("second cancel = %v\n%s", err, out.String())
	}
}

func TestAnOrderedDrainIsNotCancelledOnTheMachine(t *testing.T) {
	t.Parallel()
	dir := fleetWorker(t)
	writeHostFile(t, dir, "drain.json", fleetlink.Drain{Since: time.Now(), OrderID: "order-1"})
	if err := hostDrainCancel(&bytes.Buffer{}, dir); !errors.Is(err, fleetlink.ErrOrderedDrain) {
		t.Fatalf("cancel of an ordered drain = %v", err)
	}
	if err := admits(dir); err == nil {
		t.Fatal("the gate opened")
	}
}

func TestOneMachineJoinsOneThing(t *testing.T) {
	t.Parallel()
	worker := fleetWorker(t)
	err := hostJoin(t.Context(), &bytes.Buffer{}, strings.NewReader(""), worker, "server.example:2222", "", true, true, false)
	if err == nil || !strings.Contains(err.Error(), "is worker worker-1 of the fleet at https://fleet.example:8443") {
		t.Fatalf("host join on a fleet worker = %v", err)
	}
	host := t.TempDir()
	writeHostFile(t, host, "link.json", hostlink.Link{Primary: "server.example:2222", ServerID: "sid", HostID: "host-1"})
	config := filepath.Join(t.TempDir(), "fleet.json")
	if err = os.WriteFile(config, []byte(`{"url":"https://fleet.example:8443","pin":"sha256:test"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	err = hostFleetJoin(t.Context(), &bytes.Buffer{}, strings.NewReader("token\n"), host, config, "", true)
	if err == nil || !strings.Contains(err.Error(), "cannot also join a fleet") {
		t.Fatalf("fleet join on a host = %v", err)
	}
	err = hostFleetJoin(t.Context(), &bytes.Buffer{}, strings.NewReader(""), t.TempDir(), config, "", true)
	if err == nil || !strings.Contains(err.Error(), "read the join token") {
		t.Fatalf("fleet join with no token on stdin = %v", err)
	}

	// The other registration is there and cannot be read: that is not a
	// machine that joined nothing, and no code or token is read or spent.
	damagedLink := t.TempDir()
	writeHostFile(t, damagedLink, "link.json", "not a link")
	err = hostFleetJoin(t.Context(), &bytes.Buffer{}, strings.NewReader(""), damagedLink, config, "", true)
	if err == nil || !strings.Contains(err.Error(), "cannot tell whether this machine is a host of a Cloudfield server") || !strings.Contains(err.Error(), "link.json") {
		t.Fatalf("fleet join beside a link that cannot be read = %v", err)
	}
	damagedFleet := t.TempDir()
	writeHostFile(t, damagedFleet, "fleet.json", "not a join")
	err = hostJoin(t.Context(), &bytes.Buffer{}, strings.NewReader(""), damagedFleet, "server.example:2222", "", true, true, false)
	if err == nil || !strings.Contains(err.Error(), "cannot tell whether this machine is a worker of a fleet") || !strings.Contains(err.Error(), "fleet.json") {
		t.Fatalf("host join beside a fleet join that cannot be read = %v", err)
	}
}

// A session VM that is being made has no directory yet and is on the
// machine all the same: a drain that begins meanwhile counts it.
func TestADrainCountsAVMThatIsStillBeingMade(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	writeHostFile(t, dir, "link.json", hostlink.Link{Primary: "server.example:2222", ServerID: "sid", HostID: "host-1"})
	created, err := fleetlink.Admit(dir, "run-a")
	if err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	if err = hostDrain(&out, dir, time.Now()); err != nil || !strings.Contains(out.String(), "1 session VM still on it") {
		t.Fatalf("drain while a VM is being made = %v\n%s", err, out.String())
	}
	out.Reset()
	if err = hostStatus(&out, dir, time.Now()); !strings.Contains(out.String(), "1 session VM left") {
		t.Fatalf("status while a VM is being made = %v\n%s", err, out.String())
	}
	// Its directory appears before the start ends: it is one VM, not two.
	if err = os.MkdirAll(filepath.Join(dir, "vm", "run-a"), 0o700); err != nil {
		t.Fatal(err)
	}
	if n, countErr := residentVMs(dir); countErr != nil || n != 1 {
		t.Fatalf("%d VMs, %v; want the one", n, countErr)
	}
	created()
	if err = os.RemoveAll(filepath.Join(dir, "vm", "run-a")); err != nil {
		t.Fatal(err)
	}
	if n, countErr := residentVMs(dir); countErr != nil || n != 0 {
		t.Fatalf("%d VMs after the start ended and the VM left, %v", n, countErr)
	}
}

// The lines selftest prints: one a check, the name the fleet service gets
// as the reason, then what was read and what it must be.
func TestSelfTestLines(t *testing.T) {
	t.Parallel()
	machine := func(dir string, kvm error, rtt time.Duration) (fleetlink.Machine, func(string) string) {
		root := t.TempDir()
		return fleetlink.Machine{
				DataDir: dir, Host: hostprobe.Host{Root: root, Device: func(string) (string, error) { return "8:2", nil }},
				KVM:   func() error { return kvm },
				Clock: func() error { return nil },
				Build: func() (string, error) { return "0a1b", nil },
				Dial:  func(context.Context, string) (time.Duration, error) { return rtt, nil },
			}, func(want string) string {
				return strings.NewReplacer("ROOT", root, "DATA", dir).Replace(want)
			}
	}
	probes := func(mark string) string {
		return mark + `  hyperthreading         cannot tell whether hyperthreading is on: open ROOT/sys/devices/system/cpu/smt/active: no such file or directory
ok    nested-virtualization  neither kvm_intel nor kvm_amd is loaded
ok    page-merging           this kernel has no page merging
` + mark + `  swap                   cannot tell whether swap is on: open ROOT/proc/swaps: no such file or directory
` + mark + `  mitigations            cannot tell whether the kernel's mitigations are at their defaults: open ROOT/proc/cmdline: no such file or directory
` + mark + `  microcode              cannot read the CPU's microcode revision: open ROOT/proc/cpuinfo: no such file or directory
` + mark + `  disk-encryption        cannot tell whether DATA is encrypted: block device 8:2: stat ROOT/sys/dev/block/8:2: no such file or directory
`
	}
	worker := func(build string) string {
		dir := filepath.Join(t.TempDir(), "data")
		writeHostFile(t, dir, "fleet.json", map[string]any{
			"url": "https://fleet.example:8443", "pin": "sha256:test", "worker_id": "worker-1", "cell_id": "cell-1",
			"settings": map[string]any{"profile": "shared", "targets": []string{"192.0.2.1:443"}, "build_sha256": build},
		})
		return dir
	}
	missing := filepath.Join(t.TempDir(), "data")
	for name, c := range map[string]struct {
		dir     string
		profile string
		kvm     error
		rtt     time.Duration
		want    string
		ready   bool
	}{
		"its own machine: unread settings warn": {
			dir: missing, kvm: nil, ready: true,
			want: probes("warn") + "ok    kvm\nok    clock\n",
		},
		"its own machine, no KVM": {
			dir: missing, kvm: errors.New("open /dev/kvm: no such file or directory"),
			want: probes("warn") + "FAIL  kvm                    open /dev/kvm: no such file or directory\nok    clock\n",
		},
		"asked to hold to the shared profile": {
			dir: missing, profile: "shared",
			want: probes("FAIL") + "ok    kvm\nok    clock\n",
		},
		"a fleet worker too far away, on another build": {
			dir: worker("ffff"), rtt: 11 * time.Millisecond,
			want: probes("FAIL") + `ok    kvm
ok    clock
FAIL  build                  this machine runs the binary with SHA-256 0a1b and must run ffff
FAIL  controller_rtt         the round trip to 192.0.2.1:443 is 11 ms, over the limit of 3 ms
`,
		},
		"a fleet worker near enough, on the build": {
			dir: worker("0a1b"), rtt: 1500 * time.Microsecond,
			want: probes("FAIL") + `ok    kvm
ok    clock
ok    build
ok    controller_rtt         the furthest machine it serves is 1.500 ms away
`,
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			m, fill := machine(c.dir, c.kvm, c.rtt)
			var out bytes.Buffer
			err := hostSelfTest(t.Context(), &out, m, c.profile)
			if c.ready != (err == nil) || (err != nil && !errors.Is(err, errNotReady)) {
				t.Errorf("selftest = %v", err)
			}
			if got, want := out.String(), fill(c.want); got != want {
				t.Errorf("selftest printed:\n%s\nwant:\n%s", got, want)
			}
		})
	}
}

func TestSelfTestProfile(t *testing.T) {
	t.Parallel()
	if err := hostSelfTest(t.Context(), &bytes.Buffer{}, fleetMachine(t.TempDir()), "cell"); err == nil {
		t.Fatal("an unknown profile passed")
	}
	err := hostSelfTest(t.Context(), &bytes.Buffer{}, fleetMachine(fleetWorker(t)), "own")
	if err == nil || !strings.Contains(err.Error(), "leave --profile out") {
		t.Fatalf("a profile on a fleet worker = %v", err)
	}
}

func TestTheWorkerCommandsAreOffUnlessTurnedOn(t *testing.T) {
	t.Setenv(workerPreviewEnv, "")
	if err := hostCmd([]string{"selftest"}); err == nil || !strings.HasPrefix(err.Error(), `unknown host command "selftest"`) {
		t.Errorf("host selftest with the switch off = %v", err)
	}
	for _, word := range []string{"--fleet", "selftest"} {
		if strings.Contains(hostUsageText(), word) {
			t.Errorf("the usage names %s with the switch off:\n%s", word, hostUsageText())
		}
	}
	t.Setenv(workerPreviewEnv, "1")
	for _, word := range []string{"host join --fleet <file>", "host selftest"} {
		if !strings.Contains(hostUsageText(), word) {
			t.Errorf("the usage does not name %q with the switch on:\n%s", word, hostUsageText())
		}
	}
	if err := hostCmd([]string{"drain", "--data-dir", t.TempDir()}); err == nil || !strings.Contains(err.Error(), "nothing to drain") {
		t.Errorf("host drain with the switch on = %v", err)
	}
}

func TestAMachineThatTookVMCallsIsNotShownReleased(t *testing.T) {
	t.Parallel()
	dir := fleetWorker(t)
	if err := neverHeldVMs(dir); err != nil {
		t.Fatalf("a machine that took no VM call = %v", err)
	}
	if err := os.WriteFile(filepath.Join(dir, "host", "journal.jsonl"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := neverHeldVMs(dir); err == nil || !strings.Contains(err.Error(), "has taken VM calls") {
		t.Fatalf("a machine with a journal of VM calls = %v", err)
	}
}
