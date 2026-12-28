package vm

import (
	"bytes"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/carry"
	"github.com/cloudfield-ai/cloudfield/internal/guest"
	"github.com/cloudfield-ai/cloudfield/internal/runtime"
)

func TestSandboxFailureDistinguishesMain255FromVMLoss(t *testing.T) {
	h := newHarness(t)
	ctx := t.Context()
	const key = "run-a"
	id := h.createStarted(key, sessionSpec(key))
	r := &Runtime{vms: h.engine}
	h.guest(key).procs[guest.MainID].exit(255)
	st, err := r.Wait(ctx, id)
	if err != nil || st.Code != 255 {
		t.Fatalf("wait = %+v, %v", st, err)
	}
	f, err := r.SandboxFailure(ctx, id, st.Code)
	if err != nil || f.Reason != "" || f.Console != nil {
		t.Fatalf("normal exit misreported as VM loss: %+v, %v", f, err)
	}
	if err = r.Start(ctx, id); err != nil {
		t.Fatal(err)
	}
	if err = h.units.Stop(ctx, unitName(key)); err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(h.engine.path(key, monitorExit), []byte("\n{\"code\":137,\"signal\":-1}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	// Discover the loss via Inspect after a server restart, not Wait.
	r = &Runtime{vms: h.newEngine(h.engine.cfg.DataDir)}
	info, err := r.Inspect(ctx, id)
	if err != nil || !info.Exited {
		t.Fatalf("inspect = %+v, %v", info, err)
	}
	f, err = r.SandboxFailure(ctx, id, info.ExitCode)
	if err != nil || !strings.Contains(f.Reason, "code 137") || strings.Contains(f.Reason, "signal") || f.Console == nil {
		t.Fatalf("hypervisor exit = %+v, %v", f, err)
	}
}

func TestVMFailureUsesTheProcessThatEndedTheVM(t *testing.T) {
	killed := &hypervisorExit{Code: -1, Signal: 9}
	for _, tt := range []struct {
		name string
		ch   *hypervisorExit
		unit unitExit
		want string
	}{
		{"signal", killed, unitExit{Result: "exit-code", Code: "exited", Status: "137"}, "Cloud Hypervisor killed by signal 9 (SIGKILL)"},
		{"oom", killed, journalExit([]byte(`{"EXIT_CODE":"exited","EXIT_STATUS":"137"}
{"UNIT_RESULT":"oom-kill"}`)), "Host out-of-memory killer (oom-kill); Cloud Hypervisor killed by signal 9 (SIGKILL)"},
		{"monitor", nil, journalExit([]byte(`{"EXIT_CODE":"killed","EXIT_STATUS":"9"}
{"UNIT_RESULT":"signal"}`)), "VM monitor killed by signal 9 (SIGKILL)"},
		{"ambiguous", nil, unitExit{Code: "exited", Status: "137"}, "VM monitor exited with code 137; cause unknown"},
		{"service", &hypervisorExit{Signal: 9, FileService: true}, unitExit{}, "VM file service stopped; Cloud Hypervisor killed by signal 9 (SIGKILL)"},
		{"missing", nil, unitExit{}, "VM stopped; cause unknown"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			// An old guest OOM did not end this VM.
			f := vmFailure([]byte("Out of memory: Killed process 213 (secret) total-vm:123kB\n"), nil, tt.ch, tt.unit)
			if f.Reason != tt.want || f.Evidence != "" {
				t.Errorf("got %+v, want %q and no guest evidence", f, tt.want)
			}
			stopped := "Sandbox stopped: " + f.Reason
			if carry.SessionReason(stopped, "") || !carry.SessionReason(stopped+" npm: killed", "") {
				t.Errorf("%q reads as the session's text %v, and with the agent's last line %v, want only the second", stopped,
					carry.SessionReason(stopped, ""), carry.SessionReason(stopped+" npm: killed", ""))
			}
		})
	}
}

func TestVMFailureRebootBeforeShutdownAndMaskedConsole(t *testing.T) {
	h := newHarness(t)
	const key = "run-a"
	spec := sessionSpec(key)
	spec.SecretEnv = []string{"TOKEN"}
	id := h.createStarted(key, spec)
	r := &Runtime{vms: h.engine}
	for name, contents := range map[string]string{
		eventsFile:        `{"event":"rebooting"} {"event":"shutdown"}`,
		consoleLog + ".1": strings.Repeat("x", runtime.ConsoleTailBytes) + "\nKernel panic - not syncing: s3c",
		consoleLog:        "ret\x1b[1m\r\nnew guest\n",
	} {
		if err := os.WriteFile(h.engine.path(key, name), []byte(contents), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := h.units.Stop(t.Context(), unitName(key)); err != nil {
		t.Fatal(err)
	}
	st, err := r.Wait(t.Context(), id)
	if err != nil {
		t.Fatal(err)
	}
	f, err := r.SandboxFailure(t.Context(), id, st.Code)
	if err != nil || !strings.Contains(f.Reason, "kernel panic") || strings.Contains(f.Reason, "syncing") || f.Evidence != "Kernel panic - not syncing: *** [1m" {
		t.Fatalf("panic = %q, evidence %q, %v", f.Reason, f.Evidence, err)
	}
	if len(f.Console) > runtime.ConsoleTailBytes || bytes.Contains(f.Console, []byte("s3cret")) || !bytes.HasSuffix(f.Console, []byte("***\x1b[1m\r\nnew guest\n")) {
		t.Errorf("console length %d, tail %q", len(f.Console), f.Console[max(0, len(f.Console)-60):])
	}
	for _, tt := range []struct{ events, want string }{
		{`{"event": "rebooting"} {"event":"shutdown"}`, "requested a reboot"},
		{`{"event":"shutdown"}`, "powered off"},
	} {
		if got := vmFailure(nil, []byte(tt.events), &hypervisorExit{}, unitExit{}); !strings.Contains(got.Reason, tt.want) {
			t.Errorf("%s: got %q, want %q", tt.events, got.Reason, tt.want)
		}
	}
}

func TestConsoleDoesNotExposeASecretSplitAtTheTailLimit(t *testing.T) {
	h := newHarness(t)
	const key = "run-a"
	h.createStarted(key, sessionSpec(key))
	path := h.engine.path(key, consoleLog)
	if err := os.WriteFile(path+".1", []byte("s3c"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("ret"+strings.Repeat("x", runtime.ConsoleTailBytes-3)), 0o600); err != nil {
		t.Fatal(err)
	}
	console, err := h.engine.failureConsole(&record{Key: key, SecretEnv: []string{"TOKEN"}, Env: []string{"TOKEN=s3cret"}})
	if err != nil || len(console) == 0 || bytes.Contains(console, []byte("ret")) {
		t.Fatalf("partial secret at tail boundary: %q, %v", console[:min(len(console), 8)], err)
	}
}

func TestLongWorkspaceSecretKeepsTheConsoleTail(t *testing.T) {
	h := newHarness(t)
	const key = "run-a"
	h.createStarted(key, sessionSpec(key))
	secret := strings.Repeat("s", 24<<10)
	const line = "\nKernel panic - not syncing: test fault\n"
	data := strings.Repeat("x", 3*runtime.ConsoleTailBytes) + secret + line
	if err := os.WriteFile(h.engine.path(key, consoleLog), []byte(data), 0o600); err != nil {
		t.Fatal(err)
	}
	console, err := h.engine.failureConsole(&record{Key: key, SecretEnv: []string{"TOKEN"}, Env: []string{"TOKEN=" + secret}})
	if err != nil || !bytes.HasSuffix(console, []byte("***"+line)) || bytes.Contains(console, []byte("ssss")) || len(console) > runtime.ConsoleTailBytes {
		t.Fatalf("panic evidence lost or secret exposed in %d bytes: %v", len(console), err)
	}
}

func TestAgentOOMRequiresRecentKillOfThatPID(t *testing.T) {
	h := newHarness(t)
	const key = "run-a"
	id := h.createStarted(key, sessionSpec(key))
	r := &Runtime{vms: h.engine}
	path := h.engine.path(key, consoleLog)
	log, err := openConsoleLog(path)
	if err != nil {
		t.Fatal(err)
	}
	for prefix, want := range map[string]string{"Memory cgroup out of memory": "session memory limit", "Out of memory": "guest ran out of memory"} {
		line := prefix + ": Killed process 214 (acp-mock) total-vm:123kB"
		if _, err := log.Write([]byte(line[:12])); err != nil {
			t.Fatal(err)
		}
		if _, err := log.Write([]byte(line[12:] + "\r\n")); err != nil {
			t.Fatal(err)
		}
		if f, err := r.AgentOOM(t.Context(), id, 21); err != nil || f.Reason != "" {
			t.Fatalf("PID prefix matched: %+v, %v", f, err)
		}
		if f, err := r.AgentOOM(t.Context(), id, 214); err != nil || !strings.Contains(f.Reason, want) || f.Evidence != line || f.Console != nil {
			t.Fatalf("kill = %+v, %v", f, err)
		}
		victims, err := os.ReadFile(path + ".oom")
		if err != nil {
			t.Fatal(err)
		}
		if recentVictim(victims, 214, time.Now().Add(time.Hour)) {
			t.Fatal("stale kill matched")
		}
	}
}
