package scheduler

import (
	"cmp"
	"crypto/sha256"
	"fmt"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/pelletier/go-toml/v2"

	"github.com/3xDevOps/cloudfield/internal/carry"
	"github.com/3xDevOps/cloudfield/internal/carry/reason"
	"github.com/3xDevOps/cloudfield/internal/coordhooks"
	"github.com/3xDevOps/cloudfield/internal/coordtransport"
	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/harness"
	"github.com/3xDevOps/cloudfield/internal/ompbroker"
	"github.com/3xDevOps/cloudfield/internal/runtime"
	"github.com/3xDevOps/cloudfield/internal/store"
)

// madeUpForgeToken has the shape of a GitHub token and was never issued.
func madeUpForgeToken() string {
	return "ghp_" + fmt.Sprintf("%x", sha256.Sum256([]byte("made-up")))[:36]
}

// A login file of any agent that holds a forge token cannot be carried.
func TestLoginFileWithAForgeTokenCannotBeCarried(t *testing.T) {
	t.Parallel()
	for agent, rel := range map[string]string{
		"gemini": ".gemini/.env", "opencode": ".local/share/opencode/auth.json", "pi": ".pi/agent/auth.json",
	} {
		t.Run(agent, func(t *testing.T) {
			t.Parallel()
			e := newTestEnv(t, nil)
			h, err := e.cfg.Homes.Path(e.member.ID)
			if err != nil {
				t.Fatal(err)
			}
			writeHomeFile(t, h, rel, "GITHUB_TOKEN="+madeUpForgeToken()+"\n")
			p, _ := harness.Lookup(agent)
			run := &domain.Run{ID: "run-carried", MemberID: e.member.ID, Harness: agent}
			why, detail, err := e.sched.agentReason(run, p)
			if why != reason.AgentForgeLogin || detail != "File: ~/"+rel || err != nil {
				t.Errorf("reason = %q, %q, %v; want %q for ~/%s", why, detail, err, reason.AgentForgeLogin, rel)
			}
		})
	}
}

// An agent that is not a shipped profile, or a shipped one whose login
// paths were changed, cannot be carried.
func TestAgentNotShippedCannotBeCarried(t *testing.T) {
	t.Parallel()
	e := newTestEnv(t, nil)
	claude, _ := harness.Lookup("claude")
	moved := claude
	moved.CredentialPaths = []string{".config/gh/hosts.yml"}
	for name, tc := range map[string]struct {
		profile harness.Profile
		want    reason.Reason
	}{
		"wrapper":            {harness.Definition{Name: "wrapper", TUIArgs: []string{"wrapper"}, CredentialPaths: []string{"/root/.config/gh/hosts.yml"}}.Profile(), reason.AgentNotShipped},
		"moved claude login": {moved, reason.AgentNotShipped},
		"claude":             {claude, ""},
		"claude definition":  {harness.Definition{Name: "claude", TUIArgs: []string{"claude"}, CredentialPaths: []string{"/root/.claude/.credentials.json"}}.Profile(), ""},
	} {
		run := &domain.Run{ID: "run-carried", MemberID: e.member.ID, Harness: tc.profile.Name}
		if why, _, err := e.sched.agentReason(run, tc.profile); why != tc.want || err != nil {
			t.Errorf("%s: reason = %q, %v; want %q", name, why, err, tc.want)
		}
	}
}

// A Claude Code sign-in kept in its settings, the account's API key or an
// added Console login, cannot be carried.
func TestSignInKeptInSettingsCannotBeCarried(t *testing.T) {
	t.Parallel()
	e := newLoginShareEnv(t)
	claude, _ := harness.Lookup("claude")
	run := &domain.Run{ID: "run-carried", MemberID: e.member.ID, Harness: "claude"}
	if why, detail, err := e.sched.agentReason(run, claude); why != reason.LoginSettings || detail != "File: ~/.claude.json" || err != nil {
		t.Errorf("API key: reason = %q, %q, %v; want %q", why, detail, err, reason.LoginSettings)
	}
	writeHomeFile(t, e.adaHome, ".claude.json", "{not JSON")
	if why, detail, err := e.sched.agentReason(run, claude); why != reason.LoginSettings || !strings.HasPrefix(detail, "Detail: ") || err != nil {
		t.Errorf("unreadable settings: reason = %q, %q, %v; want %q with the error", why, detail, err, reason.LoginSettings)
	}
	console := e.addLogin(t, e.member.ID, "lgn-cons000000", "console", "")
	run = &domain.Run{ID: "run-carried", MemberID: e.member.ID, AccountMemberID: console.Member, AccountLogin: console.Login, Harness: "claude"}
	if why, _, err := e.sched.agentReason(run, claude); why != reason.LoginSettings || err != nil {
		t.Errorf("added Console login: reason = %q, %v; want %q", why, err, reason.LoginSettings)
	}
}

