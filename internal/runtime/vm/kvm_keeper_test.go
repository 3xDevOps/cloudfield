//go:build kvm

package vm

import (
	"bufio"
	"context"
	"io"
	"os"
	"path"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/acpkeeper"
	"github.com/cloudfield-ai/cloudfield/internal/coordtransport"
	"github.com/cloudfield-ai/cloudfield/internal/runtime"
)

// TestKVMKeeperStartsTheAgentFromTheHome starts an agent CLI from
// ~/.local/bin, where every agent installs, under its keeper as the
// scheduler does: a root managed exec of the staged binary that starts the
// agent as the session's user.
func TestKVMKeeperStartsTheAgentFromTheHome(t *testing.T) {
	e := kvmEngine(t)
	home := filepath.Join(e.root, "..", "src-keeper")
	t.Cleanup(func() { _ = os.RemoveAll(home) })
	writeHome(t, home, map[string]string{".local/bin/fake-agent": "#!/bin/sh\necho \"$(id -u) $PATH\" > \"$HOME/agent-ran\"\nexec sleep infinity\n"})
	if err := os.Chmod(filepath.Join(home, ".local", "bin", "fake-agent"), 0o755); err != nil {
		t.Fatal(err)
	}
	kvmUserSession(t, e, "run-keeper", runtime.Mount{HostPath: home, ContainerPath: "/root"},
		runtime.Mount{HostPath: e.cfg.Helper, ContainerPath: coordtransport.CLIPath, ReadOnly: true, Kind: runtime.MountServerBinary})
	m, err := e.startManagedExec(t.Context(), "run-keeper", runtime.ExecSpec{
		Argv: acpkeeper.ServeArgv(coordtransport.CLIPath, path.Join(acpkeeper.SocketRoot, "test", "keeper.sock"), sessionUser, []string{"fake-agent"}),
		User: "0", CreationKey: "acp-test",
	}, false)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = m.Stop(context.Background(), 0)
		_ = m.Detach()
	})
	att := m.Attachment()
	if _, err = io.WriteString(att.Stdin(), "token\n"); err != nil {
		t.Fatal(err)
	}
	if line, _ := bufio.NewReader(att.Stdout()).ReadString('\n'); line != "ready\n" {
		stderr, _ := io.ReadAll(att.Stderr())
		t.Fatalf("the keeper answered %q: %s", line, stderr)
	}
	want := "1000 /root/.local/bin:"
	for start := time.Now(); ; time.Sleep(100 * time.Millisecond) {
		ran, _ := os.ReadFile(filepath.Join(home, "agent-ran"))
		if strings.HasPrefix(string(ran), want) {
			break
		}
		if time.Since(start) > 10*time.Second {
			t.Fatalf("the agent wrote %q, want %q...", ran, want)
		}
	}
}

// TestKVMShutdownLetsGoOfAFrozenVMsKeeper lets go of an agent's keeper as a
// server shutdown does, in a VM the memory brake froze: the detach waits 3
// seconds for an answer that never comes, then the close ends the attachment
// without waiting for the guest to take the detach. It closes the client a
// second time, as a shutdown closes a terminal's, which must not wait again.
func TestKVMShutdownLetsGoOfAFrozenVMsKeeper(t *testing.T) {
	e := kvmEngine(t)
	const key = "run-keeper-frozen"
	kvmUserSession(t, e, key, runtime.Mount{HostPath: e.cfg.Helper, ContainerPath: coordtransport.CLIPath, ReadOnly: true, Kind: runtime.MountServerBinary})
	socket := path.Join(acpkeeper.SocketRoot, "frozen", "keeper.sock")
	keeper, err := e.startManagedExec(t.Context(), key, runtime.ExecSpec{
		Argv: acpkeeper.ServeArgv(coordtransport.CLIPath, socket, sessionUser, []string{"sleep", "infinity"}),
		User: "0", CreationKey: "acp-frozen",
	}, false)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = io.WriteString(keeper.Attachment().Stdin(), "token\n"); err != nil {
		t.Fatal(err)
	}
	if line, _ := bufio.NewReader(keeper.Attachment().Stdout()).ReadString('\n'); line != "ready\n" {
		t.Fatalf("the keeper answered %q", line)
	}
	_ = keeper.Detach()
	conn, err := e.dialSocket(t.Context(), execPlace{key: key}, socket)
	if err != nil {
		t.Fatal(err)
	}
	client, err := acpkeeper.Attach(t.Context(), conn, acpkeeper.Hello{Gen: 1, Token: "token"})
	if err != nil {
		t.Fatal(err)
	}
	froze, err := e.freeze(key)
	if !froze || err != nil {
		t.Fatalf("freeze = %v, %v", froze, err)
	}
	t.Cleanup(func() { _ = e.thaw(key) })

	start := time.Now()
	detached := make(chan error, 1)
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		detachErr := client.Detach(ctx)
		_ = client.Close()
		_ = client.Close()
		detached <- detachErr
	}()
	select {
	case err = <-detached:
		if err == nil {
			t.Fatal("the frozen guest confirmed the detach")
		}
	case <-time.After(12 * time.Second):
		t.Fatal("letting go of the frozen VM's keeper still waits after 12 seconds")
	}
	t.Logf("let go of the frozen VM's keeper in %s", time.Since(start).Round(time.Millisecond))
}

