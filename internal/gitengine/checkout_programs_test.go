package gitengine

import (
	"bytes"
	"context"
	"crypto/sha1"
	"encoding/binary"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
)

// programKinds plants, for each kind of program git can be configured to
// run, the settings and attributes that name it. program is the path of a
// script that leaves a marker when run.
var programKinds = map[string]func(program string) (config []string, attributes string){
	"filters": func(program string) ([]string, string) {
		return []string{"filter.mark.clean=" + program, "filter.mark.smudge=" + program,
			"filter.mark.process=" + program, "filter.mark.required=true"}, "* filter=mark\n"
	},
	"textconv": func(program string) ([]string, string) {
		return []string{"diff.mark.textconv=" + program, "diff.mark.cachetextconv=false"}, "* diff=mark\n"
	},
	"external diff": func(program string) ([]string, string) {
		return []string{"diff.external=" + program, "diff.mark.command=" + program}, "* diff=mark\n"
	},
	"hooks": func(program string) ([]string, string) {
		return []string{"core.hooksPath=" + filepath.Dir(program)}, ""
	},
	"fsmonitor": func(program string) ([]string, string) {
		return []string{"core.fsmonitor=" + program, "core.fsmonitorHookVersion=2"}, ""
	},
	"core commands": func(program string) ([]string, string) {
		return []string{"core.sshCommand=" + program, "core.askPass=" + program, "core.editor=" + program,
			"sequence.editor=" + program, "core.pager=" + program, "pager.diff=" + program,
			"core.alternateRefsCommand=" + program, "interactive.diffFilter=" + program}, ""
	},
	"credential helpers": func(program string) ([]string, string) {
		return []string{"credential.helper=!" + program}, ""
	},
	"signing programs": func(program string) ([]string, string) {
		return []string{"commit.gpgSign=true", "tag.gpgSign=true", "gpg.format=openpgp", "user.signingKey=mark",
			"gpg.program=" + program, "gpg.ssh.program=" + program, "gpg.x509.program=" + program,
			"gpg.ssh.defaultKeyCommand=" + program}, ""
	},
}

// hookNames are the hooks a server read or commit could reach.
var hookNames = []string{"pre-commit", "prepare-commit-msg", "commit-msg", "post-commit", "post-index-change",
	"reference-transaction", "post-checkout", "post-rewrite", "fsmonitor-watchman", "pre-auto-gc"}

// TestNoProgramTheCheckoutConfiguresRuns plants each kind of program in
// the checkout's .git/config, its .gitattributes and .git/info/attributes,
// and in a nested repository's, then runs every server path that reads or
// commits the checkout. None of the programs may run.
func TestNoProgramTheCheckoutConfiguresRuns(t *testing.T) {
	for kind, plant := range programKinds {
		t.Run(kind, func(t *testing.T) {
			markers := t.TempDir()
			bin := filepath.Join(t.TempDir(), "hooks")
			if err := os.Mkdir(bin, 0o755); err != nil {
				t.Fatal(err)
			}
			script := "#!/bin/sh\n/bin/touch '" + filepath.Join(markers, "ran") + "'\n/bin/cat\n"
			program := filepath.Join(bin, "program")
			for _, name := range append([]string{"program"}, hookNames...) {
				if err := os.WriteFile(filepath.Join(bin, name), []byte(script), 0o755); err != nil {
					t.Fatal(err)
				}
			}
			config, attributes := plant(program)
			e, checkout, run := programSession(t, config, attributes, bin)

			ranAfter := func(step string, stepErr error) {
				t.Helper()
				if _, err := os.Stat(filepath.Join(markers, "ran")); err == nil {
					t.Fatalf("%s ran a program the checkout configures", step)
				}
				if stepErr != nil {
					t.Fatalf("%s: %v", step, stepErr)
				}
			}
			meta, err := e.readRunMeta(run)
			if err != nil {
				t.Fatal(err)
			}
			_, _, err = e.diffStats(t.Context(), run, checkout, meta.Base)
			ranAfter("stats", err)
			err = e.writeSnapshotTreeOnce(t, run, checkout)
			ranAfter("snapshot", err)
			_, err = e.RunPatch(t.Context(), run, PatchRequest{})
			ranAfter("live patch", err)
			_, err = e.FileDiff(t.Context(), run, "file.txt")
			ranAfter("file diff", err)
			_, err = e.ListTree(t.Context(), checkout, "", "")
			ranAfter("listing", err)
			_, err = e.CommitAll(t.Context(), run, "a commit", domain.GitIdentity{}, nil)
			ranAfter("commit", err)
		})
	}
}