// A carried Gemini CLI home holds a settings file with the account's kind
// of sign-in and nothing else of its settings; a settings file that cannot
// be read gives login_settings with the error.
func TestCarriedGeminiSettingsHoldOnlyTheSignInKind(t *testing.T) {
	t.Parallel()
	gemini, _ := harness.Lookup("gemini")
	for name, tc := range map[string]struct {
		settings, want string
		fails          bool
	}{
		"kind":        {settings: `{"security":{"auth":{"selectedType":"oauth-personal"}},"mcpServers":{"made-up":{"command":"made-up"}}}`, want: `{"security":{"auth":{"selectedType":"oauth-personal"}}}`},
		"no kind":     {settings: `{"mcpServers":{"made-up":{"command":"made-up"}}}`},
		"not a name":  {settings: `{"security":{"auth":{"selectedType":"made up; rm"}}}`, fails: true},
		"not JSON":    {settings: `{"security":`, fails: true},
		"no settings": {},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			e := newTestEnv(t, nil)
			h, err := e.cfg.Homes.Path(e.member.ID)
			if err != nil {
				t.Fatal(err)
			}
			writeHomeFile(t, h, ".gemini/oauth_creds.json", "{}\n")
			if tc.settings != "" {
				writeHomeFile(t, h, ".gemini/settings.json", tc.settings)
			}
			run := &domain.Run{ID: "run-carried", MemberID: e.member.ID, Harness: "gemini", Permission: domain.PermissionDefault}
			why, detail, err := e.sched.agentReason(run, gemini)
			if err != nil {
				t.Fatal(err)
			}
			if tc.fails {
				if why != reason.LoginSettings || !strings.HasPrefix(detail, "Detail: ") {
					t.Errorf("reason = %q, %q; want %q with the error", why, detail, reason.LoginSettings)
				}
				return
			}
			if why != "" {
				t.Fatalf("reason = %q, %q", why, detail)
			}
			if why, detail, err = e.sched.viewReason(t.Context(), run, gemini); why != "" || err != nil {
				t.Fatalf("view reason = %q, %q, %v", why, detail, err)
			}
			e.confine(run.ID, true)
			plan, err := e.sched.BuildEnvironmentPlan(t.Context(), run, e.ws, e.member, gemini, EnvironmentPurposeRun)
			if err != nil {
				t.Fatal(err)
			}
			if got, ok := viewOf(t, plan).files[".gemini/settings.json"]; got != tc.want || ok != (tc.want != "") {
				t.Errorf("~/.gemini/settings.json = %q, %v; want %q", got, ok, tc.want)
			}
		})
	}
}

// Gemini CLI settings that turn unreadable after the agent's login was
// checked give the start login_settings with the error.
func TestCarriedGeminiSettingsChangedBeforeTheStart(t *testing.T) {
	t.Parallel()
	gemini, _ := harness.Lookup("gemini")
	e := newTestEnv(t, nil)
	h, err := e.cfg.Homes.Path(e.member.ID)
	if err != nil {
		t.Fatal(err)
	}
	writeHomeFile(t, h, ".gemini/oauth_creds.json", "{}\n")
	writeHomeFile(t, h, ".gemini/settings.json", `{"security":{"auth":{"selectedType":"oauth-personal"}}}`)
	run := &domain.Run{ID: "run-carried", MemberID: e.member.ID, Harness: "gemini", Permission: domain.PermissionDefault}
	if why, detail, reasonErr := e.sched.agentReason(run, gemini); why != "" || reasonErr != nil {
		t.Fatalf("reason = %q, %q, %v", why, detail, reasonErr)
	}
	writeHomeFile(t, h, ".gemini/settings.json", `{"security":`)
	why, detail, err := e.sched.viewReason(t.Context(), run, gemini)
	if why != reason.LoginSettings || !strings.HasPrefix(detail, "Detail: ") || err != nil {
		t.Errorf("view reason = %q, %q, %v; want %q with the error", why, detail, err, reason.LoginSettings)
	}
}

// A carried session plans no omp broker and no program disks.
func TestCarriedPlanHasNoOmpBrokerOrProgramDisks(t *testing.T) {
	t.Parallel()
	e := newTestEnv(t, nil)
	e.sched.cfg.Runtime = vmRuntime{}
	state, err := os.MkdirTemp("", "omp")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(state) })
	e.sched.cfg.StateDir = state
	e.sched.useOMPBroker(ompbroker.NewManager(ompbroker.Config{Dir: t.TempDir()}))
	for _, agent := range []string{"omp", "claude"} {
		p, _ := harness.Lookup(agent)
		for _, confined := range []bool{false, true} {
			run := &domain.Run{ID: domain.RunID(fmt.Sprintf("run-%s-%v", agent, confined)), MemberID: e.member.ID, Harness: agent, Permission: domain.PermissionDefault}
			e.confine(run.ID, confined)
			plan, err := e.sched.BuildEnvironmentPlan(t.Context(), run, e.ws, e.member, p, EnvironmentPurposeRun)
			if err != nil {
				t.Fatal(err)
			}
			broker := plan.Env["OMP_AUTH_BROKER_URL"] != ""
			for _, m := range plan.Mounts {
				broker = broker || m.ContainerPath == ompBrokerDir
			}
			if broker != !confined {
				t.Errorf("%s, confined %v: omp broker %v", agent, confined, broker)
			}
			if programs := len(plan.Programs) > 0; programs != !confined {
				t.Errorf("%s, confined %v: program disks %+v", agent, confined, plan.Programs)
			}
		}
	}
}

