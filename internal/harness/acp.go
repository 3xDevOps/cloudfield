package harness

import (
	"slices"
	"strconv"
	"strings"

	"github.com/cloudfield-ai/cloudfield/internal/agentstatus"
)

// SessionPlaceholder is replaced by a stored agent session id in ResumeArgs.
const SessionPlaceholder = "{session}"

// Enhanced says how an agent speaks the Agent Client Protocol (ACP), which
// is what an enhanced run drives it through.
type Enhanced string

const (
	// EnhancedNative: the agent's own CLI serves ACP (ACPArgs, no install).
	EnhancedNative Enhanced = "native"
	// EnhancedAdapter: a separate adapter package serves ACP (ACPInstall).
	EnhancedAdapter Enhanced = "adapter"
	// EnhancedNone: the agent can run only in its own terminal.
	EnhancedNone Enhanced = "none"
)

// ACPInstall is an ACP adapter installed from npm into the member home's
// ~/.local, pinned to the version recorded in acpregistry.json, the
// vendored snapshot of the ACP registry.
type ACPInstall struct {
	RegistryID string
	Package    string
	Version    string
	// Binary is the executable the package links into ~/.local/bin.
	Binary string
	// CLIEnv names the variable the adapter reads the agent CLI's path from,
	// for an adapter that bundles a CLI of its own, and CLIVersion is that
	// bundled CLI's version.
	CLIEnv     string
	CLIVersion string
	// CLIPackage is the CLI's npm package when the adapter depends on it by
	// range; the assistant's install pins it to CLIVersion.
	CLIPackage string
}

// The adapters the registry pins. Versions move only together with
// acpregistry.json; TestACPRegistryPins holds them equal. CLIVersion moves with
// the CLI the pinned adapter installs: the Claude Code claude-agent-acp's Agent
// SDK bundles, and the newest @openai/codex in codex-acp's dependency range.
// scripts/bump-agent-pins.sh moves all of them, editing these lines as text.
var (
	claudeACP = &ACPInstall{RegistryID: "claude-acp", Package: "@agentclientprotocol/claude-agent-acp", Version: "0.86.0", Binary: "claude-agent-acp", CLIEnv: "CLAUDE_CODE_EXECUTABLE", CLIVersion: "2.1.287"}
	codexACP  = &ACPInstall{RegistryID: "codex-acp", Package: "@agentclientprotocol/codex-acp", Version: "2.13.0", Binary: "codex-acp", CLIEnv: "CODEX_PATH", CLIVersion: "0.172.0", CLIPackage: "@openai/codex"}
	piACP     = &ACPInstall{RegistryID: "pi-acp", Package: "pi-acp", Version: "0.0.34", Binary: "pi-acp"}
)

func (p Profile) EnhancedSupport() Enhanced {
	switch {
	case p.ACPInstall != nil:
		return EnhancedAdapter
	case len(p.ACPArgs) > 0:
		return EnhancedNative
	}
	return EnhancedNone
}

// ResumeCommand reopens session in the agent's terminal. prompt is its first
// message where ResumeTakesPrompt, and dropped otherwise.
func (p Profile) ResumeCommand(session, prompt, model, effort string) []string {
	return resumeArgv(p.ResumeArgs, session, prompt, p.LaunchArgs(model, effort))
}

func (p Profile) ResumeTakesPrompt() bool {
	return slices.ContainsFunc(p.ResumeArgs, func(a string) bool { return strings.Contains(a, TaskPlaceholder) })
}

// HeadlessResumeCommand continues session as a headless run with prompt.
func (p Profile) HeadlessResumeCommand(session, prompt, model, effort string) []string {
	return resumeArgv(p.HeadlessResumeArgs, session, prompt, p.LaunchArgs(model, effort))
}

func resumeArgv(template []string, session, prompt string, launch []string) []string {
	out := make([]string, len(template))
	for i, a := range template {
		out[i] = strings.ReplaceAll(a, SessionPlaceholder, session)
	}
	return Argv(out, prompt, launch)
}

// Before 19.2, --no-tools can still start configured MCP servers. Check in
// the sandbox, which may use an image install or a borrowed binary. Bound
// the RPC process there too: a paused VM may miss the server's stop request.
const ompSideQuestion = `version=$(omp --version </dev/null) || exit 1
if ! printf '%s\n' "$version" | awk -F '[/.]' '/^omp\/[0-9]+\.[0-9]+\.[0-9]+$/ { ok = $2 > 19 || ($2 == 19 && $3 >= 2) } END { exit !ok }'; then
  echo "Side questions need oh-my-pi 19.2.0 or newer; found $version. Run omp update in your environment." >&2
  exit 1
fi
exec omp "$@"`

// SideQuestionCommand starts a second CLI. Only Claude Code needs a saved
// conversation. Standard sessions may have no Enhanced adapter installed.
func (p Profile) SideQuestionCommand(session, model, effort string, enhanced bool) []string {
	if len(p.SideQuestionArgs) == 0 {
		return nil
	}
	if p.Name != "claude" {
		return append(slices.Clone(p.SideQuestionArgs), p.LaunchArgs(model, effort)...)
	}
	if session == "" {
		return nil
	}
	args := append(expand(p.SideQuestionArgs, SessionPlaceholder, session), p.LaunchArgs(model, effort)...)
	if !enhanced {
		return args
	}
	// The side exec does not inherit the Enhanced adapter's CLI selection.
	adapter := append([]string{claudeACP.Binary, "--cli"}, args[1:]...)
	return p.ACPCommand(adapter, args[0], "")
}