// programSession is a session checkout whose .git/config, .gitattributes
// and .git/info/attributes carry config and attributes, with hooks in
// .git/hooks from bin, and a nested repository at quiet, tracked at the
// commit it has checked out, carrying the same. A tracked file in each
// keeps its size but not its time, so only its content tells whether it
// changed.
func programSession(t *testing.T, config []string, attributes, bin string) (*Engine, string, domain.RunID) {
	t.Helper()
	e := newUnitEngine(t)
	seedEvidenceWorkspace(t, e, "ws-programs")
	run := domain.RunID("run-programs")
	checkout, _, err := e.CreateRunCheckout(t.Context(), "ws-programs", run, "main", "a task", "")
	if err != nil {
		t.Fatal(err)
	}
	nested := filepath.Join(checkout, "quiet")
	putFile(t, filepath.Join(nested, "f.txt"), "one\n")
	gitOutput(t, nested, "init", "-q")
	gitOutput(t, nested, "add", "f.txt")
	gitOutput(t, nested, "-c", "user.name=In", "-c", "user.email=in@example.test", "commit", "-q", "-m", "nested")
	gitOutput(t, checkout, "update-index", "--add", "--cacheinfo", "160000,"+gitOutput(t, nested, "rev-parse", "HEAD")+",quiet")
	later := time.Now().Add(time.Hour)
	for _, repo := range []string{checkout, nested} {
		for _, setting := range config {
			key, value, _ := strings.Cut(setting, "=")
			gitOutput(t, repo, "config", key, value)
		}
		if attributes != "" {
			putFile(t, filepath.Join(repo, ".gitattributes"), attributes)
			putFile(t, filepath.Join(repo, ".git", "info", "attributes"), attributes)
		}
		hooks := filepath.Join(repo, ".git", "hooks")
		if err = os.MkdirAll(hooks, 0o755); err != nil {
			t.Fatal(err)
		}
		for _, name := range hookNames {
			script, readErr := os.ReadFile(filepath.Join(bin, name))
			if errors.Is(readErr, os.ErrNotExist) {
				continue
			}
			if readErr != nil {
				t.Fatal(readErr)
			}
			if err = os.WriteFile(filepath.Join(hooks, name), script, 0o755); err != nil {
				t.Fatal(err)
			}
		}
	}
	putFile(t, filepath.Join(checkout, "file.txt"), "one\nTWO\n")
	putFile(t, filepath.Join(nested, "f.txt"), "two\n")
	for _, file := range []string{filepath.Join(checkout, "file.txt"), filepath.Join(nested, "f.txt")} {
		if err = os.Chtimes(file, later, later); err != nil {
			t.Fatal(err)
		}
	}
	return e, checkout, run
}

func putFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestASnapshotRecordsANestedRepositorysCommit(t *testing.T) {
	e, checkout, run := programSession(t, nil, "", t.TempDir())
	nested := filepath.Join(checkout, "quiet")
	gitOutput(t, nested, "-c", "user.name=In", "-c", "user.email=in@example.test", "-c", "core.hooksPath=/dev/null",
		"commit", "-q", "--allow-empty", "-m", "next")
	head := gitOutput(t, nested, "rev-parse", "HEAD")
	lock := e.snapshotLock(run)
	lock.Lock()
	tree, err := e.writeSnapshotTreeLocked(t.Context(), run, checkout)
	lock.Unlock()
	if err != nil {
		t.Fatal(err)
	}
	store, err := e.snapshotStorePath(run)
	if err != nil {
		t.Fatal(err)
	}
	if listing := gitOutput(t, store, "ls-tree", tree, "--", "quiet"); listing != "160000 commit "+head+"\tquiet" {
		t.Fatalf("snapshot records %q, want the nested repository's commit %s", listing, head)
	}
}

// nestedVariants change a nested repository's .git so that it is still a
// repository to git but not to the server's reader.
var nestedVariants = map[string]func(t *testing.T, gitDir string){
	"a HEAD with no space after ref:": func(t *testing.T, gitDir string) {
		head, err := os.ReadFile(filepath.Join(gitDir, "HEAD"))
		if err != nil {
			t.Fatal(err)
		}
		putFile(t, filepath.Join(gitDir, "HEAD"), strings.Replace(string(head), "ref: ", "ref:", 1))
	},
	"refs linked inside .git": func(t *testing.T, gitDir string) {
		moveAndLink(t, filepath.Join(gitDir, "refs"), filepath.Join(gitDir, "refs-real"))
	},
	"objects linked outside the checkout": func(t *testing.T, gitDir string) {
		moveAndLink(t, filepath.Join(gitDir, "objects"), filepath.Join(t.TempDir(), "objects"))
	},
	"no objects folder": func(t *testing.T, gitDir string) {
		if err := os.RemoveAll(filepath.Join(gitDir, "objects")); err != nil {
			t.Fatal(err)
		}
	},
}