// The omp broker serves no carried session, nor a session whose parent
// is carried.
func TestOmpBrokerRefusesACarriedSession(t *testing.T) {
	t.Parallel()
	e := newTestEnv(t, nil)
	confiner := &fakeConfiner{}
	e.sched.SetConfiner(confiner)
	parent := &domain.Run{WorkspaceID: e.ws.ID, MemberID: e.member.ID, Harness: "omp", Mode: domain.LaunchTUI, Status: domain.RunRunning}
	if err := e.db.CreateRun(t.Context(), parent); err != nil {
		t.Fatal(err)
	}
	child := &domain.Run{WorkspaceID: e.ws.ID, MemberID: e.member.ID, Harness: "omp", Mode: domain.LaunchTUI, Status: domain.RunRunning}
	if err := e.db.CreateRun(t.Context(), child); err != nil {
		t.Fatal(err)
	}
	for _, id := range []domain.RunID{parent.ID, child.ID} {
		if _, err := e.sched.authorizeOMP(t.Context(), string(id)); err != nil {
			t.Fatalf("an ordinary session = %v", err)
		}
	}
	if err := confiner.Record(t.Context(), parent.ID, carry.Confinement{Confined: true}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.sched.authorizeOMP(t.Context(), string(parent.ID)); err == nil || !strings.Contains(err.Error(), "carried session") {
		t.Errorf("the carried session = %v, want a refusal", err)
	}
	child.ParentRunID = parent.ID
	if carried, err := e.sched.carriedOrChildOfCarried(t.Context(), child); !carried || err != nil {
		t.Errorf("the carried session's child = %v, %v; want carried", carried, err)
	}
}

// A carried Codex session gets the developer_instructions its start kept,
// in its own ~/.codex/config.toml, written anew at each start over what the
// session wrote there, and in a Standard launch's argument,
// only when they pass the screen of an instruction file; an ordinary
// session gets them all. A config that cannot be read leaves them out
// with a note, never failing the start, and a later edit of the member
// home does not reach the running session.
func TestCarriedCodexDeveloperInstructionsAreScreened(t *testing.T) {
	t.Parallel()
	codex, _ := harness.Lookup("codex")
	long := strings.Repeat("Prefer small diffs. ", 7680)
	for _, tc := range []struct {
		name, config, value string
		confined, acp       bool
		// kept: in the launch's instructions; copied: in the carried
		// home's config.toml; note: in the start's left-out list.
		kept, copied bool
		note         string
	}{
		{name: "plain carried", value: "Prefer small diffs.", confined: true, kept: true, copied: true},
		{name: "plain carried enhanced", value: "Prefer small diffs.", confined: true, acp: true, kept: true, copied: true},
		{name: "token carried", value: "Push with " + madeUpForgeToken() + ".", confined: true, note: "(secret detected at "},
		{name: "token ordinary", value: "Push with " + madeUpForgeToken() + ".", kept: true},
		{name: "array carried", config: "developer_instructions = [\"Prefer small diffs.\"]\n", confined: true, note: "(could not be read)"},
		{name: "long carried", value: long, confined: true, copied: true, note: "(over the 128 KiB limit of a command-line argument)"},
		{name: "long carried enhanced", value: long, confined: true, acp: true, kept: true, copied: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			e := newTestEnv(t, withServerBinary(fakeServerBinary(t, "role card cli")))
			root := t.TempDir()
			e.sched.UseCoordination(&recordingCoordinator{
				fakeCoordinator: fakeCoordinator{root: filepath.Join(root, "coord")},
				files:           make(map[domain.RunID]map[string][]byte),
			}, filepath.Join(root, "bin"), true)
			h, err := e.cfg.Homes.Path(e.member.ID)
			if err != nil {
				t.Fatal(err)
			}
			writeHomeFile(t, h, ".codex/config.toml", cmp.Or(tc.config, "developer_instructions = \""+tc.value+"\"\nmodel = \"made-up-model\"\n[mcp_servers.made-up]\ncommand = \"made-up\"\n"))
			run := &domain.Run{ID: "run-carried", WorkspaceID: e.ws.ID, MemberID: e.member.ID, Harness: "codex", Mode: domain.LaunchTUI, ACP: tc.acp, Permission: domain.PermissionDefault}
			e.confine(run.ID, tc.confined)
			sub := e.subscribe(t)
			var left []string
			if tc.confined {
				writeHomeFile(t, filepath.Join(e.sched.scratchRoot(), string(run.ID), carriedUpperName, "upper"), ".codex/config.toml", "model = \"written-by-the-session\"\n")
				plan, planErr := e.sched.BuildEnvironmentPlan(t.Context(), run, e.ws, e.member, codex, EnvironmentPurposeRun)
				if planErr != nil {
					t.Fatal(planErr)
				}
				left = plan.LeftOut
				got, ok := viewOf(t, plan).files[".codex/config.toml"]
				if ok != tc.copied {
					t.Fatalf("the carried home's ~/.codex/config.toml = %q, %v; want it %v", got, ok, tc.copied)
				}
				var keys map[string]any
				if parseErr := toml.Unmarshal([]byte(got), &keys); ok && (parseErr != nil || len(keys) != 1 || keys["developer_instructions"] != tc.value) {
					t.Errorf("the carried home's ~/.codex/config.toml = %q, %v; want only developer_instructions", got, parseErr)
				}
				if slices.ContainsFunc(plan.Mounts, func(m runtime.Mount) bool { return m.ContainerPath == path.Join(plan.Home, ".codex/config.toml") }) {
					t.Error("the carried home's ~/.codex/config.toml is a mount Codex cannot rename a new file over")
				}
				writeHomeFile(t, h, ".codex/config.toml", "developer_instructions = \"Edited later.\"\n")
			}
			text, err := e.sched.launchInstructions(t.Context(), run, codex, harness.NativeLaunch{}, coordhooks.NewCLI, coordtransport.CloudfieldMountDir, false, nil)
			if err != nil {
				t.Fatal(err)
			}
			held := tc.value != "" && strings.Contains(text, tc.value)
			if text == "" || held != tc.kept || strings.Contains(text, "Edited later.") {
				t.Errorf("instructions hold the member's %v and the later edit %v; want %v and false", held, strings.Contains(text, "Edited later."), tc.kept)
			}
			for _, a := range codex.InstructionLaunchArgs(coordtransport.CloudfieldMountDir, text) {
				if !tc.acp && len(a) >= maxArgBytes {
					t.Errorf("an argument of %d bytes", len(a))
				}
			}
			if tc.note != "" {
				named := strings.Contains(instructionsNote(left), "developer_instructions in ~/.codex/config.toml "+tc.note)
				if !named && notesHolding(sub, run.ID, "developer_instructions in ~/.codex/config.toml "+tc.note) == 0 {
					t.Errorf("no note names developer_instructions %s; left out %v", tc.note, left)
				}
			}
		})
	}
}