// TestKVMWakeReachesTheKeeperWithoutStartingAProcess saves and restores a VM
// whose agent runs under a keeper, then does what a wake does: it proves
// that the keeper's exec is the one it started and attaches to the keeper
// as the next generation. The staged binary is made unusable first, so
// neither step can have started a process of it.
func TestKVMWakeReachesTheKeeperWithoutStartingAProcess(t *testing.T) {
	e := kvmEngine(t)
	const key = "run-keeper-wake"
	kvmSession(t, e, key, runtime.Mount{HostPath: e.cfg.Helper, ContainerPath: coordtransport.CLIPath, ReadOnly: true, Kind: runtime.MountServerBinary})
	socket := path.Join(acpkeeper.SocketRoot, "wake", "keeper.sock")
	keeper, err := e.startManagedExec(t.Context(), key, runtime.ExecSpec{
		Argv: acpkeeper.ServeArgv(coordtransport.CLIPath, socket, "", []string{"sleep", "infinity"}),
		User: "0", CreationKey: "acp-wake",
	}, false)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = io.WriteString(keeper.Attachment().Stdin(), "token\n"); err != nil {
		t.Fatal(err)
	}
	if line, _ := bufio.NewReader(keeper.Attachment().Stdout()).ReadString('\n'); line != "ready\n" {
		t.Fatalf("the keeper answered %q", line)
	}
	_ = keeper.Detach()
	attach := func(gen uint64) *acpkeeper.Client {
		t.Helper()
		conn, dialErr := e.dialSocket(t.Context(), execPlace{key: key}, socket)
		if dialErr != nil {
			t.Fatal(dialErr)
		}
		client, attachErr := acpkeeper.Attach(t.Context(), conn, acpkeeper.Hello{Gen: gen, Token: "token"})
		if attachErr != nil {
			t.Fatal(attachErr)
		}
		return client
	}
	first := attach(1)
	if err = first.Detach(t.Context()); err != nil {
		t.Fatal(err)
	}
	_ = first.Close()
	if code, _, stderr, execErr := e.exec(t.Context(), key, []string{"mount", "--bind", "/dev/null", coordtransport.CLIPath}, ""); execErr != nil || code != 0 {
		t.Fatalf("hide the staged binary: exit %d, %v: %s", code, execErr, stderr)
	}
	if err = e.save(t.Context(), key); err != nil {
		t.Fatal(err)
	}
	if err = e.restore(t.Context(), key); err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	if _, err = e.recoverExec(t.Context(), key, keeper.Identity()); err != nil {
		t.Fatalf("prove the keeper's exec after the restore: %v", err)
	}
	recovered := time.Since(start)
	second := attach(2)
	t.Logf("after the restore: keeper exec proved in %s, attached %s later", recovered.Round(100*time.Microsecond), (time.Since(start) - recovered).Round(100*time.Microsecond))
	_ = second.Close()
}