func moveAndLink(t *testing.T, from, to string) {
	t.Helper()
	if err := os.Rename(from, to); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(to, from); err != nil {
		t.Fatal(err)
	}
}

// TestNoProgramRunsInAnUnreadNestedRepository plants a filter in a nested
// repository the server's reader does not resolve, and checks that staging
// still succeeds, runs nothing, and keeps the index's gitlink.
func TestNoProgramRunsInAnUnreadNestedRepository(t *testing.T) {
	for variant, change := range nestedVariants {
		t.Run(variant, func(t *testing.T) {
			markers := t.TempDir()
			program := filepath.Join(t.TempDir(), "program")
			if err := os.WriteFile(program, []byte("#!/bin/sh\n/bin/touch '"+filepath.Join(markers, "ran")+"'\n/bin/cat\n"), 0o755); err != nil {
				t.Fatal(err)
			}
			config, attributes := programKinds["filters"](program)
			e, checkout, run := programSession(t, nil, "", t.TempDir())
			nested := filepath.Join(checkout, "quiet")
			for _, setting := range config {
				key, value, _ := strings.Cut(setting, "=")
				gitOutput(t, nested, "config", key, value)
			}
			putFile(t, filepath.Join(nested, ".git", "info", "attributes"), attributes)
			putFile(t, filepath.Join(nested, ".gitattributes"), attributes)
			indexed := gitOutput(t, checkout, "ls-files", "-s", "--", "quiet")
			change(t, filepath.Join(nested, ".git"))

			ran := func(step string, err error) {
				t.Helper()
				if _, statErr := os.Stat(filepath.Join(markers, "ran")); statErr == nil {
					t.Fatalf("%s ran a program the nested repository configures", step)
				}
				if err != nil {
					t.Fatalf("%s: %v", step, err)
				}
			}
			meta, err := e.readRunMeta(run)
			if err != nil {
				t.Fatal(err)
			}
			_, _, err = e.diffStats(t.Context(), run, checkout, meta.Base)
			ran("stats", err)
			lock := e.snapshotLock(run)
			lock.Lock()
			tree, err := e.writeSnapshotTreeLocked(t.Context(), run, checkout)
			lock.Unlock()
			ran("snapshot", err)
			store, err := e.snapshotStorePath(run)
			if err != nil {
				t.Fatal(err)
			}
			if got, want := gitOutput(t, store, "ls-tree", tree, "--", "quiet"), strings.Fields(indexed)[1]; !strings.Contains(got, want) {
				t.Fatalf("snapshot records %q, want the index's gitlink %s", got, want)
			}
			_, err = e.RunPatch(t.Context(), run, PatchRequest{})
			ran("live patch", err)
			_, err = e.FileDiff(t.Context(), run, "file.txt")
			ran("file diff", err)
			_, err = e.CommitAll(t.Context(), run, "a commit", domain.GitIdentity{}, nil)
			ran("commit", err)
		})
	}
}

// TestStatsLeaveOutASubmoduleGitmodulesIgnores checks that the stats, like
// git's own diff, hide a gitlink .gitmodules marks ignore = all, but not
// files at a path whose stanza outlived its submodule.
func TestStatsLeaveOutASubmoduleGitmodulesIgnores(t *testing.T) {
	e, checkout, run := programSession(t, nil, "", t.TempDir())
	putFile(t, filepath.Join(checkout, ".gitmodules"), "[submodule \"quiet\"]\n\tpath = quiet\n\tignore = all\n"+
		"[submodule \"vendored\"]\n\tpath = vendored\n\tignore = all\n[submodule \"plain\"]\n\tpath = plain\n\tignore = all\n")
	putFile(t, filepath.Join(checkout, "vendored", "a.txt"), "a\n")
	putFile(t, filepath.Join(checkout, "plain"), "p\n")
	gitOutput(t, checkout, "add", "vendored/a.txt", "plain")
	files := statPathsOf(t, e, run, checkout)
	if files["quiet"] || !files["vendored/a.txt"] || !files["plain"] {
		t.Fatalf("stats = %v, want vendored/a.txt and plain, not quiet", files)
	}
	// A file staged over a gitlink the fork point holds is a change git
	// shows, ignore = all or not.
	e, checkout, run = forkedGitlinkSession(t)
	putFile(t, filepath.Join(checkout, ".gitmodules"), "[submodule \"sub\"]\n\tpath = sub\n\tignore = all\n")
	if err := os.RemoveAll(filepath.Join(checkout, "sub")); err != nil {
		t.Fatal(err)
	}
	putFile(t, filepath.Join(checkout, "sub"), "s\n")
	gitOutput(t, checkout, "update-index", "--force-remove", "sub")
	gitOutput(t, checkout, "add", "sub")
	if files = statPathsOf(t, e, run, checkout); !files["sub"] {
		t.Fatalf("stats = %v, want sub, a file staged over a gitlink", files)
	}
}