// A carried start of a run an ordinary isolated start wrote to does not
// see what that start wrote.
func TestCarriedStartAfterOrdinaryStartGetsAFreshUpper(t *testing.T) {
	t.Parallel()
	e := newTestEnv(t, nil)
	h, err := e.cfg.Homes.Path(e.member.ID)
	if err != nil {
		t.Fatal(err)
	}
	writeCarryHome(t, h)
	claude, _ := harness.Lookup("claude")
	run := &domain.Run{ID: "run-carried", MemberID: e.member.ID, Harness: "claude", Permission: domain.PermissionIsolated}
	e.confine(run.ID, false)
	ordinary, err := e.sched.BuildEnvironmentPlan(t.Context(), run, e.ws, e.member, claude, EnvironmentPurposeRun)
	if err != nil {
		t.Fatal(err)
	}
	writeHomeFile(t, filepath.Join(ordinary.Mounts[0].Overlay, "upper"), ".config/gh/hosts.yml", "github.com:\n    oauth_token: canary-upper\n")
	e.confine(run.ID, true)
	carried, err := e.sched.BuildEnvironmentPlan(t.Context(), run, e.ws, e.member, claude, EnvironmentPurposeRun)
	if err != nil {
		t.Fatal(err)
	}
	if at := viewOf(t, carried).shows("canary-upper"); len(at) > 0 {
		t.Errorf("the carried home shows the ordinary start's write at %v", at)
	}
}

