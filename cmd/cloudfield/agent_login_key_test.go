package main

import (
	"encoding/json"
	"io"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/protocol"
)

func TestCodexKeyCLI(t *testing.T) {
	const key = "fabricated-stdin"
	agent := protocol.AgentInfo{Name: "codex", Source: "shipped", Installed: true, APIKeyLogin: true, LoginFound: new(false)}
	save := &fakeReply{result: struct{}{}}
	check := &fakeReply{result: struct{}{}}
	list := &fakeReply{}
	subs := fakeLinkedServer(t, map[string]*fakeReply{
		protocol.MethodServerInfo:     {result: protocol.ServerInfoResult{Features: []string{protocol.FeatureLogins, protocol.FeatureCodexLogins}}},
		protocol.MethodAgentLoginList: {result: protocol.AgentLoginListResult{Agent: "codex", Logins: []protocol.AgentLogin{{ID: "lgn-work", Name: "work", Kind: "api_key"}}}},
		protocol.MethodAgentList:      list, protocol.MethodAgentLoginAPIKey: save, protocol.MethodAgentLoginCheck: check,
	})
	old := os.Stdin
	defer func() { os.Stdin = old }()
	login := func(input string, args ...string) (string, error) {
		t.Helper()
		list.answer(protocol.AgentListResult{Agents: []protocol.AgentInfo{agent}})
		r, w, err := os.Pipe()
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = r.Close() }()
		os.Stdin = r
		go func() { _, _ = w.WriteString(input); _ = w.Close() }()
		return captureStdout(t, func() error { return agentLogin(args) })
	}
	for _, args := range [][]string{
		{"codex", "--with-api-key=" + key}, {"codex", "--with-api-key", key}, {"codex", "--with-api-key", "--" + key},
		{"codex", "--replace"}, {"claude", "--with-api-key"}, {"codex", "--with-api-key", "--as", "default"}, {"codex", "--with-api-key", "--console"},
	} {
		if err := agentLogin(args); err == nil || strings.Contains(err.Error(), key) {
			t.Fatal("invalid flags accepted or input echoed")
		}
	}
	if len(subs()) != 0 {
		t.Fatal("invalid flags reached the server")
	}
	for _, v := range []string{"", key + "\nextra", key + "\x00", strings.Repeat("a", protocol.MaxCodexAPIKeyBytes+1)} {
		if out, err := login(v, "codex", "--with-api-key"); err == nil || out != "" || strings.Contains(err.Error(), key) {
			t.Fatal("bad stdin accepted or echoed")
		}
	}
	agent.LoginFound = new(true)
	if _, err := login(key, "codex", "--with-api-key"); err == nil || !strings.Contains(err.Error(), "--replace") {
		t.Fatal("missing replacement warning")
	}
	if save.params() != nil {
		t.Fatal("attempted save before consent")
	}
	out, err := login(key+"\r\n", "--with-api-key", "--replace", "codex")
	if err != nil || strings.Contains(out, key) || !strings.Contains(out, "saved") || !strings.Contains(out, "not verified") {
		t.Fatal("unexpected key result")
	}
	if !strings.Contains(out, "Background codex exec") || !strings.Contains(out, "CODEX_API_KEY overrides") || !strings.Contains(out, "request using the saved key") {
		t.Error("save result must distinguish the billing override from verification")
	}
	var p protocol.AgentLoginAPIKeyParams
	if json.Unmarshal(save.params(), &p) != nil || p.APIKey != key || p.Agent != "codex" || !p.Replace || check.params() == nil {
		t.Fatal("wrong key request")
	}
	for _, replace := range []bool{false, true} {
		args := []string{"codex", "--as", "personal", "--with-api-key"}
		if replace {
			args = []string{"codex", "--as", "work", "--with-api-key", "--replace"}
		}
		out, err = login(key, args...)
		p = protocol.AgentLoginAPIKeyParams{}
		if err != nil || strings.Contains(out, key) || json.Unmarshal(save.params(), &p) != nil || p.APIKey != key || p.Replace != replace || replace && (p.LoginID != "lgn-work" || p.Name != "") || !replace && (p.Name != "personal" || p.LoginID != "") {
			t.Fatal("wrong named key request or leaked input")
		}
	}
	if slices.Contains(subs(), protocol.SubsystemTerminal) {
		t.Fatal("key sign-in opened a terminal")
	}
}

