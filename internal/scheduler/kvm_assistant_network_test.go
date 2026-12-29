//go:build kvm && integration

package scheduler

import (
	"bufio"
	"context"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/runtime"
)

// TestKVMAssistantNetworkRule is TestIntegrationAssistantNetworkRule for a
// session VM: with the sandbox on, the VM has lo alone, a direct
// connection fails, and the forwarder carries a CONNECT to egress.sock.
func TestKVMAssistantNetworkRule(t *testing.T) {
	assistantDir, err := os.MkdirTemp("", "kan-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(assistantDir) })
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
	if err = e.sched.markAssistantSignIn(member, "claude"); err != nil {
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
	script := `ls /sys/class/net | tr '\n' ' '; echo
timeout 5 bash -c 'exec 3<>/dev/tcp/1.1.1.1/443' && echo direct-connected || echo direct-refused
exec 3<>/dev/tcp/127.0.0.1/3128 && printf 'CONNECT api.anthropic.com:443 HTTP/1.1\r\nHost: api.anthropic.com:443\r\n\r\n' >&3 && head -n1 <&3
exec cat`
	exec, err := e.sched.StartAssistantExec(ctx, member, "claude", "", runtime.ExecSpec{Argv: []string{"/bin/bash", "-c", script}, CreationKey: "assistant-kvm-network"}, func() {})
	if err != nil {
		t.Fatalf("StartAssistantExec: %v", err)
	}
	defer func() {
		_, _ = exec.Stop(context.Background(), time.Second)
		_ = exec.Detach()
	}()
	out := bufio.NewReader(exec.Attachment().Stdout())
	var lines []string
	for range 3 {
		line, readErr := out.ReadString('\n')
		if readErr != nil {
			t.Fatalf("read the VM: %v (so far %q)", readErr, lines)
		}
		lines = append(lines, strings.TrimSpace(line))
	}
	if lines[0] != "lo" {
		t.Errorf("interfaces %q, want lo alone", lines[0])
	}
	if lines[1] != "direct-refused" {
		t.Errorf("a direct connection from the VM: %q", lines[1])
	}
	if !strings.Contains(lines[2], "403") || !slices.Equal(proxy.seen(), []string{"CONNECT api.anthropic.com:443"}) {
		t.Errorf("through the forwarder: %q, recorded %v", lines[2], proxy.seen())
	}
}