// A carried home's lower layer holds each directory on the way to a mount
// in it, so none is created by the runtime.
func TestCarriedLowerHoldsTheParentsOfItsMounts(t *testing.T) {
	t.Parallel()
	e := newTestEnv(t, nil)
	h, err := e.cfg.Homes.Path(e.member.ID)
	if err != nil {
		t.Fatal(err)
	}
	writeCarryHome(t, h)
	plan := carriedClaudePlan(t, e)
	owned := os.Geteuid() == 0
	if owned {
		if err := e.sched.applyRunOwnership(e.ws, &domain.Run{ID: "run-carried"}, e.member.ID, plan.Mounts, "1000:1000"); err != nil {
			t.Fatal(err)
		}
	}
	for _, m := range plan.Mounts[1:] {
		rel, ok := strings.CutPrefix(m.ContainerPath, plan.Home+"/")
		if !ok || path.Dir(rel) == "." {
			continue
		}
		dir := filepath.Join(plan.Mounts[0].HostPath, path.Dir(rel))
		if info, err := os.Lstat(dir); err != nil || !info.IsDir() {
			t.Errorf("the lower layer has no directory ~/%s for %s: %v", path.Dir(rel), m.ContainerPath, err)
			continue
		}
		if got := ownerOf(t, dir); owned && got != 1000 {
			t.Errorf("~/%s in the lower layer is owned by %d, want the session user 1000", path.Dir(rel), got)
		}
	}
}

// A carried session on an added Claude login mounts one account settings
// file, the carried home's own.
func TestCarriedAddedClaudeLoginHasOneAccountConfig(t *testing.T) {
	t.Parallel()
	e := newLoginShareEnv(t)
	work := e.addLogin(t, e.member.ID, "lgn-work000000", "work", workLogin)
	claude, _ := harness.Lookup("claude")
	run := &domain.Run{ID: "run-carried", MemberID: e.member.ID, AccountMemberID: work.Member, AccountLogin: work.Login, Harness: "claude", Permission: domain.PermissionDefault}
	e.confine(run.ID, true)
	plan, err := e.sched.BuildEnvironmentPlan(t.Context(), run, e.ws, e.member, claude, EnvironmentPurposeRun)
	if err != nil {
		t.Fatal(err)
	}
	var configs []runtime.Mount
	for _, m := range plan.Mounts {
		if m.ContainerPath == path.Join(plan.Home, ".claude/.claude.json") {
			configs = append(configs, m)
		}
	}
	if len(configs) != 1 || !strings.Contains(configs[0].HostPath, carriedAccountDirName) {
		t.Errorf("account settings mounts %+v, want the carried home's own", configs)
	}
}

// A carried session on a shared account whose owner holds the agent's
// install, which its launcher does not, has that install.
func TestCarriedSharedAccountLinksTheOwnersInstall(t *testing.T) {
	t.Parallel()
	e := newShareEnv(t, nil)
	writeCarryHome(t, e.ownerHome)
	if err := os.Chmod(filepath.Join(e.ownerHome, claudeVersion), 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := e.db.ShareAccount(t.Context(), e.owner.ID, e.member.ID); err != nil {
		t.Fatal(err)
	}
	claude, _ := harness.Lookup("claude")
	run := &domain.Run{ID: "run-carried", MemberID: e.member.ID, AccountMemberID: e.owner.ID, Harness: "claude", Permission: domain.PermissionDefault}
	e.confine(run.ID, true)
	plan, err := e.sched.BuildEnvironmentPlan(t.Context(), run, e.ws, e.member, claude, EnvironmentPurposeRun)
	if err != nil {
		t.Fatal(err)
	}
	if got := viewOf(t, plan).files[claudeVersion]; got != "made-up claude\n" {
		t.Errorf("~/%s = %q, want the owner's install", claudeVersion, got)
	}
}

// A login file that is a symlink gives a carried start home_links with the
// file named, through the carry decision.
func TestSymlinkedLoginGivesHomeLinksThroughConfine(t *testing.T) {
	t.Parallel()
	e := newTestEnv(t, func(cfg *Config) {
		cfg.Egress = fakeEgress{"HTTPS_PROXY": "http://172.30.0.1:3128"}
	})
	h, err := e.cfg.Homes.Path(e.member.ID)
	if err != nil {
		t.Fatal(err)
	}
	writeHomeFile(t, h, ".ssh/id_ed25519", "made-up key\n")
	homeSymlink(t, h, "../.ssh/id_ed25519", agentLogin)
	run := &domain.Run{ID: "run-carried", WorkspaceID: e.ws.ID, MemberID: e.member.ID, Harness: "claude", Branch: "cloudfield/fix", BaseBranch: "main", Permission: domain.PermissionDefault}
	e.sched.SetConfiner(confinerOver(e.db, marksOf{run.ID: true}))
	conf, err := e.sched.confine(t.Context(), run, e.ws, e.member)
	if err != nil {
		t.Fatal(err)
	}
	if conf.Reason != reason.HomeLinks || conf.Detail != "File: ~/"+agentLogin {
		t.Errorf("confinement %+v, want %q naming ~/%s", conf, reason.HomeLinks, agentLogin)
	}
}

// On a shared account, the login checked is the account owner's.
func TestSharedAccountLoginIsCheckedInTheOwnersHome(t *testing.T) {
	t.Parallel()
	e := newShareEnv(t, nil)
	writeHomeFile(t, e.adaHome, agentLogin, agentLoginContent)
	writeHomeFile(t, e.ownerHome, ".ssh/id_ed25519", "made-up key\n")
	homeSymlink(t, e.ownerHome, "../.ssh/id_ed25519", agentLogin)
	claude, _ := harness.Lookup("claude")
	run := &domain.Run{ID: "run-carried", MemberID: e.member.ID, AccountMemberID: e.owner.ID, Harness: "claude"}
	if why, detail, err := e.sched.agentReason(run, claude); why != reason.HomeLinks || detail != "File: ~/"+agentLogin || err != nil {
		t.Errorf("reason = %q, %q, %v; want %q", why, detail, err, reason.HomeLinks)
	}
}

// On a shared account, a login file the owner lacks comes from the
// launcher's home and is checked there.
func TestSharedAccountChecksTheLaunchersOwnLogin(t *testing.T) {
	t.Parallel()
	gemini, _ := harness.Lookup("gemini")
	for name, linked := range map[string]bool{"plain": false, "symlink": true} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			e := newShareEnv(t, nil)
			writeHomeFile(t, e.ownerHome, ".gemini/settings.json", `{"security":{"auth":{"selectedType":"oauth-personal"}}}`)
			if linked {
				writeHomeFile(t, e.adaHome, ".ssh/id_ed25519", "made-up key\n")
				homeSymlink(t, e.adaHome, "../.ssh/id_ed25519", ".gemini/oauth_creds.json")
			} else {
				writeHomeFile(t, e.adaHome, ".gemini/oauth_creds.json", "{}\n")
			}
			run := &domain.Run{ID: "run-carried", MemberID: e.member.ID, AccountMemberID: e.owner.ID, Harness: "gemini"}
			why, detail, err := e.sched.agentReason(run, gemini)
			if err != nil {
				t.Fatal(err)
			}
			if linked && (why != reason.HomeLinks || detail != "File: ~/.gemini/oauth_creds.json") || !linked && why != "" {
				t.Errorf("reason = %q, %q", why, detail)
			}
		})
	}
}

