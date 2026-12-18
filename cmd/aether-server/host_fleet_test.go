package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/fleetlink"
	"github.com/3xDevOps/cloudfield/internal/hostlink"

	fleet "github.com/3xDevOps/cloudfield/wire/fleet/v1"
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

func fleetWorker(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	writeHostFile(t, dir, "fleet.json", map[string]any{
		"url": "https://fleet.example:8443", "pin": "sha256:test", "worker_id": "worker-1", "cell_id": "cell-1",
		"settings": map[string]any{"profile": "shared"},
	})
	return dir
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
		{"ready", &fleetlink.Status{State: fleet.StateReady, Accepted: true, UpdatedAt: now}, true, []string{"state: ready, reported"}},
		{"refused", &fleetlink.Status{State: fleet.StateRefused, Reason: fleet.ReasonControllerRTT, Accepted: true, UpdatedAt: now,
			Failures: []fleetlink.Failure{{Code: fleet.ReasonControllerRTT, Detail: "the round trip to 192.0.2.10:8443 is 11 ms, over the limit of 3 ms"}}},
			true, []string{"state: refused (controller_rtt)", "  controller_rtt: the round trip to 192.0.2.10:8443 is 11 ms, over the limit of 3 ms"}},
		{"report not taken", &fleetlink.Status{State: fleet.StateReady, UpdatedAt: now, Error: "dial tcp: connection refused"},
			false, []string{"the fleet service did not take the last report: dial tcp: connection refused"}},
		{"stale", &fleetlink.Status{State: fleet.StateReady, Accepted: true, UpdatedAt: now.Add(-2 * time.Minute)}, false, []string{"state: ready"}},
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
	if err := drainGate(dir); err != nil {
		t.Fatalf("gate before a drain = %v", err)
	}
	for _, run := range []string{"run-a", "run-b"} {
		if err := os.MkdirAll(filepath.Join(dir, "vm", run), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	var out bytes.Buffer
	if err := hostDrain(&out, dir, now); err != nil || !strings.Contains(out.String(), "2 session VMs are still on it") {
		t.Fatalf("drain = %v\n%s", err, out.String())
	}
	if err := drainGate(dir); err == nil || !strings.Contains(err.Error(), "takes no new session VM") {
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
	if err := drainGate(dir); err != nil {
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
	if err := drainGate(dir); err == nil {
		t.Fatal("the gate opened")
	}
}

func TestOneMachineJoinsOneThing(t *testing.T) {
	t.Parallel()
	worker := fleetWorker(t)
	err := hostJoin(t.Context(), &bytes.Buffer{}, strings.NewReader(""), worker, "server.example:2222", true, true)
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
}

func TestSelfTestProfile(t *testing.T) {
	t.Parallel()
	if err := hostSelfTest(t.Context(), &bytes.Buffer{}, t.TempDir(), "cell"); err == nil {
		t.Fatal("an unknown profile passed")
	}
	err := hostSelfTest(t.Context(), &bytes.Buffer{}, fleetWorker(t), "own")
	if err == nil || !strings.Contains(err.Error(), "leave --profile out") {
		t.Fatalf("a profile on a fleet worker = %v", err)
	}
}

func TestTheWorkerCommandsAreOffUnlessTurnedOn(t *testing.T) {
	t.Setenv(workerPreviewEnv, "")
	for _, sub := range []string{"selftest", "drain"} {
		err := hostCmd([]string{sub})
		if err == nil || err.Error() != `unknown host command "`+sub+`" (want join-code, join, serve, status or freeze-group)` {
			t.Errorf("host %s with the switch off = %v", sub, err)
		}
	}
	for _, word := range []string{"--fleet", "selftest", "drain"} {
		if strings.Contains(hostUsageText(), word) {
			t.Errorf("the usage names %s with the switch off:\n%s", word, hostUsageText())
		}
	}
	t.Setenv(workerPreviewEnv, "1")
	for _, word := range []string{"host join --fleet <file>", "host selftest", "host drain"} {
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
