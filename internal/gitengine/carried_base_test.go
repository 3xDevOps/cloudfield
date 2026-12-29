package gitengine

import (
	"bytes"
	"crypto/sha1" //nolint:gosec // git's index and commit graph end with a SHA-1.
	"encoding/hex"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/guest"
)

// patchGitFile replaces the one raw copy of the object id from with to in
// the file rel of checkout's .git and sets the SHA-1 that ends the file
// again, as git's index and commit graph carry one.
func patchGitFile(t *testing.T, checkout, rel, from, to string) {
	t.Helper()
	name := filepath.Join(checkout, ".git", filepath.FromSlash(rel))
	data, err := os.ReadFile(name)
	if err != nil {
		t.Fatal(err)
	}
	old, _ := hex.DecodeString(from)
	next, _ := hex.DecodeString(to)
	if bytes.Count(data, old) != 1 {
		t.Fatalf(".git/%s holds %s %d times, want once", rel, from, bytes.Count(data, old))
	}
	copy(data[bytes.Index(data, old):], next)
	sum := sha1.Sum(data[:len(data)-sha1.Size]) //nolint:gosec // the file's own checksum.
	copy(data[len(data)-sha1.Size:], sum[:])
	if err = os.Chmod(name, 0o644); err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(name, data, 0o644); err != nil {
		t.Fatal(err)
	}
}

// looseObject is the path of object id's loose file in checkout.
func looseObjectPath(checkout, id string) string {
	return filepath.Join(checkout, ".git", "objects", id[:2], id[2:])
}

// A settings file changed since the base commit is moved and named whatever
// the checkout's index, commit graph or loose objects hold: the comparison
// reads nothing from the index or the commit graph, and a loose object
// under the base tree's id holding another tree counts as a base it
// cannot read.
func TestResetComparesOnlyWithTheBaseCommitItself(t *testing.T) {
	for _, forge := range []string{"index", "loose tree", "commit graph"} {
		t.Run(forge, func(t *testing.T) {
			checkout := committedCheckout(t)
			writeTree(t, checkout, "committed\n", ".claude/settings.json")
			base := commitAll(t, checkout)
			committed := runCheckoutGit(t, checkout, "rev-parse", base+":.claude/settings.json")
			baseTreeID := runCheckoutGit(t, checkout, "rev-parse", base+"^{tree}")
			writeTree(t, checkout, "planted!!\n", ".claude/settings.json")
			past := time.Now().Add(-time.Hour)
			if err := os.Chtimes(filepath.Join(checkout, ".claude", "settings.json"), past, past); err != nil {
				t.Fatal(err)
			}
			runCheckoutGit(t, checkout, "add", ".claude/settings.json")
			planted := runCheckoutGit(t, checkout, "rev-parse", ":.claude/settings.json")
			switch forge {
			case "index":
				patchGitFile(t, checkout, "index", planted, committed)
			case "loose tree":
				forged := runCheckoutGit(t, checkout, "write-tree")
				data, err := os.ReadFile(looseObjectPath(checkout, forged))
				if err != nil {
					t.Fatal(err)
				}
				if err = os.Chmod(looseObjectPath(checkout, baseTreeID), 0o644); err != nil {
					t.Fatal(err)
				}
				if err = os.WriteFile(looseObjectPath(checkout, baseTreeID), data, 0o644); err != nil {
					t.Fatal(err)
				}
			case "commit graph":
				forged := runCheckoutGit(t, checkout, "write-tree")
				runCheckoutGit(t, checkout, "commit-graph", "write", "--reachable")
				patchGitFile(t, checkout, "objects/info/commit-graph", baseTreeID, forged)
			}
			listed, diffErr := exec.Command("git", "-C", checkout, "diff", "--name-only", base, "--").Output()
			if forge == "loose tree" && diffErr == nil || forge != "loose tree" && (diffErr != nil || len(listed) > 0) {
				t.Fatalf("git diff = %q, %v: not what the planted %s does to git", listed, diffErr, forge)
			}

			reset, err := ResetCarriedGit(checkout, base, freshOf(t), resetGitIn(checkout))
			if err != nil {
				t.Fatal(err)
			}
			want := (moved{Kind: movedSettings, Path: ".claude/settings.json", To: asideOf(t, checkout) + "/1"}).sentence()
			if _, statErr := os.Lstat(filepath.Join(checkout, ".claude", "settings.json")); statErr == nil || !slices.Contains(reset.Notes, want) {
				t.Errorf("settings.json %v, notes %q; want it moved with %q", statErr, reset.Notes, want)
			}
			if unread := slices.Contains(reset.Notes, baseUnread); unread != (forge == "loose tree") {
				t.Errorf("notes %q; want the base named unread only for the loose tree", reset.Notes)
			}
		})
	}
}