// CarryReason answers for the account of the member's launch defaults
// when it is one shared with them, and names that account.
func TestCarryReasonOnALaunchDefaultAccount(t *testing.T) {
	t.Parallel()
	for name, shared := range map[string]bool{"shared": true, "not shared": false} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			e := newShareEnv(t, nil)
			writeHomeFile(t, e.ownerHome, ".ssh/id_ed25519", "made-up key\n")
			homeSymlink(t, e.ownerHome, "../.ssh/id_ed25519", agentLogin)
			writeHomeFile(t, e.adaHome, agentLogin, agentLoginContent)
			if shared {
				if _, err := e.db.ShareAccount(t.Context(), e.owner.ID, e.member.ID); err != nil {
					t.Fatal(err)
				}
			}
			if err := e.db.PutLaunchDefaults(t.Context(), e.member.ID, store.LaunchDefaults{Agent: "claude", Account: e.owner.ID, Source: "member"}, 0); err != nil {
				t.Fatal(err)
			}
			why, detail, err := e.sched.CarryReason(t.Context(), e.member.ID, "claude")
			want, wantDetail := reason.Reason(""), ""
			if shared {
				want, wantDetail = reason.HomeLinks, "Account: "+e.owner.DisplayName+"\nFile: ~/"+agentLogin
			}
			if why != want || detail != wantDetail || err != nil {
				t.Errorf("reason = %q, %q, %v; want %q, %q", why, detail, err, want, wantDetail)
			}
		})
	}
}

// CarryReason answers for a member and an agent, before any start.
func TestCarryReasonBeforeAStart(t *testing.T) {
	t.Parallel()
	e := newTestEnv(t, nil)
	h, err := e.cfg.Homes.Path(e.member.ID)
	if err != nil {
		t.Fatal(err)
	}
	writeHomeFile(t, h, ".codex/auth.json", "{}\n")
	writeHomeFile(t, h, ".ssh/id_ed25519", "made-up key\n")
	homeSymlink(t, h, "../.ssh/id_ed25519", agentLogin)
	for agent, want := range map[string]reason.Reason{
		"codex": "", "claude": reason.HomeLinks, "copilot": reason.AgentForgeLogin, "fake": reason.AgentNotShipped,
	} {
		if why, _, err := e.sched.CarryReason(t.Context(), e.member.ID, agent); why != want || err != nil {
			t.Errorf("%s: reason = %q, %v; want %q", agent, why, err, want)
		}
	}
}

