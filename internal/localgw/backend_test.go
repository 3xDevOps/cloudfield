package localgw

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"

	"github.com/cloudfield-ai/cloudfield/internal/cli"
	edgeclient "github.com/cloudfield-ai/cloudfield/internal/edge/client"
	edgeproto "github.com/cloudfield-ai/cloudfield/internal/edge/proto"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/testhome"
)

// TestRoundTripCancelUnblocks: a control call stuck on a peer that never
// answers must return promptly when the caller's context is cancelled,
// as CodeUnavailable "request cancelled", by closing its channel.
func TestRoundTripCancelUnblocks(t *testing.T) {
	// A blackHolePipe accepts the request write and then never produces
	// a response byte, like a wedged TCP connection; only Close unblocks
	// the pending read.
	pipe := newBlackHolePipe()
	client := protocol.NewClient(pipe)

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan *protocol.Error, 1)
	go func() {
		_, _, err := roundTrip(ctx, client, "server.status", nil, nil)
		var perr *protocol.Error
		if !errors.As(err, &perr) {
			t.Errorf("roundTrip error = %v, want *protocol.Error", err)
			done <- nil
			return
		}
		done <- perr
	}()

	// Let the call reach its blocked read before cancelling.
	select {
	case <-pipe.wrote:
	case <-time.After(5 * time.Second):
		t.Fatal("request was never written")
	}
	cancel()

	select {
	case perr := <-done:
		if perr == nil {
			return // subtest already failed
		}
		if perr.Code != protocol.CodeUnavailable || perr.Message != "request cancelled" {
			t.Fatalf("error = %+v, want CodeUnavailable %q", perr, "request cancelled")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("roundTrip did not unblock on ctx cancellation")
	}
	if !pipe.closed() {
		t.Fatal("cancellation must close the control channel to unblock its read")
	}
}

// blackHolePipe is an io.ReadWriteCloser whose reads block until Close.
type blackHolePipe struct {
	wrote chan struct{} // closed after the first successful write
	done  chan struct{} // closed by Close
}

func newBlackHolePipe() *blackHolePipe {
	return &blackHolePipe{wrote: make(chan struct{}), done: make(chan struct{})}
}

func (p *blackHolePipe) Write(b []byte) (int, error) {
	select {
	case <-p.done:
		return 0, errors.New("pipe closed")
	default:
	}
	select {
	case <-p.wrote:
	default:
		close(p.wrote)
	}
	return len(b), nil
}

func (p *blackHolePipe) Read([]byte) (int, error) {
	<-p.done
	return 0, errors.New("pipe closed")
}

func (p *blackHolePipe) Close() error {
	select {
	case <-p.done:
	default:
		close(p.done)
	}
	return nil
}

func (p *blackHolePipe) closed() bool {
	select {
	case <-p.done:
		return true
	default:
		return false
	}
}

// TestUnreachableErrorClassification: only unambiguous local network
// failures earn the "network unreachable: " prefix; everything else stays
// "server unreachable: ". Both keep CodeUnavailable.
func TestUnreachableErrorClassification(t *testing.T) {
	opErr := func(err error) error {
		return &net.OpError{Op: "dial", Net: "tcp", Err: os.NewSyscallError("connect", err)}
	}
	cases := []struct {
		name   string
		err    error
		prefix string
	}{
		{"dns", &net.DNSError{Err: "no such host", Name: "cloudfield.invalid", IsNotFound: true}, "network unreachable: "},
		{"dns wrapped", fmt.Errorf("cli: dial: %w", &net.DNSError{Err: "no such host", Name: "cloudfield.invalid"}), "network unreachable: "},
		{"enetunreach", opErr(syscall.ENETUNREACH), "network unreachable: "},
		{"enetunreach bare wrapped", fmt.Errorf("cli: dial: %w", syscall.ENETUNREACH), "network unreachable: "},
		{"enetdown", opErr(syscall.ENETDOWN), "network unreachable: "},
		{"enetdown bare wrapped", fmt.Errorf("cli: dial: %w", syscall.ENETDOWN), "network unreachable: "},
		{"ehostunreach", opErr(syscall.EHOSTUNREACH), "network unreachable: "},
		{"ehostunreach bare wrapped", fmt.Errorf("cli: dial: %w", syscall.EHOSTUNREACH), "network unreachable: "},
		{"ehostdown", opErr(syscall.EHOSTDOWN), "network unreachable: "},
		{"ehostdown bare wrapped", fmt.Errorf("cli: dial: %w", syscall.EHOSTDOWN), "network unreachable: "},
		{"econnrefused", opErr(syscall.ECONNREFUSED), "server unreachable: "},
		{"timeout", fmt.Errorf("cli: dial: %w", os.ErrDeadlineExceeded), "server unreachable: "},
		{"handshake", errors.New("cli: ssh handshake with 127.0.0.1:1: ssh: handshake failed"), "server unreachable: "},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			perr := unreachableError(tc.err)
			if perr.Code != protocol.CodeUnavailable {
				t.Fatalf("code = %d, want %d", perr.Code, protocol.CodeUnavailable)
			}
			if !strings.HasPrefix(perr.Message, tc.prefix) {
				t.Fatalf("message = %q, want prefix %q", perr.Message, tc.prefix)
			}
			if !strings.HasSuffix(perr.Message, tc.err.Error()) {
				t.Fatalf("message = %q, want it to carry %q", perr.Message, tc.err.Error())
			}
		})
	}
}

// closedAddr returns a loopback address guaranteed to refuse connections:
// a listener is bound to get a free port, then closed.
func closedAddr(t *testing.T) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	addr := ln.Addr().String()
	if err := ln.Close(); err != nil {
		t.Fatalf("close listener: %v", err)
	}
	return addr
}

