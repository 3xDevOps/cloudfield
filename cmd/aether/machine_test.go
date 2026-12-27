package main

import (
	"encoding/json"
	"fmt"
	"io"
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

func TestMachineJoinQuotesAddress(t *testing.T) {
	for _, addr := range []string{"[2001:db8::1]:2222", "box$(hostname):2222"} {
		if got := joinCommand(addr, "dev"); !strings.HasSuffix(got, "host join '"+addr+"'") {
			t.Errorf("join command leaves %q open to shell expansion: %s", addr, got)
		}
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

func TestMachineDrainLeavesJoinedMachineUnverified(t *testing.T) {
	replies := fakeMachines(protocol.Host{ID: "host-1", Name: "big-1", Mode: "joined", Fingerprint: "SHA256:abc"})
	var out strings.Builder
	err := machineDrain(fakeControlMethods(t, replies), &out, "big-1")
	if p := replies[protocol.MethodHostSet].params(); p != nil || err == nil && out.Len() == 0 {
		t.Fatalf("drain before verification: set %s, output %q, error %v", p, out.String(), err)
	}
}

func TestMachineDrainReportsRemainingSession(t *testing.T) {
	replies := fakeMachines(protocol.Host{ID: "host-1", Name: "studio", Mode: "on", Sessions: 1})
	var out strings.Builder
	if err := machineDrain(fakeControlMethods(t, replies), &out, "studio"); err != nil {
		t.Fatal(err)
	}
	if got := out.String(); got != "studio takes no new sessions. 1 session left.\n" {
		t.Fatalf("drain: %q", got)
	}
}

func TestMachineAmbiguousName(t *testing.T) {
	a, b := protocol.Host{ID: "host-1", Name: "rack"}, protocol.Host{ID: "host-2", Name: "rack"}
	replies := fakeMachines(a, b)
	c := fakeControlMethods(t, replies)
	info := protocol.ServerInfoResult{Features: []string{protocol.FeatureMachines}}
	id, err := launchMachine(c, info, "rack")
	if id != "" || err == nil || !strings.Contains(err.Error(), a.ID) || !strings.Contains(err.Error(), b.ID) {
		t.Errorf("--machine rack: got %q, %v, want a refusal naming both IDs", id, err)
	}
	if err := machineDrain(c, io.Discard, "rack"); err == nil || replies[protocol.MethodHostSet].params() != nil {
		t.Errorf("drain rack: got %v, set %s", err, replies[protocol.MethodHostSet].params())
	}
}

func TestMachineReservedNameRequiresID(t *testing.T) {
	for _, name := range []string{"server", "Main machine", "Automatic", "host-2f8c1d7a90"} {
		h := protocol.Host{ID: "host-1", Name: name}
		replies := fakeMachines(h)
		err := machineDrain(fakeControlMethods(t, replies), io.Discard, name)
		if err == nil || !strings.Contains(err.Error(), h.ID) || replies[protocol.MethodHostSet].params() != nil {
			t.Errorf("drain %q: got %v, set %s", name, err, replies[protocol.MethodHostSet].params())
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
		name, answers                       string
		yes, force, poweredOff, interactive bool
		calls                               int
		wantErr                             string
	}{
		{name: "both answers", answers: "y\ny\n", interactive: true, calls: 2},
		{name: "both answers after power off", answers: "y\ny\n", poweredOff: true, interactive: true, calls: 2},
		{name: "second refused", answers: "y\nn\n", interactive: true, calls: 1, wantErr: "was not removed"},
		{name: "first refused", answers: "n\n", interactive: true, wantErr: "was not removed"},
		{name: "script", wantErr: "--yes is required"},
		{name: "script with yes", yes: true, calls: 1, wantErr: "--yes --force"},
		{name: "script after power off", yes: true, poweredOff: true, calls: 1, wantErr: "--yes --force --powered-off"},
		{name: "force", yes: true, force: true, calls: 1},
	} {
		replies := fakeMachines(protocol.Host{ID: "host-1", Name: "big-1", Mode: "on", Link: "unreachable", Sessions: 2})
		calls := 0
		replies[protocol.MethodHostRemove] = &fakeReply{byParams: func(raw json.RawMessage) any {
			calls++
			var p protocol.HostRemoveParams
			_ = json.Unmarshal(raw, &p)
			if p.PoweredOff != tc.poweredOff {
				t.Errorf("%s: call %d changed power-off confirmation: %s", tc.name, calls, raw)
			}
			if !p.Force {
				return &protocol.Error{Code: protocol.CodeInvalidState, Message: "2 sessions could not be saved", Data: json.RawMessage(fmt.Sprintf(`{"reason":%q}`, protocol.ErrorReasonUnsavedSessions))}
			}
			return struct{}{}
		}}
		var out strings.Builder
		params := protocol.HostRemoveParams{Force: tc.force, PoweredOff: tc.poweredOff}
		err := machineRemove(fakeControlMethods(t, replies), &out, strings.NewReader(tc.answers), "big-1", params, tc.yes, tc.interactive)
		if calls != tc.calls || (tc.wantErr == "") != (err == nil) || err != nil && !strings.Contains(err.Error(), tc.wantErr) {
			t.Errorf("%s: %d calls, %v\n%s", tc.name, calls, err, out.String())
		}
	}
}

func TestMachineRemoveFlags(t *testing.T) {
	const id = "host-2f8c1d7a90"
	for _, tc := range []struct {
		flags             string
		force, poweredOff bool
	}{
		{flags: "--yes"},
		{flags: "--yes --force", force: true},
		{flags: "--yes --powered-off", poweredOff: true},
		{flags: "--yes --force --powered-off", force: true, poweredOff: true},
	} {
		t.Run(tc.flags, func(t *testing.T) {
			replies := fakeMachines(protocol.Host{ID: "host-1", Name: id}, protocol.Host{ID: id, Name: "rack"})
			remove := &fakeReply{result: struct{}{}}
			if !tc.poweredOff {
				remove.err = &protocol.Error{Code: protocol.CodeInvalidState, Message: "machine still running", Data: json.RawMessage(`{"reason":"machine_running"}`)}
			}
			replies[protocol.MethodHostRemove] = remove
			fakeLinkedServer(t, replies)
			err := runMachine(append([]string{"remove", id}, strings.Fields(tc.flags)...))
			var sent map[string]any
			if json.Unmarshal(remove.params(), &sent) != nil || sent["host_id"] != id {
				t.Errorf("remove sent %s, error %v", remove.params(), err)
			}
			for field, want := range map[string]bool{"force": tc.force, "powered_off": tc.poweredOff} {
				if value, present := sent[field]; present != want || present && value != true {
					t.Errorf("%s should be present and true only with its flag, sent %s", field, remove.params())
				}
			}
			if tc.poweredOff {
				if err != nil {
					t.Fatal(err)
				}
			} else if err == nil || !strings.Contains(err.Error(), "machine still running") ||
				strings.Contains(err.Error(), "--force") != tc.force || !strings.Contains(err.Error(), "--powered-off") || !strings.Contains(strings.ToLower(err.Error()), "power off") {
				t.Errorf("missing refusal or power-off instructions: %v", err)
			}
		})
	}
}

// An older server would drop the field and run the session itself.
func TestLaunchMachine(t *testing.T) {
	c := fakeControlMethods(t, fakeMachines(
		protocol.Host{ID: "host-1", Name: "big-1"},
		protocol.Host{ID: "host-2", Name: "host-3"},
		protocol.Host{ID: "host-3", Name: "server"},
	))
	info := protocol.ServerInfoResult{ServerVersion: "v0.10.0"}
	if _, err := launchMachine(c, info, "big-1"); err == nil || !strings.Contains(err.Error(), "update the server") {
		t.Fatalf("older server: %v", err)
	}
	info.Features = []string{protocol.FeatureMachines}
	for name, want := range map[string]string{"big-1": "host-1", "host-1": "host-1", "host-3": "host-3", "server": "server", "nope": ""} {
		if got, err := launchMachine(c, info, name); got != want || (want == "") != (err != nil) {
			t.Errorf("launchMachine(%q) = %q, %v", name, got, err)
		}
	}
}

func TestMachinePermissionOnlyChangesTheCallersChoice(t *testing.T) {
	for _, allowed := range []bool{true, false} {
		h := protocol.Host{ID: "host-1", Name: "studio", Mode: "on", HomeAllowed: !allowed}
		replies := fakeMachines(h)
		h.HomeAllowed = allowed
		set := &fakeReply{result: h}
		replies[protocol.MethodHostMemberSet] = set
		var out strings.Builder
		if err := machinePermission(fakeControlMethods(t, replies), &out, h.Name, allowed); err != nil {
			t.Fatal(err)
		}
		var got protocol.HostMemberSetParams
		if err := json.Unmarshal(set.params(), &got); err != nil || got.HostID != h.ID || got.Allowed != allowed || replies[protocol.MethodHostSet].params() != nil {
			t.Fatalf("member change %s, machine change %s: %v", set.params(), replies[protocol.MethodHostSet].params(), err)
		}
		if !strings.Contains(out.String(), h.Name) || strings.Contains(out.String(), loginsReadable) != allowed {
			t.Fatalf("allow %v: %s", allowed, out.String())
		}
	}
}
