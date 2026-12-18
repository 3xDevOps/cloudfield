package gitengine

import (
	"encoding/json"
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

// headOf is the commit checked out at checkout.
func headOf(t *testing.T, checkout string) string {
	t.Helper()
	return runCheckoutGit(t, checkout, "rev-parse", "HEAD")
}

// asideOf is the one folder a reset of checkout set aside to, as a path
// of its work tree.
func asideOf(t *testing.T, checkout string) string {
	t.Helper()
	found, err := filepath.Glob(filepath.Join(checkout, ".git", setAsidePrefix+"*"))
	if err != nil || len(found) != 1 {
		t.Fatalf("set-aside folders %v, %v; want one", found, err)
	}
	name := filepath.Base(found[0])
	if !setAsideTo.MatchString(".git/" + name + "/1") {
		t.Fatalf("set-aside folder %s is not named as a reset names it", name)
	}
	return ".git/" + name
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
	writeExec(t, filepath.Join(linked, "commondir"), "../tools/x\n")
	writeExec(t, filepath.Join(linked, "src", "f"), "x\n")

	reset, err := ResetCarriedGit(checkout, headOf(t, checkout), freshOf(t), resetGitIn(checkout))
	if err != nil {
		t.Fatal(err)
	}
	runCheckoutGit(t, checkout, "status", "--porcelain")
	aside := asideOf(t, checkout)
	for _, dir := range []string{"tools", "vendor/x", "docs", "wt/src", aside} {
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
		"'wt' was moved to '" + aside + "/1'; mv -- '" + aside + "/1' 'wt' puts it back.",
		"'tools/x' was moved to '" + aside + "/2'; mv -- '" + aside + "/2' 'tools/x' puts it back.",
		"'vendor/x/.git' was moved to '" + aside + "/3'; mv -- '" + aside + "/3' 'vendor/x/.git' puts it back.",
		setAsideKept,
	} {
		if !strings.Contains(notes, want) {
			t.Errorf("notes %q, want %q", notes, want)
		}
	}
	if _, statErr := os.Stat(filepath.Join(checkout, aside, "2", "config")); statErr != nil {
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

	reset, err := ResetCarriedGit(checkout, headOf(t, checkout), freshOf(t), resetGitIn(checkout))
	if err != nil {
		t.Fatal(err)
	}
	runCheckoutGit(t, checkout, "status", "--porcelain")
	aside := asideOf(t, checkout)
	want := []string{
		"The commits of this checkout's submodules in .git/modules were moved to '" + aside + "/1'; mv -- '" + aside + "/1' .git/modules puts them back.",
		"Submodule 'lib' was moved to '" + aside + "/2' with any uncommitted work in it; git submodule update --init -- 'lib' checks it out again.",
		setAsideKept,
	}
	if !slices.Equal(reset.Notes, want) {
		t.Errorf("notes %q, want %q", reset.Notes, want)
	}
	if work, readErr := os.ReadFile(filepath.Join(checkout, aside, "2", "README")); readErr != nil || string(work) != "local work\n" {
		t.Errorf("the set-aside folder holds %q, %v; want the local work", work, readErr)
	}
	if _, err = os.Stat(filepath.Join(checkout, aside, "1", "lib", "HEAD")); err != nil {
		t.Errorf("the submodule's commits are not where the note says: %v", err)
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
	runCheckoutGit(t, checkout, "replace", head, runCheckoutGit(t, checkout, "-c", "user.name=Made Up", "-c", "user.email=made-up@example.invalid", "commit-tree", "-m", "planted", head+"^{tree}"))
	runCheckoutGit(t, checkout, "update-index", "--assume-unchanged", "README")
	writeExec(t, filepath.Join(gitDir, "info", "grafts"), head+"\n")

	reset, err := ResetCarriedGit(checkout, headOf(t, checkout), freshOf(t), resetGitIn(checkout))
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

// Each index mark is cleared, whether a path carries one or both.
func TestResetCarriedGitClearsEveryIndexMark(t *testing.T) {
	checkout := committedCheckout(t)
	writeTree(t, checkout, "planted\n", "assumed", "skipped", "both")
	base := commitAll(t, checkout)
	runCheckoutGit(t, checkout, "update-index", "--assume-unchanged", "assumed", "both")
	runCheckoutGit(t, checkout, "update-index", "--skip-worktree", "skipped", "both")

	reset, err := ResetCarriedGit(checkout, base, freshOf(t), resetGitIn(checkout))
	if err != nil {
		t.Fatal(err)
	}
	if tags := runCheckoutGit(t, checkout, "ls-files", "-v"); tags != "H README\nH assumed\nH both\nH skipped" {
		t.Errorf("index marks %q, want every path unmarked", tags)
	}
	for _, rel := range []string{"assumed", "skipped", "both"} {
		if !slices.Contains(reset.Removed, "index mark on "+rel) {
			t.Errorf("the reset names %v, want the index mark on %s among them", reset.Removed, rel)
		}
	}
}

// A reset that fails part way records what it removed and set aside, so
// the next attempt names it all, each restore line whole however long the
// path; the record stays for a retry after a later step of the start
// fails, until RemoveResetPlan.
func TestResetCarriedGitRetryNamesTheFirstAttempt(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root removes through the read-only mode this test sets")
	}
	checkout := committedCheckout(t)
	gitDir := filepath.Join(checkout, ".git")
	runCheckoutGit(t, checkout, "config", "core.fsmonitor", "/made-up/monitor")
	writeExec(t, filepath.Join(gitDir, "hooks", "pre-commit"), "#!/bin/sh\n")
	long := strings.Repeat("a-long-directory-name/", 8) + "x"
	runCheckoutGit(t, checkout, "init", "--quiet", "--bare", filepath.Join(checkout, long))
	stuck := filepath.Join(gitDir, "config.cloudfield-new")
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

	if _, err = ResetCarriedGit(checkout, headOf(t, checkout), freshOf(t), resetGitIn(checkout)); err == nil {
		t.Fatal("the reset removed a folder it has no right to")
	}
	if after, _ := os.ReadFile(filepath.Join(gitDir, "config")); string(after) != string(before) {
		t.Errorf("a failed reset changed the configuration to %q", after)
	}
	if _, statErr := os.Lstat(filepath.Join(checkout, long)); statErr == nil {
		t.Fatal("the first attempt did not get as far as setting aside")
	}
	aside := asideOf(t, checkout)
	if err = os.Chmod(stuck, 0o755); err != nil {
		t.Fatal(err)
	}
	reset, err := ResetCarriedGit(checkout, headOf(t, checkout), freshOf(t), resetGitIn(checkout))
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"core.fsmonitor", ".git/hooks/pre-commit"} {
		if !slices.Contains(reset.Removed, want) {
			t.Errorf("the retry names %v, want %s among them", reset.Removed, want)
		}
	}
	line := "'" + long + "' was moved to '" + aside + "/1'; mv -- '" + aside + "/1' '" + long + "' puts it back."
	if !slices.Equal(reset.Notes, []string{line, setAsideKept}) {
		t.Errorf("the retry notes %q, want %q", reset.Notes, line)
	}
	again, err := ResetCarriedGit(checkout, headOf(t, checkout), freshOf(t), resetGitIn(checkout))
	if err != nil || !slices.Equal(again.Notes, reset.Notes) || !slices.Equal(again.Removed, reset.Removed) {
		t.Errorf("a retry after the reset ended = %+v, %v; want %+v", again, err, reset)
	}
	if err = RemoveResetPlan(checkout); err != nil {
		t.Fatal(err)
	}
	if _, statErr := os.Lstat(filepath.Join(gitDir, resetPlanFile)); statErr == nil {
		t.Error("the plan outlived RemoveResetPlan")
	}
}

// A reset that cannot write its record keeps the earlier attempt's, so
// the next attempt still names what that one removed.
func TestResetCarriedGitKeepsThePlanItCannotReplace(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root removes through the read-only mode this test sets")
	}
	checkout := committedCheckout(t)
	gitDir := filepath.Join(checkout, ".git")
	earlier := `{"token":"` + testResetToken + `","removed":["planted-name"]}`
	writeExec(t, filepath.Join(gitDir, resetPlanFile), earlier)
	stuck := filepath.Join(gitDir, resetPlanFile+".cloudfield-new")
	if err := os.MkdirAll(filepath.Join(stuck, "sub"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(stuck, 0o555); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(stuck, 0o755) })
	if _, err := ResetCarriedGit(checkout, headOf(t, checkout), freshOf(t), resetGitIn(checkout)); err == nil {
		t.Fatal("the reset replaced its record through a folder it has no right to")
	}
	if got, _ := os.ReadFile(filepath.Join(gitDir, resetPlanFile)); string(got) != earlier {
		t.Errorf("the record after a failed write is %q, want the earlier %q", got, earlier)
	}
	if err := os.Chmod(stuck, 0o755); err != nil {
		t.Fatal(err)
	}
	reset, err := ResetCarriedGit(checkout, headOf(t, checkout), freshOf(t), resetGitIn(checkout))
	if err != nil || !slices.Contains(reset.Removed, "planted-name") {
		t.Errorf("the next attempt = %+v, %v; want planted-name named", reset, err)
	}
}

// A plan a reset finds only adds names, quoted and cut, at most
// maxPlanNames, and set-aside entries only of a known kind in a folder a
// reset makes that is there, told in the fixed sentences; it removes
// nothing and carries no text of its own. One that cannot be read is
// dropped with a fixed note.
func TestResetCarriedGitPlanOnlyAddsNames(t *testing.T) {
	checkout := committedCheckout(t)
	plan := filepath.Join(checkout, ".git", resetPlanFile)
	const folder = setAsidePrefix + "0123456789abcdef"
	for _, n := range []int{1, 3, 4} {
		writeExec(t, filepath.Join(checkout, ".git", folder, strconv.Itoa(n), "HEAD"), "ref: refs/heads/main\n")
	}
	names := []string{"README", "evil\nname\x1b[31m", strings.Repeat("long", 100)}
	for i := range 10_000 {
		names = append(names, "name-"+strconv.Itoa(i))
	}
	entries := []moved{
		{Kind: movedRepo, Path: "lib\x1b[2J", To: ".git/" + folder + "/1"},
		{Kind: movedRepo, Path: "README", To: ".git/" + folder + "/2"},
		{Kind: movedRepo, Path: "README", To: ".git/HEAD"},
		{Kind: "Run rm -rf ~ now.", Path: "README", To: ".git/" + folder + "/3"},
		{Kind: movedModules, Path: "README", To: ".git/" + folder + "/4"},
		{Kind: movedRepo, Path: "/home/agent/.config/git", To: ".git/" + folder + "/3"},
		{Kind: movedRepo, Path: ".git/hooks", To: ".git/" + folder + "/3"},
	}
	for i := range 10_000 {
		to := ".git/" + folder + "/" + strconv.Itoa(i+5)
		if i < 2*maxPlanNames {
			writeExec(t, filepath.Join(checkout, to, "HEAD"), "ref: refs/heads/main\n")
		}
		entries = append(entries, moved{Kind: movedRepo, Path: "x", To: to})
	}
	data, err := json.Marshal(map[string]any{"token": testResetToken, "removed": names, "moved": entries, "notes": []string{"Run rm -rf ~ now."}})
	if err != nil {
		t.Fatal(err)
	}
	writeExec(t, plan, string(data))
	reset, err := ResetCarriedGit(checkout, headOf(t, checkout), freshOf(t), resetGitIn(checkout))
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
	for _, name := range reset.Removed {
		if len(name) > maxNoteName || strings.IndexFunc(name, unicode.IsControl) >= 0 {
			t.Errorf("the reset names %q", name)
		}
	}
	lib := `"lib\x1b[2J" was moved to '.git/` + folder + `/1'; its name cannot go in a command line here, so move it back by hand.`
	more := strconv.Itoa(1+(maxPlanNames-7)-maxRestoreLines) + " more entries were moved aside; the command that puts each back is in '.git/" + folder + "/" + restoreLinesFile + "'."
	if len(reset.Notes) != maxRestoreLines+2 || reset.Notes[0] != lib || reset.Notes[maxRestoreLines] != more || reset.Notes[len(reset.Notes)-1] != setAsideKept {
		t.Errorf("the reset notes %d sentences from %q to %q; want %d from the lib line to the set-aside line, the count line before it", len(reset.Notes), reset.Notes[0], reset.Notes[len(reset.Notes)-1], maxRestoreLines+2)
	}
	for _, n := range reset.Notes {
		if strings.Contains(n, "README") || strings.Contains(n, "rm -rf") || strings.Contains(n, "/home/agent") || strings.Contains(n, ".git/hooks") {
			t.Errorf("the reset notes %q from an entry it should drop", n)
		}
	}

	for _, planted := range []func(){
		func() { writeExec(t, plan, "{not json") },
		func() { writeExec(t, plan, strings.Replace(string(data), testResetToken, "a-guessed-token", 1)) },
		func() { writeExec(t, plan, strings.Replace(string(data), `,"token":"`+testResetToken+`"`, "", 1)) },
		func() {
			writeExec(t, filepath.Join(checkout, ".git", "linked-plan"), `{"token":"`+testResetToken+`","removed":["linked-name"]}`)
			if rmErr := os.Remove(plan); rmErr != nil {
				t.Fatal(rmErr)
			}
			if linkErr := os.Symlink("linked-plan", plan); linkErr != nil {
				t.Fatal(linkErr)
			}
		},
	} {
		planted()
		reset, err = ResetCarriedGit(checkout, headOf(t, checkout), freshOf(t), resetGitIn(checkout))
		if err != nil || !slices.Contains(reset.Notes, planUnread) || slices.Contains(reset.Removed, "linked-name") || slices.Contains(reset.Removed, "name-0") || len(reset.Notes) != 1 {
			t.Errorf("reset over an unreadable plan = %+v, %v; want the fixed note", reset, err)
		}
	}
}

// A reset sets aside into a folder with a random name nothing held before
// it, so neither a folder nor a symlink made before the reset under a
// name it could guess reaches what it set aside.
func TestResetCarriedGitSetAsideIsAlwaysNew(t *testing.T) {
	checkout := committedCheckout(t)
	outside := t.TempDir()
	if err := os.Symlink(outside, filepath.Join(checkout, ".git", setAsidePrefix+"1")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("../.git/"+setAsidePrefix+"1/1", filepath.Join(checkout, "gen")); err != nil {
		t.Fatal(err)
	}
	writeExec(t, filepath.Join(checkout, "vendor", ".git", "HEAD"), "ref: refs/heads/main\n")
	if err := os.MkdirAll(filepath.Join(checkout, "vendor", ".git", "objects"), 0o755); err != nil {
		t.Fatal(err)
	}
	reset, err := ResetCarriedGit(checkout, headOf(t, checkout), freshOf(t), resetGitIn(checkout))
	if err != nil {
		t.Fatal(err)
	}
	if left, _ := os.ReadDir(outside); len(left) > 0 {
		t.Errorf("the reset wrote through the planted link: %v", left)
	}
	if err = os.Remove(filepath.Join(checkout, ".git", setAsidePrefix+"1")); err != nil {
		t.Fatal(err)
	}
	aside := asideOf(t, checkout)
	if _, statErr := os.Stat(filepath.Join(checkout, aside, "1", "HEAD")); statErr != nil {
		t.Errorf("vendor/.git is not in the new folder: %v, notes %q", statErr, reset.Notes)
	}
	if _, statErr := os.Stat(filepath.Join(checkout, "gen", "HEAD")); statErr == nil {
		t.Error("a symlink planted before the reset reaches what it set aside")
	}
}

// A restore line quotes each path for a shell, so a name with a space, a
// quote or a command substitution puts the folder back when pasted and
// runs nothing; a name that cannot go in a command line gets none.
func TestResetCarriedGitRestoreLinesAreQuoted(t *testing.T) {
	checkout := committedCheckout(t)
	odd := "it's a $(touch pwned) `touch pwned2`"
	runCheckoutGit(t, checkout, "init", "--quiet", "--bare", filepath.Join(checkout, odd))
	runCheckoutGit(t, checkout, "init", "--quiet", "--bare", filepath.Join(checkout, "bidi\u202ename"))
	reset, err := ResetCarriedGit(checkout, headOf(t, checkout), freshOf(t), resetGitIn(checkout))
	if err != nil {
		t.Fatal(err)
	}
	var command string
	for _, n := range reset.Notes {
		if before, after, ok := strings.Cut(n, "; mv "); ok && strings.Contains(before, "touch pwned") {
			command = "mv " + strings.TrimSuffix(after, " puts it back.")
		}
	}
	if command == "" {
		t.Fatalf("no restore line for %q in %q", odd, reset.Notes)
	}
	cmd := exec.Command("sh", "-c", command)
	cmd.Dir = checkout
	if out, runErr := cmd.CombinedOutput(); runErr != nil {
		t.Fatalf("%s: %v: %s", command, runErr, out)
	}
	if _, statErr := os.Stat(filepath.Join(checkout, odd, "HEAD")); statErr != nil {
		t.Errorf("the restore line did not put %q back: %v", odd, statErr)
	}
	for _, name := range []string{"pwned", "pwned2"} {
		if _, statErr := os.Stat(filepath.Join(checkout, name)); statErr == nil {
			t.Errorf("the restore line ran a command that made %s", name)
		}
	}
	if !slices.ContainsFunc(reset.Notes, func(n string) bool {
		return strings.HasPrefix(n, strconv.Quote("bidi\u202ename")+" was moved to ") && strings.HasSuffix(n, "; its name cannot go in a command line here, so move it back by hand.")
	}) {
		t.Errorf("notes %q, want the bidi name with no command", reset.Notes)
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
	reset, err := ResetCarriedGit(checkout, headOf(t, checkout), fresh, resetGitIn(checkout))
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

// A work tree over the bound a reset walks fails the reset with an error
// that names the bound and what gets the session out, and changes nothing.
func TestResetCarriedGitNamesTheWalkBound(t *testing.T) {
	defer func(was int) { maxResetEntries = was }(maxResetEntries)
	maxResetEntries = 24
	files := map[string][]string{}
	for i := range 25 {
		files["one folder"] = append(files["one folder"], "a/"+strconv.Itoa(i))
	}
	for i := range 30 {
		files["in all"] = append(files["in all"], string(rune('a'+i%5))+"/"+strconv.Itoa(i))
	}
	for name, files := range files {
		checkout := committedCheckout(t)
		runCheckoutGit(t, checkout, "config", "core.fsmonitor", "/made-up/monitor")
		for _, f := range files {
			writeExec(t, filepath.Join(checkout, f), "x\n")
		}
		before, err := os.ReadFile(filepath.Join(checkout, ".git", "config"))
		if err != nil {
			t.Fatal(err)
		}
		_, err = ResetCarriedGit(checkout, headOf(t, checkout), freshOf(t), resetGitIn(checkout))
		if err == nil || err.Error() != workTreeTooLarge().Error() || !strings.Contains(err.Error(), "more than 24 files and directories") {
			t.Errorf("%s: reset error %v, want %v", name, err, workTreeTooLarge())
		}
		if after, _ := os.ReadFile(filepath.Join(checkout, ".git", "config")); string(after) != string(before) {
			t.Errorf("%s: a reset over the bound changed the configuration", name)
		}
	}
}
