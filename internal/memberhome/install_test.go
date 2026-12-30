package memberhome

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/harness"
)

// OpenCode's install command must leave an executable that sessions run,
// the owner's own and one borrowed on their shared account. The stand-ins
// lay out files as npm does for opencode-ai, and as https://opencode.ai/install
// does, which writes $HOME/.opencode/bin/opencode.
func TestOpenCodeInstallCommandInstallsWhereSessionsLook(t *testing.T) {
	stubs := t.TempDir()
	for name, script := range map[string]string{
		"npm": `[ "$1 $2 $3 $4 $5 $7" = "install -g --ignore-scripts=false --allow-scripts=opencode-ai --prefix opencode-ai" ] || { echo "npm stand-in: $*" >&2; exit 1; }
mkdir -p "$6/lib/node_modules/opencode-ai/bin" "$6/bin"
printf '#!/bin/sh\n' >"$6/lib/node_modules/opencode-ai/bin/opencode.exe"
chmod 755 "$6/lib/node_modules/opencode-ai/bin/opencode.exe"
ln -s ../lib/node_modules/opencode-ai/bin/opencode.exe "$6/bin/opencode"
`,
		"curl": `echo 'mkdir -p "$HOME/.opencode/bin" && printf "#!/bin/sh\n" >"$HOME/.opencode/bin/opencode" && chmod 755 "$HOME/.opencode/bin/opencode"'
`,
	} {
		if err := os.WriteFile(filepath.Join(stubs, name), []byte("#!/bin/sh\n"+script), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	m, err := New(filepath.Join(t.TempDir(), "homes"), t.TempDir(), nil)
	if err != nil {
		t.Fatal(err)
	}
	home, err := m.Path("owner")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := m.Path("ada"); err != nil {
		t.Fatal(err)
	}
	opencode, _ := harness.Lookup("opencode")
	install := exec.Command("sh", "-c", opencode.InstallScript)
	install.Env = []string{"HOME=" + home, "PATH=" + stubs + ":/usr/bin:/bin"}
	if out, err := install.CombinedOutput(); err != nil {
		t.Fatalf("%s: %v\n%s", opencode.InstallScript, err, out)
	}
	for _, launcher := range []domain.MemberID{"owner", "ada"} {
		if got, err := m.Installation(launcher, "owner", "opencode", opencode.InstallPaths); err != nil || got != "owner" {
			t.Errorf("after %s, Installation(%s, owner) = %q, %v; want owner", opencode.InstallScript, launcher, got, err)
		}
	}
}

func TestProgramUnitIsTheFileOrPackageALauncherRunsFrom(t *testing.T) {
	home := t.TempDir()
	file := func(rel string) {
		p := filepath.Join(home, rel)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte("#!/bin/sh\n"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	link := func(target, rel string) {
		if err := os.Symlink(target, filepath.Join(home, rel)); err != nil {
			t.Fatal(err)
		}
	}
	file(".local/bin/omp")
	file(".local/share/claude/versions/2.1.329")
	link("/root/.local/share/claude/versions/2.1.329", ".local/bin/claude")
	file(".local/lib/node_modules/@agentclientprotocol/claude-agent-acp/dist/index.js")
	link("../lib/node_modules/@agentclientprotocol/claude-agent-acp/dist/index.js", ".local/bin/claude-agent-acp")
	file(".local/lib/node_modules/opencode-ai/bin/opencode")
	link("../lib/node_modules/opencode-ai/bin/opencode", ".local/bin/opencode")
	link("/usr/bin/true", ".local/bin/elsewhere")

	for exe, want := range map[string]string{
		"omp":              ".local/bin/omp",
		"claude":           ".local/share/claude/versions/2.1.329",
		"claude-agent-acp": ".local/lib/node_modules/@agentclientprotocol/claude-agent-acp",
		"opencode":         ".local/lib/node_modules/opencode-ai",
		"elsewhere":        "",
		"missing":          "",
	} {
		if got, err := ProgramUnit(home, exe); err != nil || got != want {
			t.Errorf("ProgramUnit(%s) = %q, %v; want %q", exe, got, err, want)
		}
	}
}