// TestSSHBackendDialFailureIsCoded: a failed dial must surface as a
// *protocol.Error with CodeUnavailable on every surface, not just Call,
// so the /ws/events refusal frame carries the same code and prefix.
func TestSSHBackendDialFailureIsCoded(t *testing.T) {
	b := NewSSHBackend(cli.Config{Addr: closedAddr(t)})

	_, perr := b.Call(context.Background(), protocol.MethodServerInfo, nil)
	if perr == nil {
		t.Fatal("Call to a closed port must fail")
	}
	if perr.Code != protocol.CodeUnavailable {
		t.Fatalf("Call code = %d, want %d", perr.Code, protocol.CodeUnavailable)
	}
	if !strings.HasPrefix(perr.Message, "server unreachable: ") {
		t.Fatalf("Call message = %q, want prefix %q", perr.Message, "server unreachable: ")
	}

	_, err := b.Events(context.Background(), protocol.SubscribeRequest{})
	if err == nil {
		t.Fatal("Events against a closed port must fail")
	}
	var eperr *protocol.Error
	if !errors.As(err, &eperr) {
		t.Fatalf("Events error %v is not a *protocol.Error", err)
	}
	if eperr.Code != protocol.CodeUnavailable {
		t.Fatalf("Events code = %d, want %d", eperr.Code, protocol.CodeUnavailable)
	}
	if !strings.HasPrefix(eperr.Message, "server unreachable: ") {
		t.Fatalf("Events message = %q, want prefix %q", eperr.Message, "server unreachable: ")
	}
}