// forkedGitlinkSession is a session whose fork point holds a gitlink, sub.
func forkedGitlinkSession(t *testing.T) (*Engine, string, domain.RunID) {
	t.Helper()
	e := newUnitEngine(t)
	seedEvidenceWorkspace(t, e, "ws-forked")
	repo, err := e.existingRepoPath("ws-forked")
	if err != nil {
		t.Fatal(err)
	}
	src := t.TempDir()
	gitOutput(t, src, "clone", "-q", repo, ".")
	gitOutput(t, src, "update-index", "--add", "--cacheinfo", "160000,"+gitOutput(t, src, "rev-parse", "HEAD")+",sub")
	gitOutput(t, src, "-c", "user.name=Main", "-c", "user.email=main@example.test", "commit", "-q", "-m", "gitlink")
	gitOutput(t, src, "push", "-q", "origin", "main")
	run := domain.RunID("run-forked")
	checkout, _, err := e.CreateRunCheckout(t.Context(), "ws-forked", run, "main", "a task", "")
	if err != nil {
		t.Fatal(err)
	}
	return e, checkout, run
}

// statPathsOf returns the paths the stats of run list.
func statPathsOf(t *testing.T, e *Engine, run domain.RunID, checkout string) map[string]bool {
	t.Helper()
	meta, err := e.readRunMeta(run)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	files, _, err := e.diffStats(ctx, run, checkout, meta.Base)
	if err != nil {
		t.Fatalf("stats: %v", err)
	}
	paths := make(map[string]bool)
	for _, file := range files {
		paths[file.Path] = true
	}
	return paths
}

func TestStatsReadAnUnreadableGitmodulesAsNoIgnores(t *testing.T) {
	e, checkout, run := programSession(t, nil, "", t.TempDir())
	gitOutput(t, checkout, "update-index", "--force-remove", "quiet")
	putFile(t, filepath.Join(checkout, ".gitmodules"), "[submodule \"quiet")
	if files := statPathsOf(t, e, run, checkout); !files["file.txt"] {
		t.Fatalf("stats = %v, want file.txt", files)
	}
}

func TestStatsReadNoIndexGitmodulesOverARefusedWorktreeCopy(t *testing.T) {
	e, checkout, run := programSession(t, nil, "", t.TempDir())
	putFile(t, filepath.Join(checkout, ".gitmodules"), "[submodule \"quiet\"]\n\tpath = quiet\n\tignore = all\n")
	gitOutput(t, checkout, "add", ".gitmodules")
	putFile(t, filepath.Join(checkout, ".gitmodules"), strings.Repeat("#", maxGitmodulesBytes+1))
	if files := statPathsOf(t, e, run, checkout); !files["quiet"] {
		t.Fatalf("stats = %v, want quiet: only the index's copy ignores it", files)
	}
}

func TestStatsIgnoreAGitmodulesInConflict(t *testing.T) {
	e, checkout, run := programSession(t, nil, "", t.TempDir())
	stanza := "[submodule \"quiet\"]\n\tpath = quiet\n\tignore = all\n"
	putFile(t, filepath.Join(checkout, ".gitmodules"), stanza)
	blob := gitOutput(t, checkout, "hash-object", "-w", ".gitmodules")
	cmd := exec.Command("git", "update-index", "--index-info")
	cmd.Dir = checkout
	cmd.Stdin = strings.NewReader("100644 " + blob + " 2\t.gitmodules\n100644 " + blob + " 3\t.gitmodules\n")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("update-index: %v\n%s", err, out)
	}
	if files := statPathsOf(t, e, run, checkout); !files["quiet"] {
		t.Fatalf("stats = %v, want quiet: git reads no .gitmodules in conflict", files)
	}
}

