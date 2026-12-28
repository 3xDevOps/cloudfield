//go:build kvm && integration

package scheduler

import (
	"bufio"
	"context"
	"errors"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/coordtransport"
	"github.com/cloudfield-ai/cloudfield/internal/runtime"
)

// answerOn binds name in dir as the Assistant's listeners do, replacing
// what is there, and answers each line with "<name> answered".
func answerOn(t *testing.T, dir, name string) net.Listener {
	t.Helper()
	p := filepath.Join(dir, name)
	if err := os.Remove(p); err != nil && !errors.Is(err, os.ErrNotExist) {
		t.Fatal(err)
	}
	ln, err := net.ListenUnix("unix", &net.UnixAddr{Name: p, Net: "unix"})
	if err != nil {
		t.Fatal(err)
	}
	ln.SetUnlinkOnClose(false)
	if err = os.Chmod(p, 0o666); err != nil {
		t.Fatal(err)
	}
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go func() {
				defer func() { _ = conn.Close() }()
				if _, err := bufio.NewReader(conn).ReadString('\n'); err == nil {
					_, _ = conn.Write([]byte(name + " answered\n"))
				}
			}()
		}
	}()
	return ln
}

// TestKVMReadyAssistantVMReachesEverySocket prepares a ready VM while the
// conversation's socket alone is bound, runs a one-off in it that calls
// over one-off.sock, then prepares the next ready VM after that one-off
// and runs a conversation turn in it that calls over assistant.sock. Both
// calls are answered, and the egress forwarder reaches egress.sock in both.
func TestKVMReadyAssistantVMReachesEverySocket(t *testing.T) {
	assistantDir := assistantTempDir(t)
	proxy := &recordingEgress{}
	e, _ := kvmScheduler(t, func(c *Config) {
		c.AssistantDir = assistantDir
		c.AssistantSandbox = true
		c.AssistantEgress = proxy
		_, c.AssistantIssuer = newFakeIssuer(t)
	})
	withCoordination(t, e)
	ctx := t.Context()
	member := e.member.ID
	seedHome(t, AssistantHomeDir(assistantDir, member), map[string]string{".claude/.credentials.json": assistantSignIn})
	if err := e.sched.markAssistantSignIn(member, "claude"); err != nil {
		t.Fatal(err)
	}
	seedAssistantInstall(t, assistantDir, member, "claude", "#!/bin/sh\nexec cat\n")
	t.Cleanup(func() {
		cctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
		defer cancel()
		if err := e.sched.RemoveAssistant(cctx, member); err != nil {
			t.Logf("RemoveAssistant: %v", err)
		}
	})
	dir := AssistantSocketDir(assistantDir, member)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	call := func(socket, key string) []string {
		t.Helper()
		script := coordtransport.BinaryPath + ` egress-forward --listen 127.0.0.1:4000 --socket ` + coordtransport.AssistantMountDir + "/" + socket + ` &
sleep 1
exec 3<>/dev/tcp/127.0.0.1/4000 && echo call >&3 && head -n1 <&3
exec 4<>/dev/tcp/127.0.0.1/3128 && printf 'CONNECT api.anthropic.com:443 HTTP/1.1\r\nHost: api.anthropic.com:443\r\n\r\n' >&4 && head -n1 <&4
exec cat`
		exec, err := e.sched.StartAssistantExec(ctx, member, "claude", "", runtime.ExecSpec{Argv: []string{"/bin/bash", "-c", script}, CreationKey: key}, func() {})
		if err != nil {
			t.Fatalf("StartAssistantExec: %v", err)
		}
		defer func() {
			_, _ = exec.Stop(context.Background(), time.Second)
			_ = exec.Detach()
		}()
		out := bufio.NewReader(exec.Attachment().Stdout())
		var lines []string
		for range 2 {
			line, readErr := out.ReadString('\n')
			if readErr != nil {
				t.Fatalf("read the VM: %v (so far %q)", readErr, lines)
			}
			lines = append(lines, strings.TrimSpace(line))
		}
		return lines
	}

	conversation := answerOn(t, dir, AssistantToolSocket)
	if err := e.sched.PrepareAssistantContainer(ctx, member); err != nil {
		t.Fatalf("prepare a VM during the conversation: %v", err)
	}
	_ = conversation.Close()
	oneOff := answerOn(t, dir, AssistantOneOffSocket)
	lines := call(AssistantOneOffSocket, "assistant-kvm-one-off")
	_ = oneOff.Close()
	if lines[0] != AssistantOneOffSocket+" answered" || !strings.Contains(lines[1], "403") {
		t.Errorf("the one-off in the VM prepared during the conversation: %q", lines)
	}

	if err := e.sched.PrepareAssistantContainer(ctx, member); err != nil {
		t.Fatalf("prepare a VM after the one-off: %v", err)
	}
	conversation = answerOn(t, dir, AssistantToolSocket)
	defer func() { _ = conversation.Close() }()
	lines = call(AssistantToolSocket, "assistant-kvm-turn")
	if lines[0] != AssistantToolSocket+" answered" || !strings.Contains(lines[1], "403") {
		t.Errorf("the turn in the VM prepared after the one-off: %q", lines)
	}
	if got := len(proxy.seen()); got != 2 {
		t.Errorf("egress.sock saw %d CONNECTs, want one from each VM", got)
	}
}
