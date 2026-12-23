package vm

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"regexp"
	"strconv"
	"strings"
	"syscall"
	"time"
	"unicode"

	"golang.org/x/sys/unix"

	"github.com/3xDevOps/cloudfield/internal/runtime"
)

// SandboxFailure reads the last monitor before a boot for checkout recovery
// replaces it. Only a lost VM has a console to publish, not a Main exit
// (even 255), a save, or a helper sharing another session's VM.
func (r *Runtime) SandboxFailure(ctx context.Context, id runtime.ID, code int) (runtime.Failure, error) {
	key, ok := vmKey(id)
	if !ok {
		if _, helper := helperPlace(id); helper {
			return runtime.Failure{}, nil
		}
		return r.Docker.SandboxFailure(ctx, id, code)
	}
	if code != lostExitCode {
		return runtime.Failure{}, nil
	}
	if _, remote := r.onHost(id); remote {
		// A host reports only the code, not whether Main returned it.
		return runtime.Failure{Reason: "Remote VM or main process exited with code 255; cause unknown", CodeOnly: true}, nil
	}
	e := r.vms
	unlock, err := e.lockCtx(ctx, key)
	if err != nil {
		return runtime.Failure{}, err
	}
	defer unlock()
	rec, err := e.load(key)
	if err != nil || !rec.Exited || !rec.Lost || rec.ExitCode != code {
		return runtime.Failure{}, err
	}
	console, err := e.failureConsole(rec)
	events, _ := fileTail(e.path(key, eventsFile), runtime.ConsoleTailBytes)
	data, _ := fileTail(e.path(key, monitorExit), 512)
	invocation, status, _ := bytes.Cut(data, []byte("\n"))
	ch := &hypervisorExit{Code: -1, Signal: -1}
	if json.Unmarshal(status, ch) != nil || ch.Code < 0 && ch.Signal <= 0 {
		ch = nil
	}
	var unit unitExit
	if ch == nil || ch.Signal == int(syscall.SIGKILL) {
		unit = e.unitExit(ctx, key, string(invocation))
	}
	f := vmFailure(console, events, ch, unit)
	if rec.Silent {
		// The exits read above are the server's own stop.
		f.Reason, f.Evidence = "VM stopped answering for 5 minutes; Cloudfield stopped it", ""
	}
	return f, err
}

// hypervisorExit is from the monitor's wait on its child, not systemd's
// wait on the monitor. The latter flattens both exit(137) and SIGKILL to
// 137. FileService means the monitor killed its child, not the reverse.
type hypervisorExit struct {
	Code        int  `json:"code"`
	Signal      int  `json:"signal"`
	FileService bool `json:"file_service,omitempty"`
}

type unitExit struct {
	Result string `json:"UNIT_RESULT"`
	Code   string `json:"EXIT_CODE"`
	Status string `json:"EXIT_STATUS"`
}

var invocationID = regexp.MustCompile(`^[0-9a-f]{32}$`)

// --collect may have unloaded the unit already. Ask only for PID 1's
// structured records for this invocation, never text from the unit itself
// or another boot with the same name. A missing journal proves nothing.
func (e *engine) unitExit(ctx context.Context, key, invocation string) unitExit {
	if !invocationID.MatchString(invocation) {
		return unitExit{}
	}
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	// State reports inactive even while systemd is finishing the stop.
	for {
		if _, err := os.Stat(e.cgroup(key)); err != nil {
			break
		}
		select {
		case <-ctx.Done():
			return unitExit{}
		case <-time.After(powerOffPoll):
		}
	}
	data, err := exec.CommandContext(ctx, "journalctl", "--quiet", "--no-pager", "-n", "12", "-o", "json",
		"--output-fields=UNIT_RESULT,EXIT_CODE,EXIT_STATUS", "_PID=1", "UNIT="+unitName(key), "INVOCATION_ID="+invocation).Output()
	if err != nil {
		return unitExit{}
	}
	return journalExit(data)
}

func journalExit(data []byte) unitExit {
	var unit unitExit
	// The main process exit and the unit result are separate messages.
	for line := range bytes.Lines(data) {
		if json.Unmarshal(line, &unit) != nil {
			return unitExit{}
		}
	}
	return unit
}

var shutdownEvent = regexp.MustCompile(`"event":\s*"shutdown"`)

