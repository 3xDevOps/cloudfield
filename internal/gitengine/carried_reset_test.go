package gitengine

import (
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/3xDevOps/cloudfield/internal/domain"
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

// listGit runs git as the reset does, its errors returned.
func listGit(args ...string) (string, error) {
	cmd := exec.Command("git", args...)
	cmd.Env = append(os.Environ(), "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=/dev/null")
	out, err := cmd.Output()
	return string(out), err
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

	if err = e.ReoriginRunCheckout(ctx, &run, map[domain.WorkspaceID]string{"ws1": repo}, false, "sandbox-1"); err != nil {
		t.Fatal(err)
	}
	if got, want := configOf(t, checkout), configOf(t, fresh); !mapsEqual(got, want) {
		t.Errorf("the reset checkout's settings are %v, want a new checkout's %v", got, want)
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

	removed, err := e.TakeCheckoutReset("run-kept")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"core.fsmonitor", "credential.helper", "remote.origin.pushurl", ".git/hooks/pre-commit", ".git/modules", ".git/info/attributes", LFSConfigChanged} {
		if !slices.Contains(removed, want) {
			t.Errorf("the reset names %v, want %s among them", removed, want)
		}
	}
	for _, name := range removed {
		for _, value := range []string{marks, gitDir, hooksPath, elsewhere, repo, "proxy.example", "lfs.example", "always", "matching"} {
			if strings.Contains(name, value) {
				t.Errorf("the reset names a value: %q", name)
			}
		}
	}
	if again, _ := e.TakeCheckoutReset("run-kept"); again != nil {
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
	fresh := []byte("[core]\n\trepositoryformatversion = 0\n\tbare = false\n")
	removed, err := ResetCarriedGit(checkout, "", fresh, listGit)
	if err != nil {
		t.Fatal(err)
	}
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

// A reset that cannot write the new configuration fails with the error
// and leaves the checkout's configuration as it was.
func TestResetCarriedGitLeavesTheConfigWholeOnError(t *testing.T) {
	checkout := t.TempDir()
	runCheckoutGit(t, checkout, "init", "--quiet")
	before, err := os.ReadFile(filepath.Join(checkout, ".git", "config"))
	if err != nil {
		t.Fatal(err)
	}
	writeExec(t, filepath.Join(checkout, ".git", "config.cloudfield-new", "blocker"), "")
	_, err = ResetCarriedGit(checkout, "", []byte("[core]\n\tbare = false\n"), listGit)
	if err == nil || !strings.Contains(err.Error(), "directory not empty") {
		t.Errorf("reset over a blocked new configuration = %v, want the error", err)
	}
	if after, _ := os.ReadFile(filepath.Join(checkout, ".git", "config")); string(after) != string(before) {
		t.Errorf("the configuration changed to %q", after)
	}
}