func TestSSHBackendTransportFailureRetryPolicy(t *testing.T) {
	for _, tc := range []struct {
		name      string
		method    string
		params    string
		wantCalls int32
		wantError bool
	}{
		{name: "dictation_clip", method: protocol.MethodDictationTranscribe, params: `{"provider":"deepgram","expected_server_id":"one","expected_member_id":"sam","terms_version":2,"session":"sample01","audio_base64":"AAA="}`, wantCalls: 1, wantError: true},
		{name: "dictation_stream", method: protocol.MethodDictationStream, params: `{"provider":"deepgram","expected_server_id":"one","expected_member_id":"sam","terms_version":2,"session":"sample01","seq":1,"audio_base64":"AAA="}`, wantCalls: 1, wantError: true},
		{name: "dictation_final", method: protocol.MethodDictationStream, params: `{"provider":"deepgram","expected_server_id":"one","expected_member_id":"sam","terms_version":2,"session":"sample01","seq":2,"final":true}`, wantCalls: 1, wantError: true},
		{name: "dictation_cancel", method: protocol.MethodDictationStream, params: `{"provider":"deepgram","expected_server_id":"one","expected_member_id":"sam","terms_version":2,"session":"sample01","seq":2,"cancel":true}`, wantCalls: 1, wantError: true},
		{name: "dictation_local", method: protocol.MethodDictationStream, params: `{"provider":"local","session":"sample01","seq":1}`, wantCalls: 2},
		{name: "dictation_default", method: protocol.MethodDictationStream, params: `{"session":"sample01","seq":1}`, wantCalls: 2},
		{name: "knowledge_write_no_replay", method: protocol.MethodKnowledgeWrite, wantCalls: 1, wantError: true},
		{name: "knowledge_propose_no_replay", method: protocol.MethodKnowledgePropose, wantCalls: 1, wantError: true},
		{name: "knowledge_activate_no_replay", method: protocol.MethodKnowledgeActivate, wantCalls: 1, wantError: true},
		{name: "knowledge_supersede_no_replay", method: protocol.MethodKnowledgeSupersede, wantCalls: 1, wantError: true},
		{name: "knowledge_invalidate_no_replay", method: protocol.MethodKnowledgeInvalidate, wantCalls: 1, wantError: true},
		{name: "knowledge_restore_no_replay", method: protocol.MethodKnowledgeRestore, wantCalls: 1, wantError: true},
		{name: "config_import_no_replay", method: protocol.MethodConfigImport, wantCalls: 1, wantError: true},
		{name: "workspace_import_no_replay", method: protocol.MethodWorkspaceImport, wantCalls: 1, wantError: true},
		{name: "member_import_no_replay", method: protocol.MethodMemberImport, wantCalls: 1, wantError: true},
		{name: "sign_ins_import_no_replay", method: protocol.MethodMemberSignInsImport, wantCalls: 1, wantError: true},
		{name: "assistant_setup_save_no_replay", method: protocol.MethodAssistantSetupSave, wantCalls: 1, wantError: true},
		{name: "carry_lift_no_replay", method: protocol.MethodCarryLift, wantCalls: 1, wantError: true},
		{name: "carry_lift_undo_no_replay", method: protocol.MethodCarryLiftUndo, wantCalls: 1, wantError: true},
		{name: "sign_ins_export_no_replay", method: protocol.MethodMemberSignInsExport, wantCalls: 1, wantError: true},
		{name: "home_remove_no_replay", method: protocol.MethodHomeRemove, wantCalls: 1, wantError: true},
		{name: "agent_remove_no_replay", method: protocol.MethodAgentRemove, wantCalls: 1, wantError: true},
		{name: "github_oauth_start_no_replay", method: protocol.MethodGitHubOAuthStart, wantCalls: 1, wantError: true},
		{name: "github_oauth_cancel_no_replay", method: protocol.MethodGitHubOAuthCancel, wantCalls: 1, wantError: true},
		{name: "mirror_configure_no_replay", method: protocol.MethodWorkspaceMirrorConfigure, wantCalls: 1, wantError: true},
		{name: "mirror_refresh_no_replay", method: protocol.MethodWorkspaceMirrorRefresh, wantCalls: 1, wantError: true},
		{name: "mirror_adopt_no_replay", method: protocol.MethodWorkspaceMirrorAdopt, wantCalls: 1, wantError: true},
		{name: "mirror_disable_no_replay", method: protocol.MethodWorkspaceMirrorDisable, wantCalls: 1, wantError: true},
		{name: "terminal_exec_no_replay", method: protocol.MethodTerminalExec, wantCalls: 1, wantError: true},
		{name: "development_start_no_replay", method: protocol.MethodDevTerminalStart, wantCalls: 1, wantError: true},
		{name: "git_commit_no_replay", method: protocol.MethodRunGitCommit, wantCalls: 1, wantError: true},
		{name: "restore_branch_no_replay", method: protocol.MethodRunRestoreBranch, wantCalls: 1, wantError: true},
		{name: "pr_create_no_replay", method: protocol.MethodRunPRCreate, wantCalls: 1, wantError: true},
		{name: "run_launch_no_replay", method: protocol.MethodRunLaunch, wantCalls: 1, wantError: true},
		{name: "template_launch_no_replay", method: protocol.MethodTemplateLaunch, wantCalls: 1, wantError: true},
		{name: "run_option_set_no_replay", method: protocol.MethodRunOptionSet, wantCalls: 1, wantError: true},
		{name: "workspace_add_no_replay", method: protocol.MethodWorkspaceAdd, wantCalls: 1, wantError: true},
		{name: "server_auto_update_set_no_replay", method: protocol.MethodServerAutoUpdateSet, wantCalls: 1, wantError: true},
		{name: "assistant_level_set_no_replay", method: protocol.MethodAssistantLevelSet, wantCalls: 1, wantError: true},
		{name: "ceiling_set_no_replay", method: protocol.MethodCeilingSet, wantCalls: 1, wantError: true},
		{name: "scope_pause_no_replay", method: protocol.MethodDelegateScopePause, wantCalls: 1, wantError: true},
		{name: "scope_resume_no_replay", method: protocol.MethodDelegateScopeResume, wantCalls: 1, wantError: true},
		{name: "rules_add_no_replay", method: protocol.MethodMemberRulesAdd, wantCalls: 1, wantError: true},
		{name: "rules_edit_no_replay", method: protocol.MethodMemberRulesEdit, wantCalls: 1, wantError: true},
		{name: "rules_set_state_no_replay", method: protocol.MethodMemberRulesSetState, wantCalls: 1, wantError: true},
		{name: "rules_undo_no_replay", method: protocol.MethodMemberRulesUndo, wantCalls: 1, wantError: true},
		{name: "rules_lift_hold_no_replay", method: protocol.MethodMemberRulesLiftHold, wantCalls: 1, wantError: true},
		{name: "rules_remove_no_replay", method: protocol.MethodMemberRulesRemove, wantCalls: 1, wantError: true},
		{name: "server_info_reconnects", method: protocol.MethodServerInfo, wantCalls: 2},
		{name: "run_list_reconnects", method: protocol.MethodRunList, wantCalls: 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			hosted := tc.wantError && (tc.method == protocol.MethodDictationStream || tc.method == protocol.MethodDictationTranscribe)
			b, calls, connections := controlWithInfo(t, func(n int32, _ protocol.Request) bool { return n != 1 }, hosted)
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()

			var params json.RawMessage
			if tc.params != "" {
				params = json.RawMessage(tc.params)
			}
			if tc.method == protocol.MethodGitHubOAuthStart || tc.method == protocol.MethodGitHubOAuthCancel {
				params = json.RawMessage(`{"gateway_link":` + strconv.Quote(linkKey(b.(*sshBackend).cfg)) + `}`)
			}
			if hosted {
				refreshDictation(t, b)
			}
			result, perr := b.Call(ctx, tc.method, params)
			if tc.wantError {
				if perr == nil || perr.Code != protocol.CodeUnavailable || result != nil {
					t.Fatalf("lost response = %s, %v; want unknown outcome without a result", result, perr)
				}
			} else if perr != nil {
				t.Fatalf("safe request did not reconnect: %v", perr)
			}
			if got := calls.Load(); got != tc.wantCalls {
				t.Fatalf("server received %d calls before an explicit retry, want %d", got, tc.wantCalls)
			}
			if got := connections.Load(); got != tc.wantCalls {
				t.Fatalf("server accepted %d connections before an explicit retry, want %d", got, tc.wantCalls)
			}

			// A new explicit call can recover, even for an import. Ordinary
			// calls already recovered and should reuse the healthy connection.
			if hosted {
				refreshDictation(t, b)
			}
			if _, perr := b.Call(ctx, tc.method, params); perr != nil {
				t.Fatalf("next explicit request did not recover: %v", perr)
			}
			if got := calls.Load(); got != tc.wantCalls+1 {
				t.Fatalf("server received %d total calls, want %d", got, tc.wantCalls+1)
			}
			if got := connections.Load(); got != 2 {
				t.Fatalf("server accepted %d total connections, want 2", got)
			}
		})
	}
}

// backendWithLostFirstResponse accepts real SSH control calls but closes the
// first request's channel without responding, after the server received it.
func backendWithLostFirstResponse(t *testing.T) (Backend, *atomic.Int32, *atomic.Int32) {
	t.Helper()
	return backendWithControl(t, func(n int32, _ protocol.Request) bool { return n != 1 })
}

