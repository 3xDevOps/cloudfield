package gitengine

import (
	"bytes"
	"context"
	"errors"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
)

// configOf lists the values of each key of the checkout's own git
// configuration, with the run's branch, which differs between sessions,
// left out.
func configOf(t *testing.T, checkout string) map[string][]string {
	t.Helper()
	values := map[string][]string{}
	for entry := range strings.SplitSeq(runCheckoutGit(t, checkout, "config", "--local", "--null", "--list"), "\x00") {
		key, value, _ := strings.Cut(entry, "\n")
		if entry != "" && key != cfgBranch {
			values[key] = append(values[key], value)
		}
	}
	return values
}

// resetGitIn runs git for a reset of the checkout at dir, each call
// through ResetGitCall, its errors returned.
func resetGitIn(dir string) ResetGit {
	return func(inCheckout bool, input []byte, args ...string) (string, error) {
		return ResetGitCall(context.Background(), args, func(ctx context.Context) (string, error) {
			cmd := exec.CommandContext(ctx, "git", append([]string{"-c", "core.hooksPath=/dev/null", "-c", "core.fsmonitor=false"}, args...)...)
			cmd.Dir = "/"
			if inCheckout {
				cmd.Dir = dir
			}
			cmd.Env = append(os.Environ(), "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=/dev/null")
			cmd.Stdin = bytes.NewReader(input)
			out, err := cmd.Output()
			return string(out), err
		})
	}
}

// freshOf is what a new repository gets from git init.
// testResetToken is the reset token freshOf gives.
const testResetToken = "made-up-reset-token"

func freshOf(t *testing.T) FreshSettings {
	t.Helper()
	dir := t.TempDir()
	runCheckoutGit(t, dir, "init", "--quiet")
	fresh := FreshSettings{Token: testResetToken}
	var err error
	if fresh.Config, err = os.ReadFile(filepath.Join(dir, ".git", "config")); err != nil {
		t.Fatal(err)
	}
	if fresh.Exclude, err = os.ReadFile(filepath.Join(dir, ".git", "info", "exclude")); err != nil {
		t.Fatal(err)
	}
	return fresh
}

func writeExec(t *testing.T, file, body string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file, []byte(body), 0o755); err != nil {
		t.Fatal(err)
	}
}

