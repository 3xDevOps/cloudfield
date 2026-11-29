//go:build integration

package server

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/protocol"
)

// The work agent echoes each typed line as a Standard agent. As a Background
// agent it writes a line a second for 40 seconds and exits 0 only if the file
// then holds exactly those lines, which a restarted or killed agent's does not.
const (
	workTUI      = `echo work-ready; while read -r l; do echo "got:$l"; echo "$l" >> /workspace/typed.log; done`
	workHeadless = `i=0; while [ $i -lt 40 ]; do i=$((i+1)); echo $i >> /workspace/bg.log; sleep 1; done; [ "$(wc -l < /workspace/bg.log)" -eq 40 ]`
)

// TestIntegrationRestartWork pins what a server update applied while people
// and agents are working does to the work an idle update waits for: a
// Standard session with a terminal attached, a Background session, an SSH
// connection into a session, a member's connection and a launch in flight.
// It stops the real server as an update does, starts the second build, and
// then repeats the stop with the first build, as a rollback does.
func TestIntegrationRestartWork(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Minute)
	defer cancel()
	e := newSoakEnv(ctx, t)
	e.start(t)
	e.seedRepo(t)
	if err := e.call(protocol.MethodAgentRegister, protocol.AgentRegisterParams{Definition: protocol.AgentDefinition{
		Name: "work", Executable: "sh",
		TUIArgs: []string{"sh", "-c", workTUI}, HeadlessArgs: []string{"sh", "-c", workHeadless},
	}}, nil); err != nil {
		t.Fatalf("agent.register: %v", err)
	}
	launch := func(mode domain.LaunchMode, task, key string) (protocol.Run, error) {
		var out protocol.RunResult
		err := e.call(protocol.MethodRunLaunch, protocol.RunLaunchParams{
			WorkspaceID: string(e.ws.ID), Task: task, Harness: "work", Mode: string(mode), IdempotencyKey: key,
		}, &out)
		return out.Run, err
	}
	status := func(id string) string {
		var out protocol.RunResult
		if err := e.call(protocol.MethodRunGet, protocol.RunIDParams{RunID: id}, &out); err != nil {
			return "error: " + err.Error()
		}
		return out.Run.Status + " " + out.Run.Reason
	}
	var runs []string
	t.Cleanup(func() {
		for _, id := range runs {
			_, _ = dockerOut("rm", "-f", containerName(id))
		}
	})

	standard, err := launch(domain.LaunchTUI, "echo what is typed", "")
	if err != nil {
		t.Fatalf("launch the Standard session: %v", err)
	}
	runs = append(runs, standard.ID)
	member, err := e.dial()
	if err != nil {
		t.Fatal(err)
	}
	defer member.Close() //nolint:errcheck // the restart closes it
	att := openAttach(t, member, standard.ID)
	att.waitOutput(t, "work-ready")
	typeLine := func(a *attachConn, line string) error {
		_, werr := a.stdin.Write([]byte(line + "\n"))
		return werr
	}
	if err = typeLine(att, "before"); err != nil {
		t.Fatalf("type before the update: %v", err)
	}
	att.waitOutput(t, "got:before")

	background, err := launch(domain.LaunchHeadless, "count", "")
	if err != nil {
		t.Fatalf("launch the Background session: %v", err)
	}
	runs = append(runs, background.ID)
	waitFor(t, time.Minute, "the Background session's first line", func() bool {
		out, ferr := containerFile(background.ID, "/workspace/bg.log")
		return ferr == nil && out != ""
	})
	probeBackground := func(when string) {
		lines, _ := containerFile(background.ID, "/workspace/bg.log")
		t.Logf("Background session %s: %d lines, %s", when, len(strings.Fields(lines)), status(background.ID))
	}
	identity := map[string]soakContainer{
		standard.ID: containerIdentity(t, standard.ID), background.ID: containerIdentity(t, background.ID),
	}

	user := newSSHUser(t, buildCLIBinary(t), e.addr, e.keyPath)
	sshCmd := user.command("ssh", standard.ID+".aether", "echo ssh-open; sleep 600")
	sshOut := &strings.Builder{}
	sshCmd.Stdout, sshCmd.Stderr = sshOut, sshOut
	if err = sshCmd.Start(); err != nil {
		t.Fatal(err)
	}
	sshDone := make(chan error, 1)
	go func() { sshDone <- sshCmd.Wait() }()
	waitFor(t, time.Minute, "the SSH connection into the session", func() bool {
		return strings.Contains(sshOut.String(), "ssh-open")
	})

	// A launch the stop lands in: the call is on the wire when the server
	// is told to stop.
	type launched struct {
		run protocol.Run
		err error
	}
	inFlight := make(chan launched, 1)
	go func() {
		r, lerr := launch(domain.LaunchTUI, "launched as the update applies", "work-in-flight")
		inFlight <- launched{r, lerr}
	}()
	time.Sleep(150 * time.Millisecond)

	probeBackground("before the update")
	down := time.Now()
	e.term(t)
	stopped := time.Since(down)

	// While the server is down.
	select {
	case werr := <-sshDone:
		t.Logf("SSH into the session during the update: the client exited (%v): %s", werr, strings.TrimSpace(sshOut.String()))
	case <-time.After(20 * time.Second):
		t.Errorf("the SSH connection into the session outlived the server process")
		_ = sshCmd.Process.Kill()
	}
	if !waitUntil(10*time.Second, func() bool { att.mu.Lock(); defer att.mu.Unlock(); return att.eof }) {
		t.Errorf("the attached terminal's stream outlived the server process")
	}
	if _, _, merr := member.SendRequest("keepalive@openssh.com", true, nil); merr == nil {
		t.Errorf("the member's connection outlived the server process")
	}
	flight := <-inFlight
	t.Logf("launch in flight when the server stopped: run=%q err=%v", flight.run.ID, flight.err)
	if out, derr := dockerOut("exec", containerName(standard.ID), "sh", "-c", "echo typed-while-down >> /workspace/down.log"); derr != nil {
		t.Errorf("the Standard session's sandbox did not answer while the server was down: %v (%s)", derr, out)
	}

	copyExecutable(t, e.binB, e.installed)
	e.start(t)
	t.Logf("update: the server took %s to stop and was back %s after the signal", stopped.Round(time.Millisecond), time.Since(down).Round(time.Millisecond))

	for id, was := range identity {
		if now := containerIdentity(t, id); now != was {
			t.Errorf("session %s: its sandbox changed across the update: %+v, was %+v", id, now, was)
		}
	}
	// The same launch asked again with its key, as a client that lost the
	// answer would.
	again, aerr := launch(domain.LaunchTUI, "launched as the update applies", "work-in-flight")
	t.Logf("the launch in flight, asked again with its key: run=%q err=%v", again.ID, aerr)
	if again.ID != "" {
		runs = append(runs, again.ID)
		t.Logf("its session after the update: %s", status(again.ID))
	}
	if flight.run.ID != "" && flight.run.ID != again.ID {
		runs = append(runs, flight.run.ID)
		t.Logf("the session the first answer named: %s", status(flight.run.ID))
		if again.ID != "" {
			t.Errorf("the launch asked again with its key started a second session: %s then %s", flight.run.ID, again.ID)
		}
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
	if out, _, code := user.run("", "ssh", standard.ID+".aether", "echo ssh-again"); code != 0 || !strings.Contains(out, "ssh-again") {
		t.Errorf("SSH into the session after the update exited %d: %s", code, out)
	}

	probeBackground("after the update")
	// A rollback is a second stop, onto the previous build.
	e.restart("rollback", e.term, e.swapTo(e.binA))(t, e)
	probeBackground("after the rollback")
	att = reattach("after the rollback")
	if err = typeLine(att, "rolled-back"); err != nil {
		t.Fatalf("type after the rollback: %v", err)
	}
	att.waitOutput(t, "got:rolled-back")
	typed, _ := containerFile(standard.ID, "/workspace/typed.log")
	if strings.Join(strings.Fields(typed), " ") != "before after rolled-back" {
		t.Errorf("the Standard agent read %q, want every typed line once", typed)
	}

	waitFor(t, 2*time.Minute, "the Background session to end", func() bool {
		return !strings.HasPrefix(status(background.ID), string(domain.RunRunning))
	})
	t.Logf("the Background session after both restarts: %s", status(background.ID))
	if s := status(background.ID); !strings.HasPrefix(s, string(domain.RunCompleted)) {
		t.Errorf("the Background session ended %q, want completed", s)
	}
}
