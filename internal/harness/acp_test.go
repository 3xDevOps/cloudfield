package harness

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/agentstatus"
)

// A pin bumped in acpregistry.json and not in the snapshot would install a
// version the snapshot does not describe.
func TestACPRegistryPins(t *testing.T) {
	raw, err := os.ReadFile("acpregistry.json")
	if err != nil {
		t.Fatal(err)
	}
	var snapshot struct {
		Agents []struct {
			ID           string `json:"id"`
			Version      string `json:"version"`
			License      string `json:"license"`
			Repository   string `json:"repository"`
			Distribution struct {
				NPX struct {
					Package string `json:"package"`
				} `json:"npx"`
			} `json:"distribution"`
		} `json:"agents"`
	}
	if err := json.Unmarshal(raw, &snapshot); err != nil {
		t.Fatal(err)
	}
	pinned := map[string]*ACPInstall{}
	for _, p := range Profiles() {
		if p.ACPInstall != nil {
			pinned[p.ACPInstall.RegistryID] = p.ACPInstall
		}
	}
	for _, entry := range snapshot.Agents {
		install, ok := pinned[entry.ID]
		if !ok {
			t.Errorf("snapshot entry %q is not used by any profile", entry.ID)
			continue
		}
		delete(pinned, entry.ID)
		if want := install.Package + "@" + install.Version; entry.Distribution.NPX.Package != want || entry.Version != install.Version {
			t.Errorf("%s: snapshot pins %s (version %s), profile installs %s", entry.ID, entry.Distribution.NPX.Package, entry.Version, want)
		}
		if entry.License == "" || entry.Repository == "" {
			t.Errorf("%s: snapshot entry lacks its license or repository", entry.ID)
		}
	}
	for id := range pinned {
		t.Errorf("profile adapter %q is missing from acpregistry.json", id)
	}
}

func TestEnhancedSupport(t *testing.T) {
	want := map[string]Enhanced{
		"antigravity": EnhancedNone, "claude": EnhancedAdapter, "codex": EnhancedAdapter, "pi": EnhancedAdapter,
		"omp": EnhancedNative, "opencode": EnhancedNative, "copilot": EnhancedNative, "gemini": EnhancedNative,
		"cursor": EnhancedNative, "custom": EnhancedNone,
	}
	for _, p := range Profiles() {
		if got := p.EnhancedSupport(); got != want[p.Name] {
			t.Errorf("%s: EnhancedSupport = %q, want %q", p.Name, got, want[p.Name])
		}
		if p.ACPInstall != nil && !slices.Equal(p.ACPArgs, []string{p.ACPInstall.Binary}) {
			t.Errorf("%s: ACPArgs %v do not run the adapter %q", p.Name, p.ACPArgs, p.ACPInstall.Binary)
		}
		for _, arg := range p.ACPArgs {
			if strings.Contains(arg, TaskPlaceholder) {
				t.Errorf("%s: ACPArgs carry the task, which travels over the protocol", p.Name)
			}
		}
		if len(p.ResumeArgs) > 0 && (p.ResumeArgs[0] != p.TUIArgs[0] || !slices.ContainsFunc(p.ResumeArgs, func(a string) bool {
			return strings.Contains(a, SessionPlaceholder)
		})) {
			t.Errorf("%s: ResumeArgs %v must run the TUI with the session placeholder", p.Name, p.ResumeArgs)
		}
	}
	custom := Definition{Name: "aider", Executable: "aider", TUIArgs: []string{"aider"}, HeadlessArgs: []string{"aider"},
		ACPArgs: []string{"aider-acp", "--stdio"}}
	if err := custom.Validate(); err != nil {
		t.Fatalf("Validate: %v", err)
	}
	if got := custom.Profile().EnhancedSupport(); got != EnhancedNative {
		t.Fatalf("definition with acp argv: EnhancedSupport = %q, want native", got)
	}
	for _, bad := range [][]string{{"/usr/bin/aider-acp"}, {"aider-acp", ""}} {
		custom.ACPArgs = bad
		if err := custom.Validate(); err == nil {
			t.Errorf("Validate accepted acp argv %q", bad)
		}
	}
}