func TestHostedStreamCancel(t *testing.T) {
	const chunk = `{"provider":"deepgram","expected_server_id":"one","expected_member_id":"sam","terms_version":2,"session":"sample01","seq":1,"audio_base64":"AAA=","more":true}`
	const cancel = `{"provider":"deepgram","expected_server_id":"one","expected_member_id":"sam","terms_version":2,"session":"sample01","seq":2,"cancel":true}`
	held, release := make(chan struct{}), make(chan struct{})
	b, calls, connections := controlWithInfo(t, func(n int32, r protocol.Request) bool {
		if r.Method != protocol.MethodDictationStream {
			return false
		}
		switch n {
		case 1:
			if string(r.Params) != chunk {
				return false
			}
			close(held)
			select {
			case <-release:
				return true
			case <-time.After(10 * time.Second):
				return false
			}
		case 2:
			return string(r.Params) == cancel
		}
		return false
	}, true)
	refreshDictation(t, b)
	unblock := sync.OnceFunc(func() { close(release) })
	defer unblock()
	ctx, stop := context.WithTimeout(t.Context(), 5*time.Second)
	defer stop()
	call := func(params string) <-chan *protocol.Error {
		done := make(chan *protocol.Error, 1)
		go func() { _, err := b.Call(ctx, protocol.MethodDictationStream, json.RawMessage(params)); done <- err }()
		return done
	}
	pending := call(chunk)
	select {
	case <-held:
	case <-ctx.Done():
		t.Fatal("chunk did not arrive")
	}
	select {
	case err := <-call(cancel):
		if err != nil {
			t.Fatal("cancel failed")
		}
	case <-ctx.Done():
		t.Fatal("cancel waited for chunk")
	}
	select {
	case <-pending:
		t.Fatal("chunk returned before release")
	default:
	}
	unblock()
	select {
	case err := <-pending:
		if err != nil {
			t.Fatal("chunk failed")
		}
	case <-ctx.Done():
		t.Fatal("chunk did not finish")
	}
	if calls.Load() != 2 || connections.Load() != 1 {
		t.Fatal("expected two calls on one connection")
	}
}

func backendWithControl(t *testing.T, reply func(int32, protocol.Request) bool) (Backend, *atomic.Int32, *atomic.Int32) {
	t.Helper()
	return controlWithInfo(t, reply, false)
}

const sampleInfo = `{"dictation_server_id":"one","member":{"id":"sam","role":"viewer"},"dictation_terms_version":2}`

func refreshDictation(t *testing.T, b Backend) {
	t.Helper()
	if _, err := b.Call(t.Context(), protocol.MethodServerInfo, nil); err != nil {
		t.Fatal(err)
	}
}

func controlWithInfo(t *testing.T, reply func(int32, protocol.Request) bool, info bool) (Backend, *atomic.Int32, *atomic.Int32) {
	t.Helper()
	var refresh func() string
	if info {
		refresh = func() string { return sampleInfo }
	}
	return controlWithRefresh(t, reply, refresh)
}

func controlWithRefresh(t *testing.T, reply func(int32, protocol.Request) bool, refresh func() string) (Backend, *atomic.Int32, *atomic.Int32) {
	t.Helper()
	home := testhome.Isolate(t)
	signer, err := ssh.NewSignerFromKey(testhome.Ed25519Key(t))
	if err != nil {
		t.Fatal(err)
	}
	cfg := &ssh.ServerConfig{NoClientAuth: true}
	cfg.AddHostKey(signer)
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = listener.Close() })
	var calls, connections atomic.Int32
	go func() {
		for {
			raw, err := listener.Accept()
			if err != nil {
				return
			}
			go func() {
				defer func() { _ = raw.Close() }()
				conn, channels, requests, err := ssh.NewServerConn(raw, cfg)
				if err != nil {
					return
				}
				connections.Add(1)
				defer func() { _ = conn.Close() }()
				go ssh.DiscardRequests(requests)
				for incoming := range channels {
					if incoming.ChannelType() != "session" {
						_ = incoming.Reject(ssh.UnknownChannelType, "expected session")
						continue
					}
					channel, requests, err := incoming.Accept()
					if err != nil {
						return
					}
					go func() {
						defer func() { _ = channel.Close() }()
						for request := range requests {
							var subsystem struct{ Name string }
							ok := request.Type == "subsystem" &&
								ssh.Unmarshal(request.Payload, &subsystem) == nil &&
								subsystem.Name == protocol.SubsystemControl
							_ = request.Reply(ok, nil)
							if !ok {
								continue
							}
							go ssh.DiscardRequests(requests)
							var rpc protocol.Request
							if err := json.NewDecoder(channel).Decode(&rpc); err != nil {
								return
							}
							result := json.RawMessage(`{}`)
							if refresh != nil && rpc.Method == protocol.MethodServerInfo {
								result = json.RawMessage(refresh())
								if len(result) == 0 {
									return
								}
							} else if !reply(calls.Add(1), rpc) {
								return
							}
							_ = json.NewEncoder(channel).Encode(protocol.Response{
								JSONRPC: "2.0", ID: rpc.ID, Result: result,
							})
							return
						}
					}()
				}
			}()
		}
	}()
	b := NewSSHBackend(cli.Config{Addr: listener.Addr().String(), KnownHosts: filepath.Join(home, "known_hosts")})
	t.Cleanup(func() { _ = b.Close() })
	return b, &calls, &connections
}

func TestCodexKeyIsNeverReplayed(t *testing.T) {
	b, calls, _ := backendWithLostFirstResponse(t)
	params := json.RawMessage(`{"agent":"codex","api_key":"made-up","gateway_link":` + strconv.Quote(linkKey(b.(*sshBackend).cfg)) + `}`)
	if _, perr := b.Call(t.Context(), protocol.MethodAgentLoginAPIKey, params); perr == nil || calls.Load() != 1 {
		t.Fatal("a lost reply must not replay a login")
	}
}

