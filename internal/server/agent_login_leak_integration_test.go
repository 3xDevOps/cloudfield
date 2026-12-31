//go:build integration

package server

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/ptyhost"
	"github.com/cloudfield-ai/cloudfield/internal/runtime"
	"github.com/cloudfield-ai/cloudfield/internal/store/storetest"
)

// pastedCode stands for the code a member pastes into a sign-in.
const pastedCode = "test-pasted-code-5e1c0d"

// echoSignInRuntime runs the sign-in of an added login as a stand-in for
// claude auth login that echoes what is typed, as a terminal does: on
// Enter it saves a login and exits, and it ends when its container goes.
type echoSignInRuntime struct {
	*e2eRuntime
}

func (r *echoSignInRuntime) ExecTTY(ctx context.Context, id runtime.ID, argv []string, dir string, cols, rows uint) (runtime.Attachment, error) {
	c, err := r.get(id)
	if err != nil {
		return nil, err
	}
	if !strings.HasPrefix(c.spec.Name, "login-") {
		return r.e2eRuntime.ExecTTY(ctx, id, argv, dir, cols, rows)
	}
	mounted := map[string]string{}
	for _, m := range c.spec.Mounts {
		mounted[strings.TrimPrefix(m.ContainerPath, c.spec.Env["HOME"]+"/")] = filepath.Join(m.HostPath, m.Subpath)
	}
	inR, inW := io.Pipe()
	outR, outW := io.Pipe()
	go func() {
		<-c.done
		_ = outW.Close()
	}()
	go func() {
		defer func() { _ = outW.Close() }()
		_, _ = io.WriteString(outW, "Paste code here if prompted > ")
		b := make([]byte, 1)
		for {
			if _, err := inR.Read(b); err != nil {
				return
			}
			if b[0] == '\r' {
				break
			}
			_, _ = outW.Write(b)
		}
		_ = os.WriteFile(mounted[".claude/.credentials.json"], []byte(`{"claudeAiOauth":{"accessToken":"test-access-leak","refreshToken":"test-refresh-leak","expiresAt":4102444800000,"subscriptionType":"max"}}`), 0o600)
		_ = os.WriteFile(mounted[".claude/.claude.json"], []byte(`{"oauthAccount":{"emailAddress":"ada@leak.example.test","organizationUuid":"org-leak","organizationName":"Test Org"}}`), 0o600)
		_, _ = io.WriteString(outW, "\r\nLogin successful.\r\n")
	}()
	return &standInTerminal{in: inW, inR: inR, out: outR, outW: outW}, nil
}

type lockedBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *lockedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *lockedBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

// holdsCode reports whether body holds the pasted code: as is, in a
// transcript's output events, which split it where it was echoed, or in a
// screen checkpoint, which holds the screen encoded.
func holdsCode(body []byte) bool {
	if bytes.Contains(body, []byte(pastedCode)) {
		return true
	}
	var screen struct {
		Data []byte `json:"data"`
	}
	if json.Unmarshal(body, &screen) == nil && bytes.Contains(screen.Data, []byte(pastedCode)) {
		return true
	}
	var output strings.Builder
	for _, line := range bytes.Split(body, []byte("\n")) {
		var event []any
		if json.Unmarshal(line, &event) == nil && len(event) == 3 && event[1] == "o" {
			if text, ok := event[2].(string); ok {
				output.WriteString(text)
			}
		}
	}
	return strings.Contains(output.String(), pastedCode)
}

// openSignInTerminal opens the terminal of sign-in id, or returns the
// server's refusal.
func openSignInTerminal(t *testing.T, client *ssh.Client, id string) (*attachConn, string) {
	t.Helper()
	sess, err := client.NewSession()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = sess.Close() })
	if err = sess.RequestPty("xterm-256color", 30, 120, ssh.TerminalModes{}); err != nil {
		t.Fatal(err)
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
		t.Fatal(err)
	}
	header, err := json.Marshal(protocol.TerminalRequest{AgentLogin: id})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = stdin.Write(append(header, '\n')); err != nil {
		t.Fatal(err)
	}
	r := bufio.NewReader(stdout)
	line, err := protocol.ReadLine(r)
	if err != nil {
		t.Fatalf("read the sign-in terminal's ack: %v", err)
	}
	var ack protocol.TerminalResponse
	if err := json.Unmarshal(line, &ack); err != nil {
		t.Fatal(err)
	}
	if !ack.OK {
		return nil, ack.Error
	}
	a := &attachConn{sess: sess, stdin: stdin}
	go a.pump(r)
	return a, ""
}