func TestAHugeGitmodulesNameIsRefusedQuickly(t *testing.T) {
	var b strings.Builder
	b.WriteString("[submodule \"" + strings.Repeat("n", 100<<10) + "\"]\n")
	for b.Len() < maxGitmodulesBytes-32 {
		b.WriteString("\tpath = x\n")
	}
	start := time.Now()
	if ignored := parseGitmodules(b.String()); ignored != nil {
		t.Fatalf("parse = %v, want nothing", ignored)
	}
	if took := time.Since(start); took > time.Second {
		t.Fatalf("parse took %s", took)
	}
	if ignored := parseGitmodules("[submodule \"a b\"] # c\n path = \"x y\" ; c\n IGNORE = all\n"); !ignored["x y"] {
		t.Fatalf("parse = %v, want x y", ignored)
	}
}

func TestAGitlinkInConflictIsResolved(t *testing.T) {
	e, checkout, run := programSession(t, nil, "", t.TempDir())
	nested := filepath.Join(checkout, "quiet")
	head := gitOutput(t, nested, "rev-parse", "HEAD")
	blob := gitOutput(t, checkout, "rev-parse", "HEAD:file.txt")
	cmd := exec.Command("git", "update-index", "--index-info")
	cmd.Dir = checkout
	cmd.Stdin = strings.NewReader("0 " + strings.Repeat("0", len(head)) + "\tquiet\n160000 " + head + " 2\tquiet\n100644 " + blob + " 3\tquiet\n")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("update-index: %v\n%s", err, out)
	}
	if got := snapshotGitlink(t, e, run, checkout, "quiet"); got != "160000 commit "+head+"\tquiet" {
		t.Fatalf("snapshot records %q, want the resolved %s", got, head)
	}
}

// snapshotGitlink takes a snapshot of run and returns its entry for path.
func snapshotGitlink(t *testing.T, e *Engine, run domain.RunID, checkout, path string) string {
	t.Helper()
	lock := e.snapshotLock(run)
	lock.Lock()
	tree, err := e.writeSnapshotTreeLocked(t.Context(), run, checkout)
	lock.Unlock()
	if err != nil {
		t.Fatalf("snapshot: %v", err)
	}
	store, err := e.snapshotStorePath(run)
	if err != nil {
		t.Fatal(err)
	}
	return gitOutput(t, store, "ls-tree", tree, "--", path)
}

func TestASnapshotRecordsANestedLinkedWorktreesCommit(t *testing.T) {
	e, checkout, run := programSession(t, nil, "", t.TempDir())
	nested := filepath.Join(checkout, "quiet")
	linked := filepath.Join(checkout, "linked")
	gitOutput(t, nested, "worktree", "add", "-q", "-b", "side", linked)
	gitOutput(t, checkout, "update-index", "--add", "--cacheinfo", "160000,"+gitOutput(t, linked, "rev-parse", "HEAD")+",linked")
	gitOutput(t, linked, "-c", "user.name=In", "-c", "user.email=in@example.test", "commit", "-q", "--allow-empty", "-m", "side")
	head := gitOutput(t, linked, "rev-parse", "HEAD")
	if got := snapshotGitlink(t, e, run, checkout, "linked"); got != "160000 commit "+head+"\tlinked" {
		t.Fatalf("snapshot records %q, want the linked worktree's commit %s", got, head)
	}
}

func TestASnapshotKeepsAnAssumeUnchangedGitlink(t *testing.T) {
	e, checkout, run := programSession(t, nil, "", t.TempDir())
	nested := filepath.Join(checkout, "quiet")
	old := gitOutput(t, nested, "rev-parse", "HEAD")
	gitOutput(t, checkout, "update-index", "--assume-unchanged", "quiet")
	gitOutput(t, nested, "-c", "user.name=In", "-c", "user.email=in@example.test", "commit", "-q", "--allow-empty", "-m", "next")
	if got := snapshotGitlink(t, e, run, checkout, "quiet"); got != "160000 commit "+old+"\tquiet" {
		t.Fatalf("snapshot records %q, want the index's %s", got, old)
	}
	if _, err := e.CommitAll(t.Context(), run, "a commit", domain.GitIdentity{}, nil); err != nil {
		t.Fatal(err)
	}
	if got := gitOutput(t, checkout, "ls-files", "-s", "-v", "--", "quiet"); got != "h 160000 "+old+" 0\tquiet" {
		t.Fatalf("the checkout's index holds %q, want the assume-unchanged %s", got, old)
	}
}

