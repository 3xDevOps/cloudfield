package gitengine

import (
	"encoding/json"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
)

// settingsSamples are a path for each agent settings file and one file in
// each agent settings folder, top-level and nested, written out here and
// not taken from the lists the reset reads.
var settingsSamples = []string{
	".claude/settings.json", ".claude/settings.local.json", ".mcp.json",
	".codex/config.toml", ".codex/hooks.json",
	".gemini/settings.json", ".gemini/.env", ".gemini/sandbox.Dockerfile", ".gemini/sandbox-macos-custom.sb",
	"opencode.json", "opencode.jsonc", ".opencode/opencode.json", ".opencode/opencode.jsonc", ".opencode/package.json",
	".cursor/cli.json", ".cursor/hooks.json", ".cursor/mcp.json",
	".github/copilot/settings.json", ".github/copilot/settings.local.json", ".github/mcp.json",
	"mcp.json", ".claude/mcp.json", ".claude/.mcp.json",
	".agents/hooks.json", ".agents/mcp_config.json",
	".claude/agents/a.md", ".claude/commands/a.md", ".claude/skills/a/SKILL.md", ".claude/workflows/a.md",
	"packages/web/.claude/skills/a/SKILL.md", "tools/.claude/skills/a/SKILL.md",
	".codex/agents/a.toml", ".codex/rules/a.rules",
	".agents/plugins/a.json", ".agents/skills/a/SKILL.md",
	".gemini/agents/a.md", ".gemini/commands/a.toml", ".gemini/skills/a/SKILL.md",
	".opencode/agent/a.md", ".opencode/agents/a.md", ".opencode/command/a.md", ".opencode/commands/a.md",
	".opencode/mode/a.md", ".opencode/modes/a.md", ".opencode/plugin/a.ts", ".opencode/plugins/a.ts",
	".opencode/skills/a/SKILL.md", ".opencode/tools/a.ts",
	".github/agents/a.md", ".github/hooks/a.json", ".github/skills/a/SKILL.md",
	".omp/a.json", ".pi/a.json",
}