// A sign-ins dialog bound to one link sends nothing once a relink in a
// terminal points the gateway at another server; bound to the new link, or
// without a passphrase, the call goes out.
func TestSignInsCallRefusedAfterARelink(t *testing.T) {
	b, calls, _ := backendWithLostFirstResponse(t)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if _, perr := b.Call(ctx, protocol.MethodServerInfo, nil); perr != nil {
		t.Fatal(perr)
	}
	opened := b.(*sshBackend).cfg
	moved := opened
	moved.User = "someone-else"
	b.Relink(moved, nil)
	sent := calls.Load()

	for _, tc := range []struct {
		name   string
		method string
		params string
		code   int
	}{
		{"Codex key bound to the old link", protocol.MethodAgentLoginAPIKey, `{"agent":"codex","api_key":"made-up","gateway_link":` + strconv.Quote(linkKey(opened)) + `}`, protocol.CodeInvalidState},
		{"Codex key without a binding", protocol.MethodAgentLoginAPIKey, `{"agent":"codex","api_key":"made-up"}`, protocol.CodeInvalidParams},
		{"GitHub start without a binding", protocol.MethodGitHubOAuthStart, `{}`, protocol.CodeInvalidState},
		{"GitHub start after relink", protocol.MethodGitHubOAuthStart, `{"gateway_link":` + strconv.Quote(linkKey(opened)) + `}`, protocol.CodeInvalidState},
		{"GitHub status after relink", protocol.MethodGitHubOAuthStatus, `{"gateway_link":` + strconv.Quote(linkKey(opened)) + `}`, protocol.CodeInvalidState},
		{"GitHub cancel after relink", protocol.MethodGitHubOAuthCancel, `{"session_id":"pending","gateway_link":` + strconv.Quote(linkKey(opened)) + `}`, protocol.CodeInvalidState},
		{"import bound to the old link", protocol.MethodMemberSignInsImport, `{"passphrase":"made-up","plan":"p","gateway_link":` + strconv.Quote(linkKey(opened)) + `}`, protocol.CodeInvalidState},
		{"import preview bound to the old link", protocol.MethodMemberSignInsImport, `{"passphrase":"made-up","dry_run":true,"gateway_link":` + strconv.Quote(linkKey(opened)) + `}`, protocol.CodeInvalidState},
		{"seal bound to the old link", protocol.MethodMemberSignInsExport, `{"passphrase":"made-up","inventory":"i","gateway_link":` + strconv.Quote(linkKey(opened)) + `}`, protocol.CodeInvalidState},
		{"seal without a binding", protocol.MethodMemberSignInsExport, `{"passphrase":"made-up","inventory":"i"}`, protocol.CodeInvalidParams},
	} {
		if _, perr := b.Call(ctx, tc.method, json.RawMessage(tc.params)); perr == nil || perr.Code != tc.code {
			t.Fatalf("%s = %v, want code %d", tc.name, perr, tc.code)
		}
	}
	if got := calls.Load(); got != sent {
		t.Fatalf("server received %d calls after the relink, want none", got-sent)
	}
	if _, perr := b.Call(ctx, protocol.MethodMemberSignInsExport, json.RawMessage(`{"dry_run":true}`)); perr != nil {
		t.Fatalf("a list without a passphrase = %v", perr)
	}
	if _, perr := b.Call(ctx, protocol.MethodMemberSignInsExport, json.RawMessage(`{"passphrase":"made-up","inventory":"i","gateway_link":`+strconv.Quote(linkKey(moved))+`}`)); perr != nil {
		t.Fatalf("a seal bound to the current link = %v", perr)
	}
	if got := calls.Load(); got != sent+2 {
		t.Fatalf("server received %d calls, want 2", got-sent)
	}
}

// TestEventsDialFailureFrameIsUnavailable: with a real SSH backend
// pointed at a closed port, the /ws/events refusal frame must carry
// CodeUnavailable and the "server unreachable: " prefix the SPA routes
// on, not a generic internal error.
func TestEventsDialFailureFrameIsUnavailable(t *testing.T) {
	g, base := newWSGateway(t, NewSSHBackend(cli.Config{Addr: closedAddr(t)}))
	conn := wsDial(t, base, "/ws/events", g.Token())

	writeWSJSON(t, conn, protocol.SubscribeRequest{})
	ack := readWSJSON[protocol.SubscribeResponse](t, conn)
	if ack.OK {
		t.Fatalf("ack = %+v, want a refusal", ack)
	}
	if ack.Code != protocol.CodeUnavailable {
		t.Fatalf("ack code = %d, want %d", ack.Code, protocol.CodeUnavailable)
	}
	if !strings.HasPrefix(ack.Error, "server unreachable: ") {
		t.Fatalf("ack error = %q, want prefix %q", ack.Error, "server unreachable: ")
	}
}

// A refusal on the edge path reaches the dashboard as data beside the
// message, with the layer that failed, on the API and on the events
// refusal frame alike.
func TestEdgeRefusalCarriesItsKind(t *testing.T) {
	t.Setenv(cli.ConfigDirEnv, t.TempDir())
	dir, err := cli.Dir()
	if err != nil {
		t.Fatal(err)
	}
	if _, err = edgeclient.EnsureDeviceKey(dir); err != nil {
		t.Fatal(err)
	}
	host, err := ssh.NewSignerFromKey(testhome.Ed25519Key(t))
	if err != nil {
		t.Fatal(err)
	}
	serverID := edgeproto.ServerID(host.PublicKey())
	b := NewSSHBackend(cli.Config{EdgeURL: "https://edge.example.test", ServerID: serverID})
	want := `{"refusal":{"kind":"not-signed-in"},"edge_path":{"layer":"authorization","server_id":"` + serverID + `","edge":"edge.example.test"}}`

	if _, perr := b.Call(context.Background(), protocol.MethodServerInfo, nil); perr == nil || string(perr.Data) != want {
		t.Fatalf("Call = %+v, want data %s", perr, want)
	}
	g, base := newWSGateway(t, b)
	conn := wsDial(t, base, "/ws/events", g.Token())
	writeWSJSON(t, conn, protocol.SubscribeRequest{})
	if ack := readWSJSON[protocol.SubscribeResponse](t, conn); ack.Code != protocol.CodeUnavailable || string(ack.Data) != want {
		t.Fatalf("ack = %+v, want code %d and data %s", ack, protocol.CodeUnavailable, want)
	}
}