func TestALinkedWorktreeAtAGitlinkPathIsNotRecorded(t *testing.T) {
	e, checkout, run := programSession(t, nil, "", t.TempDir())
	indexed := gitOutput(t, checkout, "rev-parse", "HEAD:file.txt")
	gitOutput(t, checkout, "worktree", "add", "-q", "--detach", filepath.Join(checkout, "wt"))
	gitOutput(t, checkout, "update-index", "--add", "--cacheinfo", "160000,"+indexed+",wt")
	if got := snapshotGitlink(t, e, run, checkout, "wt"); got != "160000 commit "+indexed+"\twt" {
		t.Fatalf("snapshot records %q, want the index's %s", got, indexed)
	}
}

// TestNoGitStartsInsideANestedRepository records every git process the
// server's paths start, through trace2 events, and checks that none works
// in a nested repository.
func TestNoGitStartsInsideANestedRepository(t *testing.T) {
	for _, variant := range []string{"", "refs linked inside .git"} {
		t.Run("nested repository "+variant, func(t *testing.T) {
			e, checkout, run := programSession(t, nil, "", t.TempDir())
			nested := filepath.Join(checkout, "quiet")
			if variant != "" {
				nestedVariants[variant](t, filepath.Join(nested, ".git"))
			}
			startedIn := traceGit(t, e, "")
			meta, err := e.readRunMeta(run)
			if err != nil {
				t.Fatal(err)
			}
			if _, _, err = e.diffStats(t.Context(), run, checkout, meta.Base); err != nil {
				t.Fatal(err)
			}
			if err = e.writeSnapshotTreeOnce(t, run, checkout); err != nil {
				t.Fatal(err)
			}
			if _, err = e.RunPatch(t.Context(), run, PatchRequest{}); err != nil {
				t.Fatal(err)
			}
			if _, err = e.FileDiff(t.Context(), run, "file.txt"); err != nil {
				t.Fatal(err)
			}
			if _, err = e.ListTree(t.Context(), checkout, "", ""); err != nil {
				t.Fatal(err)
			}
			if _, err = e.CommitAll(t.Context(), run, "a commit", domain.GitIdentity{}, nil); err != nil {
				t.Fatal(err)
			}
			startedIn(t, nested)
		})
	}
}

// traceGit makes e run git through a wrapper that runs before, a shell
// snippet, and records trace2 events. The returned check fails t if any
// git process was started in, or worked in, the folder nested.
func traceGit(t *testing.T, e *Engine, before string) func(*testing.T, string) {
	t.Helper()
	events := filepath.Join(t.TempDir(), "events")
	// Through a descriptor, which reaches a git in a view.
	useGitWrapper(t, e, filepath.Join(t.TempDir(), "git"), before+"\nexec 9>>'"+events+"'\nexport GIT_TRACE2_EVENT=9")
	return func(t *testing.T, nested string) {
		t.Helper()
		data, err := os.ReadFile(events)
		if err != nil {
			t.Fatal(err)
		}
		for line := range strings.SplitSeq(strings.TrimSpace(string(data)), "\n") {
			var event struct {
				Event    string   `json:"event"`
				Repo     int      `json:"repo"`
				Worktree string   `json:"worktree"`
				Cd       string   `json:"cd"`
				Argv     []string `json:"argv"`
			}
			if err = json.Unmarshal([]byte(line), &event); err != nil {
				t.Fatalf("trace2 event %q: %v", line, err)
			}
			switch {
			case event.Event == "child_start" && event.Cd != "":
				t.Fatalf("git started %q in %s", event.Argv, event.Cd)
			case event.Event == "def_repo" && event.Repo == 1 && (event.Worktree == nested || strings.HasPrefix(event.Worktree, nested+"/")):
				t.Fatalf("a git process worked in the nested repository %s", event.Worktree)
			}
		}
	}
}