func vmFailure(console, events []byte, ch *hypervisorExit, unit unitExit) runtime.Failure {
	if console == nil {
		console = []byte{}
	}
	f := runtime.Failure{Console: console, Reason: "VM stopped; cause unknown"}
	if rebootEvent.Match(events) {
		// The runtime stops the unit on seeing a reboot; the resulting
		// shutdown event and process exits are consequences, not causes.
		f.Reason = "Guest requested a reboot; cause unknown"
		f.Evidence = kernelLine(console, "reboot: Restarting system")
		if line := kernelLine(console, "Kernel panic - not syncing:"); line != "" {
			f.Reason, f.Evidence = "Guest kernel panic stopped the VM", line
		}
		return f
	}
	if ch != nil {
		switch {
		case ch.Signal > 0 && ch.Signal <= 64:
			f.Reason = "Cloud Hypervisor killed by " + signalDescription(ch.Signal)
		case ch.Code >= 0 && ch.Code <= 255:
			f.Reason = fmt.Sprintf("Cloud Hypervisor exited with code %d", ch.Code)
		}
		if ch.FileService {
			f.Reason = "VM file service stopped; " + f.Reason
			return f
		}
		if ch.Code == 0 && ch.Signal <= 0 {
			f.Evidence = kernelLine(console, "reboot: Power down")
			if f.Evidence != "" || shutdownEvent.Match(events) {
				f.Reason = "VM powered off; " + f.Reason
			}
		}
	} else if n, err := strconv.Atoi(unit.Status); err == nil {
		switch unit.Code {
		case "killed", "dumped":
			f.Reason = "VM monitor killed by " + signalDescription(n)
		case "exited":
			f.Reason = fmt.Sprintf("VM monitor exited with code %d; cause unknown", n)
		}
	}
	if unit.Result == "oom-kill" {
		f.Reason = "Host out-of-memory killer (oom-kill); " + f.Reason
	}
	return f
}

func signalDescription(n int) string {
	s := fmt.Sprintf("signal %d", n)
	if name := unix.SignalName(syscall.Signal(n)); name != "" {
		s += " (" + name + ")"
	}
	return s
}

// AgentOOM is called only for a SIGKILL while the guest lives. Neither an
// earlier kill in this VM nor a kill of another process explains it.
func (r *Runtime) AgentOOM(ctx context.Context, id runtime.ID, pid int) (runtime.Failure, error) {
	key, ok := vmKey(id)
	if !ok || pid <= 0 {
		return runtime.Failure{}, nil
	}
	if _, remote := r.onHost(id); remote {
		return runtime.Failure{}, nil
	}
	e := r.vms
	unlock, err := e.lockCtx(ctx, key)
	if err != nil {
		return runtime.Failure{}, err
	}
	defer unlock()
	rec, err := e.load(key)
	if err != nil || !rec.Booted || rec.Exited {
		return runtime.Failure{}, err
	}
	victims, _ := fileTail(e.path(key, consoleLog+".oom"), victimBytes)
	if !recentVictim(victims, pid, time.Now()) {
		return runtime.Failure{}, nil
	}
	console, err := e.failureConsole(rec)
	if err != nil {
		return runtime.Failure{}, err
	}
	victim := ": Killed process " + strconv.Itoa(pid) + " ("
	line := kernelLine(console, "Memory cgroup out of memory"+victim, "Out of memory"+victim)
	if line == "" {
		return runtime.Failure{}, nil
	}
	reason := "Agent killed: guest ran out of memory"
	if strings.HasPrefix(line, "Memory cgroup") {
		reason = "Agent killed: session memory limit reached"
	}
	return runtime.Failure{Reason: reason, Evidence: line}, nil
}

// Keep only a bounded printable line. No console text enters Reason.
func kernelLine(console []byte, prefixes ...string) string {
	var match []byte
	for line := range bytes.Lines(console) {
		for _, prefix := range prefixes {
			if bytes.HasPrefix(line, []byte(prefix)) {
				match = line
				break
			}
		}
	}
	match = bytes.TrimRight(match, "\r\n")
	return strings.Map(func(r rune) rune {
		if !unicode.IsPrint(r) {
			return ' '
		}
		return r
	}, string(match[:min(len(match), 1024)]))
}

// The two files are consecutive bytes, not necessarily complete lines.
// Join before masking: a secret or a kernel message can straddle rotation.
func (e *engine) failureConsole(rec *record) ([]byte, error) {
	path := e.path(rec.Key, consoleLog)
	var secrets []string
	limit := runtime.ConsoleTailBytes
	if len(rec.SecretEnv) != 0 {
		env, err := e.env(rec)
		if err != nil {
			return nil, err
		}
		secrets = runtime.SecretValues(rec.SecretEnv, env)
		limit += runtime.MaskOverlap(secrets)
	}
	data, cut := fileTail(path, limit)
	if left := limit - len(data); left > 0 {
		previous, truncated := fileTail(path+".1", left)
		if len(previous) > 0 {
			data, cut = append(previous, data...), truncated
		}
	}
	if len(secrets) != 0 && len(data) != 0 {
		masked := runtime.MaskSecrets(string(data), cut || len(data) == limit, secrets)
		data = []byte(masked[max(0, len(masked)-runtime.ConsoleTailBytes):])
	}
	return data, nil
}

// The unit can replace these files. Never follow a link, block opening a
// FIFO, or allocate according to an untrusted file size.
func fileTail(path string, limit int) ([]byte, bool) {
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, false
	}
	defer func() { _ = f.Close() }()
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Size() == 0 {
		return nil, false
	}
	off := max(0, info.Size()-int64(limit))
	data := make([]byte, info.Size()-off)
	n, _ := f.ReadAt(data, off)
	return data[:n], off > 0
}