// writeTree writes body at each of rels in dir.
func writeTree(t *testing.T, dir, body string, rels ...string) {
	t.Helper()
	for _, rel := range rels {
		name := filepath.Join(dir, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(name), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(name, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

// commitAll commits every file of checkout and returns the commit.
func commitAll(t *testing.T, checkout string) string {
	t.Helper()
	runCheckoutGit(t, checkout, "add", "--all", "--force")
	runCheckoutGit(t, checkout, "-c", "user.name=Made Up", "-c", "user.email=made-up@example.invalid", "commit", "--quiet", "--allow-empty", "-m", "base")
	return headOf(t, checkout)
}

// restoreBySh runs, with sh in checkout, the command of the note that
// names rel as moved.
func restoreBySh(t *testing.T, checkout string, notes []string, rel string) {
	t.Helper()
	quoted := restoreArg(rel)
	for _, n := range notes {
		if !strings.Contains(n, " "+quoted+" puts it back.") {
			continue
		}
		_, after, _ := strings.Cut(n, "; ")
		command := strings.TrimSuffix(after, " puts it back.")
		cmd := exec.Command("sh", "-c", command)
		cmd.Dir = checkout
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("restore of %s by %q: %v\n%s", rel, command, err, out)
		}
		return
	}
	t.Fatalf("no note gives the command that puts %s back: %q", rel, notes)
}

// A reset moves aside each agent settings file that is new or differs
// from the base commit, names each with the command that puts it back,
// and leaves each one the base commit holds unchanged.
func TestResetMovesEachAgentSettingsFileNewOrChanged(t *testing.T) {
	samples := settingsSamples
	for _, tc := range []struct {
		name            string
		inBase, changed bool
	}{
		{"tracked unchanged", true, false},
		{"tracked changed", true, true},
		{"untracked", false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			checkout := committedCheckout(t)
			if tc.inBase {
				writeTree(t, checkout, "committed\n", samples...)
			}
			base := commitAll(t, checkout)
			if tc.changed {
				writeTree(t, checkout, "planted\n", samples...)
			}
			reset, err := ResetCarriedGit(checkout, base, freshOf(t), resetGitIn(checkout))
			if err != nil {
				t.Fatal(err)
			}
			for _, rel := range samples {
				_, statErr := os.Lstat(filepath.Join(checkout, filepath.FromSlash(rel)))
				if tc.changed && statErr == nil {
					t.Errorf("%s is still in the work tree", rel)
				}
				if !tc.changed && statErr != nil {
					t.Errorf("%s, unchanged from the base commit, was moved: %v", rel, statErr)
				}
			}
			if !tc.changed {
				if len(reset.Notes) != 0 {
					t.Errorf("notes %q, want none", reset.Notes)
				}
				return
			}
			if !slices.Contains(reset.Notes, settingsKept) || slices.ContainsFunc(reset.Notes, func(n string) bool { return strings.HasPrefix(n, "Changed or deleted since") }) {
				t.Errorf("notes %q, want settingsKept and no other changed file", reset.Notes)
			}
			for _, rel := range samples {
				restoreBySh(t, checkout, reset.Notes, rel)
				if data, err := os.ReadFile(filepath.Join(checkout, filepath.FromSlash(rel))); err != nil || string(data) != "planted\n" {
					t.Errorf("%s after its restore line: %q, %v", rel, data, err)
				}
			}
		})
	}
}

// A settings folder with more new or changed files than the cap is moved
// whole, the files it holds unchanged with it, and one restore line puts
// it back; at the cap each file is moved alone.
func TestResetMovesASettingsFolderWholePastItsCap(t *testing.T) {
	for _, n := range []int{maxSettingsInDir, maxSettingsInDir + 1} {
		checkout := committedCheckout(t)
		writeTree(t, checkout, "committed\n", ".claude/commands/kept.md")
		base := commitAll(t, checkout)
		var planted []string
		for i := range n {
			planted = append(planted, ".claude/commands/new-"+strconv.Itoa(i)+".md")
		}
		writeTree(t, checkout, "planted\n", planted...)
		reset, err := ResetCarriedGit(checkout, base, freshOf(t), resetGitIn(checkout))
		if err != nil {
			t.Fatal(err)
		}
		_, keptErr := os.Lstat(filepath.Join(checkout, ".claude", "commands", "kept.md"))
		whole := slices.ContainsFunc(reset.Notes, func(s string) bool {
			return strings.HasPrefix(s, "Agent settings folder '.claude/commands' held more than ")
		})
		if n > maxSettingsInDir {
			if !whole || keptErr == nil {
				t.Errorf("%d files: notes %q, kept.md %v; want the folder moved whole", n, reset.Notes, keptErr)
			}
			restoreBySh(t, checkout, reset.Notes, ".claude/commands")
			for _, rel := range append(planted, ".claude/commands/kept.md") {
				if _, err = os.Lstat(filepath.Join(checkout, filepath.FromSlash(rel))); err != nil {
					t.Errorf("%s after the restore line: %v", rel, err)
				}
			}
			continue
		}
		if whole || keptErr != nil || len(reset.Notes) != n+2 {
			t.Errorf("%d files: notes %q, kept.md %v; want each file moved alone", n, reset.Notes, keptErr)
		}
		for _, rel := range planted {
			restoreBySh(t, checkout, reset.Notes, rel)
			if data, readErr := os.ReadFile(filepath.Join(checkout, filepath.FromSlash(rel))); readErr != nil || string(data) != "planted\n" {
				t.Errorf("%s after its restore line: %q, %v", rel, data, readErr)
			}
		}
	}
}

// A reset names every other path changed since the base commit, tracked
// or not and in sorted order, up to its cap and then how many more, with
// the sentence on what it does not check; what it set aside is not named
// again.
func TestResetNamesTheOtherChangedFiles(t *testing.T) {
	checkout := committedCheckout(t)
	writeTree(t, checkout, "committed\n", "scripts/build.sh", "gone.txt", ".claude/settings.json")
	base := commitAll(t, checkout)
	writeTree(t, checkout, "planted\n", "scripts/build.sh", "CLAUDE.md", ".claude/settings.json")
	if err := os.Remove(filepath.Join(checkout, "gone.txt")); err != nil {
		t.Fatal(err)
	}
	var many []string
	for i := range maxChangedNames {
		many = append(many, "new/"+strconv.Itoa(1000+i))
	}
	writeTree(t, checkout, "planted\n", many...)
	if err := os.MkdirAll(filepath.Join(checkout, "empty"), 0o755); err != nil {
		t.Fatal(err)
	}
	reset, err := ResetCarriedGit(checkout, base, freshOf(t), resetGitIn(checkout))
	if err != nil {
		t.Fatal(err)
	}
	want := "Changed or deleted since the base commit and not moved: 'CLAUDE.md', 'gone.txt', 'new', 'scripts/build.sh'."
	if !slices.Contains(reset.Notes, want) || !slices.Contains(reset.Notes, changedNotChecked) {
		t.Errorf("notes %q, want %q and changedNotChecked", reset.Notes, want)
	}

	checkout = committedCheckout(t)
	base = headOf(t, checkout)
	many = many[:0]
	for i := range maxChangedNames + 3 {
		many = append(many, strconv.Itoa(1000+i))
	}
	writeTree(t, checkout, "planted\n", many...)
	if reset, err = ResetCarriedGit(checkout, base, freshOf(t), resetGitIn(checkout)); err != nil {
		t.Fatal(err)
	}
	want = "Changed or deleted since the base commit and not moved: '" + strings.Join(many[:maxChangedNames], "', '") + "' and 3 more."
	if !slices.Contains(reset.Notes, want) {
		t.Errorf("notes %q, want %q", reset.Notes, want)
	}
}

// Skills folders below the top of the work tree are moved like the top
// one: past the cap whole, a symlink where a nested .claude or skills
// folder belongs as the link, while other files of a nested .claude stay
// and are named.
func TestResetMovesNestedSkills(t *testing.T) {
	checkout := committedCheckout(t)
	base := commitAll(t, checkout)
	var many []string
	for i := range maxSettingsInDir + 1 {
		many = append(many, "big/.claude/skills/s-"+strconv.Itoa(i)+"/SKILL.md")
	}
	writeTree(t, checkout, "planted\n", append(many, "kept/.claude/settings.json")...)
	outside := t.TempDir()
	for _, rel := range []string{"linked", "deep/x/.claude"} {
		if err := os.MkdirAll(filepath.Join(checkout, rel), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	for _, rel := range []string{"linked/.claude", "deep/x/.claude/skills"} {
		if err := os.Symlink(outside, filepath.Join(checkout, filepath.FromSlash(rel))); err != nil {
			t.Fatal(err)
		}
	}
	reset, err := ResetCarriedGit(checkout, base, freshOf(t), resetGitIn(checkout))
	if err != nil {
		t.Fatal(err)
	}
	aside := asideOf(t, checkout)
	want := []string{
		(moved{Kind: movedSettingsFolder, Path: "big/.claude/skills", To: aside + "/1"}).sentence(),
		(moved{Kind: movedSettings, Path: "deep/x/.claude/skills", To: aside + "/2"}).sentence(),
		(moved{Kind: movedSettings, Path: "linked/.claude", To: aside + "/3"}).sentence(),
		settingsKept,
		"Changed or deleted since the base commit and not moved: 'kept'.",
		changedNotChecked,
	}
	if !slices.Equal(reset.Notes, want) {
		t.Errorf("notes %q, want %q", reset.Notes, want)
	}
	if info, statErr := os.Lstat(filepath.Join(checkout, aside, "3")); statErr != nil || info.Mode()&os.ModeSymlink == 0 {
		t.Errorf("linked/.claude set aside: %v, %v; want the link", info, statErr)
	}
	if _, statErr := os.Lstat(filepath.Join(checkout, "kept", ".claude", "settings.json")); statErr != nil {
		t.Errorf("kept/.claude/settings.json was moved: %v", statErr)
	}
}

// A symlink at a settings path that the base commit holds unchanged is
// moved as the link when what it points to in the work tree is new or
// changed, holds such a path, is under a new symlink or is the whole
// work tree, and stays when that is unchanged, outside the work tree or in
// .git.
func TestResetMovesAnUnchangedLinkToAChangedTarget(t *testing.T) {
	checkout := committedCheckout(t)
	writeTree(t, checkout, "committed\n", "config/claude.json", "config/kept.json", "shared/skills/a/SKILL.md")
	for link, target := range map[string]string{
		".claude/settings.json": "../config/claude.json",
		".claude/skills/shared": "../../shared/skills",
		".mcp.json":             "config/kept.json",
		".cursor/mcp.json":      "../.git/config",
		".codex":                "/config",
		".gemini/settings.json": "../new/settings.json",
		".pi":                   ".",
	} {
		if err := os.MkdirAll(filepath.Dir(filepath.Join(checkout, link)), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(target, filepath.Join(checkout, link)); err != nil {
			t.Fatal(err)
		}
	}
	base := commitAll(t, checkout)
	writeTree(t, checkout, "planted\n", "config/claude.json", "shared/skills/b/SKILL.md")
	if err := os.Symlink(t.TempDir(), filepath.Join(checkout, "new")); err != nil {
		t.Fatal(err)
	}

	reset, err := ResetCarriedGit(checkout, base, freshOf(t), resetGitIn(checkout))
	if err != nil {
		t.Fatal(err)
	}
	aside := asideOf(t, checkout)
	want := []string{
		(moved{Kind: movedSettingsLink, Path: ".claude/settings.json", To: aside + "/1"}).sentence(),
		(moved{Kind: movedSettingsLink, Path: ".claude/skills/shared", To: aside + "/2"}).sentence(),
		(moved{Kind: movedSettingsLink, Path: ".gemini/settings.json", To: aside + "/3"}).sentence(),
		(moved{Kind: movedSettingsLink, Path: ".pi", To: aside + "/4"}).sentence(),
		settingsKept,
		"Changed or deleted since the base commit and not moved: 'config/claude.json', 'new', 'shared/skills/b'.",
		changedNotChecked,
	}
	if !slices.Equal(reset.Notes, want) {
		t.Errorf("notes %q, want %q", reset.Notes, want)
	}
	for _, rel := range []string{".mcp.json", ".cursor/mcp.json", ".codex", "config/claude.json", "shared/skills/b/SKILL.md"} {
		if _, statErr := os.Lstat(filepath.Join(checkout, filepath.FromSlash(rel))); statErr != nil {
			t.Errorf("%s was moved: %v", rel, statErr)
		}
	}
	for _, rel := range []string{".claude/settings.json", ".claude/skills/shared", ".gemini/settings.json", ".pi"} {
		restoreBySh(t, checkout, reset.Notes, rel)
		if info, statErr := os.Lstat(filepath.Join(checkout, filepath.FromSlash(rel))); statErr != nil || info.Mode()&os.ModeSymlink == 0 {
			t.Errorf("%s after its restore line: %v, %v; want the link", rel, info, statErr)
		}
	}
}

// A settings path seen only through a symlinked folder is not moved and
// is named as not moved: neither one moved to where the link points nor
// an unchanged one the link reaches, nor a link it reaches whose target
// changed.
func TestResetMovesNoSettingsThroughALinkedFolder(t *testing.T) {
	for _, tc := range []struct {
		name, target string
		wantMoved    []string
		wantNamed    string
	}{
		{"folder moved and linked", "../apps/web", []string{"apps/web/.claude/skills/a/SKILL.md"},
			"Changed or deleted since the base commit and not moved: 'packages/web', 'packages/web/.claude/skills/a/SKILL.md'."},
		{"linked to an unchanged skill", "../shared", nil,
			"Changed or deleted since the base commit and not moved: 'packages/web', 'packages/web/.claude/skills/a/SKILL.md'."},
		{"linked to a link whose target changed", "../shared", nil,
			"Changed or deleted since the base commit and not moved: 'config.json', 'packages/web', 'packages/web/.claude/skills/a/SKILL.md', 'packages/web/.claude/skills/x'."},
	} {
		t.Run(tc.name, func(t *testing.T) {
			checkout := committedCheckout(t)
			writeTree(t, checkout, "committed\n", "packages/web/.claude/skills/a/SKILL.md", "shared/.claude/skills/a/SKILL.md", "config.json")
			changedTarget := strings.HasPrefix(tc.name, "linked to a link")
			if changedTarget {
				for _, rel := range []string{"packages/web/.claude/skills/x", "shared/.claude/skills/x"} {
					if err := os.Symlink("../../../../config.json", filepath.Join(checkout, filepath.FromSlash(rel))); err != nil {
						t.Fatal(err)
					}
				}
			}
			base := commitAll(t, checkout)
			if changedTarget {
				writeTree(t, checkout, "planted\n", "config.json")
			}
			web := filepath.Join(checkout, "packages", "web")
			if tc.target == "../apps/web" {
				if err := os.MkdirAll(filepath.Join(checkout, "apps"), 0o755); err != nil {
					t.Fatal(err)
				}
				if err := os.Rename(web, filepath.Join(checkout, "apps", "web")); err != nil {
					t.Fatal(err)
				}
			} else if err := os.RemoveAll(web); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(tc.target, web); err != nil {
				t.Fatal(err)
			}
			reset, err := ResetCarriedGit(checkout, base, freshOf(t), resetGitIn(checkout))
			if err != nil {
				t.Fatal(err)
			}
			var want []string
			for i, rel := range tc.wantMoved {
				want = append(want, (moved{Kind: movedSettings, Path: rel, To: asideOf(t, checkout) + "/" + strconv.Itoa(i+1)}).sentence(), settingsKept)
			}
			want = append(want, tc.wantNamed, changedNotChecked)
			if !slices.Equal(reset.Notes, want) {
				t.Errorf("notes %q, want %q", reset.Notes, want)
			}
			if data, readErr := os.ReadFile(filepath.Join(checkout, "shared", ".claude", "skills", "a", "SKILL.md")); readErr != nil || string(data) != "committed\n" {
				t.Errorf("shared's unchanged skill: %q, %v", data, readErr)
			}
			if _, statErr := os.Lstat(filepath.Join(checkout, "shared", ".claude", "skills", "x")); changedTarget && statErr != nil {
				t.Errorf("shared's link was moved: %v", statErr)
			}
		})
	}
}

// A symlink where a settings folder belongs, new or in place of a folder
// the base commit holds, is moved as the link, and what it points to,
// outside the work tree or in it, stays where it is.
func TestResetMovesASettingsSymlinkAsTheLink(t *testing.T) {
	checkout := committedCheckout(t)
	writeTree(t, checkout, "committed\n", ".codex/config.toml", ".cursor/mcp.json", "inside/mcp.json")
	base := commitAll(t, checkout)
	outside := t.TempDir()
	writeTree(t, outside, "planted\n", "settings.json", "commands/x.md", "config.toml")
	if err := os.RemoveAll(filepath.Join(checkout, ".codex")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(checkout, ".codex")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(checkout, ".claude")); err != nil {
		t.Fatal(err)
	}
	if err := os.RemoveAll(filepath.Join(checkout, ".cursor")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("inside", filepath.Join(checkout, ".cursor")); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(checkout, ".gemini"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(outside, "commands"), filepath.Join(checkout, ".gemini", "commands")); err != nil {
		t.Fatal(err)
	}
	reset, err := ResetCarriedGit(checkout, base, freshOf(t), resetGitIn(checkout))
	if err != nil {
		t.Fatal(err)
	}
	aside := asideOf(t, checkout)
	for i, rel := range []string{".claude", ".codex", ".cursor", ".gemini/commands"} {
		to := path.Join(aside, strconv.Itoa(i+1))
		if info, statErr := os.Lstat(filepath.Join(checkout, to)); statErr != nil || info.Mode()&os.ModeSymlink == 0 {
			t.Errorf("%s at %s: %v, %v; want the link", rel, to, info, statErr)
		}
		if !slices.Contains(reset.Notes, (moved{Kind: movedSettings, Path: rel, To: to}).sentence()) {
			t.Errorf("notes %q do not name %s as moved to %s", reset.Notes, rel, to)
		}
	}
	if slices.ContainsFunc(reset.Notes, func(n string) bool { return strings.Contains(n, "held more than") }) {
		t.Errorf("notes %q name a link as a folder moved whole", reset.Notes)
	}
	for _, rel := range []string{"settings.json", "commands/x.md", "config.toml"} {
		if _, statErr := os.Stat(filepath.Join(outside, rel)); statErr != nil {
			t.Errorf("the reset touched %s behind the link: %v", rel, statErr)
		}
	}
	if _, statErr := os.Stat(filepath.Join(checkout, "inside", "mcp.json")); statErr != nil {
		t.Errorf("the reset touched inside/mcp.json behind the link: %v", statErr)
	}
}

// A settings file whose name cannot go in a command line is named, quoted,
// with no command.
func TestResetNamesAnUnsafeSettingsFileWithoutACommand(t *testing.T) {
	checkout := committedCheckout(t)
	base := headOf(t, checkout)
	writeTree(t, checkout, "planted\n", ".claude/commands/a\nb.md")
	reset, err := ResetCarriedGit(checkout, base, freshOf(t), resetGitIn(checkout))
	if err != nil {
		t.Fatal(err)
	}
	want := `Agent settings file ".claude/commands/a\nb.md", new or changed since the base commit, was moved to '` + asideOf(t, checkout) + `/1'; its name cannot go in a command line here, so move it back by hand.`
	if !slices.Contains(reset.Notes, want) {
		t.Errorf("notes %q, want %q", reset.Notes, want)
	}
}

// A retry names the agent settings files and folders and the .env an
// earlier attempt of the same reset moved, from its plan, and drops a .env
// entry for another path.
func TestResetRetryNamesTheSettingsMoved(t *testing.T) {
	checkout := committedCheckout(t)
	const folder = ".git/" + setAsidePrefix + "0123456789abcdef/"
	writeTree(t, checkout, "planted\n", folder+"1", folder+"2/x.md", folder+"3", folder+"4", folder+"5")
	entries := []moved{
		{Kind: movedSettings, Path: ".claude/settings.json", To: folder + "1"},
		{Kind: movedSettingsFolder, Path: ".claude/commands", To: folder + "2"},
		{Kind: movedGeminiEnv, Path: geminiEnv, To: folder + "3"},
		{Kind: movedSettingsLink, Path: ".pi", To: folder + "4"},
	}
	planned := append(slices.Clone(entries), moved{Kind: movedGeminiEnv, Path: "README", To: folder + "5"})
	data, err := json.Marshal(resetPlan{Token: testResetToken, Moved: planned})
	if err != nil {
		t.Fatal(err)
	}
	writeTree(t, checkout, string(data), ".git/"+resetPlanFile)
	reset, err := ResetCarriedGit(checkout, headOf(t, checkout), freshOf(t), resetGitIn(checkout))
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(reset.Notes, []string{entries[0].sentence(), entries[1].sentence(), entries[2].sentence(), entries[3].sentence(), settingsKept, changedNotChecked}) {
		t.Errorf("notes %q, want the plan's settings line, settingsKept and changedNotChecked", reset.Notes)
	}
}

// For a Gemini session a reset moves aside a .env at the top of the work
// tree that is new or differs from the base commit, saying why, with the
// command that puts it back; for another agent's session the file stays
// and is named with the other changed files.
func TestResetMovesTheTopEnvOnlyForAGeminiSession(t *testing.T) {
	for _, tc := range []struct {
		agent, committed string
		moves            bool
	}{
		{geminiAgent, "", true},
		{geminiAgent, "committed\n", true},
		{"claude", "", false},
		{"claude", "committed\n", false},
	} {
		checkout := committedCheckout(t)
		if tc.committed != "" {
			writeTree(t, checkout, tc.committed, geminiEnv)
		}
		base := commitAll(t, checkout)
		writeTree(t, checkout, "planted\n", geminiEnv)
		fresh := freshOf(t)
		fresh.Agent = tc.agent
		reset, err := ResetCarriedGit(checkout, base, fresh, resetGitIn(checkout))
		if err != nil {
			t.Fatal(err)
		}
		_, statErr := os.Lstat(filepath.Join(checkout, geminiEnv))
		listed := slices.Contains(reset.Notes, "Changed or deleted since the base commit and not moved: '.env'.")
		if !tc.moves {
			if statErr != nil || !listed || len(reset.Notes) != 2 {
				t.Errorf("%s session: .env %v, notes %q; want it kept and only listed", tc.agent, statErr, reset.Notes)
			}
			continue
		}
		want := (moved{Kind: movedGeminiEnv, Path: geminiEnv, To: asideOf(t, checkout) + "/1"}).sentence()
		if statErr == nil || listed || !slices.Equal(reset.Notes, []string{want, settingsKept, changedNotChecked}) {
			t.Errorf("%s session, base %q: .env %v, notes %q; want it moved with %q", tc.agent, tc.committed, statErr, reset.Notes, want)
		}
		restoreBySh(t, checkout, reset.Notes, geminiEnv)
		if data, readErr := os.ReadFile(filepath.Join(checkout, geminiEnv)); readErr != nil || string(data) != "planted\n" {
			t.Errorf(".env after its restore line: %q, %v", data, readErr)
		}
	}
	checkout := committedCheckout(t)
	writeTree(t, checkout, "committed\n", geminiEnv)
	base := commitAll(t, checkout)
	fresh := freshOf(t)
	fresh.Agent = geminiAgent
	reset, err := ResetCarriedGit(checkout, base, fresh, resetGitIn(checkout))
	if _, statErr := os.Lstat(filepath.Join(checkout, geminiEnv)); err != nil || statErr != nil || len(reset.Notes) != 0 {
		t.Errorf("a .env the base commit holds unchanged: %v, %v, notes %q; want it kept", err, statErr, reset.Notes)
	}
	if err = os.Remove(filepath.Join(checkout, geminiEnv)); err != nil {
		t.Fatal(err)
	}
	reset, err = ResetCarriedGit(checkout, base, fresh, resetGitIn(checkout))
	if err != nil || !slices.Contains(reset.Notes, "Changed or deleted since the base commit and not moved: '.env'.") {
		t.Errorf("a deleted .env: %v, notes %q; want it named as changed", err, reset.Notes)
	}
}

// The reset of a kept checkout on the server's disk gets the session's
// agent, so a Gemini session's .env is moved aside, and git's lists byte
// for byte, so a skill under a folder whose name starts with a space is
// moved too; the reset's record goes once the reset is recorded, and on a
// later start after the same sandbox.
func TestAHostResetGetsTheSessionsAgent(t *testing.T) {
	e := newUnitEngine(t)
	ctx := t.Context()
	repo, err := e.InitWorkspaceRepo(ctx, "ws1")
	if err != nil {
		t.Fatal(err)
	}
	seedBareMain(t, e, "ws1")
	fork := runCheckoutGit(t, repo, "rev-parse", "refs/heads/main")
	checkout, branch, err := e.CreateRunCheckoutAt(ctx, "ws1", "run-gemini", fork, "main", domain.DefaultBranchPrefix, "a task", repo, false)
	if err != nil {
		t.Fatal(err)
	}
	writeTree(t, checkout, "planted\n", geminiEnv, " pkg/.claude/skills/a/SKILL.md")
	run := domain.Run{ID: "run-gemini", WorkspaceID: "ws1", Branch: branch, BaseBranch: "main", BaseCommit: fork, Harness: geminiAgent}
	if err = e.ReoriginRunCheckout(ctx, &run, map[domain.WorkspaceID]string{"ws1": repo}, false, "sandbox-1"); err != nil {
		t.Fatal(err)
	}
	reset, err := e.TakeCheckoutReset(run.ID)
	if err != nil {
		t.Fatal(err)
	}
	want := (moved{Kind: movedGeminiEnv, Path: geminiEnv, To: asideOf(t, checkout) + "/2"}).sentence()
	if _, statErr := os.Lstat(filepath.Join(checkout, geminiEnv)); statErr == nil || !slices.Contains(reset.Notes, want) {
		t.Errorf(".env %v, notes %q; want it moved with %q", statErr, reset.Notes, want)
	}
	want = (moved{Kind: movedSettings, Path: " pkg/.claude/skills/a/SKILL.md", To: asideOf(t, checkout) + "/1"}).sentence()
	if _, statErr := os.Lstat(filepath.Join(checkout, " pkg", ".claude", "skills", "a", "SKILL.md")); statErr == nil || !slices.Contains(reset.Notes, want) {
		t.Errorf("a skill under ' pkg': %v, notes %q; want it moved with %q", statErr, reset.Notes, want)
	}
	plan := filepath.Join(checkout, ".git", resetPlanFile)
	if _, statErr := os.Lstat(plan); statErr == nil {
		t.Error("the reset's record is there after the reset")
	}
	writeTree(t, checkout, "{}", ".git/"+resetPlanFile)
	if err = e.ReoriginRunCheckout(ctx, &run, map[domain.WorkspaceID]string{"ws1": repo}, false, "sandbox-1"); err != nil {
		t.Fatal(err)
	}
	if _, statErr := os.Lstat(plan); statErr == nil {
		t.Error("the reset's record is there after a later start")
	}
}

// A settings file the base commit holds and the work tree no longer has
// is named as changed and moves nothing, alone or as most of a folder
// past the cap, and a retry after an earlier attempt moved a changed one
// names it from the plan.
func TestResetNamesDeletedSettingsAndMovesNothingMissing(t *testing.T) {
	checkout := committedCheckout(t)
	var commands []string
	for i := range maxSettingsInDir + 1 {
		commands = append(commands, ".claude/commands/c-"+strconv.Itoa(i)+".md")
	}
	writeTree(t, checkout, "committed\n", append([]string{".mcp.json", ".claude/commands/kept.md"}, commands...)...)
	base := commitAll(t, checkout)
	for _, rel := range append([]string{".mcp.json"}, commands...) {
		if err := os.Remove(filepath.Join(checkout, filepath.FromSlash(rel))); err != nil {
			t.Fatal(err)
		}
	}
	reset, err := ResetCarriedGit(checkout, base, freshOf(t), resetGitIn(checkout))
	if err != nil {
		t.Fatal(err)
	}
	if _, statErr := os.Lstat(filepath.Join(checkout, ".claude", "commands", "kept.md")); statErr != nil {
		t.Errorf("kept.md, unchanged, was moved: %v", statErr)
	}
	want := "Changed or deleted since the base commit and not moved: '.claude/commands/c-0.md', "
	listed := slices.ContainsFunc(reset.Notes, func(n string) bool { return strings.HasPrefix(n, want) && strings.Contains(n, "'.mcp.json'") })
	if !listed || slices.ContainsFunc(reset.Notes, func(n string) bool { return strings.HasPrefix(n, "Agent settings") }) {
		t.Errorf("notes %q, want the deleted files named and nothing moved", reset.Notes)
	}

	checkout = committedCheckout(t)
	writeTree(t, checkout, "committed\n", ".claude/settings.json")
	base = commitAll(t, checkout)
	const to = ".git/" + setAsidePrefix + "0123456789abcdef/1"
	writeTree(t, checkout, "planted\n", to)
	if err = os.Remove(filepath.Join(checkout, ".claude", "settings.json")); err != nil {
		t.Fatal(err)
	}
	entry := moved{Kind: movedSettings, Path: ".claude/settings.json", To: to}
	data, err := json.Marshal(resetPlan{Token: testResetToken, Moved: []moved{entry}})
	if err != nil {
		t.Fatal(err)
	}
	writeTree(t, checkout, string(data), ".git/"+resetPlanFile)
	if reset, err = ResetCarriedGit(checkout, base, freshOf(t), resetGitIn(checkout)); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(reset.Notes, []string{entry.sentence(), settingsKept, changedNotChecked}) {
		t.Errorf("retry notes %q, want the plan's line and changedNotChecked", reset.Notes)
	}
}