func TestCodexKeyCLIChecksNameBeforeInput(t *testing.T) {
	for _, tc := range []struct {
		name    string
		list    *fakeReply
		want    string
		replace bool
	}{
		{"taken", &fakeReply{result: protocol.AgentLoginListResult{Agent: "codex", Logins: []protocol.AgentLogin{{Name: "work", ID: "lgn-work"}}}}, "another name", false},
		{"lookup failed", &fakeReply{err: &protocol.Error{Code: protocol.CodeUnavailable, Message: "lookup failed"}}, "lookup failed", false},
		{"wrong method", &fakeReply{result: protocol.AgentLoginListResult{Agent: "codex", Logins: []protocol.AgentLogin{{Name: "work", ID: "lgn-work", Kind: "subscription"}}}}, "same sign-in method", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			save := &fakeReply{result: struct{}{}}
			c := fakeControlMethods(t, map[string]*fakeReply{
				protocol.MethodServerInfo:     {result: protocol.ServerInfoResult{Features: []string{protocol.FeatureLogins, protocol.FeatureCodexLogins}}},
				protocol.MethodAgentList:      {result: protocol.AgentListResult{Agents: []protocol.AgentInfo{{Name: "codex", Source: "shipped", Installed: true, APIKeyLogin: true}}}},
				protocol.MethodAgentLoginList: tc.list, protocol.MethodAgentLoginAPIKey: save,
			})
			r, w, err := os.Pipe()
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = r.Close() }()
			const input = "fabricated-stdin"
			if _, err = w.WriteString(input); err != nil {
				t.Fatal(err)
			}
			if err = w.Close(); err != nil {
				t.Fatal(err)
			}
			err = loginCodexKey(c, r, io.Discard, tc.replace, "work")
			if err == nil || !strings.Contains(err.Error(), tc.want) || strings.Contains(err.Error(), input) || tc.name == "taken" && (!strings.Contains(err.Error(), "work") || !strings.Contains(err.Error(), "--replace")) {
				t.Error("wrong refusal before key input")
			}
			if rest, readErr := io.ReadAll(r); readErr != nil || string(rest) != input || save.params() != nil {
				t.Error("read or submitted a key without an available name")
			}
		})
	}
}

func TestCodexKeyCLIRefusesInUseDeviceSwitch(t *testing.T) {
	found := true
	agent := protocol.AgentInfo{Name: "codex", Source: "shipped", Installed: true, APIKeyLogin: true, LoginFound: &found, LoginCommand: "codex login --device-auth", LoginKind: "device"}
	subs := fakeLinkedServer(t, map[string]*fakeReply{
		protocol.MethodAgentList:       {result: protocol.AgentListResult{Agents: []protocol.AgentInfo{agent}}},
		protocol.MethodAgentLoginCheck: {err: &protocol.Error{Code: protocol.CodeConflict, Message: "in use"}},
	})
	if err := agentLogin([]string{"codex"}); err == nil || !strings.Contains(err.Error(), "in use") || slices.Contains(subs(), protocol.SubsystemTerminal) {
		t.Fatal("a device switch must check existing sessions before opening a terminal")
	}
}

func TestCodexKeyBillingHelp(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	for _, args := range [][]string{{"agent", "--help"}, {"agent", "login", "--help"}} {
		out, err := captureStdout(t, func() error { return dispatch(args) })
		if err != nil || !strings.Contains(out, "Background codex exec") || !strings.Contains(out, "CODEX_API_KEY overrides") {
			t.Errorf("%v must explain which key pays", args)
		}
	}
	hint := loginHint(protocol.AgentInfo{Name: "codex", APIKeyLogin: true})
	if !strings.Contains(hint, "CODEX_API_KEY overrides") {
		t.Error("Codex login hint omits the billing override")
	}
}

func TestNamedCodexDeviceReplacementMethod(t *testing.T) {
	add := &fakeReply{}
	subs := fakeLinkedServer(t, map[string]*fakeReply{
		protocol.MethodServerInfo:     {result: protocol.ServerInfoResult{Features: []string{protocol.FeatureLogins, protocol.FeatureCodexLogins}}},
		protocol.MethodAgentLoginList: {result: protocol.AgentLoginListResult{Agent: "codex", Logins: []protocol.AgentLogin{{Name: "work", ID: "lgn-work", Kind: "api_key"}}}},
		protocol.MethodAgentLoginAdd:  add,
	})
	err := addLogin(io.Discard, protocol.AgentInfo{Name: "codex"}, "work", false, true)
	if err == nil || !strings.Contains(err.Error(), "same sign-in method") || add.params() != nil || slices.Contains(subs(), protocol.SubsystemTerminal) {
		t.Fatal("device sign-in attempted to replace a known API key login")
	}
}

func TestNamedCodexOldServer(t *testing.T) {
	save, add := &fakeReply{}, &fakeReply{}
	subs := fakeLinkedServer(t, map[string]*fakeReply{
		protocol.MethodServerInfo:       {result: protocol.ServerInfoResult{Features: []string{protocol.FeatureLogins}}},
		protocol.MethodAgentLoginAPIKey: save, protocol.MethodAgentLoginAdd: add,
	})
	for _, args := range [][]string{{"codex", "--as", "work"}, {"codex", "--as", "work", "--with-api-key", "--replace"}, {"codex", "--attach", "lgn-signin0000"}} {
		if err := agentLogin(args); err == nil || !strings.Contains(err.Error(), protocol.FeatureCodexLogins) {
			t.Fatalf("old server: %v", err)
		}
	}
	if save.params() != nil || add.params() != nil || slices.Contains(subs(), protocol.SubsystemTerminal) {
		t.Fatal("attempted sign-in on old server")
	}
}