// CopyCommand starts the program CopyArgs name for conversation session.
func (p Profile) CopyCommand(session string) []string {
	return expand(p.CopyArgs, SessionPlaceholder, session)
}

// ACPCommand is the argv that starts adapter. An adapter with a bundled CLI
// runs cli from PATH instead when it is at least the bundled version and the
// environment names no CLI. version is that of cli in ~/.local/bin, the first
// directory on the session's PATH, as the server read it from the launcher's
// home. The session takes it for that CLI only when its own ~/.local/bin
// holds one it can run: a session that borrowed the account owner's Claude
// Code keeps the owner's versions mounted over those a launcher's later
// install links to. Otherwise it asks the CLI it finds with --version, which
// starts the CLI once more.
func (p Profile) ACPCommand(adapter []string, cli, version string) []string {
	i := p.ACPInstall
	if i == nil || i.CLIEnv == "" || cli == "" || adapter[0] != i.Binary {
		return adapter
	}
	pick := `cli=$(command -v "$1") && timeout 10 "$cli" --version </dev/null 2>/dev/null | awk -v min="$2" '
NR == 1 { for (f = 1; f < NF && $f !~ /^[0-9]+\./; f++); split($f, have, "."); split(min, want, "."); ok = 1
	for (n = 1; n <= 3; n++) { if (have[n] + 0 > want[n] + 0) break; if (have[n] + 0 < want[n] + 0) { ok = 0; break } }
	if (n > 3 && $f ~ /-/) ok = 0 }
END { exit !ok }' 2>/dev/null`
	if have, ok := versionNumbers(version); ok {
		want, _ := versionNumbers(i.CLIVersion)
		// A prerelease of the bundled version, such as 0.172.0-alpha.2, is older.
		if c := slices.Compare(have, want); c < 0 || c == 0 && strings.Contains(version, "-") {
			return adapter
		}
		pick = `{ cli="$HOME/.local/bin/$1"; [ -x "$cli" ] || { ` + pick + `; }; }`
	}
	script := `if [ -z "${` + i.CLIEnv + `:-}" ] && ` + pick + `; then export ` + i.CLIEnv + `="$cli"; fi; shift 2; exec "$@"`
	return append([]string{"/bin/sh", "-c", script, "sh", cli, i.CLIVersion}, adapter...)
}

// versionNumbers is the three numbers a version such as 2.1.335 or
// 0.168.0-alpha.1 starts with, false for any other text.
func versionNumbers(version string) ([]int, bool) {
	core, _, _ := strings.Cut(version, "-")
	fields := strings.Split(core, ".")
	if len(fields) != 3 {
		return nil, false
	}
	numbers := make([]int, len(fields))
	for i, field := range fields {
		n, err := strconv.Atoi(field)
		if err != nil || n < 0 {
			return nil, false
		}
		numbers[i] = n
	}
	return numbers, true
}

// InstallCommand is the shell command that installs the agent into the member home.
func (p Profile) InstallCommand(enhanced bool) string {
	if p.InstallScript == "" || !enhanced || p.ACPInstall == nil {
		return p.InstallScript
	}
	return p.InstallScript + " && " + p.ACPInstall.installLine()
}

// Label is the name the agent is shown by: its vendor's product name for a
// shipped profile, the registered name otherwise.
func (p Profile) Label() string {
	if p.DisplayName != "" {
		return p.DisplayName
	}
	return p.Name
}

func (i *ACPInstall) installLine() string {
	return `npm install -g --force --prefix "$HOME/.local" ` + i.Package + "@" + i.Version
}

// withAdapterUpdate runs the agent's own update, then brings an adapter the
// member installed to its pinned version. The agent's script may end with
// exit, so it runs in a subshell. An adapter that is not installed is left
// alone: only an explicit install (InstallCommand) adds one.
func withAdapterUpdate(agent string, adapter *ACPInstall) string {
	return "(\n" + agent + "\n) || exit\n" + strings.NewReplacer("{pkg}", adapter.Package, "{exe}", adapter.Binary,
		"{version}", adapter.Version, "{server}", agentstatus.ReporterCommand).Replace(
		`dir="$HOME/.local/lib/node_modules/{pkg}"
[ -d "$dir" ] || exit 0
[ "$(node -p 'require(process.argv[1]).version' "$dir/package.json" 2>/dev/null)" = "{version}" ] && exit 0
command -v npm >/dev/null 2>&1 || { echo "npm is not in this environment's PATH, and {exe} updates through npm" >&2; exit 1; }
rm -rf "$HOME/.local/lib/.{exe}-update."*
stage=$(mktemp -d "$HOME/.local/lib/.{exe}-update.XXXXXX") || exit 1
trap 'rm -rf "$stage"' EXIT
npm install -g --prefix "$stage" "{pkg}@{version}" || exit 1
"{server}" package-exchange "$dir" "$stage/lib/node_modules/{pkg}"`)
}
