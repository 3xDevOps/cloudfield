//go:build integration

package server

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"path/filepath"
	"testing"
	"time"

	xterm "github.com/gitpod-io/xterm-go"
	"golang.org/x/crypto/ssh"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/store/storetest"
)

// TestIntegrationMasterTerminal drives the member terminal end to end over
// the wired server against real Docker: first open starts the container,
// the shell answers in the member's home, a second tab shares the
// container, the session survives a detach and a server restart with the
// container re-adopted, and terminal.stop tears it down. Plan verification
// item 3.
func TestIntegrationMasterTerminal(t *testing.T) {
	requireBinary(t, "git")
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()

	rt, image, verifyNoLeaks := pickRuntime(t)
	if _, fallback := rt.(*e2eRuntime); fallback {
		t.Skip("the master terminal needs a real shell in the container; Docker daemon unreachable")
	}
	dataDir := filepath.Join(t.TempDir(), "data")
	newServer := func() *Server {
		srv, err := New(ctx, Config{
			DataDir: dataDir, Addr: "127.0.0.1:0", Runtime: rt,
			StandardImage: image,
		})
		if err != nil {
			t.Fatalf("server.New: %v", err)
		}
		return srv
	}
	srv := newServer()

	_, signer := writeClientKey(t)
	member := &domain.Member{
		DisplayName: "Terminal Owner",
		Color:       "#4363d8",
		Role:        domain.RoleSuperAdmin,
	}
	if err := storetest.GitHubMember(ctx, srv.db, member, signer.PublicKey()); err != nil {
		t.Fatalf("seed member: %v", err)
	}

	runDone := make(chan error, 1)
	runCtx, stopServer := context.WithCancel(ctx)
	go func() { runDone <- srv.Run(runCtx) }()
	addr := waitSSHAddr(t, srv)
	client := dialSSH(t, addr, signer)
	ctrl := openControl(t, client)

	// First open starts the container; the shell runs in the member home.
	main := openTerminal(t, client, "main")
	if _, writeErr := main.stdin.Write([]byte("echo home=$HOME\n")); writeErr != nil {
		t.Fatal(writeErr)
	}
	main.waitOutput(t, "home=/root")

	// A second tab shares the same container via exec.
	t2 := openTerminal(t, client, "t2")
	if _, writeErr := t2.stdin.Write([]byte("echo tab-two-ready\n")); writeErr != nil {
		t.Fatal(writeErr)
	}
	t2.waitOutput(t, "tab-two-ready")
	for _, tab := range []*attachConn{main, t2} {
		if _, writeErr := tab.stdin.Write([]byte("sh -c 'printf \"\\033[?1003h\\033[?1006h\"; kill -9 $$'\necho after-$((7*8))\n")); writeErr != nil {
			t.Fatal(writeErr)
		}
		tab.waitOutput(t, "after-56")
		clientScreen := xterm.New(xterm.WithCols(120), xterm.WithRows(30))
		clientScreen.WriteString(tab.output())
		mode := clientScreen.DecPrivateModes().MouseTrackingMode
		clientScreen.Dispose()
		if mode != "" && mode != "NONE" {
			t.Errorf("shell tracks the mouse (%s) after the program was killed", mode)
		}
	}

	var status protocol.TerminalStatusResult
	if err := ctrl.Call(protocol.MethodTerminalStatus, struct{}{}, &status); err != nil {
		t.Fatalf("terminal.status: %v", err)
	}
	if !status.Running || len(status.Tabs) < 2 {
		t.Fatalf("status = %+v, want running with both tabs", status)
	}

	// Detach both tabs, restart the server: the container is re-adopted
	// and the same main session answers a fresh attach.
	main.close()
	t2.close()
	stopServer()
	select {
	case err := <-runDone:
		if err != nil {
			t.Fatalf("server.Run: %v", err)
		}
	case <-time.After(30 * time.Second):
		t.Fatal("server did not shut down")
	}
	if err := srv.Close(); err != nil {
		t.Fatalf("server.Close: %v", err)
	}

	srv = newServer()
	runCtx2, stopServer2 := context.WithCancel(ctx)
	defer stopServer2()
	runDone2 := make(chan error, 1)
	go func() { runDone2 <- srv.Run(runCtx2) }()
	addr = waitSSHAddr(t, srv)
	client = dialSSH(t, addr, signer)
	ctrl = openControl(t, client)

	// Recovery probes the container with a short Wait before adopting it,
	// so the first status calls can race it; poll with a fresh decode.
	deadline := time.Now().Add(30 * time.Second)
	for {
		var fresh protocol.TerminalStatusResult
		if err := ctrl.Call(protocol.MethodTerminalStatus, struct{}{}, &fresh); err != nil {
			t.Fatalf("terminal.status after restart: %v", err)
		}
		if fresh.Running {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("status after restart = %+v, want the re-adopted container running", fresh)
		}
		time.Sleep(200 * time.Millisecond)
	}
	reattached := openTerminal(t, client, "main")
	if _, writeErr := reattached.stdin.Write([]byte("echo back-again\n")); writeErr != nil {
		t.Fatal(writeErr)
	}
	reattached.waitOutput(t, "back-again")
	// A program that exits with mouse tracking on, as a killed TUI does.
	if _, writeErr := reattached.stdin.Write([]byte("printf '\\033[?1003h\\033[?1006h'; echo mouse-$((6*7))\n")); writeErr != nil {
		t.Fatal(writeErr)
	}
	reattached.waitOutput(t, "mouse-42")
	reattached.close()

	// terminal.stop stops the container and keeps it; status reports not running.
	if err := ctrl.Call(protocol.MethodTerminalStop, struct{}{}, nil); err != nil {
		t.Fatalf("terminal.stop: %v", err)
	}
	if err := ctrl.Call(protocol.MethodTerminalStatus, struct{}{}, &status); err != nil {
		t.Fatalf("terminal.status after stop: %v", err)
	}
	if status.Running {
		t.Fatalf("status after stop = %+v, want stopped", status)
	}

	// Reopening starts a new shell, which must not inherit mouse tracking.
	reopened := openTerminal(t, client, "main")
	if _, writeErr := reopened.stdin.Write([]byte("echo reopened-$((2*3))\n")); writeErr != nil {
		t.Fatal(writeErr)
	}
	reopened.waitOutput(t, "reopened-6")
	reopened.close()
	screen := xterm.New(xterm.WithCols(120), xterm.WithRows(30))
	defer screen.Dispose()
	screen.WriteString(reopened.output())
	if mode := screen.DecPrivateModes().MouseTrackingMode; mode != "" && mode != "NONE" {
		t.Fatalf("reopened terminal tracks the mouse (%s) for its new shell", mode)
	}
	if err := ctrl.Call(protocol.MethodTerminalStop, struct{}{}, nil); err != nil {
		t.Fatalf("terminal.stop after reopen: %v", err)
	}

	stopServer2()
	select {
	case err := <-runDone2:
		if err != nil {
			t.Fatalf("server.Run after restart: %v", err)
		}
	case <-time.After(30 * time.Second):
		t.Fatal("restarted server did not shut down")
	}
	verifyNoLeaks(t)
}