const sampleClip = `{"provider":"deepgram","terms_version":2,"expected_server_id":"one","expected_member_id":"sam","session":"sample01","audio_base64":"AAA="}`

func TestDictationSample(t *testing.T) {
	raw, err := os.ReadFile("../protocol/testdata/dictation-v2.json")
	if err != nil {
		t.Fatal(err)
	}
	var sample struct {
		Info   json.RawMessage `json:"server_info"`
		Clip   json.RawMessage
		Stream []json.RawMessage
	}
	if err := json.Unmarshal(raw, &sample); err != nil {
		t.Fatal(err)
	}
	pair := infoSelection(sample.Info)
	if pair.server == "" {
		t.Fatal("missing sample destination")
	}
	c := new(cli.Conn)
	b := &sshBackend{conn: c, binding: &dictationBinding{c, pair}}
	for i, packet := range append([]json.RawMessage{sample.Clip}, sample.Stream...) {
		method := protocol.MethodDictationStream
		if i == 0 {
			method = protocol.MethodDictationTranscribe
		}
		selected, perr := b.selectedDictation(method, packet)
		if perr != nil || selected == nil || selected.binding != b.binding {
			t.Fatalf("unexpected destination for packet %d", i)
		}
	}
}

func TestDictationSelection(t *testing.T) {
	b, calls, _ := controlWithInfo(t, func(int32, protocol.Request) bool { return true }, true)
	reject := func(raw string) {
		t.Helper()
		if out, err := b.Call(t.Context(), protocol.MethodDictationTranscribe, json.RawMessage(raw)); err == nil || out != nil {
			t.Fatal("unexpected clip result")
		}
	}
	reject(sampleClip)
	refreshDictation(t, b)
	other := json.RawMessage(`{"provider":"other","expected_server_id":"one","expected_member_id":"sam","terms_version":2}`)
	if out, err := b.Call(t.Context(), protocol.MethodDictationStream, other); err == nil || out != nil || calls.Load() != 0 {
		t.Fatal("unexpected stream for an unknown provider")
	}
	for _, change := range [][2]string{
		{"one", "two"}, {"sam", "Sam"}, {"sam", ""}, {"one", ""},
		{"expected_member_id", "Expected_member_id"}, {"expected_server_id", "expected_ſerver_id"},
		{"expected_member_id", "member"}, {"expected_server_id", "server"},
		{"terms_version", "version"}, {":2", ":1"},
		{`"provider"`, `"provider":"local","provider"`},
		{`"provider"`, `"Provider":"deepgram","provider"`},
		{`"sam"`, `"sam","expected_member_id":"sam"`},
	} {
		reject(strings.Replace(sampleClip, change[0], change[1], 1))
	}
	if calls.Load() != 0 {
		t.Fatal("unexpected clip delivery")
	}
	ssh := b.(*sshBackend)
	ssh.Relink(ssh.cfg, nil)
	reject(sampleClip)
	if calls.Load() != 0 {
		t.Fatal("clip delivered before refresh")
	}
	refreshDictation(t, b)
	if _, err := b.Call(t.Context(), protocol.MethodDictationTranscribe, json.RawMessage(sampleClip)); err != nil || calls.Load() != 1 {
		t.Fatal("expected one clip")
	}
}

func TestDictationRefreshOrder(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	held, release := make(chan struct{}), make(chan struct{})
	var refreshes atomic.Int32
	b, calls, _ := controlWithRefresh(t, func(int32, protocol.Request) bool { return true }, func() string {
		switch refreshes.Add(1) {
		case 2:
			close(held)
			select {
			case <-release:
			case <-ctx.Done():
			}
		case 3:
			return `{}`
		}
		return sampleInfo
	})
	refreshDictation(t, b)
	done := make(chan *protocol.Error, 1)
	go func() { _, err := b.Call(ctx, protocol.MethodServerInfo, nil); done <- err }()
	select {
	case <-held:
	case <-ctx.Done():
		t.Fatal("refresh did not arrive")
	}
	reject := func() {
		t.Helper()
		if _, err := b.Call(ctx, protocol.MethodDictationTranscribe, json.RawMessage(sampleClip)); err == nil || calls.Load() != 0 {
			t.Fatal("unexpected delivery during refresh")
		}
	}
	reject()
	refreshDictation(t, b)
	close(release)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	reject()
}

func TestDictationPendingReply(t *testing.T) {
	for _, tc := range []struct {
		name, info string
		accept     bool
	}{
		{"matching", sampleInfo, true}, {"empty", `{}`, false}, {"member", strings.Replace(sampleInfo, "sam", "lee", 1), false}, {"server", strings.Replace(sampleInfo, "one", "two", 1), false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			held, release := make(chan struct{}), make(chan struct{})
			var reads atomic.Int32
			b, _, _ := controlWithRefresh(t, func(int32, protocol.Request) bool {
				close(held)
				select {
				case <-release:
					return true
				case <-ctx.Done():
					return false
				}
			}, func() string {
				if reads.Add(1) == 2 {
					return tc.info
				}
				return sampleInfo
			})
			refreshDictation(t, b)
			done := make(chan bool, 1)
			go func() {
				out, err := b.Call(ctx, protocol.MethodDictationTranscribe, json.RawMessage(sampleClip))
				done <- (tc.accept && out != nil && err == nil) || (!tc.accept && out == nil && err != nil)
			}()
			select {
			case <-held:
			case <-ctx.Done():
				t.Fatal("clip did not arrive")
			}
			refreshDictation(t, b)
			if !tc.accept {
				refreshDictation(t, b)
			}
			close(release)
			if !<-done || ctx.Err() != nil {
				t.Fatal("unexpected reply after refresh")
			}
		})
	}
}