// A code pasted into a sign-in, echoed by the agent as a terminal does, is
// gone once the sign-in ends, whether it added its login or was cancelled:
// from the data directory (transcripts, logins, homes, the store and its
// write-ahead log), the PTY host's memory, the audit history, the server's
// debug log, and every error and terminal refusal returned.
func TestIntegrationASignInKeepsNoPastedCode(t *testing.T) {
	logs := &lockedBuffer{}
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(logs, &slog.HandlerOptions{Level: slog.LevelDebug})))
	t.Cleanup(func() { slog.SetDefault(previous) })

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	data := filepath.Join(t.TempDir(), "d")
	srv, err := New(ctx, Config{DataDir: data, Addr: "127.0.0.1:0", Runtime: &echoSignInRuntime{e2eRuntime: newE2ERuntime()}, StandardImage: "e2e/fake"})
	if err != nil {
		t.Fatalf("server.New: %v", err)
	}
	runCtx, stop := context.WithCancel(ctx)
	ran := make(chan error, 1)
	go func() { ran <- srv.Run(runCtx) }()
	defer func() {
		stop()
		select {
		case ranErr := <-ran:
			if ranErr != nil {
				t.Errorf("server.Run: %v", ranErr)
			}
		case <-time.After(30 * time.Second):
			t.Error("server did not shut down")
		}
	}()
	addr := waitSSHAddr(t, srv)
	_, signer := writeClientKey(t)
	ada := &domain.Member{DisplayName: "Ada", Color: "#4363d8", Role: domain.RoleSuperAdmin}
	if err = storetest.GitHubMember(ctx, srv.db, ada, signer.PublicKey()); err != nil {
		t.Fatal(err)
	}
	client := dialSSH(t, addr, signer)
	ctrl := openControl(t, client)

	var said []string
	call := func(method string, params, out any) error {
		callErr := ctrl.Call(method, params, out)
		if callErr != nil {
			said = append(said, callErr.Error())
		}
		return callErr
	}
	listed := func() protocol.AgentLoginListResult {
		t.Helper()
		var list protocol.AgentLoginListResult
		if callErr := call(protocol.MethodAgentLoginList, protocol.AgentLoginParams{Agent: "claude"}, &list); callErr != nil {
			t.Fatalf("agent.login.list: %v", callErr)
		}
		return list
	}
	paste := func(name string) (string, *attachConn) {
		t.Helper()
		var added protocol.AgentLoginAddResult
		if callErr := call(protocol.MethodAgentLoginAdd, protocol.AgentLoginAddParams{Agent: "claude", Name: name}, &added); callErr != nil {
			t.Fatalf("agent.login.add %s: %v", name, callErr)
		}
		if running := listed().SignIn; running == nil || running.LoginID != added.LoginID || running.Name != name {
			t.Fatalf("sign_in = %+v; want %s's", running, name)
		}
		term, refusal := openSignInTerminal(t, client, added.LoginID)
		if refusal != "" {
			t.Fatalf("the sign-in terminal of %s was refused: %s", name, refusal)
		}
		term.waitOutput(t, "Paste code here")
		if _, writeErr := term.stdin.Write([]byte(pastedCode)); writeErr != nil {
			t.Fatal(writeErr)
		}
		term.waitOutput(t, pastedCode)
		return added.LoginID, term
	}
	inTranscripts := func() bool {
		found := false
		_ = filepath.WalkDir(filepath.Join(data, "transcripts"), func(path string, d fs.DirEntry, err error) error {
			if err == nil && d.Type().IsRegular() {
				body, _ := os.ReadFile(path)
				found = found || holdsCode(body)
			}
			return nil
		})
		return found
	}

	finished, term := paste("work")
	deadline := time.Now().Add(30 * time.Second)
	for !inTranscripts() {
		if time.Now().After(deadline) {
			t.Fatal("the echoed code never reached a transcript, so its absence later proves nothing")
		}
		time.Sleep(100 * time.Millisecond)
	}
	if _, writeErr := term.stdin.Write([]byte("\r")); writeErr != nil {
		t.Fatal(writeErr)
	}
	var login protocol.AgentLogin
	if callErr := call(protocol.MethodAgentLoginResult, protocol.AgentLoginParams{Agent: "claude", LoginID: finished}, &login); callErr != nil || login.ID != finished {
		t.Fatalf("agent.login.result = %+v, %v; want work added", login, callErr)
	}

	cancelled, _ := paste("spare")
	if callErr := call(protocol.MethodAgentLoginCancel, protocol.AgentLoginParams{Agent: "claude", LoginID: cancelled}, nil); callErr != nil {
		t.Fatalf("agent.login.cancel: %v", callErr)
	}
	if callErr := call(protocol.MethodAgentLoginResult, protocol.AgentLoginParams{Agent: "claude", LoginID: cancelled}, nil); callErr == nil || !strings.Contains(callErr.Error(), "the sign-in was cancelled; nothing was added") {
		t.Fatalf("agent.login.result of the cancelled sign-in = %v", callErr)
	}
	if _, refusal := openSignInTerminal(t, client, cancelled); refusal == "" {
		t.Fatal("the cancelled sign-in's terminal opened again")
	} else {
		said = append(said, refusal)
	}
	if callErr := call(protocol.MethodAgentLoginCancel, protocol.AgentLoginParams{Agent: "claude", LoginID: finished}, nil); callErr == nil {
		t.Fatal("cancelling the sign-in that added work succeeded")
	}

	var unopened protocol.AgentLoginAddResult
	if callErr := call(protocol.MethodAgentLoginAdd, protocol.AgentLoginAddParams{Agent: "claude", Name: "unopened"}, &unopened); callErr != nil {
		t.Fatal(callErr)
	}
	if callErr := call(protocol.MethodAgentLoginCancel, protocol.AgentLoginParams{Agent: "claude", LoginID: unopened.LoginID}, nil); callErr != nil {
		t.Fatalf("cancelling a sign-in whose terminal never opened: %v", callErr)
	}
	if list := listed(); list.SignIn != nil || len(list.Logins) != 2 || list.Logins[1].ID != finished {
		t.Fatalf("logins after the sign-ins = %+v; want default and work, no sign-in running", list)
	}
	for _, id := range []string{cancelled, unopened.LoginID} {
		if _, statErr := os.Lstat(filepath.Join(data, "logins", string(ada.ID), "claude", id)); !errors.Is(statErr, fs.ErrNotExist) {
			t.Errorf("login directory %s after cancel: %v; want it gone", id, statErr)
		}
	}

	var audit protocol.AuditListResult
	if callErr := call(protocol.MethodAuditList, protocol.AuditListParams{}, &audit); callErr != nil {
		t.Fatal(callErr)
	}
	var added []string
	for _, entry := range audit.Entries {
		if entry.Method == "agent.login.added" {
			added = append(added, entry.Target+" "+entry.Via)
		}
	}
	if strings.Join(added, ",") != finished+" cli" {
		t.Fatalf("agent.login.added entries = %q; want work's alone", added)
	}
	auditJSON, err := json.Marshal(audit)
	if err != nil {
		t.Fatal(err)
	}

	for _, id := range []string{finished, cancelled} {
		if _, err := srv.pty.ObserveSession(ptyhost.LoginSignInSession(ada.ID, domain.LoginID(id))); !errors.Is(err, ptyhost.ErrNoSession) {
			t.Errorf("the PTY host still holds sign-in %s: %v", id, err)
		}
	}
	if err := filepath.WalkDir(data, func(path string, d fs.DirEntry, err error) error {
		if err != nil || !d.Type().IsRegular() {
			return err
		}
		body, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		if holdsCode(body) {
			t.Errorf("the pasted code is in %s", path)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	for sink, text := range map[string]string{"audit history": string(auditJSON), "server log": logs.String(), "errors and refusals": strings.Join(said, "\n")} {
		if strings.Contains(text, pastedCode) {
			t.Errorf("the pasted code is in the %s:\n%s", sink, text)
		}
	}
	if len(said) < 3 {
		t.Fatalf("errors and refusals seen = %q; want the cancelled result, the refused terminal and the refused cancel", said)
	}
}
