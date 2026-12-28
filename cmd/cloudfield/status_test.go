package main

import (
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/3xDevOps/cloudfield/internal/cli"
	"github.com/3xDevOps/cloudfield/internal/protocol"
	"github.com/3xDevOps/cloudfield/internal/shellquote"
	"github.com/3xDevOps/cloudfield/internal/testhome"
)

func TestStatusNotLinkedShowsWhatThisComputerHoldsAndTheFirstStep(t *testing.T) {
	testhome.Isolate(t)
	r, err := gatherStatus()
	if err != nil {
		t.Fatal(err)
	}
	var out strings.Builder
	printStatus(&out, r)
	for _, want := range []string{
		"config      ", filepath.Join("cloudfield", "config.json") + "\n",
		"github      not signed in\n",
		"link        not linked\n",
		named("next        cloudfield login, then cloudfield servers, or cloudfield link --claim <code> for a server you set up\n"),
	} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("status lacks %q:\n%s", want, out.String())
		}
	}
}

// The link runs on a super admin's machine, which may have no cfd.
func TestStatusHandsThePendingApprovalToAnAdmin(t *testing.T) {
	if cli.SelfCommand() == "cloudfield" {
		t.Fatal("this binary is named cloudfield, so a command handed to an admin cannot be told from one the caller runs")
	}
	fakeLinkedServer(t, map[string]*fakeReply{
		protocol.MethodServerInfo: {result: protocol.ServerInfoResult{Member: protocol.Member{ID: "mem-p", Pending: true}}},
	})
	r, err := gatherStatus()
	if err != nil || r.Next != "a super admin links your GitHub account: cloudfield member link --github <login> --member mem-p" {
		t.Fatalf("status of a pending member = next %q, %v; want the admin's command naming cloudfield", r.Next, err)
	}
}

func TestStatusNextStep(t *testing.T) {
	admin := protocol.Member{ID: "mem-1", Role: "admin"}
	ws := []protocol.Workspace{{ID: "ws-1", Name: "app", Role: "admin"}}
	memberWS := []protocol.Workspace{{ID: "ws-1", Name: "app", Role: "collaborator"}}
	found, missing := true, false
	ready := []protocol.AgentInfo{{Name: "mine", Installed: true}}
	sha := strings.Repeat("a", 40)
	for _, tc := range []struct {
		name       string
		member     protocol.Member
		workspaces []protocol.Workspace
		agents     []protocol.AgentInfo
		mirrors    map[string]protocol.WorkspaceMirrorResult
		want       string
	}{
		{"no workspace", admin, nil, nil, nil, named("cloudfield workspace import <path|url>")},
		{"no workspace, super admin", protocol.Member{Role: "super_admin"}, nil, nil, nil, named("cloudfield workspace import <path|url>")},
		{"no workspace, not an admin", protocol.Member{Role: "member"}, nil, nil, nil, "an admin runs: cloudfield workspace import <path|url>"},
		{"no agent installed", admin, ws, []protocol.AgentInfo{{Name: "claude"}}, nil, named("cloudfield agent add <name>")},
		{"no login file, device login", admin, ws, []protocol.AgentInfo{{Name: "claude"}, {Name: "codex", Installed: true, LoginFound: &missing, LoginCommand: "codex login --device-auth", LoginKind: "device"}}, nil, named("cloudfield agent login codex")},
		{"no login file, interactive login", admin, ws, []protocol.AgentInfo{{Name: "codex"}, {Name: "claude", Installed: true, LoginFound: &missing, LoginCommand: "claude auth login", LoginKind: "interactive"}}, nil, "a human runs in a terminal: cloudfield agent login claude"},
		{"no login file, custom agent", admin, ws, []protocol.AgentInfo{{Name: "mine", Installed: true, LoginFound: &missing}}, nil, "a human runs in a terminal: cloudfield terminal, then mine's own sign-in"},
		{"one agent signed out beside one logged in", admin, ws, []protocol.AgentInfo{{Name: "codex", Installed: true, LoginFound: &found}, {Name: "claude", Installed: true, LoginFound: &found, LoginProblem: "the agent refused", LoginCommand: "claude auth login", LoginKind: "interactive"}}, nil, "a human runs in a terminal: cloudfield agent login claude"},
		{"one agent logged in", admin, ws, []protocol.AgentInfo{{Name: "claude", Installed: true, LoginFound: &missing}, {Name: "codex", Installed: true, LoginFound: &found}}, nil, ""},
		{"no login path declared", admin, ws, []protocol.AgentInfo{{Name: "mine", Installed: true}}, nil, ""},
		{"mirror fetched, not adopted", admin, ws, ready, map[string]protocol.WorkspaceMirrorResult{"ws-1": {Enabled: true, Status: "ready", Generation: 3, ObservedCommit: sha}}, "a human runs: cloudfield workspace mirror adopt --workspace ws-1 --generation 3 --commit " + sha + " --yes"},
		{"mirror never fetched", admin, ws, ready, map[string]protocol.WorkspaceMirrorResult{"ws-1": {Enabled: true, Status: "auth-failed", LastError: "denied"}}, named("cloudfield workspace mirror refresh --workspace ws-1")},
		{"mirror adopted", admin, ws, ready, map[string]protocol.WorkspaceMirrorResult{"ws-1": {Enabled: true, Status: "ready", ObservedCommit: sha, AcceptedCommit: sha}}, ""},
		{"mirror fetched, not an admin", protocol.Member{Role: "member"}, memberWS, ready, map[string]protocol.WorkspaceMirrorResult{"ws-1": {Enabled: true, Status: "ready", Generation: 3, ObservedCommit: sha}}, "an admin runs: cloudfield workspace mirror adopt --workspace ws-1 --generation 3 --commit " + sha + " --yes"},
		{"mirror never fetched, not an admin", protocol.Member{Role: "member"}, memberWS, ready, map[string]protocol.WorkspaceMirrorResult{"ws-1": {Enabled: true, Status: "auth-failed"}}, "an admin runs: cloudfield workspace mirror refresh --workspace ws-1"},
		{"mirror never fetched, older server's admin", admin, []protocol.Workspace{{ID: "ws-1", Name: "app"}}, ready, map[string]protocol.WorkspaceMirrorResult{"ws-1": {Enabled: true, Status: "auth-failed"}}, named("cloudfield workspace mirror refresh --workspace ws-1")},
	} {
		if got := nextStep(tc.member, tc.workspaces, tc.agents, tc.mirrors, nil); got != tc.want {
			t.Errorf("%s: next = %q, want %q", tc.name, got, tc.want)
		}
	}
}