// Each CLI reads the prompt from its own place on the resume command line;
// one with no place for it gets the command without it.
func TestResumeCommandCarriesAPromptWhereTheAgentTakesOne(t *testing.T) {
	tests := []struct {
		agent, prompt string
		want          []string
	}{
		{"claude", "go on", []string{"claude", "--dangerously-skip-permissions", "--resume", "s1", "--model", "m", "--effort", "high", "go on"}},
		{"codex", "go on", []string{"codex", "resume", "s1", "--model", "m", "-c", "model_reasoning_effort=high", "go on"}},
		{"omp", "go on", []string{"omp", "--auto-approve", "--resume=s1", "--model=m", "--thinking=high", "go on"}},
		{"omp", "", []string{"omp", "--auto-approve", "--resume=s1", "--model=m", "--thinking=high"}},
		{"opencode", "go on", []string{"opencode", "--session=s1", "--model", "m"}},
	}
	for _, tt := range tests {
		p, _ := Lookup(tt.agent)
		effort := "high"
		if tt.agent == "opencode" {
			effort = ""
		}
		if got := p.ResumeCommand("s1", tt.prompt, "m", effort); !slices.Equal(got, tt.want) {
			t.Errorf("%s ResumeCommand(%q) = %q, want %q", tt.agent, tt.prompt, got, tt.want)
		}
	}
	var takes []string
	for _, p := range Profiles() {
		if p.ResumeTakesPrompt() {
			takes = append(takes, p.Name)
		}
	}
	if want := []string{"claude", "codex", "omp"}; !slices.Equal(takes, want) {
		t.Errorf("agents whose resume takes a prompt = %v, want %v", takes, want)
	}
}

func TestInstallCommand(t *testing.T) {
	claude, _ := Lookup("claude")
	if got := claude.InstallCommand(false); got != claude.InstallScript {
		t.Fatalf("InstallCommand(false) = %q", got)
	}
	want := claude.InstallScript + ` && npm install -g --force --prefix "$HOME/.local" ` + claude.ACPInstall.Package + "@" + claude.ACPInstall.Version
	if got := claude.InstallCommand(true); got != want {
		t.Fatalf("InstallCommand(true) = %q, want %q", got, want)
	}
	omp, _ := Lookup("omp")
	if got := omp.InstallCommand(true); got != omp.InstallScript {
		t.Fatalf("native agent InstallCommand(true) = %q, want its own install", got)
	}
	for _, p := range Profiles() {
		npm := strings.Contains(p.InstallScript, "npm install -g")
		if npm != (p.NPMPackage != "") || npm && !strings.Contains(p.InstallScript, " "+p.NPMPackage+";") {
			t.Errorf("%s: NPMPackage %q does not name the package of %q", p.Name, p.NPMPackage, p.InstallScript)
		}
	}
}

// The adapter half of an update script leaves a member without the adapter
// alone, and moves an installed one to the pin through the same staged
// exchange as the agent itself.
func TestAdapterUpdate(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("updates run in Linux containers")
	}
	if _, err := exec.LookPath("node"); err != nil {
		t.Skip("the update reads the installed version with node")
	}
	testBinary, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	adapter := &ACPInstall{Package: "@example/agent-acp", Version: "2.0.0", Binary: "agent-acp"}
	run := func(t *testing.T, installed string) string {
		t.Helper()
		home := t.TempDir()
		stubs := filepath.Join(home, "stubs")
		pkgDir := filepath.Join(home, ".local", "lib", "node_modules", adapter.Package)
		for _, dir := range []string{stubs, filepath.Dir(pkgDir)} {
			if err := os.MkdirAll(dir, 0o755); err != nil {
				t.Fatal(err)
			}
		}
		if installed != "" {
			if err := os.MkdirAll(pkgDir, 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(pkgDir, "package.json"), []byte(`{"name":"x","version":"`+installed+`"}`), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		npm := `#!/bin/sh
[ "$1" = install ] || exit 1
while [ $# -gt 0 ]; do
	[ "$1" = --prefix ] && { shift; prefix=$1; }
	last=$1
	shift
done
echo "$last" >> "$HOME/npm-installs"
dir="$prefix/lib/node_modules/${last%@*}"
mkdir -p "$dir" && printf '{"version":"%s"}' "${last##*@}" > "$dir/package.json"
`
		if err := os.WriteFile(filepath.Join(stubs, "npm"), []byte(npm), 0o755); err != nil {
			t.Fatal(err)
		}
		script := strings.ReplaceAll(withAdapterUpdate("true", adapter), agentstatus.ReporterCommand, testBinary)
		cmd := exec.CommandContext(t.Context(), "/bin/sh", "-c", script)
		node, _ := exec.LookPath("node")
		cmd.Env = []string{"HOME=" + home, "PATH=" + stubs + ":" + filepath.Dir(node) + ":/usr/bin:/bin"}
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("update: %v\n%s", err, out)
		}
		installs, _ := os.ReadFile(filepath.Join(home, "npm-installs"))
		if installed != "" {
			got, _ := os.ReadFile(filepath.Join(pkgDir, "package.json"))
			if !strings.Contains(string(got), `"2.0.0"`) {
				t.Fatalf("adapter after update = %s", got)
			}
		} else if _, err := os.Stat(pkgDir); err == nil {
			t.Fatal("update installed an adapter the member never asked for")
		}
		return string(installs)
	}
	if got := run(t, ""); got != "" {
		t.Fatalf("missing adapter: npm ran %q", got)
	}
	if got := run(t, "2.0.0"); got != "" {
		t.Fatalf("current adapter: npm ran %q", got)
	}
	if got := run(t, "1.0.0"); got != "@example/agent-acp@2.0.0\n" {
		t.Fatalf("stale adapter: npm ran %q", got)
	}
}