// A start that is not confined, after a confined sandbox wrote to a kept
// checkout's git settings, gives the checkout the settings a new checkout
// gets, key for key, and removes the hooks, attributes, worktree and
// submodule settings and alternates the sandbox planted: git in the
// session then runs none of them and pushes nowhere they point. The reset
// names keys and paths, never a value, is noted once, and runs once for
// each confined sandbox.
func TestResetCarriedCheckoutRunsNothingItWrote(t *testing.T) {
	e := newUnitEngine(t)
	ctx := t.Context()
	repo, err := e.InitWorkspaceRepo(ctx, "ws1")
	if err != nil {
		t.Fatal(err)
	}
	seedBareMain(t, e, "ws1")
	fork := runCheckoutGit(t, repo, "rev-parse", "refs/heads/main")
	const endpoint = "http://git.cloudfield.internal/ws1.git"
	fresh, _, err := e.CreateRunCheckoutAt(ctx, "ws1", "run-fresh", fork, "main", domain.DefaultBranchPrefix, "a fresh task", repo, false)
	if err != nil {
		t.Fatal(err)
	}
	checkout, branch, err := e.CreateRunCheckoutAt(ctx, "ws1", "run-kept", fork, "main", domain.DefaultBranchPrefix, "a task", endpoint, false)
	if err != nil {
		t.Fatal(err)
	}
	run := domain.Run{ID: "run-kept", WorkspaceID: "ws1", Branch: branch, BaseBranch: "main", BaseCommit: fork}

	marks := t.TempDir()
	elsewhere := filepath.Join(t.TempDir(), "elsewhere.git")
	runCheckoutGit(t, t.TempDir(), "init", "--quiet", "--bare", elsewhere)
	mark := func(name string) string { return "#!/bin/sh\ntouch " + filepath.Join(marks, name) + "\ncat\n" }
	gitDir := filepath.Join(checkout, ".git")
	hooksPath := t.TempDir()
	for _, hook := range []string{"pre-commit", "pre-push", "post-commit", "reference-transaction"} {
		writeExec(t, filepath.Join(gitDir, "hooks", hook), mark("hook-"+hook))
		writeExec(t, filepath.Join(hooksPath, hook), mark("hookspath-"+hook))
	}
	writeExec(t, filepath.Join(gitDir, "fsmonitor"), mark("fsmonitor"))
	writeExec(t, filepath.Join(gitDir, "modules", "lib", "hooks", "post-checkout"), mark("submodule-hook"))
	writeExec(t, filepath.Join(gitDir, "modules", "lib", "HEAD"), "ref: refs/heads/main\n")
	writeExec(t, filepath.Join(gitDir, "modules", "lib", "config"), "[core]\n\tfsmonitor = "+filepath.Join(gitDir, "fsmonitor")+"\n")
	writeExec(t, filepath.Join(gitDir, "worktrees", "w", "config.worktree"), "[core]\n\tfsmonitor = "+filepath.Join(gitDir, "fsmonitor")+"\n")
	writeExec(t, filepath.Join(gitDir, "info", "attributes"), "* filter=planted diff=planted merge=planted\n")
	writeExec(t, filepath.Join(gitDir, "config.worktree"), "[core]\n\tfsmonitor = "+filepath.Join(gitDir, "fsmonitor")+"\n")
	writeExec(t, filepath.Join(gitDir, "objects", "info", "http-alternates"), "https://git.example.test/made-up/objects\n")
	writeExec(t, filepath.Join(gitDir, "planted.inc"), "[core]\n\tfsmonitor = "+filepath.Join(gitDir, "fsmonitor")+"\n")
	writeExec(t, filepath.Join(gitDir, "info", "exclude"), "work.txt\n")
	if err = os.WriteFile(filepath.Join(checkout, ".lfsconfig"), []byte("[lfs]\n\turl = https://lfs.example.test/made-up\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	program := "!" + filepath.Join(gitDir, "fsmonitor")
	planted := [][2]string{
		{"core.fsmonitor", filepath.Join(gitDir, "fsmonitor")},
		{"core.hooksPath", hooksPath},
		{"core.sshCommand", program},
		{"core.pager", program},
		{"core.editor", program},
		{"core.askPass", program},
		{"core.gitProxy", program},
		{"sequence.editor", program},
		{"credential.helper", program},
		{"gpg.program", program},
		{"gpg.ssh.program", program},
		{"diff.external", program},
		{"diff.planted.command", program},
		{"diff.planted.textconv", program},
		{"merge.planted.driver", program},
		{"filter.planted.clean", filepath.Join(gitDir, "fsmonitor")},
		{"filter.planted.smudge", filepath.Join(gitDir, "fsmonitor")},
		{"filter.planted.process", filepath.Join(gitDir, "fsmonitor")},
		{"alias.st", program},
		{"uploadpack.packObjectsHook", program},
		{"protocol.ext.allow", "always"},
		{"remote.origin.receivepack", program},
		{"remote.origin.uploadpack", program},
		{"remote.origin.proxy", "http://proxy.example.test:3128"},
		{"http.proxy", "http://proxy.example.test:3128"},
		{"submodule.lib.update", program},
		{"init.templateDir", hooksPath},
		{"remote.origin.pushurl", elsewhere},
		{"url." + elsewhere + ".pushInsteadOf", repo},
		{"remote.planted.url", elsewhere},
		{"branch." + branch + ".pushRemote", "planted"},
		{"push.default", "matching"},
		{"include.path", "planted.inc"},
		{"includeIf.onbranch:" + branch + ".path", "planted.inc"},
		{"extensions.worktreeConfig", "true"},
	}
	for _, kv := range planted {
		runCheckoutGit(t, checkout, "config", "--add", kv[0], kv[1])
	}

	writeTree(t, checkout, "planted\n", ".claude/settings.json", "notes.txt")
	if err = e.ReoriginRunCheckout(ctx, &run, map[domain.WorkspaceID]string{"ws1": repo}, false, "sandbox-1"); err != nil {
		t.Fatal(err)
	}
	if got, want := configOf(t, checkout), configOf(t, fresh); !mapsEqual(got, want) {
		t.Errorf("the reset checkout's settings are %v, want a new checkout's %v", got, want)
	}
	if _, statErr := os.Lstat(filepath.Join(fresh, ".git", "shallow")); statErr == nil {
		t.Error("a new checkout is shallow")
	}
	wantExclude, err := os.ReadFile(filepath.Join(fresh, ".git", "info", "exclude"))
	if err != nil {
		t.Fatal(err)
	}
	if got, _ := os.ReadFile(filepath.Join(gitDir, "info", "exclude")); string(got) != string(wantExclude) {
		t.Errorf(".git/info/exclude = %q, want a new checkout's %q", got, wantExclude)
	}
	if _, statErr := os.Lstat(filepath.Join(gitDir, "planted.inc")); statErr != nil {
		t.Errorf("the reset removed .git/planted.inc, which nothing reads once the configuration is new: %v", statErr)
	}
	for _, rel := range []string{"hooks/pre-commit", "hooks/pre-push", "modules", "worktrees", "info/attributes", "config.worktree", "objects/info/http-alternates"} {
		if _, statErr := os.Lstat(filepath.Join(gitDir, rel)); statErr == nil {
			t.Errorf(".git/%s is still there", rel)
		}
	}
	if err = os.WriteFile(filepath.Join(checkout, "work.txt"), []byte("work\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runCheckoutGit(t, checkout, "status", "--porcelain")
	runCheckoutGit(t, checkout, "add", "work.txt")
	runCheckoutGit(t, checkout, "-c", "user.name=Made Up", "-c", "user.email=made-up@example.invalid", "commit", "--quiet", "-m", "work")
	runCheckoutGit(t, checkout, "diff", "HEAD~1", "--stat")
	runCheckoutGit(t, checkout, "push", "--quiet", "origin", "HEAD:refs/heads/"+branch)
	if got := runCheckoutGit(t, repo, "rev-parse", "refs/heads/"+branch); got != runCheckoutGit(t, checkout, "rev-parse", "HEAD") {
		t.Errorf("the workspace repository's %s is at %s, want the pushed work", branch, got)
	}
	if got := runCheckoutGit(t, checkout, "remote"); got != "origin" {
		t.Errorf("the checkout's remotes are %q, want origin alone", got)
	}
	if ran, _ := os.ReadDir(marks); len(ran) > 0 {
		t.Errorf("git ran %d planted programs: %v", len(ran), ran)
	}
	if refs := runCheckoutGit(t, elsewhere, "for-each-ref"); refs != "" {
		t.Errorf("the push reached the planted repository: %s", refs)
	}

	reset, err := e.TakeCheckoutReset("run-kept")
	if err != nil {
		t.Fatal(err)
	}
	removed := reset.Removed
	for _, want := range []string{"core.fsmonitor", "credential.helper", "remote.origin.pushurl", ".git/hooks/pre-commit", ".git/info/attributes"} {
		if !slices.Contains(removed, want) {
			t.Errorf("the reset names %v, want %s among them", removed, want)
		}
	}
	if slices.Contains(removed, ".git/planted.inc") {
		t.Errorf("the reset names .git/planted.inc, which it left: %v", removed)
	}
	aside := asideOf(t, checkout)
	modulesMoved := moved{Kind: movedModules, Path: ".git/modules", To: aside + "/1"}.sentence()
	settingsMoved := moved{Kind: movedSettings, Path: ".claude/settings.json", To: aside + "/2"}.sentence()
	changed := "Changed or deleted since the base commit and not moved: '.lfsconfig', 'notes.txt'."
	if !slices.Equal(reset.Notes, []string{modulesMoved, settingsMoved, setAsideKept, settingsKept, changed, changedNotChecked, LFSConfigChanged}) {
		t.Errorf("the reset notes %q, want .git/modules and the agent settings set aside, the changed files and the .lfsconfig line", reset.Notes)
	}
	if _, statErr := os.Lstat(filepath.Join(checkout, aside, "1", "lib", "HEAD")); statErr != nil {
		t.Errorf("the submodules' commits are not where the note says: %v", statErr)
	}
	for _, name := range append(removed, reset.Notes...) {
		for _, value := range []string{marks, gitDir, hooksPath, elsewhere, repo, "proxy.example", "lfs.example", "always", "matching"} {
			if strings.Contains(name, value) {
				t.Errorf("the reset names a value: %q", name)
			}
		}
	}
	if again, _ := e.TakeCheckoutReset("run-kept"); again.Removed != nil || again.Notes != nil {
		t.Errorf("the reset was given twice: %v", again)
	}

	writeExec(t, filepath.Join(gitDir, "hooks", "pre-commit"), mark("hook-again"))
	if err = e.ReoriginRunCheckout(ctx, &run, map[domain.WorkspaceID]string{"ws1": repo}, false, "sandbox-1"); err != nil {
		t.Fatal(err)
	}
	if _, statErr := os.Lstat(filepath.Join(gitDir, "hooks", "pre-commit")); statErr != nil {
		t.Error("a second start after the same confined sandbox reset the checkout again")
	}
	if err = e.ReoriginRunCheckout(ctx, &run, map[domain.WorkspaceID]string{"ws1": repo}, false, "sandbox-2"); err != nil {
		t.Fatal(err)
	}
	if _, statErr := os.Lstat(filepath.Join(gitDir, "hooks", "pre-commit")); statErr == nil {
		t.Error("a start after a later confined sandbox kept its hook")
	}
}

func mapsEqual(a, b map[string][]string) bool {
	if len(a) != len(b) {
		return false
	}
	for k, v := range a {
		if !slices.Equal(v, b[k]) {
			return false
		}
	}
	return true
}

// A reset removes a symlink standing at .git/hooks, .git/modules or on the
// way to .git/info/attributes, and nothing it points to.
func TestResetCarriedGitFollowsNoSymlink(t *testing.T) {
	checkout := t.TempDir()
	runCheckoutGit(t, checkout, "init", "--quiet")
	runCheckoutGit(t, checkout, "-c", "user.name=Made Up", "-c", "user.email=made-up@example.invalid", "commit", "--quiet", "--allow-empty", "-m", "first")
	base := headOf(t, checkout)
	outside := t.TempDir()
	for _, name := range []string{"hooks", "modules", "info"} {
		writeExec(t, filepath.Join(outside, name, "pre-commit"), "#!/bin/sh\n")
		writeExec(t, filepath.Join(outside, name, "attributes"), "* filter=planted\n")
		if err := os.RemoveAll(filepath.Join(checkout, ".git", name)); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(filepath.Join(outside, name), filepath.Join(checkout, ".git", name)); err != nil {
			t.Fatal(err)
		}
	}
	reset, err := ResetCarriedGit(checkout, base, freshOf(t), resetGitIn(checkout))
	if err != nil {
		t.Fatal(err)
	}
	removed := reset.Removed
	for _, name := range []string{"hooks", "modules", "info"} {
		for _, file := range []string{"pre-commit", "attributes"} {
			if _, statErr := os.Stat(filepath.Join(outside, name, file)); statErr != nil {
				t.Errorf("the reset removed %s/%s outside the checkout: %v", name, file, statErr)
			}
		}
		if info, statErr := os.Lstat(filepath.Join(checkout, ".git", name)); statErr == nil && info.Mode()&os.ModeSymlink != 0 {
			t.Errorf(".git/%s is still a symlink", name)
		}
	}
	if info, statErr := os.Lstat(filepath.Join(checkout, ".git", "hooks")); statErr != nil || !info.IsDir() {
		t.Errorf(".git/hooks = %v, %v; want a directory", info, statErr)
	}
	for _, want := range []string{".git/hooks", ".git/modules", ".git/info"} {
		if !slices.Contains(removed, want) {
			t.Errorf("the reset names %v, want %s among them", removed, want)
		}
	}
}

// A reset that cannot write in .git fails with the error before it changes
// anything.
func TestResetCarriedGitLeavesTheConfigWholeOnError(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root writes through the read-only mode this test sets")
	}
	checkout := t.TempDir()
	runCheckoutGit(t, checkout, "init", "--quiet")
	runCheckoutGit(t, checkout, "-c", "user.name=Made Up", "-c", "user.email=made-up@example.invalid", "commit", "--quiet", "--allow-empty", "-m", "first")
	runCheckoutGit(t, checkout, "config", "core.fsmonitor", "/made-up/monitor")
	gitDir := filepath.Join(checkout, ".git")
	before, err := os.ReadFile(filepath.Join(gitDir, "config"))
	if err != nil {
		t.Fatal(err)
	}
	if err = os.Chmod(gitDir, 0o555); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(gitDir, 0o755) })
	_, err = ResetCarriedGit(checkout, headOf(t, checkout), freshOf(t), resetGitIn(checkout))
	if !errors.Is(err, fs.ErrPermission) {
		t.Errorf("reset of a read-only .git = %v, want the permission error", err)
	}
	if after, _ := os.ReadFile(filepath.Join(gitDir, "config")); string(after) != string(before) {
		t.Errorf("the configuration changed to %q", after)
	}
}