func TestStatusNextStepSeedsAnUnpushedBase(t *testing.T) {
	ws := []protocol.Workspace{{ID: "ws-1", Name: "app", BaseBranch: "main", Role: "admin"}}
	ready := []protocol.AgentInfo{{Name: "mine", Installed: true}}
	for _, tc := range []struct {
		name   string
		member protocol.Member
		clone  string
		want   string
	}{
		{"clone linked", protocol.Member{Role: "admin"}, "/src/my app", "git -C '/src/my app' push cloudfield main"},
		{"no clone", protocol.Member{Role: "admin"}, "", named("cloudfield workspace import <path>")},
		{"no clone, not an admin", protocol.Member{Role: "member"}, "", "an admin runs: cloudfield workspace import <path>"},
	} {
		ws := ws
		if tc.member.Role == "member" {
			ws = []protocol.Workspace{{ID: "ws-1", Name: "app", BaseBranch: "main", Role: "collaborator"}}
		}
		got := nextStep(tc.member, ws, ready, nil, map[string]seedClone{"ws-1": {path: tc.clone, remote: "cloudfield"}})
		if got != tc.want {
			t.Errorf("%s: next = %q, want %q", tc.name, got, tc.want)
		}
	}
}

// The seeding step names cloudfield whenever the clone has it, as before; a
// cloudfield remote only when it is the clone's one remote on the server.
func TestStatusNextStepNamesTheClonesRemote(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not on PATH")
	}
	ws := []protocol.Workspace{{ID: "ws_1", Name: "app", BaseBranch: "main", Role: "admin"}}
	ready := []protocol.AgentInfo{{Name: "mine", Installed: true}}
	for _, tc := range []struct {
		name    string
		remotes [][2]string
		want    string
	}{
		{"both, two workspaces", [][2]string{{"cloudfield", "ssh://cloudfield@host:2222/ws_1.git"}, {"cloudfield", "ssh://cloudfield@host:2222/ws_2.git"}}, "cloudfield"},
		{"both, one URL", [][2]string{{"cloudfield", "ssh://cloudfield@host:2222/ws_1.git"}, {"cloudfield", "ssh://cloudfield@host:2222/ws_1.git"}}, "cloudfield"},
		{"only cloudfield, on the host", [][2]string{{"cloudfield", "ssh://cloudfield@host:2222/ws_1.git"}}, "cloudfield"},
		{"only cloudfield, elsewhere", [][2]string{{"cloudfield", "git@github.com:acme/app.git"}}, "cloudfield"},
	} {
		repo := t.TempDir()
		args := [][]string{{"init", "-q"}}
		for _, r := range tc.remotes {
			args = append(args, []string{"remote", "add", r[0], r[1]})
		}
		for _, a := range args {
			if out, err := exec.Command("git", append([]string{"-C", repo}, a...)...).CombinedOutput(); err != nil {
				t.Fatalf("git %v: %v: %s", a, err, out)
			}
		}
		cfg := cli.Config{Addr: "host:2222", Repos: []cli.LinkedRepo{{WorkspaceID: "ws_1", Path: repo}}}
		got := nextStep(protocol.Member{Role: "admin"}, ws, ready, nil, map[string]seedClone{"ws_1": unseededClone(cfg, "ws_1")})
		if want := "git -C " + shellquote.Quote(repo) + " push " + tc.want + " main"; got != want {
			t.Errorf("%s: next = %q, want %q", tc.name, got, want)
		}
	}
}

func TestStatusListsLinkedClones(t *testing.T) {
	var out strings.Builder
	printStatus(&out, statusReport{
		Link:       &statusLink{Addr: "host:2222"},
		Workspaces: []protocol.Workspace{{ID: "ws_app", Name: "app"}},
		Repos: []statusRepo{
			{LinkedRepo: cli.LinkedRepo{WorkspaceID: "ws_app", Path: "/src/app"}},
			{LinkedRepo: cli.LinkedRepo{WorkspaceID: "ws_gone", Path: "/src/old"}},
			{LinkedRepo: cli.LinkedRepo{Path: "/src/moved"}, Error: "git remote: exit status 128"},
		},
	})
	for _, want := range []string{
		"repo        /src/app -> workspace app (ws_app)\n",
		"repo        /src/old -> workspace ws_gone, not on this server\n",
		"repo        /src/moved: git remote: exit status 128\n",
	} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("status lacks %q:\n%s", want, out.String())
		}
	}
}
