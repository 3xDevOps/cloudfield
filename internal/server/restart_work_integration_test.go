//go:build integration

package server

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/protocol"
)

// Each agent appends its shell's PID once when it starts, so a restarted
// agent leaves a second line. The Standard agent records each typed line
// before it acknowledges it. The Background agent writes a numbered line a
// second until the test releases it, records how many it wrote, and exits
// once the test has read them.
const (
	workTUI      = `echo $$ >> /workspace/agent.pid; while read -r l; do echo "$l" >> /workspace/typed.log && echo "got:$l"; done`
	workHeadless = `echo $$ >> /workspace/bg.pid; i=0; while [ ! -e /workspace/bg.release ]; do i=$((i+1)); echo $i >> /workspace/bg.log; sleep 1; done; echo $i > /workspace/bg.done; while [ ! -e /workspace/bg.ack ]; do sleep 0.2; done`
	// workHold holds a launch in its setup script, after its session and
	// the receipt of its idempotency key are recorded.
	workHold     = `: > /tmp/held; while :; do sleep 1; done`
	inFlightTask = "launched as the update applies"
)

// TestIntegrationRestartWork pins what a server update applied while people
// and agents are working does to the work an idle update waits for: a
// Standard session with a terminal attached, a Background session, an SSH
// connection into a session, a member's connection and a launch held in
// the workspace setup script. It stops the real server as an update does,
// starts the second build, and then repeats the stop with the first build,
// as a rollback does. A launch the stop catches before its session is
// recorded is not covered.
func TestIntegrationRestartWork(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Minute)
	defer cancel()
	e := newSoakEnv(ctx, t)
	e.start(t)
	e.seedRepo(t)
	user := newSSHUser(t, buildCLIBinary(t), e.addr, e.keyPath)
	if err := e.call(protocol.MethodAgentRegister, protocol.AgentRegisterParams{Definition: protocol.AgentDefinition{
		Name: "work", Executable: "sh",
		TUIArgs: []string{"sh", "-c", workTUI}, HeadlessArgs: []string{"sh", "-c", workHeadless},
	}}, nil); err != nil {
		t.Fatalf("agent.register: %v", err)
	}
	launch := func(mode domain.LaunchMode, task, key string) (protocol.RunLaunchResult, error) {
		var out protocol.RunLaunchResult
		err := e.call(protocol.MethodRunLaunch, protocol.RunLaunchParams{
			WorkspaceID: string(e.ws.ID), Task: task, Harness: "work", Mode: string(mode), IdempotencyKey: key,
		}, &out)
		return out, err
	}
	status := func(id string) string {
		var out protocol.RunResult
		if err := e.call(protocol.MethodRunGet, protocol.RunIDParams{RunID: id}, &out); err != nil {
			return "error: " + err.Error()
		}
		return out.Run.Status + " " + out.Run.Reason
	}
	list := func() ([]protocol.Run, error) {
		var out protocol.RunListResult
		err := e.call(protocol.MethodRunList, protocol.RunListParams{WorkspaceID: string(e.ws.ID)}, &out)
		return out.Runs, err
	}
	setupScript := func(script string) {
		if err := e.call(protocol.MethodWorkspaceEnvironmentSet, protocol.WorkspaceEnvironmentSetParams{
			WorkspaceID: string(e.ws.ID), SetupScript: &script,
		}, nil); err != nil {
			t.Fatalf("workspace.environment.set: %v", err)
		}
	}
	fileLines := func(id, path string) []string {
		out, err := containerFile(id, path)
		if err != nil || out == "" {
			return nil
		}
		return strings.Split(out, "\n")
	}
	var runs []string
	t.Cleanup(func() {
		listed, _ := list()
		for _, r := range listed {
			runs = append(runs, r.ID)
		}
		for _, id := range runs {
			_, _ = dockerOut("rm", "-f", containerName(id))
		}
	})

	started, err := launch(domain.LaunchTUI, "echo what is typed", "")
	if err != nil {
		t.Fatalf("launch the Standard session: %v", err)
	}
	standard := started.Run
	runs = append(runs, standard.ID)
	member, err := e.dial()
	if err != nil {
		t.Fatal(err)
	}
	defer member.Close() //nolint:errcheck // the restart closes it
	att := openAttach(t, member, standard.ID)
	// Not a line the agent prints: the attached stream can lack what it
	// printed as it started.
	waitFor(t, time.Minute, "the Standard agent to start", func() bool {
		return len(fileLines(standard.ID, "/workspace/agent.pid")) > 0
	})
	typeLine := func(a *attachConn, line string) error {
		_, werr := a.stdin.Write([]byte(line + "\n"))
		return werr
	}
	if err = typeLine(att, "before"); err != nil {
		t.Fatalf("type before the update: %v", err)
	}
	att.waitOutput(t, "got:before")

	started, err = launch(domain.LaunchHeadless, "count", "")
	if err != nil {
		t.Fatalf("launch the Background session: %v", err)
	}
	background := started.Run
	runs = append(runs, background.ID)
	waitFor(t, time.Minute, "the Background session's first line", func() bool {
		return len(fileLines(background.ID, "/workspace/bg.log")) > 0
	})
	requireBackgroundRunning := func(when string) {
		n := len(fileLines(background.ID, "/workspace/bg.log"))
		if !waitUntil(10*time.Second, func() bool { return len(fileLines(background.ID, "/workspace/bg.log")) > n }) {
			t.Fatalf("the Background session stopped writing %s: %d lines, %s", when, n, status(background.ID))
		}
	}
	identity := map[string]soakContainer{
		standard.ID: containerIdentity(t, standard.ID), background.ID: containerIdentity(t, background.ID),
	}
	requireSameSandboxes := func(when string) {
		for id, was := range identity {
			if now := containerIdentity(t, id); now != was {
				t.Errorf("session %s: its sandbox changed %s: %+v, was %+v", id, when, now, was)
			}
		}
	}

	sshCtx, sshCancel := context.WithCancel(ctx)
	sshCmd := exec.CommandContext(sshCtx, "ssh", "-F", user.config, standard.ID+".aether",
		`echo ssh-open; while read -r l; do echo "ssh:$l"; done`)
	sshCmd.Env = user.env
	sshIn, err := sshCmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	sshOutR, sshOutW := io.Pipe()
	var sshErrOut strings.Builder
	sshCmd.Stdout, sshCmd.Stderr = sshOutW, &sshErrOut
	if err = sshCmd.Start(); err != nil {
		t.Fatal(err)
	}
	var sshErr error
	sshExited := make(chan struct{})
	go func() {
		sshErr = sshCmd.Wait()
		_ = sshOutW.Close()
		close(sshExited)
	}()
	t.Cleanup(func() { sshCancel(); <-sshExited })
	sshLines := make(chan string, 16)
	go func() {
		s := bufio.NewScanner(sshOutR)
		for s.Scan() {
			sshLines <- s.Text()
		}
		close(sshLines)
	}()
	sshLine := func(want string) error {
		timeout := time.After(time.Minute)
		for {
			select {
			case l, ok := <-sshLines:
				if !ok {
					<-sshExited
					return fmt.Errorf("ssh exited (%v) before %q: %s", sshErr, want, sshErrOut.String())
				}
				if l == want {
					return nil
				}
			case <-timeout:
				return fmt.Errorf("no %q from ssh within a minute", want)
			}
		}
	}
	if err = sshLine("ssh-open"); err != nil {
		t.Fatalf("SSH into the session: %v", err)
	}

	setupScript(workHold)
	type launched struct {
		res protocol.RunLaunchResult
		err error
	}
	inFlight := make(chan launched, 1)
	go func() {
		r, lerr := launch(domain.LaunchTUI, inFlightTask, "work-in-flight")
		inFlight <- launched{r, lerr}
	}()
	var held string
	waitFor(t, time.Minute, "the launch to be held in its setup script", func() bool {
		listed, _ := list()
		for _, r := range listed {
			if r.Task == inFlightTask {
				held = r.ID
			}
		}
		if held == "" {
			return false
		}
		_, ferr := containerFile(held, "/tmp/held")
		return ferr == nil
	})
	runs = append(runs, held)

	requireBackgroundRunning("before the update")
	if _, err = io.WriteString(sshIn, "ping\n"); err != nil {
		t.Fatalf("write to ssh: %v", err)
	}
	if err = sshLine("ssh:ping"); err != nil {
		t.Fatalf("SSH into the session before the update: %v", err)
	}
	select {
	case f := <-inFlight:
		t.Fatalf("the held launch answered before the stop: %+v, %v", f.res.Run, f.err)
	default:
	}
	down := time.Now()
	e.term(t)
	stopped := time.Since(down)

	// While the server is down.
	select {
	case <-sshExited:
		if sshErr == nil {
			t.Errorf("ssh into the session exited 0 when the server stopped, want a dropped connection")
		}
		t.Logf("SSH into the session during the update: the client exited (%v): %s", sshErr, strings.TrimSpace(sshErrOut.String()))
	case <-time.After(20 * time.Second):
		t.Errorf("the SSH connection into the session outlived the server process")
	}
	if !waitUntil(10*time.Second, func() bool { att.mu.Lock(); defer att.mu.Unlock(); return att.eof }) {
		t.Errorf("the attached terminal's stream outlived the server process")
	}
	if _, _, merr := member.SendRequest("keepalive@openssh.com", true, nil); merr == nil {
		t.Errorf("the member's connection outlived the server process")
	}
	flight := <-inFlight
	t.Logf("held launch when the server stopped: run=%q err=%v", flight.res.Run.ID, flight.err)
	if flight.err == nil && flight.res.Run.ID != held {
		t.Errorf("the held launch answered session %q, want %s", flight.res.Run.ID, held)
	}
	if out, derr := dockerOut("exec", containerName(standard.ID), "sh", "-c", "echo typed-while-down >> /workspace/down.log"); derr != nil {
		t.Errorf("the Standard session's sandbox did not answer while the server was down: %v (%s)", derr, out)
	}

	copyExecutable(t, e.binB, e.installed)
	e.start(t)
	t.Logf("update: the server took %s to stop and was back %s after the signal", stopped.Round(time.Millisecond), time.Since(down).Round(time.Millisecond))
	requireSameSandboxes("across the update")

	// The same launch asked again with its key, as a client that lost the
	// answer would. With the hold gone, a retry the key did not replay
	// starts a second session.
	setupScript("")
	again, aerr := launch(domain.LaunchTUI, inFlightTask, "work-in-flight")
	if aerr != nil {
		t.Errorf("the held launch asked again with its key: %v", aerr)
	} else {
		runs = append(runs, again.Run.ID)
		if !again.Replayed || again.Run.ID != held || again.Run.Status != string(domain.RunFailed) {
			t.Errorf("the held launch asked again with its key answered run=%s replayed=%v status=%s %s, want %s replayed and failed",
				again.Run.ID, again.Replayed, again.Run.Status, again.Run.Reason, held)
		}
	}
	listed, err := list()
	if err != nil {
		t.Fatalf("run.list: %v", err)
	}
	var sessions []string
	for _, r := range listed {
		if r.Task == inFlightTask {
			sessions = append(sessions, r.ID+" "+r.Status)
		}
	}
	if len(sessions) != 1 {
		t.Errorf("the held launch has %d sessions after its retry, want 1: %v", len(sessions), sessions)
	}

	reattach := func(what string) *attachConn {
		var a *attachConn
		waitFor(t, time.Minute, "the terminal to attach again "+what, func() bool {
			c, derr := e.dial()
			if derr != nil {
				return false
			}
			t.Cleanup(func() { _ = c.Close() })
			a, derr = tryAttach(t, c, standard.ID)
			return derr == nil
		})
		return a
	}
	att = reattach("after the update")
	if err = typeLine(att, "after"); err != nil {
		t.Fatalf("type after the update: %v", err)
	}
	att.waitOutput(t, "got:after")
	if s := status(standard.ID); !strings.HasPrefix(s, string(domain.RunRunning)) {
		t.Errorf("the Standard session after the update is %q, want running", s)
	}
	oneShot, oneShotCancel := context.WithTimeout(ctx, time.Minute)
	sshAgain := exec.CommandContext(oneShot, "ssh", "-F", user.config, standard.ID+".aether", "echo ssh-again")
	sshAgain.Env = user.env
	answer, aerr := sshAgain.CombinedOutput()
	oneShotCancel()
	if aerr != nil || !strings.Contains(string(answer), "ssh-again") {
		t.Errorf("SSH into the session after the update: %v: %s", aerr, answer)
	}

	requireBackgroundRunning("before the rollback")
	// A rollback is a second stop, onto the previous build.
	e.restart("rollback", e.term, e.swapTo(e.binA))(t, e)
	requireSameSandboxes("across the rollback")
	att = reattach("after the rollback")
	if err = typeLine(att, "rolled-back"); err != nil {
		t.Fatalf("type after the rollback: %v", err)
	}
	att.waitOutput(t, "got:rolled-back")
	if typed := fileLines(standard.ID, "/workspace/typed.log"); strings.Join(typed, "|") != "before|after|rolled-back" {
		t.Errorf("the Standard agent recorded %q, want each typed line once", typed)
	}
	if pids := fileLines(standard.ID, "/workspace/agent.pid"); len(pids) != 1 {
		t.Errorf("the Standard agent started %d times, want once: %q", len(pids), pids)
	}

	if out, derr := dockerOut("exec", containerName(background.ID), "touch", "/workspace/bg.release"); derr != nil {
		t.Fatalf("release the Background agent: %v (%s)", derr, out)
	}
	var wrote string
	waitFor(t, time.Minute, "the Background agent to count its lines", func() bool {
		wrote, err = containerFile(background.ID, "/workspace/bg.done")
		return err == nil && wrote != ""
	})
	ticks := fileLines(background.ID, "/workspace/bg.log")
	for i, l := range ticks {
		if l != fmt.Sprint(i+1) {
			t.Errorf("the Background agent's line %d is %q, want %d: %q", i+1, l, i+1, ticks)
			break
		}
	}
	if fmt.Sprint(len(ticks)) != wrote {
		t.Errorf("the Background agent counted %s lines, its file holds %d", wrote, len(ticks))
	}
	if pids := fileLines(background.ID, "/workspace/bg.pid"); len(pids) != 1 {
		t.Errorf("the Background agent started %d times, want once: %q", len(pids), pids)
	}
	if out, derr := dockerOut("exec", containerName(background.ID), "touch", "/workspace/bg.ack"); derr != nil {
		t.Fatalf("let the Background agent exit: %v (%s)", derr, out)
	}
	waitFor(t, time.Minute, "the Background session to end", func() bool {
		return !strings.HasPrefix(status(background.ID), string(domain.RunRunning))
	})
	if s := status(background.ID); !strings.HasPrefix(s, string(domain.RunCompleted)) {
		t.Errorf("the Background session ended %q, want completed", s)
	}
}