func TestOMPSideQuestionRequiresToolFreeRPC(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("agents run in Linux sandboxes")
	}
	p, _ := Lookup("omp")
	bin := t.TempDir()
	stub := `#!/bin/sh
if [ "$1" = --version ]; then echo "omp/$VERSION"; exit; fi
case " $* " in *" --mode=rpc --no-session --no-tools "*) echo started;; esac
`
	if err := os.WriteFile(filepath.Join(bin, "omp"), []byte(stub), 0o755); err != nil {
		t.Fatal(err)
	}
	for _, version := range []string{"18.20.3", "19.1.9", "unknown", "19.2.0", "19.5.1"} {
		argv := p.SideQuestionCommand("s1", "", "", true)
		cmd := exec.CommandContext(t.Context(), argv[0], argv[1:]...)
		cmd.Env = []string{"PATH=" + bin + ":/usr/bin:/bin", "VERSION=" + version}
		out, err := cmd.CombinedOutput()
		if version == "19.2.0" || version == "19.5.1" {
			if err != nil || string(out) != "started\n" {
				t.Errorf("omp %s: %s, %v", version, out, err)
			}
		} else if err == nil || !strings.Contains(string(out), "omp update") {
			t.Errorf("omp %s: %s, %v; wanted refusal before starting RPC", version, out, err)
		}
	}
}

func TestSideQuestionUsesTheEnhancedClaudeCLI(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("adapters run in Linux containers")
	}
	profile, _ := Lookup("claude")
	bin := t.TempDir()
	if err := os.WriteFile(filepath.Join(bin, "claude-agent-acp"), []byte("#!/bin/sh\necho \"${CLAUDE_CODE_EXECUTABLE:-bundled} $*\"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct{ version, want string }{{"", "bundled"}, {"1.0.0", "bundled"}, {"99.0.0", filepath.Join(bin, "claude")}} {
		if c.version != "" {
			if err := os.WriteFile(filepath.Join(bin, "claude"), []byte("#!/bin/sh\necho '"+c.version+" (Claude Code)'\n"), 0o755); err != nil {
				t.Fatal(err)
			}
		}
		cmd := exec.CommandContext(t.Context(), "/usr/bin/env", profile.SideQuestionCommand("s1", "opus", "low", true)...)
		cmd.Env = []string{"PATH=" + bin + ":/usr/bin:/bin"}
		out, err := cmd.CombinedOutput()
		if want := c.want + ` --cli -p --resume s1 --no-session-persistence --input-format stream-json --output-format stream-json --verbose --settings {"disableAllHooks":true} --strict-mcp-config --model opus --effort low`; err != nil || strings.TrimSpace(string(out)) != want {
			t.Fatalf("with native version %q: %s, %v; want %s", c.version, out, err, want)
		}
	}
}

