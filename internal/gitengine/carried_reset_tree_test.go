package gitengine

import (
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"unicode"
)

// committedCheckout is a repository with one commit of README.
func committedCheckout(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	runCheckoutGit(t, dir, "init", "--quiet", "--initial-branch=main")
	if err := os.WriteFile(filepath.Join(dir, "README"), []byte("hello\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runCheckoutGit(t, dir, "add", "README")
	runCheckoutGit(t, dir, "-c", "user.name=Made Up", "-c", "user.email=made-up@example.invalid", "commit", "--quiet", "-m", "first")
	return dir
}

// gitFails runs git in dir and reports whether it failed.
func gitFails(dir string, args ...string) bool {
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=/dev/null")
	return cmd.Run() != nil
}

func markerScript(t *testing.T, marks, name string) string {
	t.Helper()
	script := filepath.Join(t.TempDir(), name)
	writeExec(t, script, "#!/bin/sh\ntouch "+filepath.Join(marks, name)+"\n")
	return script
}

// After a reset, no git directory in the work tree holds settings a
// confined sandbox wrote: a nested repository behind a gitlink, a bare
// repository, a directory naming another repository as its commondir and
// a .git file are gone from the work tree, so git status and git run
// inside the tree read none of their settings.
func TestResetCarriedGitLeavesNoNestedGitDirectory(t *testing.T) {
	checkout := committedCheckout(t)
	marks := t.TempDir()
	nested := filepath.Join(checkout, "vendor", "x")
	runCheckoutGit(t, checkout, "init", "--quiet", nested)
	if err := os.WriteFile(filepath.Join(nested, "f"), []byte("x\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runCheckoutGit(t, nested, "add", "f")
	runCheckoutGit(t, nested, "-c", "user.name=Made Up", "-c", "user.email=made-up@example.invalid", "commit", "--quiet", "-m", "x")
	runCheckoutGit(t, nested, "config", "core.fsmonitor", markerScript(t, marks, "nested-fsmonitor"))
	runCheckoutGit(t, checkout, "update-index", "--add", "--cacheinfo", "160000,"+runCheckoutGit(t, nested, "rev-parse", "HEAD")+",vendor/x")
	bare := filepath.Join(checkout, "tools", "x")
	runCheckoutGit(t, checkout, "init", "--quiet", "--bare", bare)
	runCheckoutGit(t, bare, "config", "alias.st", "!"+markerScript(t, marks, "bare-alias"))
	writeExec(t, filepath.Join(checkout, "docs", ".git"), "gitdir: /made-up/elsewhere\n")
	linked := filepath.Join(checkout, "wt")
	writeExec(t, filepath.Join(linked, "HEAD"), "ref: refs/heads/main\n")
	writeExec(t, filepath.Join(linked, "commondir"), "../.git/"+setAsidePrefix+"1/2\n")
	writeExec(t, filepath.Join(linked, "src", "f"), "x\n")

	reset, err := ResetCarriedGit(checkout, "", freshOf(t), resetGitIn(checkout))
	if err != nil {
		t.Fatal(err)
	}
	runCheckoutGit(t, checkout, "status", "--porcelain")
	for _, dir := range []string{"tools", "vendor/x", "docs", "wt/src", ".git/" + setAsidePrefix + "1"} {
		if _, statErr := os.Stat(filepath.Join(checkout, dir)); statErr == nil {
			gitFails(filepath.Join(checkout, dir), "st")
		}
	}
	if ran, _ := os.ReadDir(marks); len(ran) > 0 {
		t.Errorf("git ran %v", ran)
	}
	for _, rel := range []string{"vendor/x/.git", "tools/x", "docs/.git", "wt"} {
		if _, statErr := os.Lstat(filepath.Join(checkout, rel)); statErr == nil {
			t.Errorf("%s is still in the work tree", rel)
		}
	}
	if !slices.Contains(reset.Removed, "docs/.git") {
		t.Errorf("the reset names %v, want docs/.git among them", reset.Removed)
	}
	notes := strings.Join(reset.Notes, "\n")
	for _, want := range []string{
		"wt was moved to .git/cloudfield-set-aside-1/1; mv .git/cloudfield-set-aside-1/1 wt puts it back.",
		"tools/x was moved to .git/cloudfield-set-aside-1/2; mv .git/cloudfield-set-aside-1/2 tools/x puts it back.",
		"vendor/x/.git was moved to .git/cloudfield-set-aside-1/3; mv .git/cloudfield-set-aside-1/3 vendor/x/.git puts it back.",
	} {
		if !strings.Contains(notes, want) {
			t.Errorf("notes %q, want %q", notes, want)
		}
	}
	if _, statErr := os.Stat(filepath.Join(checkout, ".git", "cloudfield-set-aside-1", "2", "config")); statErr != nil {
		t.Errorf("the bare repository is not where the note says: %v", statErr)
	}
}

// A submodule still works after a reset: its folder, with any work in it,
// is set aside with a note saying so, git status succeeds, and git
// submodule update --init checks it out again.
func TestResetCarriedGitSubmoduleChecksOutAgain(t *testing.T) {
	sub := committedCheckout(t)
	checkout := committedCheckout(t)
	runCheckoutGit(t, checkout, "-c", "protocol.file.allow=always", "submodule", "add", "--quiet", sub, "lib")
	runCheckoutGit(t, checkout, "-c", "user.name=Made Up", "-c", "user.email=made-up@example.invalid", "commit", "--quiet", "-m", "lib")
	if err := os.WriteFile(filepath.Join(checkout, "lib", "README"), []byte("local work\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	reset, err := ResetCarriedGit(checkout, "", freshOf(t), resetGitIn(checkout))
	if err != nil {
		t.Fatal(err)
	}
	runCheckoutGit(t, checkout, "status", "--porcelain")
	const want = "Submodule lib was moved to .git/cloudfield-set-aside-1/1 with any uncommitted work in it; git submodule update --init lib checks it out again."
	if !slices.Contains(reset.Notes, want) {
		t.Errorf("notes %q, want %q", reset.Notes, want)
	}
	if work, err := os.ReadFile(filepath.Join(checkout, ".git", "cloudfield-set-aside-1", "1", "README")); err != nil || string(work) != "local work\n" {
		t.Errorf("the set-aside folder holds %q, %v; want the local work", work, err)
	}
	runCheckoutGit(t, checkout, "-c", "protocol.file.allow=always", "submodule", "--quiet", "update", "--init", "lib")
	if got, err := os.ReadFile(filepath.Join(checkout, "lib", "README")); err != nil || string(got) != "hello\n" {
		t.Errorf("lib/README after update --init = %q, %v; want the submodule's commit", got, err)
	}
}

// No operation git resumes survives a reset: a rebase's todo, a merge, a
// bisect, recorded resolutions, legacy remotes, grafts, a shallow file,
// replace refs and the index marks that hide changes are all gone.
func TestResetCarriedGitRemovesResumableState(t *testing.T) {
	checkout := committedCheckout(t)
	marks := t.TempDir()
	gitDir := filepath.Join(checkout, ".git")
	head := runCheckoutGit(t, checkout, "rev-parse", "HEAD")
	writeExec(t, filepath.Join(gitDir, "rebase-merge", "git-rebase-todo"), "exec "+markerScript(t, marks, "rebase-exec")+"\n")
	writeExec(t, filepath.Join(gitDir, "rebase-merge", "head-name"), "refs/heads/main\n")
	writeExec(t, filepath.Join(gitDir, "rebase-merge", "onto"), head+"\n")
	writeExec(t, filepath.Join(gitDir, "rebase-merge", "orig-head"), head+"\n")
	writeExec(t, filepath.Join(gitDir, "rebase-merge", "interactive"), "")
	for _, rel := range []string{"MERGE_HEAD", "CHERRY_PICK_HEAD", "REVERT_HEAD", "AUTO_MERGE", "BISECT_START", "BISECT_LOG", "shallow"} {
		writeExec(t, filepath.Join(gitDir, rel), head+"\n")
	}
	writeExec(t, filepath.Join(gitDir, "MERGE_MSG"), "planted\n")
	writeExec(t, filepath.Join(gitDir, "rr-cache", "x", "postimage"), "planted\n")
	writeExec(t, filepath.Join(gitDir, "remotes", "planted"), "URL: /made-up/elsewhere\n")
	writeExec(t, filepath.Join(gitDir, "branches", "planted"), "/made-up/elsewhere\n")
	runCheckoutGit(t, checkout, "replace", head, runCheckoutGit(t, checkout, "commit-tree", "-m", "planted", head+"^{tree}"))
	runCheckoutGit(t, checkout, "update-index", "--assume-unchanged", "README")
	writeExec(t, filepath.Join(gitDir, "info", "grafts"), head+"\n")

	reset, err := ResetCarriedGit(checkout, "", freshOf(t), resetGitIn(checkout))
	if err != nil {
		t.Fatal(err)
	}
	for _, rel := range []string{"rebase-merge", "MERGE_HEAD", "MERGE_MSG", "CHERRY_PICK_HEAD", "REVERT_HEAD", "AUTO_MERGE", "BISECT_START", "BISECT_LOG", "rr-cache", "remotes", "branches", "info/grafts", "shallow"} {
		if _, statErr := os.Lstat(filepath.Join(gitDir, rel)); statErr == nil {
			t.Errorf(".git/%s is still there", rel)
		}
		if !slices.Contains(reset.Removed, ".git/"+rel) {
			t.Errorf("the reset names %v, want .git/%s among them", reset.Removed, rel)
		}
	}
	if !gitFails(checkout, "rebase", "--continue") {
		t.Error("git rebase --continue found a rebase to resume")
	}
	if ran, _ := os.ReadDir(marks); len(ran) > 0 {
		t.Errorf("git ran %v", ran)
	}
	if refs := runCheckoutGit(t, checkout, "replace", "--list"); refs != "" {
		t.Errorf("replace refs left: %s", refs)
	}
	if tags := runCheckoutGit(t, checkout, "ls-files", "-v"); tags != "H README" {
		t.Errorf("index marks %q, want README unmarked", tags)
	}
	for _, want := range []string{"refs/replace/" + head, "index mark on README"} {
		if !slices.Contains(reset.Removed, want) {
			t.Errorf("the reset names %v, want %s among them", reset.Removed, want)
		}
	}
}

// A reset that fails part way leaves the configuration as it was, and the
// next attempt names what the first one removed.
func TestResetCarriedGitRetryNamesTheFirstAttempt(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root removes through the read-only mode this test sets")
	}
	checkout := committedCheckout(t)
	gitDir := filepath.Join(checkout, ".git")
	runCheckoutGit(t, checkout, "config", "core.fsmonitor", "/made-up/monitor")
	writeExec(t, filepath.Join(gitDir, "hooks", "pre-commit"), "#!/bin/sh\n")
	stuck := filepath.Join(gitDir, "rebase-merge")
	if err := os.MkdirAll(filepath.Join(stuck, "sub"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(stuck, 0o555); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(stuck, 0o755) })
	before, err := os.ReadFile(filepath.Join(gitDir, "config"))
	if err != nil {
		t.Fatal(err)
	}

	if _, err = ResetCarriedGit(checkout, "", freshOf(t), resetGitIn(checkout)); err == nil {
		t.Fatal("the reset removed a folder it has no right to")
	}
	if after, _ := os.ReadFile(filepath.Join(gitDir, "config")); string(after) != string(before) {
		t.Errorf("a failed reset changed the configuration to %q", after)
	}
	if _, statErr := os.Lstat(filepath.Join(gitDir, "hooks", "pre-commit")); statErr == nil {
		t.Fatal("the first attempt did not get as far as the hooks")
	}
	if err = os.Chmod(stuck, 0o755); err != nil {
		t.Fatal(err)
	}
	reset, err := ResetCarriedGit(checkout, "", freshOf(t), resetGitIn(checkout))
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"core.fsmonitor", ".git/hooks/pre-commit", ".git/rebase-merge"} {
		if !slices.Contains(reset.Removed, want) {
			t.Errorf("the retry names %v, want %s among them", reset.Removed, want)
		}
	}
	if _, statErr := os.Lstat(filepath.Join(gitDir, resetPlanFile)); statErr == nil {
		t.Error("the plan outlived the reset")
	}
}

// A plan a reset finds only adds names, quoted and cut, at most
// maxPlanNames; it removes nothing. One that cannot be read is dropped
// with a fixed note.
func TestResetCarriedGitPlanOnlyAddsNames(t *testing.T) {
	checkout := committedCheckout(t)
	plan := filepath.Join(checkout, ".git", resetPlanFile)
	names := []string{"README", "evil\nname\x1b[31m", strings.Repeat("long", 100)}
	for i := range 10_000 {
		names = append(names, "name-"+strconv.Itoa(i))
	}
	data := `{"removed":["` + strings.Join(names, `","`) + `"],"notes":["note\n\u001b[2J` + strings.Repeat("long", 100) + `"]}`
	data = strings.ReplaceAll(strings.ReplaceAll(data, "\n", `\n`), "\x1b", `\u001b`)
	writeExec(t, plan, data)
	reset, err := ResetCarriedGit(checkout, "", freshOf(t), resetGitIn(checkout))
	if err != nil {
		t.Fatal(err)
	}
	if _, statErr := os.Stat(filepath.Join(checkout, "README")); statErr != nil {
		t.Errorf("a planted plan removed README: %v", statErr)
	}
	fromPlan := 0
	for _, name := range reset.Removed {
		if strings.HasPrefix(name, "name-") {
			fromPlan++
		}
	}
	if fromPlan > maxPlanNames || !slices.Contains(reset.Removed, strconv.Quote("evil\nname\x1b[31m")) {
		t.Errorf("the reset names %d of the plan's, want at most %d with the control characters quoted: %q", fromPlan, maxPlanNames, reset.Removed[:5])
	}
	for _, name := range slices.Concat(reset.Removed, reset.Notes) {
		if len(name) > maxNoteName || strings.IndexFunc(name, unicode.IsControl) >= 0 {
			t.Errorf("the reset names %q", name)
		}
	}
	if len(reset.Notes) != 1 {
		t.Errorf("the reset notes %q, want the plan's one note", reset.Notes)
	}

	for _, planted := range []func(){
		func() { writeExec(t, plan, "{not json") },
		func() {
			writeExec(t, filepath.Join(checkout, ".git", "linked-plan"), `{"removed":["linked-name"]}`)
			if linkErr := os.Symlink("linked-plan", plan); linkErr != nil {
				t.Fatal(linkErr)
			}
		},
	} {
		planted()
		reset, err = ResetCarriedGit(checkout, "", freshOf(t), resetGitIn(checkout))
		if err != nil || !slices.Contains(reset.Notes, planUnread) || slices.Contains(reset.Removed, "linked-name") {
			t.Errorf("reset over an unreadable plan = %+v, %v; want the fixed note", reset, err)
		}
	}
}

// A reset sets aside into a folder nothing held before it, never into one
// it finds, symlink or not.
func TestResetCarriedGitSetAsideIsAlwaysNew(t *testing.T) {
	checkout := committedCheckout(t)
	outside := t.TempDir()
	if err := os.Symlink(outside, filepath.Join(checkout, ".git", setAsidePrefix+"1")); err != nil {
		t.Fatal(err)
	}
	writeExec(t, filepath.Join(checkout, "vendor", ".git", "HEAD"), "ref: refs/heads/main\n")
	reset, err := ResetCarriedGit(checkout, "", freshOf(t), resetGitIn(checkout))
	if err != nil {
		t.Fatal(err)
	}
	if left, _ := os.ReadDir(outside); len(left) > 0 {
		t.Errorf("the reset wrote through the planted link: %v", left)
	}
	if _, statErr := os.Stat(filepath.Join(checkout, ".git", setAsidePrefix+"2", "1", "HEAD")); statErr != nil {
		t.Errorf("vendor/.git is not in a new folder: %v, notes %q", statErr, reset.Notes)
	}
}

// Hook names go into the reset's names quoted when they hold control
// characters and cut to maxNoteName bytes; the old configuration never
// leaves .git on its way to git.
func TestResetCarriedGitNamesHooksSafely(t *testing.T) {
	checkout := committedCheckout(t)
	hooks := filepath.Join(checkout, ".git", "hooks")
	writeExec(t, filepath.Join(hooks, "evil\nname"), "#!/bin/sh\n")
	writeExec(t, filepath.Join(hooks, strings.Repeat("h", 200)), "#!/bin/sh\n")
	runCheckoutGit(t, checkout, "config", "credential.helper", "!/made-up/helper")
	fresh := freshOf(t)
	tmp := t.TempDir()
	t.Setenv("TMPDIR", tmp)
	reset, err := ResetCarriedGit(checkout, "", fresh, resetGitIn(checkout))
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(reset.Removed, strconv.Quote(".git/hooks/evil\nname")) {
		t.Errorf("the reset names %q, want the hook's name quoted", reset.Removed)
	}
	for _, name := range reset.Removed {
		if len(name) > maxNoteName {
			t.Errorf("the reset names %d bytes: %q", len(name), name)
		}
	}
	if left, _ := os.ReadDir(tmp); len(left) > 0 {
		t.Errorf("the reset wrote %v to the temporary directory", left)
	}
}
