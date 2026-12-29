package main

import (
	"encoding/json"
	"fmt"
	"os/exec"
	"strings"
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/cli"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
)

// SSH keys and invite codes no longer sign anyone in, so link takes
// neither.
func TestParseLinkArgsTakesNoKeyOrInviteCode(t *testing.T) {
	for _, flag := range []string{"--key", "--invite"} {
		if _, err := parseLinkArgs([]string{"my-server", flag, "x"}); err == nil || !strings.Contains(err.Error(), "flag provided but not defined: "+flag[1:]) {
			t.Errorf("link my-server %s x = %v, want the flag refused", flag, err)
		}
	}
}

// originStub answers workspace.origin the way the server does for a caller
// or a URL it will not take, and records what it was asked.
type originStub struct {
	err    error
	called bool
}

func (s *originStub) Call(method string, params, result any) error {
	s.called = true
	if method != protocol.MethodWorkspaceOrigin {
		return fmt.Errorf("unexpected call %s", method)
	}
	if s.err != nil {
		return s.err
	}
	res, ok := result.(*protocol.WorkspaceOriginResult)
	if !ok {
		return fmt.Errorf("unexpected result type %T", result)
	}
	res.Workspace = protocol.Workspace{
		ID:     params.(protocol.WorkspaceOriginParams).WorkspaceID,
		Origin: params.(protocol.WorkspaceOriginParams).Origin,
	}
	return nil
}

// originRepo is a scratch clone whose origin remote is upstream.
func originRepo(t *testing.T, upstream string) string {
	t.Helper()
	repo := t.TempDir()
	for _, args := range [][]string{{"init"}, {"remote", "add", "origin", upstream}} {
		cmd := exec.Command("git", append([]string{"-C", repo}, args...)...)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v: %s", args, err, out)
		}
	}
	return repo
}

// Recording the clone's origin is a bonus the link never fails over. A
// viewer is denied it and a URL the server will not take is refused;
// either way the link that already wrote the remote finishes quietly.
func TestRecordWorkspaceOriginToleratesARefusal(t *testing.T) {
	const upstream = "https://github.com/acme/app.git"
	list := []protocol.Workspace{{ID: "ws_1", Name: "app"}}
	repo := originRepo(t, upstream)

	for _, tc := range []struct {
		name string
		err  error
	}{
		{"viewer", &protocol.Error{Code: protocol.CodeDenied, Message: "pushing to a workspace requires the collaborator role"}},
		{"rejected origin", &protocol.Error{Code: protocol.CodeInvalidParams, Message: "origin must be empty or a git URL"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			stub := &originStub{err: tc.err}
			out, err := captureStdout(t, func() error {
				return recordWorkspaceOrigin(stub, list, "ws_1", repo)
			})
			if err != nil {
				t.Fatalf("recordWorkspaceOrigin = %v, want the link to finish", err)
			}
			if !stub.called {
				t.Fatal("workspace.origin was never attempted")
			}
			if out != "" {
				t.Fatalf("printed %q, want nothing when the origin was not recorded", out)
			}
		})
	}

	// Any other failure is still the link's failure.
	stub := &originStub{err: &protocol.Error{Code: protocol.CodeInternal, Message: "store closed"}}
	if _, err := captureStdout(t, func() error {
		return recordWorkspaceOrigin(stub, list, "ws_1", repo)
	}); err == nil {
		t.Fatal("recordWorkspaceOrigin swallowed an internal error")
	}

	// A recorded origin is reported as the server stored it.
	out, err := captureStdout(t, func() error {
		return recordWorkspaceOrigin(&originStub{}, list, "ws_1", repo)
	})
	if err != nil {
		t.Fatalf("recordWorkspaceOrigin: %v", err)
	}
	if want := "workspace origin -> " + upstream + "\n"; out != want {
		t.Fatalf("printed %q, want %q", out, want)
	}
}

func TestLinkKeepsASettingChangedMeanwhile(t *testing.T) {
	info := &fakeReply{}
	fakeLinkedServer(t, map[string]*fakeReply{protocol.MethodServerInfo: info})
	linked, err := cli.Load()
	if err != nil {
		t.Fatal(err)
	}
	info.byParams = func(json.RawMessage) any {
		changed := linked
		changed.AutoUpdate = "off"
		if serr := cli.Save(changed); serr != nil {
			t.Error(serr)
		}
		return protocol.ServerInfoResult{ServerVersion: "v1.0.0", ProtocolVersion: protocol.Version}
	}
	if err = runLink([]string{linked.Addr}); err != nil {
		t.Fatal(err)
	}
	if saved, serr := cli.Saved(); serr != nil || saved.AutoUpdates() {
		t.Fatalf("saved = %+v, %v, want automatic updates off", saved, serr)
	}
}