// openTerminal opens the cloudfield-terminal subsystem for one tab and returns
// the live stream.
func openTerminal(t *testing.T, client *ssh.Client, tab string) *attachConn {
	t.Helper()
	sess, err := client.NewSession()
	if err != nil {
		t.Fatalf("terminal session: %v", err)
	}
	t.Cleanup(func() { _ = sess.Close() })
	if err = sess.RequestPty("xterm-256color", 30, 120, ssh.TerminalModes{}); err != nil {
		t.Fatalf("pty-req: %v", err)
	}
	stdin, err := sess.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	stdout, err := sess.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err = sess.RequestSubsystem(protocol.SubsystemTerminal); err != nil {
		t.Fatalf("cloudfield-terminal subsystem: %v", err)
	}
	header, err := json.Marshal(protocol.TerminalRequest{Tab: tab})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = stdin.Write(append(header, '\n')); err != nil {
		t.Fatalf("write terminal header: %v", err)
	}
	r := bufio.NewReader(stdout)
	line, err := protocol.ReadLine(r)
	if err != nil {
		t.Fatalf("read terminal ack: %v", err)
	}
	var ack protocol.TerminalResponse
	if err := json.Unmarshal(line, &ack); err != nil || !ack.OK {
		t.Fatalf("terminal ack = %s (err %v)", line, fmt.Errorf("%v", err))
	}
	if ack.Tab != tab {
		t.Fatalf("terminal ack tab = %q, want %q", ack.Tab, tab)
	}
	a := &attachConn{sess: sess, stdin: stdin}
	go a.pump(r)
	return a
}