// A carried start still updates the agent in the home that holds its
// install.
func TestCarriedLaunchStillSchedulesTheUpdate(t *testing.T) {
	t.Parallel()
	e, _, _ := newUpdateEnv(t, nil)
	installInHome(t, e, "claude")
	h, err := e.cfg.Homes.Path(e.member.ID)
	if err != nil {
		t.Fatal(err)
	}
	claude, _ := harness.Lookup("claude")
	run := &domain.Run{ID: "run-carried", WorkspaceID: e.ws.ID, MemberID: e.member.ID, Harness: "claude"}
	plan := &EnvironmentPlan{Home: "/root", Confined: true, Mounts: []runtime.Mount{{HostPath: t.TempDir(), ContainerPath: "/root", Overlay: t.TempDir()}}}
	e.sched.updateHarness(run, plan, claude)
	e.sched.mu.Lock()
	_, scheduled := e.sched.harnessUpdates[harnessUpdateKey{home: h, harness: "claude"}]
	e.sched.mu.Unlock()
	waitHarnessUpdates(t, e)
	if !scheduled {
		t.Error("no update of the member home's install")
	}
}

// A carried session on a shared account whose owner alone holds the
// agent's install schedules no update: the update runs only in its
// launcher's own home.
func TestCarriedLaunchNeverUpdatesTheOwnersInstall(t *testing.T) {
	t.Parallel()
	e := newShareEnv(t, nil)
	writeCarryHome(t, e.ownerHome)
	if err := os.Chmod(filepath.Join(e.ownerHome, claudeVersion), 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := e.db.ShareAccount(t.Context(), e.owner.ID, e.member.ID); err != nil {
		t.Fatal(err)
	}
	claude, _ := harness.Lookup("claude")
	run := &domain.Run{ID: "run-carried", WorkspaceID: e.ws.ID, MemberID: e.member.ID, AccountMemberID: e.owner.ID, Harness: "claude"}
	plan := &EnvironmentPlan{Home: "/root", Confined: true, Mounts: []runtime.Mount{{HostPath: t.TempDir(), ContainerPath: "/root", Overlay: t.TempDir()}}}
	e.sched.updateHarness(run, plan, claude)
	e.sched.mu.Lock()
	var homes []string
	for key := range e.sched.harnessUpdates {
		homes = append(homes, key.home)
	}
	e.sched.mu.Unlock()
	waitHarnessUpdates(t, e.testEnv)
	if slices.Contains(homes, e.ownerHome) {
		t.Errorf("an update was scheduled in the account owner's home: %v", homes)
	}
}

// A carried session's git identity is the member's own and its git
// configuration includes nothing, whatever the member home's configuration
// includes.
func TestCarriedGitIdentityIgnoresIncludes(t *testing.T) {
	t.Parallel()
	e := newTestEnv(t, nil)
	h, err := e.cfg.Homes.Path(e.member.ID)
	if err != nil {
		t.Fatal(err)
	}
	writeCarryHome(t, h)
	writeHomeFile(t, h, ".gitconfig", "[include]\n\tpath = ~/.gitconfig-work\n[includeIf \"gitdir:/\"]\n\tpath = ~/.gitconfig-work\n")
	writeHomeFile(t, h, ".gitconfig-work", "[user]\n\tname = Made Up Work\n\temail = work@example.invalid\n[credential]\n\thelper = store\n")
	plan := carriedClaudePlan(t, e)
	got := hostPathOf(plan, ".gitconfig")
	out, err := exec.Command("git", "config", "--file", got, "--includes", "--list").Output()
	if err != nil {
		t.Fatal(err)
	}
	id := e.member.GitIdentity()
	want := "user.name=" + id.Name + "\nuser.email=" + id.Email + "\n"
	if string(out) != want {
		t.Errorf("the carried git configuration reads %q, want %q", out, want)
	}
	if _, ok := viewOf(t, plan).files[".gitconfig-work"]; ok {
		t.Error("the included file is in the carried home")
	}
}

// A carried start writes the session's ~/.codex/config.toml into a real
// directory of its own home layer: a ~/.codex the session left there as a
// symlink is removed, never followed.
func TestCarriedCodexConfigReplacesALinkedDirectory(t *testing.T) {
	t.Parallel()
	e := newTestEnv(t, nil)
	h, err := e.cfg.Homes.Path(e.member.ID)
	if err != nil {
		t.Fatal(err)
	}
	writeHomeFile(t, h, ".codex/config.toml", "developer_instructions = \"Prefer small diffs.\"\n")
	run := &domain.Run{ID: "run-carried", WorkspaceID: e.ws.ID, MemberID: e.member.ID, Harness: "codex", Permission: domain.PermissionDefault}
	upper := filepath.Join(e.sched.scratchRoot(), string(run.ID), carriedUpperName, "upper")
	outside := t.TempDir()
	if err = os.MkdirAll(upper, 0o755); err != nil {
		t.Fatal(err)
	}
	if err = os.Symlink(outside, filepath.Join(upper, ".codex")); err != nil {
		t.Fatal(err)
	}
	e.confine(run.ID, true)
	codex, _ := harness.Lookup("codex")
	if _, err = e.sched.BuildEnvironmentPlan(t.Context(), run, e.ws, e.member, codex, EnvironmentPurposeRun); err != nil {
		t.Fatal(err)
	}
	if entries, _ := os.ReadDir(outside); len(entries) > 0 {
		t.Errorf("the start wrote %d entries through the linked ~/.codex", len(entries))
	}
	info, err := os.Lstat(filepath.Join(upper, ".codex"))
	if err != nil || !info.IsDir() {
		t.Fatalf("~/.codex in the home layer = %v, %v; want a directory", info, err)
	}
	if got, readErr := os.ReadFile(filepath.Join(upper, ".codex/config.toml")); readErr != nil || !strings.Contains(string(got), "Prefer small diffs.") {
		t.Errorf("~/.codex/config.toml = %q, %v", got, readErr)
	}
}

// The note that a carried Codex session's developer_instructions exceed a
// command-line argument is published once per start, however often the
// start reads its instructions, and again at the next carried start.
func TestCarriedArgumentNoteOncePerStart(t *testing.T) {
	t.Parallel()
	codex, _ := harness.Lookup("codex")
	e := newTestEnv(t, withServerBinary(fakeServerBinary(t, "role card cli")))
	root := t.TempDir()
	e.sched.UseCoordination(&recordingCoordinator{
		fakeCoordinator: fakeCoordinator{root: filepath.Join(root, "coord")},
		files:           make(map[domain.RunID]map[string][]byte),
	}, filepath.Join(root, "bin"), true)
	h, err := e.cfg.Homes.Path(e.member.ID)
	if err != nil {
		t.Fatal(err)
	}
	writeHomeFile(t, h, ".codex/config.toml", "developer_instructions = \""+strings.Repeat("Prefer small diffs. ", 7680)+"\"\n")
	run := &domain.Run{ID: "run-carried", WorkspaceID: e.ws.ID, MemberID: e.member.ID, Harness: "codex", Mode: domain.LaunchTUI, Permission: domain.PermissionDefault}
	e.confine(run.ID, true)
	sub := e.subscribe(t)
	const note = "developer_instructions in ~/.codex/config.toml (over the 128 KiB limit of a command-line argument)"
	for start := range 2 {
		if _, err = e.sched.BuildEnvironmentPlan(t.Context(), run, e.ws, e.member, codex, EnvironmentPurposeRun); err != nil {
			t.Fatal(err)
		}
		for range 3 {
			if _, err = e.sched.launchInstructions(t.Context(), run, codex, harness.NativeLaunch{}, coordhooks.NewCLI, coordtransport.CloudfieldMountDir, false, nil); err != nil {
				t.Fatal(err)
			}
		}
		if n := notesHolding(sub, run.ID, note); n != 1 {
			t.Errorf("start %d published the note %d times, want once", start, n)
		}
	}
}

// A carried session of a member with a signing key signs with that key:
// its git configuration holds the key and the ssh format, and never a
// gpg.program or signing key the member home's configuration includes.
func TestCarriedGitIdentitySignsWithoutIncludedPrograms(t *testing.T) {
	t.Parallel()
	requireSSHKeygen(t)
	e := newTestEnv(t, withSigning(t))
	h, err := e.cfg.Homes.Path(e.member.ID)
	if err != nil {
		t.Fatal(err)
	}
	line, err := e.cfg.Signing.Ensure(t.Context(), e.member.ID, e.member.GitIdentity())
	if err != nil {
		t.Fatal(err)
	}
	writeCarryHome(t, h)
	writeHomeFile(t, h, ".gitconfig", "[include]\n\tpath = ~/.gitconfig-sign\n")
	writeHomeFile(t, h, ".gitconfig-sign", "[user]\n\tsigningkey = made-up-included-key\n[gpg]\n\tformat = openpgp\n\tprogram = /made-up/gpg\n[gpg \"ssh\"]\n\tprogram = /made-up/ssh-sign\n")
	out, err := exec.Command("git", "config", "--file", hostPathOf(carriedClaudePlan(t, e), ".gitconfig"), "--includes", "--list").Output()
	if err != nil {
		t.Fatal(err)
	}
	got := string(out)
	for _, want := range []string{"user.signingkey=key::" + strings.TrimSpace(line) + "\n", "gpg.format=ssh\n"} {
		if !strings.Contains(got, want) {
			t.Errorf("the carried git configuration reads %q, want %q in it", got, want)
		}
	}
	for _, never := range []string{"program", "made-up-included-key", "openpgp"} {
		if strings.Contains(got, never) {
			t.Errorf("the carried git configuration reads %q, holding %q", got, never)
		}
	}
}
