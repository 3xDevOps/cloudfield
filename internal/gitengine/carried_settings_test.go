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
)

// settingsSamples are a path for each of agentSettingsFiles and one file
// in each of agentSettingsDirs.
func settingsSamples() []string {
	samples := slices.Clone(agentSettingsFiles)
	for _, d := range agentSettingsDirs {
		samples = append(samples, d+"/made-up.md")
	}
	return samples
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
	quoted := shellQuote(rel)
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
	samples := settingsSamples()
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
			if !slices.Contains(reset.Notes, settingsKept) || slices.ContainsFunc(reset.Notes, func(n string) bool { return strings.HasPrefix(n, "Changed since") }) {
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
		if whole || keptErr != nil {
			t.Errorf("%d files: notes %q, kept.md %v; want each file moved alone", n, reset.Notes, keptErr)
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
	want := "Changed since the base commit and left in place: CLAUDE.md, gone.txt, new, scripts/build.sh."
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
	want = "Changed since the base commit and left in place: " + strings.Join(many[:maxChangedNames], ", ") + " and 3 more."
	if !slices.Contains(reset.Notes, want) {
		t.Errorf("notes %q, want %q", reset.Notes, want)
	}
}

// A symlink where a settings folder belongs, new or in place of a folder
// the base commit holds, is moved as the link, and what it points to stays
// where it is.
func TestResetMovesASettingsSymlinkAsTheLink(t *testing.T) {
	checkout := committedCheckout(t)
	writeTree(t, checkout, "committed\n", ".codex/config.toml")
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
	for i, rel := range []string{".claude", ".codex", ".gemini/commands"} {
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

// A retry names the agent settings files and folders an earlier attempt
// of the same reset moved, from its plan.
func TestResetRetryNamesTheSettingsMoved(t *testing.T) {
	checkout := committedCheckout(t)
	const folder = ".git/" + setAsidePrefix + "0123456789abcdef/"
	writeTree(t, checkout, "planted\n", folder+"1", folder+"2/x.md")
	entries := []moved{
		{Kind: movedSettings, Path: ".claude/settings.json", To: folder + "1"},
		{Kind: movedSettingsFolder, Path: ".claude/commands", To: folder + "2"},
	}
	data, err := json.Marshal(resetPlan{Token: testResetToken, Moved: entries})
	if err != nil {
		t.Fatal(err)
	}
	writeTree(t, checkout, string(data), ".git/"+resetPlanFile)
	reset, err := ResetCarriedGit(checkout, headOf(t, checkout), freshOf(t), resetGitIn(checkout))
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(reset.Notes, []string{entries[0].sentence(), entries[1].sentence(), settingsKept}) {
		t.Errorf("notes %q, want the plan's settings line and settingsKept", reset.Notes)
	}
}