// An Enhanced Claude Code or Codex session runs the CLI on PATH, which Cloudfield
// updates, rather than the one the pinned adapter installs, unless that CLI is
// older than the adapter's. A version the server read from the home decides
// without asking the CLI, unless the session's ~/.local/bin holds no such CLI:
// a session that borrowed the account owner's Claude Code mounts the owner's
// versions over the ones a launcher's later install links to.
func TestACPCommandRunsTheCLIOnPath(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("adapters run in Linux containers")
	}
	for _, agent := range []struct{ name, version string }{
		{"claude", "%s (Claude Code)"},
		{"codex", "codex-cli %s"},
	} {
		t.Run(agent.name, func(t *testing.T) {
			profile, _ := Lookup(agent.name)
			install := *profile.ACPInstall
			install.CLIVersion = "2.1.287"
			profile.ACPInstall = &install
			run := func(t *testing.T, version, read string, borrowed bool, env ...string) string {
				t.Helper()
				home := t.TempDir()
				bin := filepath.Join(home, ".local", "bin")
				account := filepath.Join(home, ".cloudfield", "account", "bin")
				for _, dir := range []string{bin, account} {
					if err := os.MkdirAll(dir, 0o755); err != nil {
						t.Fatal(err)
					}
				}
				cliDir := bin
				if borrowed {
					cliDir = account
					if err := os.Symlink("../share/versions/"+read, filepath.Join(bin, "my-cli")); err != nil {
						t.Fatal(err)
					}
				}
				stubs := map[string]string{filepath.Join(bin, install.Binary): "#!/bin/sh\necho \"cli=${" + install.CLIEnv + "-unset} args=$*\"\n"}
				if version != "-" {
					stubs[filepath.Join(cliDir, "my-cli")] = "#!/bin/sh\n[ \"$1\" = --version ] && [ -n \"" + version + "\" ] && echo \"" + fmt.Sprintf(agent.version, version) + "\"\n"
				}
				for file, body := range stubs {
					if err := os.WriteFile(file, []byte(body), 0o755); err != nil {
						t.Fatal(err)
					}
				}
				argv := profile.ACPCommand([]string{install.Binary, "--flag"}, "my-cli", read)
				// env finds the adapter on the session's PATH, not the test's.
				cmd := exec.CommandContext(t.Context(), "/usr/bin/env", argv...)
				cmd.Env = append([]string{"HOME=" + home, "PATH=" + bin + ":" + account + ":/usr/bin:/bin"}, env...)
				out, err := cmd.CombinedOutput()
				if err != nil {
					t.Fatalf("%v: %v\n%s", argv, err, out)
				}
				return strings.NewReplacer(bin, "$BIN", account, "$ACCOUNT").Replace(strings.TrimSpace(string(out)))
			}
			const onPath, bundled = "cli=$BIN/my-cli args=--flag", "cli=unset args=--flag"
			for _, c := range []struct {
				name, version, read string
				borrowed            bool
				env                 []string
				want                string
			}{
				{"newer", "2.1.322", "", false, nil, onPath},
				{"same", "2.1.287", "", false, nil, onPath},
				{"prerelease of the same", "2.1.287-alpha.2", "", false, nil, bundled},
				{"prerelease of a newer", "2.1.322-alpha.1", "", false, nil, onPath},
				{"newer minor", "2.2.0", "", false, nil, onPath},
				{"older", "2.1.250", "", false, nil, bundled},
				{"older minor", "2.0.999", "", false, nil, bundled},
				{"no version", "", "", false, nil, bundled},
				{"not on path", "-", "", false, nil, bundled},
				{"already named", "2.1.322", "", false, []string{install.CLIEnv + "=/opt/cli"}, "cli=/opt/cli args=--flag"},
				{"read newer", "2.1.250", "2.1.322", false, nil, onPath},
				{"read prerelease of the same", "2.1.322", "2.1.287-beta.1", false, nil, bundled},
				{"read prerelease of a newer", "2.1.250", "2.1.322-beta.1", false, nil, onPath},
				{"read older", "2.1.322", "2.1.250", false, nil, bundled},
				{"read no version", "2.1.322", "latest", false, nil, onPath},
				{"read and already named", "2.1.322", "2.1.322", false, []string{install.CLIEnv + "=/opt/cli"}, "cli=/opt/cli args=--flag"},
				{"read and missing in the session", "2.1.322", "2.1.322", true, nil, "cli=$ACCOUNT/my-cli args=--flag"},
				{"read, missing in the session and older there", "2.1.250", "2.1.322", true, nil, bundled},
			} {
				t.Run(c.name, func(t *testing.T) {
					if got := run(t, c.version, c.read, c.borrowed, c.env...); got != c.want {
						t.Fatalf("adapter saw %q, want %q", got, c.want)
					}
				})
			}
		})
	}

	claude, _ := Lookup("claude")
	custom := []string{"my-acp"}
	if got := claude.ACPCommand(custom, "claude", "9.9.9"); !slices.Equal(got, custom) {
		t.Fatalf("an overridden ACP command = %q, want it unchanged", got)
	}
	pi, _ := Lookup("pi")
	if got := pi.ACPCommand(pi.ACPArgs, "pi", "9.9.9"); !slices.Equal(got, pi.ACPArgs) {
		t.Fatalf("pi ACPCommand = %q, want its adapter unchanged", got)
	}
}