// A reset that cannot read the base commit whole from the checkout, its
// commit missing or an object on the way not the one its id names, still
// ends: it moves every agent settings file in the work tree, changed or
// not, names no other change and says why.
func TestResetMovesEverySettingsFileWhenTheBaseCannotBeRead(t *testing.T) {
	for _, harm := range []string{"commit missing", "tree forged"} {
		t.Run(harm, func(t *testing.T) {
			checkout := committedCheckout(t)
			writeTree(t, checkout, "committed\n", ".claude/settings.json", ".mcp.json", "notes.txt")
			base := commitAll(t, checkout)
			writeTree(t, checkout, "planted\n", "notes.txt", ".lfsconfig")
			victim := base
			if harm == "tree forged" {
				victim = runCheckoutGit(t, checkout, "rev-parse", base+"^{tree}")
				if err := os.Chmod(looseObjectPath(checkout, victim), 0o644); err != nil {
					t.Fatal(err)
				}
				other := runCheckoutGit(t, checkout, "rev-parse", base+":notes.txt")
				data, err := os.ReadFile(looseObjectPath(checkout, other))
				if err != nil {
					t.Fatal(err)
				}
				if err = os.WriteFile(looseObjectPath(checkout, victim), data, 0o644); err != nil {
					t.Fatal(err)
				}
			} else if err := os.Remove(looseObjectPath(checkout, victim)); err != nil {
				t.Fatal(err)
			}

			reset, err := ResetCarriedGit(checkout, base, freshOf(t), resetGitIn(checkout))
			if err != nil {
				t.Fatal(err)
			}
			aside := asideOf(t, checkout)
			want := []string{
				(moved{Kind: movedSettings, Path: ".claude/settings.json", To: aside + "/1"}).sentence(),
				(moved{Kind: movedSettings, Path: ".mcp.json", To: aside + "/2"}).sentence(),
				settingsKept,
				baseUnread,
				LFSConfigChanged,
			}
			if !slices.Equal(reset.Notes, want) {
				t.Errorf("notes %q, want %q", reset.Notes, want)
			}
			if _, statErr := os.Lstat(filepath.Join(checkout, "notes.txt")); statErr != nil {
				t.Errorf("notes.txt was moved: %v", statErr)
			}
		})
	}
}

