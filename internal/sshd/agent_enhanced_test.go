package sshd

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/harness"
	"github.com/cloudfield-ai/cloudfield/internal/memberhome"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
)

func installInHome(t *testing.T, homes *memberhome.Manager, member domain.MemberID, files ...string) {
	t.Helper()
	home, err := homes.Path(member)
	if err != nil {
		t.Fatal(err)
	}
	for _, file := range files {
		full := filepath.Join(home, file)
		if err := os.MkdirAll(filepath.Dir(full), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte("#!/bin/sh\n"), 0o700); err != nil {
			t.Fatal(err)
		}
	}
}

func TestAgentListReportsEnhancedModeAndLogin(t *testing.T) {
	t.Parallel()
	s, owner := newAgentTestServer(t)
	ctx := context.Background()
	grantee := &domain.Member{DisplayName: "grantee", TailnetLogin: "grantee@example.com", Role: domain.RoleCollaborator}
	if err := s.cfg.Store.CreateMember(ctx, grantee); err != nil {
		t.Fatal(err)
	}
	homes, err := memberhome.New(filepath.Join(t.TempDir(), "homes"), t.TempDir(), nil)
	if err != nil {
		t.Fatal(err)
	}
	s.cfg.Homes = homes
	s.cfg.Runs = &fakeRuns{}
	installInHome(t, homes, grantee.ID, ".local/bin/codex", ".local/bin/codex-acp", ".codex/auth.json",
		".local/bin/omp", ".local/bin/claude")
	installInHome(t, homes, owner.ID, ".local/bin/claude", ".local/bin/claude-agent-acp", ".claude/.credentials.json",
		".local/bin/pi", ".local/bin/pi-acp")

	list := func(account domain.MemberID) map[string]protocol.AgentInfo {
		t.Helper()
		raw, err := json.Marshal(protocol.AgentListParams{AccountMemberID: string(account)})
		if err != nil {
			t.Fatal(err)
		}
		result, perr := s.agentList(ctx, grantee.ID, raw)
		if perr != nil {
			t.Fatal(perr)
		}
		agents := map[string]protocol.AgentInfo{}
		for _, agent := range result.(protocol.AgentListResult).Agents {
			agents[agent.Name] = agent
		}
		return agents
	}
	type state struct {
		enhancedInstalled, loginFound bool
		defaultMode                   string
		enhancedDefault               bool
	}
	check := func(agents map[string]protocol.AgentInfo, want map[string]state) {
		t.Helper()
		for name, w := range want {
			got := agents[name]
			if got.EnhancedInstalled != w.enhancedInstalled || (got.LoginFound == nil || *got.LoginFound != w.loginFound) || got.DefaultMode != w.defaultMode ||
				got.EnhancedDefault != w.enhancedDefault {
				t.Errorf("%s = enhanced_installed %v, login_found %v, default_mode %q, enhanced_default %v; want %+v",
					name, got.EnhancedInstalled, got.LoginFound, got.DefaultMode, got.EnhancedDefault, w)
			}
		}
	}
	own := list(grantee.ID)
	s.cfg.SessionVMs = true
	vm := list(grantee.ID)
	s.cfg.SessionVMs = false
	if own["codex"].RequiresNewVM || !vm["codex"].RequiresNewVM || vm["claude"].RequiresNewVM {
		t.Fatal("only agents that need a private database mount in a VM should require a new VM")
	}
	check(own, map[string]state{
		"codex": {true, true, "acp", true},
		"omp":   {true, false, "acp", true},
		// Claude's adapter is the owner's, not the grantee's. Claude and
		// OpenCode prefer enhanced before it is installed, and default to
		// it only after.
		"claude":   {false, false, "tui", true},
		"opencode": {false, false, "tui", true},
	})
	codex, _ := harness.Lookup("codex")
	if got := own["codex"].EnhancedInstallScript; got != codex.InstallCommand(true) {
		t.Fatalf("codex enhanced install script = %q", got)
	}
	if got := own["omp"].EnhancedInstallScript; got != "" {
		t.Fatalf("native omp enhanced install script = %q, want none", got)
	}
}

// A server definition replaces the shipped command and may have no ACP one, so
// setup must not start on Enhanced for it.
func TestAgentListRecommendsNoEnhancedForAnOverriddenAgent(t *testing.T) {
	t.Parallel()
	s, member := newAgentTestServer(t)
	s.cfg.Runs = &fakeRuns{overridden: map[string]bool{"claude": true}}
	agents, err := s.ListAgents(t.Context(), member.ID, member.ID)
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]bool{}
	for _, agent := range agents {
		got[agent.Name] = agent.EnhancedDefault
	}
	if got["claude"] || !got["codex"] {
		t.Fatalf("enhanced_default = claude %v, codex %v; want false for the overridden claude and true for codex", got["claude"], got["codex"])
	}
}

