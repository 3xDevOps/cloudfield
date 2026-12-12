package harness

import (
	"encoding/json"
	"maps"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/3xDevOps/cloudfield/internal/acphost/acpmock"
	"github.com/3xDevOps/cloudfield/internal/domain"
)

type noPrompt struct {
	// flag must also be in the ACP argv when inACP is set.
	flag          string
	inACP         bool
	env           map[string]string
	acpMode       string
	permissionEnv map[string]string
	optOut        bool
	// modes are the ACP session modes, for an agent whose session cannot
	// be recorded without a login; others come from acpmock's fixture.
	modes []string
}

var noPromptSettings = map[string]noPrompt{
	"claude": {
		flag:    "--dangerously-skip-permissions",
		env:     map[string]string{"IS_SANDBOX": "1"},
		acpMode: "bypassPermissions",
	},
	"codex": {
		flag:    "--dangerously-bypass-approvals-and-sandbox",
		acpMode: "agent-full-access",
	},
	"omp": {flag: "--auto-approve", inACP: true},
	"opencode": {
		permissionEnv: map[string]string{"OPENCODE_CONFIG_CONTENT": `{"permission":"allow"}`},
	},
	"pi": {optOut: true},
	"copilot": {
		flag:  "--allow-all",
		inACP: true,
		env:   map[string]string{"COPILOT_ALLOW_ALL": "true"},
	},
	// buildAvailableModes in gemini-cli 0.64.0.
	"gemini": {
		flag:    "--approval-mode=yolo",
		env:     map[string]string{"GEMINI_CLI_TRUST_WORKSPACE": "true"},
		acpMode: "yolo",
		modes:   []string{"default", "autoEdit", "yolo", "plan"},
	},
	"cursor":      {flag: "--force", inACP: true},
	"antigravity": {flag: "--dangerously-skip-permissions"},
}

func TestEveryShippedAgentRunsWithoutPermissionPrompts(t *testing.T) {
	for _, p := range Profiles() {
		if p.Name == "custom" {
			continue
		}
		want, ok := noPromptSettings[p.Name]
		if !ok {
			t.Errorf("%s ships without a no-prompt setting in noPromptSettings", p.Name)
			continue
		}
		t.Run(p.Name, func(t *testing.T) {
			if want.flag == "" && want.permissionEnv == nil && !want.optOut {
				t.Fatal("no way to turn its permission prompts off")
			}
			if want.flag != "" {
				argvs := map[string][]string{"tui": p.TUIArgs, "headless": p.HeadlessArgs, "headless resume": p.HeadlessResumeArgs}
				// A terminal resuming through the app-server keeps the
				// session's permissions.
				if !p.Capabilities.Steer {
					argvs["resume"] = p.ResumeArgs
				}
				if want.inACP {
					argvs["acp"] = p.ACPArgs
				}
				for mode, argv := range argvs {
					if len(argv) > 0 && !slices.Contains(argv, want.flag) {
						t.Errorf("%s argv %v lacks %s", mode, argv, want.flag)
					}
				}
			}
			for key, value := range want.env {
				if p.Env[key] != value {
					t.Errorf("Env[%s] = %q, want %q for %s", key, p.Env[key], value, want.flag)
				}
			}
			if !maps.Equal(p.PermissionEnv, want.permissionEnv) {
				t.Errorf("PermissionEnv = %v, want %v", p.PermissionEnv, want.permissionEnv)
			}
			if p.ACPMode != want.acpMode {
				t.Errorf("ACPMode = %q, want %q", p.ACPMode, want.acpMode)
			}
			if want.acpMode == "" {
				return
			}
			modes := want.modes
			if modes == nil {
				modes = recordedModes(t, p.Name)
			}
			if !slices.Contains(modes, want.acpMode) {
				t.Errorf("%s does not offer mode %q", p.Name, want.acpMode)
			}
		})
	}
}