// A file base holds whose exec bit changed and a settings symlink base
// holds that now points elsewhere are changed, the link moved; a gitlink
// whose folder is empty is neither walked nor named.
func TestResetComparesModesLinksAndGitlinks(t *testing.T) {
	checkout := committedCheckout(t)
	writeTree(t, checkout, "committed\n", "run.sh", "a.json", "b.json")
	if err := os.MkdirAll(filepath.Join(checkout, ".claude"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("../a.json", filepath.Join(checkout, ".claude", "settings.json")); err != nil {
		t.Fatal(err)
	}
	runCheckoutGit(t, checkout, "add", "--all")
	runCheckoutGit(t, checkout, "update-index", "--add", "--cacheinfo", "160000,"+headOf(t, checkout)+",lib")
	runCheckoutGit(t, checkout, "-c", "user.name=Made Up", "-c", "user.email=made-up@example.invalid", "commit", "--quiet", "-m", "base")
	base := headOf(t, checkout)
	if err := os.Mkdir(filepath.Join(checkout, "lib"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(filepath.Join(checkout, "run.sh"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(checkout, ".claude", "settings.json")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("../b.json", filepath.Join(checkout, ".claude", "settings.json")); err != nil {
		t.Fatal(err)
	}

	reset, err := ResetCarriedGit(checkout, base, freshOf(t), resetGitIn(checkout))
	if err != nil {
		t.Fatal(err)
	}
	want := []string{
		(moved{Kind: movedSettings, Path: ".claude/settings.json", To: asideOf(t, checkout) + "/1"}).sentence(),
		settingsKept,
		"Changed or deleted since the base commit and not moved: 'run.sh'.",
		changedNotChecked,
	}
	if !slices.Equal(reset.Notes, want) {
		t.Errorf("notes %q, want %q", reset.Notes, want)
	}
}

// A base commit whose tree holds more entries than a reset reads counts as
// one it cannot read whole: every agent settings file is moved.
func TestResetCountsATooLargeBaseAsUnread(t *testing.T) {
	defer func(was int) { maxResetEntries = was }(maxResetEntries)
	checkout := committedCheckout(t)
	var many []string
	for i := range 30 {
		many = append(many, "gone/"+strconv.Itoa(i))
	}
	writeTree(t, checkout, "committed\n", append(many, ".mcp.json")...)
	base := commitAll(t, checkout)
	if err := os.RemoveAll(filepath.Join(checkout, "gone")); err != nil {
		t.Fatal(err)
	}
	maxResetEntries = 20

	reset, err := ResetCarriedGit(checkout, base, freshOf(t), resetGitIn(checkout))
	if err != nil {
		t.Fatal(err)
	}
	want := []string{(moved{Kind: movedSettings, Path: ".mcp.json", To: asideOf(t, checkout) + "/1"}).sentence(), settingsKept, baseUnread}
	if !slices.Equal(reset.Notes, want) {
		t.Errorf("notes %q, want %q", reset.Notes, want)
	}
}

// A restore line reads a path starting with - as a path: each one runs
// with sh and puts the file, folder or repository back where it was.
func TestRestoreLinesReadADashPathAsAPath(t *testing.T) {
	checkout := committedCheckout(t)
	base := commitAll(t, checkout)
	var many []string
	for i := range maxSettingsInDir + 1 {
		many = append(many, "-tbig/.claude/skills/s-"+strconv.Itoa(i)+"/SKILL.md")
	}
	writeTree(t, checkout, "planted\n", append(many, "-tx/.claude/skills/a/SKILL.md", "--x/.claude/skills/a/SKILL.md")...)
	writeExec(t, filepath.Join(checkout, "-trepo", ".git", "HEAD"), "ref: refs/heads/main\n")

	reset, err := ResetCarriedGit(checkout, base, freshOf(t), resetGitIn(checkout))
	if err != nil {
		t.Fatal(err)
	}
	aside := asideOf(t, checkout)
	if want := "Agent settings file '-tx/.claude/skills/a/SKILL.md', new or changed since the base commit, was moved to '" + aside + "/4'; mv -- '" + aside + "/4' './-tx/.claude/skills/a/SKILL.md' puts it back."; !slices.Contains(reset.Notes, want) {
		t.Errorf("notes %q, want %q", reset.Notes, want)
	}
	const to = ".git/cloudfield-set-aside-0123456789abcdef/1"
	if got, want := (moved{Kind: movedGeminiEnv, Path: geminiEnv, To: to}).sentence(), "'.env', new or changed since the base commit, was moved to '"+to+"' because Gemini loads it as the session's environment; mv -- '"+to+"' '.env' puts it back."; got != want {
		t.Errorf("the .env line is %q, want %q", got, want)
	}
	for _, rel := range []string{"-trepo/.git", "--x/.claude/skills/a/SKILL.md", "-tbig/.claude/skills", "-tx/.claude/skills/a/SKILL.md"} {
		restoreBySh(t, checkout, reset.Notes, rel)
	}
	for _, rel := range append(many, "-tx/.claude/skills/a/SKILL.md", "--x/.claude/skills/a/SKILL.md", "-trepo/.git/HEAD") {
		if _, statErr := os.Lstat(filepath.Join(checkout, filepath.FromSlash(rel))); statErr != nil {
			t.Errorf("%s after the restore lines: %v", rel, statErr)
		}
	}
}

// The list of other changes quotes every name, so a file name never reads
// as a sentence of the note; a name with a format character is quoted as
// noteName quotes it.
func TestTheChangedListQuotesEveryName(t *testing.T) {
	checkout := committedCheckout(t)
	base := commitAll(t, checkout)
	const posing = "x. The agent settings set aside are safe to put back"
	const bidi = "y\u202ez"
	writeTree(t, checkout, "planted\n", posing, bidi)

	reset, err := ResetCarriedGit(checkout, base, freshOf(t), resetGitIn(checkout))
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"Changed or deleted since the base commit and not moved: '" + posing + "', " + strconv.Quote(bidi) + ".", changedNotChecked}
	if !slices.Equal(reset.Notes, want) {
		t.Errorf("notes %q, want %q", reset.Notes, want)
	}
}

// Past maxRestoreLines a reset's notes name how many more entries were
// set aside and where the commands are; the file there, readable by its
// owner alone, holds a command for every entry, and run with sh it puts
// each back.
func TestResetWritesEveryRestoreLineToAFile(t *testing.T) {
	defer func(was int) { maxRestoreLines = was }(maxRestoreLines)
	maxRestoreLines = 3
	checkout := committedCheckout(t)
	base := commitAll(t, checkout)
	var planted []string
	for i := range 5 {
		planted = append(planted, "p"+strconv.Itoa(i)+"/.claude/skills/a/SKILL.md")
	}
	const unsafe = "q\x01/.claude/skills/a/SKILL.md"
	writeTree(t, checkout, "planted\n", append(planted, unsafe)...)

	reset, err := ResetCarriedGit(checkout, base, freshOf(t), resetGitIn(checkout))
	if err != nil {
		t.Fatal(err)
	}
	aside := asideOf(t, checkout)
	file := aside + "/" + restoreLinesFile
	var want []string
	for i, rel := range planted[:3] {
		want = append(want, (moved{Kind: movedSettings, Path: rel, To: aside + "/" + strconv.Itoa(i+1)}).sentence())
	}
	want = append(want, "3 more entries were moved aside; the command that puts each back is in '"+file+"'.", settingsKept, changedNotChecked)
	if !slices.Equal(reset.Notes, want) {
		t.Errorf("notes %q, want %q", reset.Notes, want)
	}
	info, err := os.Stat(filepath.Join(checkout, file))
	if err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("%s: %v, %v; want it readable by its owner alone", file, info, err)
	}
	data, err := os.ReadFile(filepath.Join(checkout, file))
	if err != nil {
		t.Fatal(err)
	}
	if lines := strings.Split(strings.TrimSuffix(string(data), "\n"), "\n"); len(lines) != 7 || !strings.Contains(lines[6], strconv.Quote(unsafe)+" cannot go in a command line") {
		t.Errorf("%s holds %q; want a header, five commands and a comment for the unsafe name", file, data)
	}
	cmd := exec.Command("sh", file)
	cmd.Dir = checkout
	if out, runErr := cmd.CombinedOutput(); runErr != nil {
		t.Fatalf("sh %s: %v\n%s", file, runErr, out)
	}
	for _, rel := range planted {
		if got, readErr := os.ReadFile(filepath.Join(checkout, filepath.FromSlash(rel))); readErr != nil || string(got) != "planted\n" {
			t.Errorf("%s after the file ran: %q, %v", rel, got, readErr)
		}
	}
}

// The folder of a submodule the base commit holds is set aside with what
// it holds, agent settings included, when the checkout's index no longer
// lists it.
func TestResetSetsAsideTheBaseCommitsSubmodules(t *testing.T) {
	for _, c := range []struct{ gitlink, planted string }{
		{".claude", ".claude/settings.json"},
		{"lib/x", "lib/x/.claude/skills/s/SKILL.md"},
	} {
		t.Run(c.gitlink, func(t *testing.T) {
			checkout := committedCheckout(t)
			runCheckoutGit(t, checkout, "update-index", "--add", "--cacheinfo", "160000,"+headOf(t, checkout)+","+c.gitlink)
			runCheckoutGit(t, checkout, "-c", "user.name=Made Up", "-c", "user.email=made-up@example.invalid", "commit", "--quiet", "-m", "base")
			base := headOf(t, checkout)
			writeTree(t, checkout, "planted\n", c.planted)
			runCheckoutGit(t, checkout, "rm", "--cached", "--quiet", c.gitlink)

			reset, err := ResetCarriedGit(checkout, base, freshOf(t), resetGitIn(checkout))
			if err != nil {
				t.Fatal(err)
			}
			if _, err = os.Lstat(filepath.Join(checkout, filepath.FromSlash(c.planted))); !os.IsNotExist(err) {
				t.Errorf("%s stays in the work tree: %v", c.planted, err)
			}
			sentence := (moved{Kind: movedSubmodule, Path: c.gitlink, To: asideOf(t, checkout) + "/1"}).sentence()
			if !slices.Contains(reset.Notes, sentence) {
				t.Errorf("notes %q, want %q", reset.Notes, sentence)
			}
		})
	}
}

// A folder where the base commit holds a submodule is walked: its files
// count as added.
func TestTheComparisonWalksAFolderAtABaseSubmodule(t *testing.T) {
	dir := t.TempDir()
	writeTree(t, dir, "planted\n", "lib/x/.claude/settings.json")
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = root.Close() }()
	tree := &baseTree{format: "sha1", files: map[string]baseFile{"lib/x": {"160000", strings.Repeat("1", 40)}}, dirs: map[string]bool{"lib": true}}

	c, err := (&resetRun{root: root}).compareWorkTree(tree)
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"lib/x/.claude/settings.json"}; !slices.Equal(c.added, want) || len(c.changed)+len(c.deleted) != 0 {
		t.Errorf("changes %+v, want added %q", c, want)
	}
}

// A base commit whose commit and trees hold more bytes than a reset reads
// counts as one it cannot read whole.
func TestResetCountsABaseOfTooManyBytesAsUnread(t *testing.T) {
	defer func(was int) { maxBaseBytes = was }(maxBaseBytes)
	for _, over := range []bool{false, true} {
		t.Run("over "+strconv.FormatBool(over), func(t *testing.T) {
			checkout := committedCheckout(t)
			writeTree(t, checkout, "committed\n", ".claude/settings.json")
			base := commitAll(t, checkout)
			total := 0
			for _, rev := range []string{base, base + "^{tree}", base + ":.claude"} {
				size, err := strconv.Atoi(runCheckoutGit(t, checkout, "cat-file", "-s", rev))
				if err != nil {
					t.Fatal(err)
				}
				total += size
			}
			maxBaseBytes = total
			if over {
				maxBaseBytes--
			}

			reset, err := ResetCarriedGit(checkout, base, freshOf(t), resetGitIn(checkout))
			if err != nil {
				t.Fatal(err)
			}
			if slices.Contains(reset.Notes, baseUnread) != over {
				t.Errorf("notes %q with %d of %d bytes read", reset.Notes, maxBaseBytes, total)
			}
		})
	}
}

// An object counts only at the size git cat-file --batch-check gave.
func TestReadObjectsTakesOnlyTheCheckedSize(t *testing.T) {
	const data = "made-up blob\n"
	id := objectID("sha1", "blob", data)
	git := func(_ bool, _ []byte, args ...string) (string, error) {
		if slices.Contains(args, "--batch-check") {
			return id + " blob 1\n", nil
		}
		return id + " blob " + strconv.Itoa(len(data)) + "\n" + data + "\n", nil
	}
	budget := maxBaseBytes
	if _, err := readObjects([]string{id}, "sha1", git, &budget); err == nil {
		t.Error("an object of another size than checked was read")
	}
}

// A file larger than a reset hashes counts as changed: an agent settings
// file is moved and any other file named.
func TestResetCountsAFileOverTheHashBoundAsChanged(t *testing.T) {
	defer func(was int64) { maxHashBytes = was }(maxHashBytes)
	for _, over := range []bool{false, true} {
		t.Run("over "+strconv.FormatBool(over), func(t *testing.T) {
			checkout := committedCheckout(t)
			writeTree(t, checkout, "committed\n", ".mcp.json", "data.bin")
			base := commitAll(t, checkout)
			maxHashBytes = int64(len("committed\n"))
			if over {
				maxHashBytes--
			}

			reset, err := ResetCarriedGit(checkout, base, freshOf(t), resetGitIn(checkout))
			if err != nil {
				t.Fatal(err)
			}
			var want []string
			if over {
				want = []string{
					(moved{Kind: movedSettings, Path: ".mcp.json", To: asideOf(t, checkout) + "/1"}).sentence(),
					settingsKept,
					"Changed or deleted since the base commit and not moved: 'data.bin'.",
					changedNotChecked,
				}
			}
			if !slices.Equal(reset.Notes, want) {
				t.Errorf("notes %q, want %q", reset.Notes, want)
			}
		})
	}
}

// A tree entry's mode is read as git reads it.
func TestTreeModeReadsAModeAsGitDoes(t *testing.T) {
	for mode, want := range map[string]string{
		"100644": "100644", "100664": "100644", "100775": "100755", "100755": "100755",
		"40000": "40000", "040000": "40000", "120000": "120000", "160000": "160000", "0": "160000",
		"": "", "1x0644": "", "100648": "", "-100644": "", "+100644": "", "777777777777": "",
	} {
		if got, ok := treeMode(mode); got != want || ok != (want != "") {
			t.Errorf("treeMode(%q) = %q, %v; want %q", mode, got, ok, want)
		}
	}
}

// A base tree whose entries carry modes git writes no more, such as
// 100664 and 040000, is read whole.
func TestResetReadsABaseWithOldModes(t *testing.T) {
	checkout := committedCheckout(t)
	writeTree(t, checkout, "committed\n", ".mcp.json", "lib/a")
	commitAll(t, checkout)
	raw := func(rev string) string {
		id, err := hex.DecodeString(runCheckoutGit(t, checkout, "rev-parse", rev))
		if err != nil {
			t.Fatal(err)
		}
		return string(id)
	}
	tree := "100664 .mcp.json\x00" + raw("HEAD:.mcp.json") + "100644 README\x00" + raw("HEAD:README") + "040000 lib\x00" + raw("HEAD:lib")
	cmd := exec.Command("git", "-C", checkout, "hash-object", "-w", "-t", "tree", "--literally", "--stdin")
	cmd.Stdin = strings.NewReader(tree)
	out, err := cmd.Output()
	if err != nil {
		t.Fatal(err)
	}
	base := runCheckoutGit(t, checkout, "-c", "user.name=Made Up", "-c", "user.email=made-up@example.invalid", "commit-tree", "-m", "base", strings.TrimSpace(string(out)))

	reset, err := ResetCarriedGit(checkout, base, freshOf(t), resetGitIn(checkout))
	if err != nil {
		t.Fatal(err)
	}
	if len(reset.Notes) != 0 {
		t.Errorf("notes %q, want none", reset.Notes)
	}
}

// A symlink where the base commit holds a submodule at a settings path
// counts as changed: it is moved as the link, with its restore line.
func TestResetMovesALinkAtABaseSubmodule(t *testing.T) {
	checkout := committedCheckout(t)
	runCheckoutGit(t, checkout, "update-index", "--add", "--cacheinfo", "160000,"+headOf(t, checkout)+",.claude/skills")
	runCheckoutGit(t, checkout, "-c", "user.name=Made Up", "-c", "user.email=made-up@example.invalid", "commit", "--quiet", "-m", "base")
	base := headOf(t, checkout)
	writeTree(t, checkout, "planted\n", ".git/x/skills/s/SKILL.md")
	if err := os.MkdirAll(filepath.Join(checkout, ".claude"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("../.git/x/skills", filepath.Join(checkout, ".claude", "skills")); err != nil {
		t.Fatal(err)
	}

	reset, err := ResetCarriedGit(checkout, base, freshOf(t), resetGitIn(checkout))
	if err != nil {
		t.Fatal(err)
	}
	if _, err = os.Lstat(filepath.Join(checkout, ".claude", "skills")); !os.IsNotExist(err) {
		t.Errorf(".claude/skills stays in the work tree: %v", err)
	}
	m := moved{Kind: movedSettings, Path: ".claude/skills", To: asideOf(t, checkout) + "/1"}
	if !slices.Contains(reset.Notes, m.sentence()) || !strings.Contains(m.sentence(), "mv -- ") {
		t.Errorf("notes %q, want %q", reset.Notes, m.sentence())
	}
}

// A git call of a reset that blocks, here on a FIFO the carried session
// left in .git, ends after resetGitTimeout: at a loose object of the base
// tree the base counts as unread, and as the index it fails the reset
// with an error saying so.
func TestResetEndsAGitCallThatBlocks(t *testing.T) {
	defer func(was time.Duration) { resetGitTimeout = was }(resetGitTimeout)
	resetGitTimeout = time.Second
	for _, at := range []string{"loose object", "index"} {
		t.Run(at, func(t *testing.T) {
			checkout := committedCheckout(t)
			writeTree(t, checkout, "committed\n", ".mcp.json")
			base := commitAll(t, checkout)
			fifo := filepath.Join(checkout, ".git", "index")
			if at == "loose object" {
				fifo = looseObjectPath(checkout, runCheckoutGit(t, checkout, "rev-parse", base+"^{tree}"))
			}
			if err := os.Remove(fifo); err != nil {
				t.Fatal(err)
			}
			if out, err := exec.Command("mkfifo", fifo).CombinedOutput(); err != nil {
				t.Fatalf("mkfifo: %v: %s", err, out)
			}

			var reset guest.Reset
			var err error
			doneWithin(t, time.Minute, func() { reset, err = ResetCarriedGit(checkout, base, freshOf(t), resetGitIn(checkout)) })
			if at == "index" {
				if err == nil || !strings.Contains(err.Error(), "did not finish within 1s") {
					t.Errorf("reset error %v, want one saying a git call did not finish", err)
				}
				return
			}
			if err != nil || !slices.Contains(reset.Notes, baseUnread) {
				t.Errorf("reset notes %q, %v; want the base counted as unread", reset.Notes, err)
			}
		})
	}
}