func TestAgentListCountsAConsoleSignInOnTheMembersOwnAccountOnly(t *testing.T) {
	t.Parallel()
	s, owner := newAgentTestServer(t)
	ctx := context.Background()
	homes, err := memberhome.New(filepath.Join(t.TempDir(), "homes"), t.TempDir(), nil)
	if err != nil {
		t.Fatal(err)
	}
	s.cfg.Homes = homes
	s.cfg.Runs = &fakeRuns{}
	loginFound := func(member, account domain.MemberID) bool {
		t.Helper()
		raw, marshalErr := json.Marshal(protocol.AgentListParams{AccountMemberID: string(account)})
		if marshalErr != nil {
			t.Fatal(marshalErr)
		}
		result, perr := s.agentList(ctx, member, raw)
		if perr != nil {
			t.Fatal(perr)
		}
		for _, agent := range result.(protocol.AgentListResult).Agents {
			if agent.Name == "claude" && agent.LoginFound != nil {
				return *agent.LoginFound
			}
		}
		t.Fatal("agent.list has no claude with login_found")
		return false
	}
	installInHome(t, homes, owner.ID, ".local/bin/claude")
	if loginFound(owner.ID, owner.ID) {
		t.Fatal("login_found before any sign-in")
	}
	ownerHome, err := homes.Path(owner.ID)
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(ownerHome, ".claude.json"), []byte(`{"primaryApiKey":"fixture-key"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if !loginFound(owner.ID, owner.ID) {
		t.Fatal("the owner's Console sign-in is not a login on their own account")
	}
}

func TestAgentListLeavesHomesAloneAndSurvivesAnUnreadableLogin(t *testing.T) {
	t.Parallel()
	s, owner := newAgentTestServer(t)
	ctx := context.Background()
	grantee := &domain.Member{DisplayName: "grantee", TailnetLogin: "grantee@example.com", Role: domain.RoleCollaborator}
	if err := s.cfg.Store.CreateMember(ctx, grantee); err != nil {
		t.Fatal(err)
	}
	homes, err := memberhome.New(filepath.Join(t.TempDir(), "homes"), t.TempDir(), nil)
	if err != nil {
		t.Fatal(err)
	}
	s.cfg.Homes = homes
	s.cfg.Runs = &fakeRuns{}
	list := func(account domain.MemberID) map[string]protocol.AgentInfo {
		t.Helper()
		raw, marshalErr := json.Marshal(protocol.AgentListParams{AccountMemberID: string(account)})
		if marshalErr != nil {
			t.Fatal(marshalErr)
		}
		result, perr := s.agentList(ctx, grantee.ID, raw)
		if perr != nil {
			t.Fatalf("agent.list on %s: %v", account, perr)
		}
		agents := map[string]protocol.AgentInfo{}
		for _, agent := range result.(protocol.AgentListResult).Agents {
			agents[agent.Name] = agent
		}
		return agents
	}

	list(grantee.ID)
	for _, member := range []domain.MemberID{owner.ID, grantee.ID} {
		// homes.Path would create the home it names.
		if _, statErr := os.Lstat(filepath.Join(homes.Root(), string(member))); !os.IsNotExist(statErr) {
			t.Errorf("agent.list created %s's home: %v", member, statErr)
		}
	}

	if os.Geteuid() == 0 {
		t.Skip("root reads a 0000 directory")
	}
	installInHome(t, homes, grantee.ID, ".local/bin/codex", ".codex/auth.json", ".local/bin/claude", ".claude/.credentials.json")
	home, err := homes.Path(grantee.ID)
	if err != nil {
		t.Fatal(err)
	}
	locked := filepath.Join(home, ".codex")
	if err := os.Chmod(locked, 0); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(locked, 0o700) })
	agents := list(grantee.ID)
	if *agents["codex"].LoginFound || !agents["codex"].Installed {
		t.Errorf("codex with an unreadable login = %+v, want installed with no login found", agents["codex"])
	}
	if !*agents["claude"].LoginFound {
		t.Errorf("claude = %+v, want its readable login found", agents["claude"])
	}
}

func TestAgentInstall(t *testing.T) {
	t.Parallel()
	s, member := newAgentTestServer(t)
	homes, err := memberhome.New(filepath.Join(t.TempDir(), "homes"), t.TempDir(), nil)
	if err != nil {
		t.Fatal(err)
	}
	s.cfg.Homes = homes
	runs := &fakeRuns{}
	s.cfg.Runs = runs
	installInHome(t, homes, member.ID, ".local/bin/claude")
	install := func(params protocol.AgentInstallParams) (protocol.AgentInstallResult, *protocol.Error) {
		t.Helper()
		raw, err := json.Marshal(params)
		if err != nil {
			t.Fatal(err)
		}
		result, perr := s.agentInstall(context.Background(), member.ID, raw)
		if perr != nil {
			return protocol.AgentInstallResult{}, perr
		}
		return result.(protocol.AgentInstallResult), nil
	}
	got, perr := install(protocol.AgentInstallParams{Name: "claude", Enhanced: true})
	if perr != nil {
		t.Fatal(perr)
	}
	want := protocol.AgentInstallResult{LogTail: "installed", Installed: true}
	if got != want {
		t.Fatalf("agent.install = %+v, want %+v", got, want)
	}
	claude, _ := harness.Lookup("claude")
	if calls := runs.Calls(); !slices.Equal(calls, []string{"agent-install:" + string(member.ID) + ":" + claude.InstallCommand(true)}) {
		t.Fatalf("RunController calls = %v", calls)
	}
	for _, refused := range []protocol.AgentInstallParams{{Name: "custom"}, {Name: "mybot"}, {Name: ""}} {
		if _, perr := install(refused); perr == nil || perr.Code != protocol.CodeInvalidParams {
			t.Errorf("agent.install %+v = %v, want invalid params", refused, perr)
		}
	}
}