func TestWithPrompts(t *testing.T) {
	ask := map[string]struct {
		tui, headless, acp, mode, resume, headlessResume string
	}{
		"claude": {
			tui:      "claude --permission-mode default task",
			headless: "claude -p --output-format stream-json --verbose --permission-mode default task",
			acp:      "claude-agent-acp", mode: "default",
			resume:         "claude --permission-mode default --resume s1 task",
			headlessResume: "claude -p --output-format stream-json --verbose --permission-mode default --resume s1 task",
		},
		"codex": {
			tui:      "codex --sandbox workspace-write --ask-for-approval on-request task",
			headless: "codex exec --json --sandbox workspace-write task",
			acp:      "codex-acp", mode: "workspace-write", resume: "codex resume s1 task",
		},
		"omp": {
			tui:      "omp --approval-mode always-ask task",
			headless: "omp -p --approval-mode always-ask task",
			acp:      "omp acp --approval-mode always-ask",
			resume:   "omp --approval-mode always-ask --resume=s1 task",
		},
		"opencode": {
			tui: "opencode --prompt=task", headless: "opencode run task",
			acp: "opencode acp", resume: "opencode --session=s1",
		},
		"pi":      {tui: "pi task", headless: "pi -p task", acp: "pi-acp"},
		"copilot": {tui: "copilot --interactive=task", headless: "copilot --prompt=task", acp: "copilot --acp"},
		"gemini": {
			tui:      "gemini --approval-mode=default --prompt-interactive=task",
			headless: "gemini --approval-mode=default --prompt=task",
			acp:      "gemini --acp", mode: "default",
		},
		"cursor":      {tui: "agent --trust task", headless: "agent -p --trust task", acp: "agent acp"},
		"antigravity": {tui: "agy --prompt-interactive=task", headless: "agy --print=task"},
	}
	for _, p := range Profiles() {
		if p.Name == "custom" {
			continue
		}
		t.Run(p.Name, func(t *testing.T) {
			want := ask[p.Name]
			original := p
			original.TUIArgs = slices.Clone(p.TUIArgs)
			original.HeadlessArgs = slices.Clone(p.HeadlessArgs)
			original.ACPArgs = slices.Clone(p.ACPArgs)
			original.ResumeArgs = slices.Clone(p.ResumeArgs)
			original.HeadlessResumeArgs = slices.Clone(p.HeadlessResumeArgs)
			original.Env = maps.Clone(p.Env)
			original.PermissionEnv = maps.Clone(p.PermissionEnv)

			got := p.WithPrompts(domain.PermissionPromptsAsk)
			for _, choice := range []domain.PermissionPrompts{"", domain.PermissionPromptsAllow} {
				if !reflect.DeepEqual(p.WithPrompts(choice), original) {
					t.Errorf("WithPrompts(%q) after ask changed the shipped launch", choice)
				}
			}
			check := func(label string, argv []string, command string) {
				t.Helper()
				if !slices.Equal(argv, strings.Fields(command)) {
					t.Errorf("%s = %q, want %q", label, argv, command)
				}
			}
			check("TUI", Argv(got.TUIArgs, "task", nil), want.tui)
			check("headless", Argv(got.HeadlessArgs, "task", nil), want.headless)
			check("ACP", got.ACPArgs, want.acp)
			check("resume", got.ResumeCommand("s1", "task", "", ""), want.resume)
			check("headless resume", got.HeadlessResumeCommand("s1", "task", "", ""), want.headlessResume)
			if got.ACPMode != want.mode {
				t.Errorf("ACPMode = %q, want %q", got.ACPMode, want.mode)
			}
			if p.Name == "copilot" {
				delete(original.Env, "COPILOT_ALLOW_ALL")
			}
			if !maps.Equal(got.Env, original.Env) {
				t.Errorf("Env = %v, want %v", got.Env, original.Env)
			}
			if p.Name == "opencode" {
				original.PermissionEnv["OPENCODE_CONFIG_CONTENT"] = `{"permission":"ask"}`
			}
			if !maps.Equal(got.PermissionEnv, original.PermissionEnv) {
				t.Errorf("PermissionEnv = %v, want %v", got.PermissionEnv, original.PermissionEnv)
			}
		})
	}
}

func recordedModes(t *testing.T, name string) []string {
	t.Helper()
	fixture, err := acpmock.Load(name)
	if err != nil {
		t.Fatal(err)
	}
	var session struct {
		Modes struct {
			AvailableModes []struct {
				ID string `json:"id"`
			} `json:"availableModes"`
		} `json:"modes"`
	}
	if err := json.Unmarshal(fixture.SessionNew, &session); err != nil {
		t.Fatal(err)
	}
	var ids []string
	for _, mode := range session.Modes.AvailableModes {
		ids = append(ids, mode.ID)
	}
	return ids
}
