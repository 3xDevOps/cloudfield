package main

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/cli"
	"github.com/3xDevOps/cloudfield/internal/protocol"
)

func fakeMachines(hosts ...protocol.Host) map[string]*fakeReply {
	return map[string]*fakeReply{
		protocol.MethodHostList: {result: protocol.HostListResult{Hosts: hosts}},
		protocol.MethodHostSet: {byParams: func(raw json.RawMessage) any {
			var p protocol.HostSetParams
			_ = json.Unmarshal(raw, &p)
			h := hosts[0]
			if p.Mode != nil {
				h.Mode = *p.Mode
			}
			if p.Name != nil {
				h.Name = *p.Name
			}
			return h
		}},
	}
}

func TestMachineListAndAdd(t *testing.T) {
	var out strings.Builder
	if err := machineList(fakeControlMethods(t, fakeMachines()), &out); err != nil || !strings.Contains(out.String(), "machine add") {
		t.Fatalf("empty list = %q, %v", out.String(), err)
	}
	out.Reset()
	since := time.Date(2027, 1, 15, 8, 0, 0, 0, time.Local)
	err := machineList(fakeControlMethods(t, fakeMachines(
		protocol.Host{ID: "host-1", Name: "big-1", Mode: "off", Sessions: 3, Link: "connected", Report: &protocol.HostReport{CPUCount: 192, MemAvailableBytes: 700 << 30, MemTotalBytes: 768 << 30}},
		protocol.Host{ID: "host-2", Name: "far", Mode: "on", Link: "unreachable", LinkSince: &since, TakesNone: "Takes no new session: it does not answer."},
		protocol.Host{ID: "host-3", Name: "new", Mode: "joined", Link: "connected", Fingerprint: "SHA256:abc"},
	)), &out)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"off, 3 sessions left", "192", "700.0 of 768.0 GiB", "unreachable since 2027-01-15 08:00", "far: Takes no new session: it does not answer.", "SHA256:abc", "machine resume host-3"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("list lacks %q:\n%s", want, out.String())
		}
	}

	now := time.Now()
	for version, pin := range map[string]string{"v0.11.0-nightly.233 (60eac5d)": " --version v0.11.0-nightly.233 &&", "dev": "--role none &&"} {
		out.Reset()
		err := machineAdd(fakeControlMethods(t, map[string]*fakeReply{
			protocol.MethodServerInfo:   {result: protocol.ServerInfoResult{ServerVersion: version}},
			protocol.MethodHostJoinCode: {result: protocol.HostJoinCodeResult{Code: "id-secret", Address: "server.example:2222", ExpiresAt: now.Add(30 * time.Minute)}},
		}), &out, "server.example:2222", now)
		if err != nil || !strings.Contains(out.String(), pin) || !strings.Contains(out.String(), "sudo cloudfield-server host join server.example:2222\n") ||
			!strings.Contains(out.String(), "id-secret") || !strings.Contains(out.String(), "30 minutes") {
			t.Errorf("%s: %v\n%s", version, err, out.String())
		}
	}
	for addr, want := range map[string]string{"server.example:2222": "server.example:2222", "localhost:2222": "", "127.0.0.1:2222": "", "": ""} {
		if got := dialedAddress(cli.Config{Addr: addr}); got != want {
			t.Errorf("dialedAddress(%q) = %q, want %q", addr, got, want)
		}
	}
}

// A machine is turned on for the first time only after its fingerprint was
// compared, by a person or in the command.
func TestMachineResumeComparesTheFingerprint(t *testing.T) {
	joined := protocol.Host{ID: "host-1", Name: "big-1", Mode: "joined", Fingerprint: "SHA256:abc"}
	for _, tc := range []struct {
		name, answer, fingerprint string
		mode                      string
		interactive, on           bool
	}{
		{name: "yes", answer: "y\n", interactive: true, on: true},
		{name: "no", answer: "n\n", interactive: true},
		{name: "script"},
		{name: "same fingerprint", fingerprint: "SHA256:abc", on: true},
		{name: "another fingerprint", fingerprint: "SHA256:xyz", interactive: true, answer: "y\n"},
		{name: "drained", mode: "off", on: true},
	} {
		h := joined
		if tc.mode != "" {
			h.Mode = tc.mode
		}
		replies := fakeMachines(h)
		var out strings.Builder
		err := machineResume(fakeControlMethods(t, replies), &out, strings.NewReader(tc.answer), "big-1", tc.fingerprint, tc.interactive)
		if (err == nil) != tc.on || (replies[protocol.MethodHostSet].params() != nil) != tc.on {
			t.Errorf("%s: err %v, set %s", tc.name, err, replies[protocol.MethodHostSet].params())
		}
	}
}

// What could not be saved is given up only by a second answer or --force.
func TestMachineRemove(t *testing.T) {
	for _, tc := range []struct {
		name, answers           string
		yes, force, interactive bool
		calls                   int
		wantErr                 string
	}{
		{name: "both answers", answers: "y\ny\n", interactive: true, calls: 2},
		{name: "second refused", answers: "y\nn\n", interactive: true, calls: 1, wantErr: "was not removed"},
		{name: "first refused", answers: "n\n", interactive: true, wantErr: "was not removed"},
		{name: "script", wantErr: "--yes is required"},
		{name: "script with yes", yes: true, calls: 1, wantErr: "--yes --force"},
		{name: "force", yes: true, force: true, calls: 1},
	} {
		replies := fakeMachines(protocol.Host{ID: "host-1", Name: "big-1", Mode: "on", Link: "unreachable", Sessions: 2})
		calls := 0
		replies[protocol.MethodHostRemove] = &fakeReply{byParams: func(raw json.RawMessage) any {
			calls++
			var p protocol.HostRemoveParams
			_ = json.Unmarshal(raw, &p)
			if !p.Force {
				return &protocol.Error{Code: protocol.CodeInvalidState, Message: "2 sessions could not be saved", Data: json.RawMessage(fmt.Sprintf(`{"reason":%q}`, protocol.ErrorReasonUnsavedSessions))}
			}
			return struct{}{}
		}}
		var out strings.Builder
		err := machineRemove(fakeControlMethods(t, replies), &out, strings.NewReader(tc.answers), "big-1", tc.yes, tc.force, tc.interactive)
		if calls != tc.calls || (tc.wantErr == "") != (err == nil) || err != nil && !strings.Contains(err.Error(), tc.wantErr) {
			t.Errorf("%s: %d calls, %v\n%s", tc.name, calls, err, out.String())
		}
	}
}

// An older server would drop the field and run the session itself.
func TestLaunchMachine(t *testing.T) {
	c := fakeControlMethods(t, fakeMachines(protocol.Host{ID: "host-1", Name: "big-1"}))
	info := protocol.ServerInfoResult{ServerVersion: "v0.10.0"}
	if _, err := launchMachine(c, info, "big-1"); err == nil || !strings.Contains(err.Error(), "update the server") {
		t.Fatalf("older server: %v", err)
	}
	info.Features = []string{protocol.FeatureMachines}
	for name, want := range map[string]string{"big-1": "host-1", "host-1": "host-1", "server": "server", "nope": ""} {
		if got, err := launchMachine(c, info, name); got != want || (want == "") != (err != nil) {
			t.Errorf("launchMachine(%q) = %q, %v", name, got, err)
		}
	}
}