const sampleCancel = `{"provider":"deepgram","terms_version":2,"expected_server_id":"one","expected_member_id":"sam","session":"sample01","seq":1,"cancel":true}`

func TestDictationRefreshWindow(t *testing.T) {
	ctx, stop := context.WithTimeout(t.Context(), 5*time.Second)
	defer stop()
	held, release := make(chan struct{}), make(chan struct{})
	var n atomic.Int32
	b, calls, _ := controlWithRefresh(t, func(_ int32, r protocol.Request) bool {
		if r.Method != protocol.MethodDictationStream || string(r.Params) != sampleCancel {
			t.Error("unexpected request")
		}
		return true
	}, func() string {
		if n.Add(1) == 2 {
			close(held)
			select {
			case <-release:
			case <-ctx.Done():
			}
			return strings.Replace(sampleInfo, "sam", "lee", 1)
		}
		return sampleInfo
	})
	refreshDictation(t, b)
	done := make(chan *protocol.Error, 1)
	go func() { _, err := b.Call(ctx, protocol.MethodServerInfo, nil); done <- err }()
	select {
	case <-held:
	case <-ctx.Done():
		t.Fatal("refresh timeout")
	}
	check := func(raw string, want int32) {
		t.Helper()
		out, err := b.Call(ctx, protocol.MethodDictationStream, json.RawMessage(raw))
		if out != nil || err == nil || err.Message != dictationUnavailable().Message || calls.Load() != want {
			t.Fatal("unexpected stream outcome")
		}
	}
	for _, field := range []string{`"audio_base64":""`, `"more":false`, `"final":true`, `"hints":[]`, `"other":1`, `"cancel":true`, `"Cancel":true`, `"Seq":1`} {
		check(strings.TrimSuffix(sampleCancel, "}")+","+field+"}", 0)
	}
	check(strings.Replace(sampleCancel, "one", "two", 1), 0)
	check(sampleClip, 0)
	check(sampleCancel, 1)
	refreshDictation(t, b)
	check(sampleClip, 1)
	close(release)
	if err := <-done; err != nil {
		t.Fatal("refresh failed")
	}
	check(sampleCancel, 1)
	refreshDictation(t, b)
	if _, err := b.Call(ctx, protocol.MethodDictationStream, json.RawMessage(strings.Replace(sampleCancel, "sam", "lee", 1))); err == nil || err.Code != protocol.CodeUnavailable || err.Message != "Check the selected server and account before dictating." {
		t.Fatal("unexpected selection message")
	}
}

func TestDictationRefreshContinuity(t *testing.T) {
	for _, info := range []string{`{}`, strings.Replace(sampleInfo, "viewer", "", 1), strings.Replace(sampleInfo, "sam", "lee", 1), strings.Replace(sampleInfo, ":2", ":1", 1)} {
		var n atomic.Int32
		b, _, _ := controlWithRefresh(t, func(int32, protocol.Request) bool { return true }, func() string {
			if n.Add(1) == 2 {
				return info
			}
			return sampleInfo
		})
		refreshDictation(t, b)
		backend := b.(*sshBackend)
		req, err := backend.selectedDictation(protocol.MethodDictationTranscribe, json.RawMessage(sampleClip))
		if err != nil {
			t.Fatal("initial selection")
		}
		refreshDictation(t, b)
		refreshDictation(t, b)
		if backend.currentBinding(req.binding.conn, req, false) {
			t.Fatal("unexpected earlier selection")
		}
	}
}

func TestDictationRefreshCancellation(t *testing.T) {
	ctx, stop := context.WithTimeout(t.Context(), 5*time.Second)
	defer stop()
	held := make(chan struct{})
	release := make(chan struct{})
	defer close(release)
	var n atomic.Int32
	b, calls, _ := controlWithRefresh(t, func(int32, protocol.Request) bool { return true }, func() string {
		if n.Add(1) == 2 {
			close(held)
			<-release
		}
		return sampleInfo
	})
	refreshDictation(t, b)
	done := make(chan *protocol.Error, 1)
	go func() { _, err := b.Call(ctx, protocol.MethodServerInfo, nil); done <- err }()
	select {
	case <-held:
	case <-ctx.Done():
		t.Fatal("refresh timeout")
	}
	stop()
	if <-done == nil {
		t.Fatal("expected interrupted refresh")
	}
	if out, err := b.Call(t.Context(), protocol.MethodDictationStream, json.RawMessage(sampleCancel)); out != nil || err == nil || calls.Load() != 0 {
		t.Fatal("unexpected stream outcome")
	}
}

