package main

import (
	"bytes"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/3xDevOps/cloudfield/internal/protocol"
)

// A server with scoped sessions signs a default login in in a sandbox of
// its own, or nowhere. The CLI types no sign-in command into a terminal
// tab for either: it gives the server's reason, and without a terminal of
// its own the command the human runs.
func TestAgentLoginOfADefaultLoginFollowsWhereTheServerSignsItIn(t *testing.T) {
	null, err := os.Open(os.DevNull)
	if err != nil {
		t.Fatal(err)
	}
	stdin := os.Stdin
	os.Stdin = null
	t.Cleanup(func() { os.Stdin = stdin; _ = null.Close() })
	subs := fakeLinkedServer(t, map[string]*fakeReply{
		protocol.MethodAgentList: {result: protocol.AgentListResult{Agents: []protocol.AgentInfo{
			{Name: "claude", LoginCommand: "claude auth login", ConsoleLoginCommand: "claude auth login --console", LoginKind: "interactive", Installed: true, SignInSandbox: true},
			{Name: "codex", LoginCommand: "codex login --device-auth", LoginKind: "device", Installed: true, SignInSandbox: true},
			{Name: "gemini", LoginCommand: "NO_BROWSER=true gemini", LoginKind: "interactive", Installed: true, SignInRefused: "test: this server signs gemini in nowhere"},
		}}},
	})
	for _, tc := range []struct {
		agent, want string
	}{
		{"gemini", "test: this server signs gemini in nowhere"},
		{"claude", "claude signs in with claude auth login in a sandbox of its own, which needs a terminal. The human runs this in their own terminal:\n  cloudfield agent login claude"},
		{"codex", "to see the Codex device code, run this command in a terminal\n  cloudfield agent login codex"},
	} {
		if err := agentLogin([]string{tc.agent}); err == nil || err.Error() != tc.want {
			t.Errorf("cloudfield agent login %s = %v; want %q", tc.agent, err, tc.want)
		}
	}
	if slices.Contains(subs(), protocol.SubsystemTerminal) {
		t.Fatal("a sign-in the server runs in a sandbox, or refuses, opened a terminal tab")
	}
}

func TestSignInEndedNamesTheDefaultLogin(t *testing.T) {
	var out bytes.Buffer
	login := protocol.AgentLogin{ID: "default", Name: "default", Kind: "subscription", Plan: "max", Email: "ada@example.test", Automatic: true, Shared: true}
	if err := signInEnded(&out, "codex", "lgn-test1", &login, nil); err != nil {
		t.Fatal(err)
	}
	if want := "signed in the default login of codex: subscription, plan max, ada@example.test\n"; out.String() != want || strings.Contains(out.String(), "--login") {
		t.Fatalf("signInEnded printed %q; want %q", out.String(), want)
	}
}