// filteredRepo puts a nested repository at dir in checkout, tracked at the
// commit it has checked out under the placeholder index path, with a
// filter that leaves a marker and a file only its content tells changed.
// It returns the marker's path.
func filteredRepo(t *testing.T, checkout, dir, placeholder string) string {
	t.Helper()
	nested := filepath.Join(checkout, dir)
	putFile(t, filepath.Join(nested, "f.txt"), "one\n")
	gitOutput(t, nested, "init", "-q")
	gitOutput(t, nested, "add", "f.txt")
	gitOutput(t, nested, "-c", "user.name=In", "-c", "user.email=in@example.test", "commit", "-q", "-m", "nested")
	gitOutput(t, checkout, "update-index", "--add", "--cacheinfo", "160000,"+gitOutput(t, nested, "rev-parse", "HEAD")+","+placeholder)
	marker := filepath.Join(t.TempDir(), "ran")
	program := filepath.Join(t.TempDir(), "program")
	if err := os.WriteFile(program, []byte("#!/bin/sh\n/bin/touch '"+marker+"'\n/bin/cat\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	config, attributes := programKinds["filters"](program)
	for _, setting := range config {
		key, value, _ := strings.Cut(setting, "=")
		gitOutput(t, nested, "config", key, value)
	}
	putFile(t, filepath.Join(nested, ".git", "info", "attributes"), attributes)
	putFile(t, filepath.Join(nested, "f.txt"), "two\n")
	later := time.Now().Add(time.Hour)
	if err := os.Chtimes(filepath.Join(nested, "f.txt"), later, later); err != nil {
		t.Fatal(err)
	}
	return marker
}

// editIndex rewrites the index path entry named from, of the same length,
// to the name to at the given stage, and seals the index again.
func editIndex(t *testing.T, checkout, from, to string, stage uint16) {
	t.Helper()
	file := filepath.Join(checkout, ".git", "index")
	data, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	at := bytes.Index(data, []byte(from+"\x00"))
	if at < 2 || len(from) != len(to) {
		t.Fatalf("index entry %q not found", from)
	}
	copy(data[at:], to)
	flags := binary.BigEndian.Uint16(data[at-2:])
	binary.BigEndian.PutUint16(data[at-2:], flags&^0x3000|stage<<12)
	sum := sha1.Sum(data[:len(data)-sha1.Size])
	copy(data[len(data)-sha1.Size:], sum[:])
	if err = os.WriteFile(file, data, 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestStagingRefusesAGitlinkAtANonCanonicalPath(t *testing.T) {
	for spelling, placeholder := range map[string]string{"a//sub": "a-/sub", "./a/sub": "-/a/sub", "a/./sub": "a/-/sub"} {
		t.Run(spelling, func(t *testing.T) {
			e, checkout, run := programSession(t, nil, "", t.TempDir())
			marker := filteredRepo(t, checkout, "a/sub", placeholder)
			editIndex(t, checkout, placeholder, spelling, 0)
			startedIn := traceGit(t, e, "")
			err := e.writeSnapshotTreeOnce(t, run, checkout)
			if err == nil || !strings.Contains(err.Error(), "canonical") {
				t.Fatalf("snapshot = %v, want a refusal of the path", err)
			}
			if _, statErr := os.Stat(marker); statErr == nil {
				t.Fatal("staging ran a program the nested repository configures")
			}
			startedIn(t, filepath.Join(checkout, "a", "sub"))
		})
	}
}

func TestStagingRefusesAGitlinkStagedAndInConflict(t *testing.T) {
	e, checkout, run := programSession(t, nil, "", t.TempDir())
	marker := filteredRepo(t, checkout, "inner", "inner")
	nestedVariants["refs linked inside .git"](t, filepath.Join(checkout, "inner", ".git"))
	gitOutput(t, checkout, "update-index", "--add", "--cacheinfo", "160000,"+gitOutput(t, checkout, "rev-parse", "HEAD")+",innes")
	editIndex(t, checkout, "innes", "inner", 2)
	startedIn := traceGit(t, e, "")
	err := e.writeSnapshotTreeOnce(t, run, checkout)
	if err == nil || !strings.Contains(err.Error(), "in conflict") {
		t.Fatalf("snapshot = %v, want a refusal of the index", err)
	}
	if _, statErr := os.Stat(marker); statErr == nil {
		t.Fatal("staging ran a program the nested repository configures")
	}
	startedIn(t, filepath.Join(checkout, "inner"))
}

func TestAFolderSwappedBeforeStagingRunsNothing(t *testing.T) {
	e, checkout, run := programSession(t, nil, "", t.TempDir())
	marker := filteredRepo(t, checkout, "swapped.real", "swapped")
	swapped := filepath.Join(checkout, "swapped")
	if err := os.Symlink("swapped.real/f.txt", swapped); err != nil {
		t.Fatal(err)
	}
	swap := "case \" $* \" in *\" add \"*) /bin/rm -f '" + swapped + "' && /bin/mv '" + swapped + ".real' '" + swapped + "';; esac"
	startedIn := traceGit(t, e, swap)
	if err := e.writeSnapshotTreeOnce(t, run, checkout); err != nil {
		t.Fatalf("snapshot: %v", err)
	}
	if info, err := os.Lstat(swapped); err != nil || !info.IsDir() {
		t.Fatalf("the wrapper did not swap the folder in: %v", err)
	}
	if _, err := os.Stat(marker); err == nil {
		t.Fatal("staging ran a program the nested repository configures")
	}
	startedIn(t, swapped)
}

// TestStagingAGitlinkPathMatchesGitAdd replaces gitlinks the fork point
// holds with a link, a file with the exec bit, a file under a text
// attribute, and nothing, and checks that staging records each as plain
// git add -A does on a copy of the checkout.
func TestStagingAGitlinkPathMatchesGitAdd(t *testing.T) {
	stageGitlinkReplacements(t, false)
	t.Run("without attribute source", func(t *testing.T) {
		stageGitlinkReplacements(t, true)
	})
}

func stageGitlinkReplacements(t *testing.T, legacy bool) {
	t.Helper()
	e := newUnitEngine(t)
	seedEvidenceWorkspace(t, e, "ws-replaced")
	repo, err := e.existingRepoPath("ws-replaced")
	if err != nil {
		t.Fatal(err)
	}
	src := t.TempDir()
	gitOutput(t, src, "clone", "-q", repo, ".")
	putFile(t, filepath.Join(src, ".gitattributes"), "text.txt text eol=crlf\n")
	putFile(t, filepath.Join(src, "sub", ".gitattributes"), "nested.txt text eol=crlf\n")
	gitOutput(t, src, "add", ".gitattributes", "sub/.gitattributes")
	paths := []string{"link", "exec", "text.txt", "sub/nested.txt", "gone"}
	for _, name := range paths {
		gitOutput(t, src, "update-index", "--add", "--cacheinfo", "160000,"+gitOutput(t, src, "rev-parse", "HEAD")+","+name)
	}
	gitOutput(t, src, "-c", "user.name=Main", "-c", "user.email=main@example.test", "commit", "-q", "-m", "gitlinks")
	gitOutput(t, src, "push", "-q", "origin", "main")
	run := domain.RunID("run-replaced")
	checkout, _, err := e.CreateRunCheckout(t.Context(), "ws-replaced", run, "main", "a task", "")
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range paths {
		if err = os.RemoveAll(filepath.Join(checkout, name)); err != nil {
			t.Fatal(err)
		}
	}
	if err = os.Symlink("target", filepath.Join(checkout, "link")); err != nil {
		t.Fatal(err)
	}
	putFile(t, filepath.Join(checkout, "exec"), "#!/bin/sh\n")
	if err = os.Chmod(filepath.Join(checkout, "exec"), 0o755); err != nil {
		t.Fatal(err)
	}
	putFile(t, filepath.Join(checkout, "text.txt"), "a\r\nb\r\n")
	putFile(t, filepath.Join(checkout, "sub", "nested.txt"), "a\r\nb\r\n")
	copied := filepath.Join(t.TempDir(), "copy")
	if out, cpErr := exec.Command("cp", "-a", checkout, copied).CombinedOutput(); cpErr != nil {
		t.Fatalf("cp: %v\n%s", cpErr, out)
	}
	gitOutput(t, copied, "add", "-A")
	if legacy {
		putFile(t, filepath.Join(checkout, ".gitattributes"), "* -text\n")
		putFile(t, filepath.Join(checkout, "sub", ".gitattributes"), "* -text\n")
		gitOutput(t, checkout, "add", ".gitattributes", "sub/.gitattributes")
		useGitWrapper(t, e, filepath.Join(t.TempDir(), "git"), `unset GIT_ATTR_SOURCE
case "$*" in *--attr-source=*) exit 129;; esac`)
	}
	lock := e.snapshotLock(run)
	lock.Lock()
	tree, err := e.writeSnapshotTreeLocked(t.Context(), run, checkout)
	lock.Unlock()
	if err != nil {
		t.Fatalf("snapshot: %v", err)
	}
	store, err := e.snapshotStorePath(run)
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range paths {
		want := ""
		if fields := strings.Fields(gitOutput(t, copied, "ls-files", "-s", "--", name)); len(fields) == 4 {
			want = fields[0] + " " + fields[1]
		}
		got := ""
		if fields := strings.Fields(gitOutput(t, store, "ls-tree", tree, "--", name)); len(fields) == 4 {
			got = fields[0] + " " + fields[2]
		}
		if got != want {
			t.Errorf("%s: staging records %q, git add -A %q", name, got, want)
		}
	}
}