func TestDictationReadCycle(t *testing.T) {
	for _, name := range []string{"single", "matching overlap", "changed overlap", "completed overlap", "canceled overlap", "relink"} {
		t.Run(name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			held, release := make(chan struct{}), make(chan struct{})
			early := name == "completed overlap" || name == "canceled overlap"
			overlap, stop := context.WithCancel(ctx)
			defer stop()
			wait := func() {
				select {
				case <-release:
				case <-ctx.Done():
				}
			}
			var reads atomic.Int32
			b, calls, connections := controlWithRefresh(t, func(int32, protocol.Request) bool { return true }, func() string {
				switch reads.Add(1) {
				case 2:
					if early {
						close(held)
						wait()
					}
					return "" // Close the channel without a response.
				case 3:
					if name == "canceled overlap" {
						stop()
						wait()
					} else if !early {
						close(held)
						wait()
					}
				case 4:
					if name == "changed overlap" {
						return strings.Replace(sampleInfo, "sam", "lee", 1)
					}
				}
				return sampleInfo
			})
			refreshDictation(t, b)
			backend := b.(*sshBackend)
			clip := json.RawMessage(sampleClip)
			old, selectionErr := backend.selectedDictation(protocol.MethodDictationTranscribe, clip)
			if selectionErr != nil || old == nil {
				t.Fatal("initial selection")
			}
			// Start the next read on a new channel with its replay available.
			if client := backend.idleControl(old.binding.conn); client != nil {
				_ = client.Close()
			}
			done := make(chan *protocol.Error, 1)
			go func() { _, err := b.Call(ctx, protocol.MethodServerInfo, nil); done <- err }()
			select {
			case <-held:
			case <-ctx.Done():
				t.Fatal("waiting for read")
			}
			reject := func() {
				t.Helper()
				if _, err := b.Call(ctx, protocol.MethodDictationTranscribe, clip); err == nil || calls.Load() != 0 {
					t.Fatal("unexpected delivery")
				}
			}
			reject()
			wantConnections := int32(2)
			switch name {
			case "canceled overlap":
				if _, err := b.Call(overlap, protocol.MethodServerInfo, nil); err == nil || overlap.Err() != context.Canceled {
					t.Fatal("expected canceled read")
				}
			case "relink":
				backend.Relink(backend.cfg, nil)
				wantConnections = 3
			case "matching overlap", "changed overlap", "completed overlap":
				refreshDictation(t, b)
			}
			close(release)
			if err := <-done; (err != nil) != (name == "relink") {
				t.Fatalf("read result: %v", err)
			}
			wantReads := int32(3)
			if name != "single" && name != "relink" {
				wantReads++
			}
			if reads.Load() != wantReads || connections.Load() != 2 {
				t.Fatal("unexpected read cycle")
			}
			if name != "single" {
				reject()
				refreshDictation(t, b)
			}
			fresh, err := backend.selectedDictation(protocol.MethodDictationTranscribe, clip)
			if err != nil || fresh == nil || fresh.binding.conn == old.binding.conn {
				t.Fatal("expected fresh selection")
			}
			if backend.currentBinding(old.binding.conn, old, false) || backend.currentBinding(fresh.binding.conn, old, false) {
				t.Fatal("unexpected earlier selection")
			}
			if _, err := b.Call(ctx, protocol.MethodDictationTranscribe, clip); err != nil || calls.Load() != 1 || connections.Load() != wantConnections {
				t.Fatal("expected one delivery on fresh connection")
			}
		})
	}
}

func TestDictationConcurrentReads(t *testing.T) {
	for _, first := range []string{"info", "capabilities", "workspace"} {
		t.Run(first, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			type gate struct{ arrived, release chan struct{} }
			var steps [4]gate
			for i := range steps {
				steps[i] = gate{make(chan struct{}), make(chan struct{})}
			}
			hold := func(i int) {
				close(steps[i].arrived)
				select {
				case <-steps[i].release:
				case <-ctx.Done():
				}
			}
			wait := func(i int) {
				t.Helper()
				select {
				case <-steps[i].arrived:
				case <-ctx.Done():
					t.Fatalf("waiting for read %d", i)
				}
			}
			var reads, workspace, audio atomic.Int32
			nextInfo := strings.Replace(sampleInfo, "sam", "lee", 1)
			b, _, connections := controlWithRefresh(t, func(_ int32, r protocol.Request) bool {
				if r.Method == protocol.MethodWorkspaceList {
					return workspace.Add(1) > 1
				}
				audio.Add(1)
				return false
			}, func() string {
				n := reads.Add(1)
				if n == 1 {
					return sampleInfo
				}
				if n <= 5 {
					hold(int(n - 2))
				}
				if n <= 3 {
					return ""
				}
				return nextInfo
			})
			refreshDictation(t, b)
			backend := b.(*sshBackend)
			method := protocol.MethodDictationTranscribe
			clip := json.RawMessage(sampleClip)
			next := json.RawMessage(strings.Replace(sampleClip, "sam", "lee", 1))
			old, err := backend.selectedDictation(method, clip)
			if err != nil || old == nil {
				t.Fatal("initial selection")
			}
			if client := backend.idleControl(old.binding.conn); client != nil {
				_ = client.Close()
			}
			reject := func(params json.RawMessage) {
				t.Helper()
				if _, e := b.Call(ctx, method, params); e == nil || audio.Load() != 0 || ctx.Err() != nil {
					t.Fatal("expected local refusal")
				}
			}
			g := newTestGateway(t, b)
			done := make(chan bool, 2)
			go func() { _, e := b.Call(ctx, protocol.MethodServerInfo, nil); done <- e == nil }()
			wait(0)
			go func() { done <- do(g, "GET", "/api/v1/capabilities", "", true).Code == 200 }()
			wait(1)
			if connections.Load() != 1 {
				t.Fatal("expected shared connection")
			}
			reject(clip)
			// Closing one channel causes the backend to retire the shared transport.
			// Leave the other handlers blocked until both retries arrive.
			switch first {
			case "info":
				close(steps[0].release)
			case "capabilities":
				close(steps[1].release)
			case "workspace":
				if _, e := b.Call(ctx, protocol.MethodWorkspaceList, nil); e != nil || workspace.Load() != 2 {
					t.Fatal("workspace read")
				}
			}
			wait(2)
			wait(3)
			for i := 2; i < 4; i++ {
				reject(clip)
				reject(next)
				close(steps[i].release)
				select {
				case ok := <-done:
					if !ok {
						t.Fatal("read failed")
					}
				case <-ctx.Done():
					t.Fatal("waiting for reply")
				}
			}
			reject(clip)
			reject(next)
			refreshDictation(t, b)
			reject(clip)
			fresh, e := backend.selectedDictation(method, next)
			if e != nil || fresh == nil || fresh.binding.conn == old.binding.conn || backend.currentBinding(fresh.binding.conn, old, false) || reads.Load() != 6 || connections.Load() != 2 {
				t.Fatal("expected fresh selection")
			}
			if _, e := b.Call(ctx, method, next); e == nil || audio.Load() != 1 || connections.Load() != 2 {
				t.Fatal("expected one delivery without a reply")
			}
		})
	}
}
