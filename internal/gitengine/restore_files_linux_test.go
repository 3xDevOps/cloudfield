package gitengine

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
)

const restoreRun domain.RunID = "run1"

// restoring is a session checkout whose fork point has a file of each kind
// a restore handles. to is the tree of its files when it was made.
type restoring struct {
	t        *testing.T
	e        *Engine
	checkout string
	to       string
}

func newRestoring(t *testing.T) *restoring {
	t.Helper()
	e := newUnitEngine(t)
	repo, err := e.InitWorkspaceRepo(t.Context(), "ws1")
	if err != nil {
		t.Fatal(err)
	}
	s := &restoring{t: t, e: e, checkout: filepath.Join(t.TempDir(), "source")}
	runCheckoutGit(t, "", "init", "-q", "-b", "main", s.checkout)
	for name, content := range map[string]string{
		".gitattributes": "dos.txt text eol=crlf\n*.psd filter=lfs\n", ".gitignore": "build/\n",
		"keep.txt": "kept\n", "edit.txt": "one\n", "gone.txt": "gone\n", "run.sh": "#!/bin/sh\n",
		"dos.txt": "one\r\ntwo\r\n", "raw.txt": "raw\r\nmixed\n", "sub/deep/only.txt": "only\n", "art.psd": "art\n",
	} {
		s.put(name, content)
	}
	s.link("keep.txt", "link")
	s.git("add", "-A")
	s.git("commit", "-q", "-m", "first")
	s.git("push", "-q", repo, "main")
	if s.checkout, _, err = e.CreateRunCheckout(t.Context(), "ws1", restoreRun, "main", "a task", ""); err != nil {
		t.Fatal(err)
	}
	s.put("mine.txt", "not committed\n")
	s.put("edit.txt", "mine\n")
	s.put("build/out", "ignored\n")
	s.to = s.stage()
	return s
}

func (s *restoring) git(args ...string) string {
	s.t.Helper()
	return runCheckoutGit(s.t, s.checkout, append(strings.Fields(testAuthor), args...)...)
}

func (s *restoring) put(name, content string) {
	s.t.Helper()
	path := filepath.Join(s.checkout, name)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		s.t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		s.t.Fatal(err)
	}
}

func (s *restoring) link(target, name string) {
	s.t.Helper()
	s.remove(name)
	if err := os.Symlink(target, filepath.Join(s.checkout, name)); err != nil {
		s.t.Fatal(err)
	}
}

func (s *restoring) remove(name string) {
	s.t.Helper()
	if err := os.RemoveAll(filepath.Join(s.checkout, name)); err != nil {
		s.t.Fatal(err)
	}
}

func (s *restoring) chmod(name string, mode fs.FileMode) {
	s.t.Helper()
	if err := os.Chmod(filepath.Join(s.checkout, name), mode); err != nil {
		s.t.Fatal(err)
	}
}

func (s *restoring) stage() string {
	s.t.Helper()
	tree, err := s.e.CheckoutTree(s.t.Context(), restoreRun)
	if err != nil {
		s.t.Fatal(err)
	}
	return tree
}

// work changes files as an agent's turn does.
func (s *restoring) work() {
	s.t.Helper()
	s.put("edit.txt", "the agent's\n")
	s.put("dos.txt", "one\r\nthree\r\n")
	s.put("raw.txt", "raw\r\nother\r\n")
	s.put("new/in/folder.txt", "new\n")
	s.remove("gone.txt")
	s.remove("sub")
	s.chmod("run.sh", 0o755)
	s.link("edit.txt", "link")
}

// exclude has git ignore rule without recording it.
func exclude(s *restoring, rule string) {
	if err := os.WriteFile(filepath.Join(s.checkout, ".git", "info", "exclude"), []byte(rule), 0o644); err != nil {
		s.t.Fatal(err)
	}
}

// filesUnder is every path under dir but .git, with its mode and content.
func filesUnder(t *testing.T, dir string) map[string]string {
	t.Helper()
	found := map[string]string{}
	err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.Name() == ".git" {
			return fs.SkipDir
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		content := ""
		switch {
		case info.Mode()&fs.ModeSymlink != 0:
			content, err = os.Readlink(path)
		case info.Mode().IsRegular():
			var data []byte
			data, err = os.ReadFile(path)
			content = string(data)
		}
		found[strings.TrimPrefix(path, dir)] = info.Mode().String() + " " + content
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return found
}

// repo is all of the checkout's .git a restore must leave alone.
func (s *restoring) repo() string {
	s.t.Helper()
	index, err := os.ReadFile(filepath.Join(s.checkout, ".git", "index"))
	if err != nil {
		s.t.Fatal(err)
	}
	head, err := os.ReadFile(filepath.Join(s.checkout, ".git", "HEAD"))
	if err != nil {
		s.t.Fatal(err)
	}
	return string(index) + "\n" + string(head) + "\n" + s.git("for-each-ref")
}

func (s *restoring) holds(what string, want map[string]string) {
	s.t.Helper()
	got := filesUnder(s.t, s.checkout)
	if maps.Equal(got, want) {
		return
	}
	for name, content := range want {
		if got[name] != content {
			s.t.Errorf("%s: %s is %q, want %q", what, name, got[name], content)
		}
	}
	for name := range got {
		if _, ok := want[name]; !ok {
			s.t.Errorf("%s: %s should not be there", what, name)
		}
	}
	s.t.FailNow()
}

func (s *restoring) restore(from, to string) {
	s.t.Helper()
	if err := s.e.RestoreFiles(s.t.Context(), restoreRun, from, to); err != nil {
		s.t.Fatal(err)
	}
}

// planned is what a restore of s.to takes, from the files as they are.
func (s *restoring) planned() (from, to string) {
	s.t.Helper()
	from, to, err := s.e.PlanRestore(s.t.Context(), restoreRun, s.stage(), s.to)
	if err != nil {
		s.t.Fatal(err)
	}
	return from, to
}

func refusedRestore(t *testing.T, err error, reason string) {
	t.Helper()
	var refused *RestoreRefused
	if !errors.As(err, &refused) || !strings.Contains(refused.Reason, reason) {
		t.Fatalf("restore = %v, want a refusal with %q", err, reason)
	}
}

func TestRestoreFilesTakesFilesBackAndForth(t *testing.T) {
	for name, after := range map[string]func(s *restoring){
		"dirty":  func(*restoring) {},
		"staged": func(s *restoring) { s.git("add", "-A") },
		"committed": func(s *restoring) {
			s.git("add", "-A")
			s.git("commit", "-q", "-m", "the agent's")
		},
	} {
		t.Run(name, func(t *testing.T) {
			s := newRestoring(t)
			then := filesUnder(t, s.checkout)
			s.work()
			after(s)
			now, from := filesUnder(t, s.checkout), s.stage()

			// None of what a session can set up in its .git may run.
			marker := filepath.Join(t.TempDir(), "ran")
			program := "touch " + marker + "; cat"
			for _, key := range []string{"filter.planted.smudge", "filter.planted.clean", "core.fsmonitor", "core.pager"} {
				s.git("config", key, program)
			}
			if err := os.WriteFile(filepath.Join(s.checkout, ".git", "info", "attributes"), []byte("* filter=planted\n"), 0o644); err != nil {
				t.Fatal(err)
			}
			repo := s.repo()
			_ = os.Remove(marker)

			if before, after := s.planned(); before != from || after != s.to {
				t.Errorf("the plan is %s to %s, want the recorded %s to %s", before, after, from, s.to)
			}
			s.holds("after a plan", now)
			s.restore(from, s.to)
			s.holds("restored", then)
			s.restore(from, s.to)
			s.holds("restored again", then)
			s.put("keep.txt", "edited since\n")
			then["/keep.txt"], now["/keep.txt"] = filesUnder(t, s.checkout)["/keep.txt"], filesUnder(t, s.checkout)["/keep.txt"]
			s.restore(s.to, from)
			s.holds("undone", now)
			if _, err := os.Lstat(marker); !errors.Is(err, fs.ErrNotExist) {
				t.Errorf("a program of the session's ran: %v", err)
			}
			if s.repo() != repo {
				t.Error("HEAD, a ref or the index changed")
			}
		})
	}
}

func TestRestoreFilesTakesChangedIgnoreRulesBackAndForth(t *testing.T) {
	for name, work := range map[string]func(s *restoring){
		"rules and files the agent wrote": func(s *restoring) {
			s.put("app/.gitignore", "dist/\n")
			s.put("app/dist/out.js", "built\n")
			s.put("app/main.js", "main\n")
			s.put(".gitignore", "build/\n*.cache\n")
			s.put(":odd *.txt", "odd\n")
		},
		"a deleted file": func(s *restoring) {
			s.put(".gitignore", "build/\n*.cache\n")
			s.remove("gone.txt")
		},
	} {
		t.Run(name, func(t *testing.T) {
			s := newRestoring(t)
			then := filesUnder(t, s.checkout)
			work(s)
			now := filesUnder(t, s.checkout)
			from, to := s.planned()
			// What the new rules ignore was never recorded, and stays.
			for _, kept := range []string{"/app", "/app/dist", "/app/dist/out.js"} {
				if content, ok := now[kept]; ok {
					then[kept] = content
				}
			}
			s.restore(from, to)
			s.holds("restored", then)
			s.restore(to, from)
			s.holds("undone", now)
		})
	}
}

// A file git ignored when the tree to restore was recorded may be older than
// it, whatever let git record the file since.
func TestRestoreFilesKeepsWhatWasIgnored(t *testing.T) {
	for name, c := range map[string]struct {
		kept string
		work func(s *restoring)
	}{
		"added by force": {"/build/out", func(s *restoring) { s.git("add", "-f", "build/out") }},
		"committed by force": {"/build/out", func(s *restoring) {
			s.git("add", "-f", "build/out")
			s.git("commit", "-q", "-m", "out")
		}},
		"no longer ignored": {"/build/out", func(s *restoring) { s.put(".gitignore", "") }},
		"ignored by the exclude file": {"/:top.log", func(s *restoring) {
			exclude(s, "*.log\n")
			s.put("sub/.gitignore", "*.tmp\n!*.log\n")
			s.put(":top.log", "older\n")
			s.to = s.stage()
			s.put(".gitignore", "build/\n!*.log\n")
		}},
	} {
		t.Run(name, func(t *testing.T) {
			s := newRestoring(t)
			c.work(s)
			s.put("new.txt", "new\n")
			changed := filesUnder(t, s.checkout)
			from, to := s.planned()
			s.restore(from, to)
			now := filesUnder(t, s.checkout)
			if _, there := now["/new.txt"]; there || now[c.kept] != changed[c.kept] || now[c.kept] == "" {
				t.Fatalf("after the restore %s is %q and new.txt %q", c.kept, now[c.kept], now["/new.txt"])
			}
			// A build may write it again before the undo.
			s.put(c.kept, "again\n")
			changed[c.kept] = filesUnder(t, s.checkout)[c.kept]
			s.restore(to, from)
			s.holds("undone", changed)
		})
	}
}

// An undo removes what the restore brought and nothing else, whatever the
// ignore rules say of it.
func TestUndoneRestoreLeavesWhatItDidNotBring(t *testing.T) {
	for name, work := range map[string]func(s *restoring){
		"an ignored file the agent deleted": func(s *restoring) { s.remove("build") },
		"a file the agent deleted and had git ignore": func(s *restoring) {
			s.remove("gone.txt")
			s.put(".gitignore", "build/\ngone.txt\n")
		},
		"a file the agent had git forget": func(s *restoring) {
			s.git("rm", "-q", "--cached", "gone.txt")
			s.put(".gitignore", "build/\ngone.txt\n")
		},
	} {
		t.Run(name, func(t *testing.T) {
			s := newRestoring(t)
			s.git("add", "-f", "build/out")
			s.git("commit", "-q", "-m", "out")
			s.to = s.stage()
			then := filesUnder(t, s.checkout)
			work(s)
			now := filesUnder(t, s.checkout)
			from, to := s.planned()
			s.restore(from, to)
			s.holds("restored", then)
			s.restore(to, from)
			s.holds("undone", now)
		})
	}
}

func TestCheckoutTreeStopsWaitingWithItsContext(t *testing.T) {
	s := newRestoring(t)
	lock := s.e.snapshotLock(restoreRun)
	lock.Lock()
	defer lock.Unlock()
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Millisecond)
	defer cancel()
	if _, err := s.e.CheckoutTree(ctx, restoreRun); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("a tree behind the snapshot lock = %v, want the deadline", err)
	}
}

func TestRestoreFilesFinishesAHalfWrittenRestore(t *testing.T) {
	for _, undo := range []bool{false, true} {
		s := newRestoring(t)
		then := filesUnder(t, s.checkout)
		s.work()
		now, from := filesUnder(t, s.checkout), s.stage()
		s.put("dos.txt", "one\r\ntwo\r\n")
		s.put("gone.txt", "gone\n")
		s.remove("new")
		s.link("keep.txt", "link")
		if undo {
			s.restore(s.to, from)
			s.holds("undone", now)
		} else {
			s.restore(from, s.to)
			s.holds("finished", then)
		}
	}
}

// A server that died between a file's two renames left it aside.
func TestRestoreFilesWritesAFileThatIsMissing(t *testing.T) {
	for _, undo := range []bool{false, true} {
		s := newRestoring(t)
		then := filesUnder(t, s.checkout)
		s.work()
		now := filesUnder(t, s.checkout)
		from, to := s.planned()
		s.remove("edit.txt")
		if undo {
			s.restore(to, from)
			s.holds("undone", now)
		} else {
			s.restore(from, to)
			s.holds("finished", then)
		}
	}
}

func TestRestoreFilesRefusals(t *testing.T) {
	// conflict makes two commits that change edit.txt on two branches.
	conflict := func(s *restoring) {
		s.git("checkout", "-q", "-b", "other")
		s.git("commit", "-q", "-am", "other")
		s.git("checkout", "-q", "-b", "ours", "HEAD~1")
		s.put("edit.txt", "ours\n")
		s.git("commit", "-q", "-am", "ours")
		s.put("edit.txt", "ours again\n")
		s.git("commit", "-q", "-am", "ours again")
	}
	fails := func(s *restoring, args ...string) {
		cmd := exec.Command("git", append(strings.Fields(testAuthor), args...)...)
		cmd.Dir, cmd.Env = s.checkout, append(os.Environ(), "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=/dev/null", "GIT_EDITOR=true")
		if out, err := cmd.CombinedOutput(); err == nil {
			s.t.Fatalf("git %v did not stop: %s", args, out)
		}
	}

	for name, c := range map[string]struct {
		// work runs before the current files are recorded, late after.
		work, late func(s *restoring)
		reason     string
	}{
		"another repository": {work: func(s *restoring) {
			runCheckoutGit(s.t, s.checkout, "init", "-q", "inner")
			runCheckoutGit(s.t, filepath.Join(s.checkout, "inner"), append(strings.Fields(testAuthor), "commit", "-q", "--allow-empty", "-m", "inner")...)
		}, reason: "submodule"},
		"merge":       {work: func(s *restoring) { conflict(s); fails(s, "merge", "other") }, reason: "a merge is in progress"},
		"rebase":      {work: func(s *restoring) { conflict(s); fails(s, "rebase", "other") }, reason: "a rebase is in progress"},
		"cherry-pick": {work: func(s *restoring) { conflict(s); fails(s, "cherry-pick", "other") }, reason: "a cherry-pick is in progress"},
		"revert":      {work: func(s *restoring) { conflict(s); fails(s, "revert", "HEAD~1") }, reason: "a revert is in progress"},
		"bisect":      {work: func(s *restoring) { s.git("bisect", "start") }, reason: "a bisect is in progress"},
		"an ignored file in the way": {work: func(s *restoring) {
			s.remove("gone.txt")
			s.stage()
			exclude(s, "gone.txt\n")
			s.put("gone.txt", "ignored\n")
		}, reason: `"gone.txt" is in the way`},
		"a folder of ignored files in the way": {work: func(s *restoring) {
			s.remove("gone.txt")
			s.stage()
			exclude(s, "ignored\n")
			s.put("gone.txt/ignored", "ignored\n")
		}, reason: `"gone.txt" is in the way`},
		"an ignored file where a folder goes": {work: func(s *restoring) {
			s.remove("sub")
			s.stage()
			exclude(s, "sub\n")
			s.put("sub", "ignored\n")
		}, reason: `"sub/deep/only.txt" is in the way`},
		"a file that became a folder": {work: func(s *restoring) {
			s.remove("gone.txt")
			s.put("gone.txt/inside", "x\n")
		}, reason: `"gone.txt" changed between a file and a folder`},
		"a filter of the fork point": {work: func(s *restoring) { s.put("art.psd", "other\n") }, reason: `"art.psd" is stored through a git filter (lfs)`},
		"a filter the agent added": {work: func(s *restoring) {
			s.put("assets/.gitattributes", "*.bin filter=crypt\n")
			s.put("assets/a.bin", "x\n")
		}, reason: `"assets/a.bin" is stored through a git filter (crypt)`},
		"edited since": {late: func(s *restoring) { s.put("edit.txt", "newer\n") }, reason: `"edit.txt" is not as it was recorded`},
		"long ignore rules in many folders": {work: func(s *restoring) {
			rules := strings.Repeat("# a rule\n", 1<<20/9)
			for i := range 5 {
				s.put(fmt.Sprintf("rules%d/.gitignore", i), rules)
			}
		}, reason: "files are over 4 MiB together"},
		"long attributes": {work: func(s *restoring) {
			s.put("a/.gitattributes", strings.Repeat("# a rule\n", 5<<20/9))
		}, reason: "files are over 4 MiB together"},
		"mode since": {late: func(s *restoring) { s.chmod("edit.txt", 0o755) }, reason: `"edit.txt" is not as it was recorded`},
		"a pipe since": {late: func(s *restoring) {
			s.remove("edit.txt")
			if out, err := exec.Command("mkfifo", filepath.Join(s.checkout, "edit.txt")).CombinedOutput(); err != nil {
				s.t.Fatalf("mkfifo: %v: %s", err, out)
			}
		}, reason: `"edit.txt" is not as it was recorded`},
		"line endings git does not keep": {work: func(s *restoring) { s.put("dos.txt", "one\nother\r\n") }, reason: `"dos.txt" is not as it was recorded`},
	} {
		t.Run(name, func(t *testing.T) {
			s := newRestoring(t)
			if c.work == nil {
				s.work()
			} else {
				c.work(s)
			}
			from := s.stage()
			if c.late != nil {
				c.late(s)
			}
			before, repo := filesUnder(t, s.checkout), s.repo()
			refusedRestore(t, s.e.RestoreFiles(t.Context(), restoreRun, from, s.to), c.reason)
			s.holds("refused", before)
			if s.repo() != repo {
				t.Error("HEAD, a ref or the index changed")
			}
			if left, err := filepath.Glob(s.checkout + snapshotStoreSuffix + ".restore-*"); err != nil || len(left) != 0 {
				t.Errorf("scratch folders left: %v, %v", left, err)
			}
		})
	}
}

func TestRestoreFilesRefusesALostTreeAndTooMuchContent(t *testing.T) {
	s := newRestoring(t)
	err := s.e.RestoreFiles(t.Context(), restoreRun, s.to, strings.Repeat("1", 40))
	refusedRestore(t, err, "is gone")
	if err = s.e.RestoreFiles(t.Context(), restoreRun, s.to, ""); !errors.Is(err, ErrInvalidObjectID) {
		t.Fatalf("no tree = %v, want ErrInvalidObjectID", err)
	}
	s.put("big.bin", "")
	if err = os.Truncate(filepath.Join(s.checkout, "big.bin"), MaxEvidenceInputBytes+1); err != nil {
		t.Fatal(err)
	}
	// Evidence refuses the file itself; a commit's stage has no bound.
	from, _, err := s.e.StageCheckout(t.Context(), restoreRun, false)
	if err != nil {
		t.Fatal(err)
	}
	refusedRestore(t, s.e.RestoreFiles(t.Context(), restoreRun, from, s.to), `over 64 MiB together, with "big.bin"`)
}

// plan is a restore whose checks passed, for a test to change the checkout
// before it writes.
func (s *restoring) plan(from string) *restore {
	s.t.Helper()
	r, err := s.e.planRestore(s.t.Context(), restoreRun, s.checkout, from, s.to, false)
	if err != nil {
		s.t.Fatal(err)
	}
	s.t.Cleanup(r.close)
	return r
}

func TestRestoreFilesRollsBackWhenAFileChangesUnderIt(t *testing.T) {
	// The changes go in the order of their paths, so each case fails after
	// others were made.
	for name, change := range map[string]func(s *restoring){
		"an edit":               func(s *restoring) { s.put("run.sh", "edited\n") },
		"a removal":             func(s *restoring) { s.remove("run.sh") },
		"a file in the way":     func(s *restoring) { s.put("sub/deep/only.txt", "taken\n") },
		"a file for a folder":   func(s *restoring) { s.put("sub", "taken\n") },
		"a link in the way":     func(s *restoring) { s.link(s.t.TempDir(), "sub") },
		"a folder for the file": func(s *restoring) { s.remove("run.sh"); s.put("run.sh/x", "x\n") },
	} {
		t.Run(name, func(t *testing.T) {
			s := newRestoring(t)
			s.work()
			r := s.plan(s.stage())
			change(s)
			before, repo := filesUnder(t, s.checkout), s.repo()
			refusedRestore(t, r.write(t.Context()), "changed during the restore")
			s.holds("rolled back", before)
			if s.repo() != repo {
				t.Error("HEAD, a ref or the index changed")
			}
		})
	}
}

func TestRestoreFilesWritesNothingThroughALinkedFolder(t *testing.T) {
	for _, planned := range []bool{false, true} {
		s := newRestoring(t)
		s.put("sub/deep/only.txt", "the agent's\n")
		from := s.stage()
		var r *restore
		if planned {
			r = s.plan(from)
		}
		outside := t.TempDir()
		if err := os.Rename(filepath.Join(s.checkout, "sub", "deep"), filepath.Join(outside, "deep")); err != nil {
			t.Fatal(err)
		}
		s.link(outside, "sub")
		before, there := filesUnder(t, s.checkout), filesUnder(t, outside)
		if planned {
			refusedRestore(t, r.write(t.Context()), "sub/deep/only.txt")
		} else {
			refusedRestore(t, s.e.RestoreFiles(t.Context(), restoreRun, from, s.to), "sub/deep/only.txt")
		}
		s.holds("refused", before)
		if !maps.Equal(filesUnder(t, outside), there) {
			t.Error("the restore changed files outside the checkout")
		}
	}
}

func TestRestoreFilesKeepsOwnersAndPermissions(t *testing.T) {
	if os.Getuid() != 0 {
		t.Skip("only root can give files away")
	}
	s := newRestoring(t)
	s.work()
	s.chmod("edit.txt", 0o600)
	from := s.stage()
	if err := filepath.WalkDir(s.checkout, func(path string, _ fs.DirEntry, err error) error {
		return errors.Join(err, os.Lchown(path, 1234, 1235))
	}); err != nil {
		t.Fatal(err)
	}
	s.restore(from, s.to)
	for name, mode := range map[string]fs.FileMode{
		"edit.txt": 0o600, "run.sh": 0o644, "gone.txt": 0o644, "link": fs.ModeSymlink | 0o777,
		"sub": fs.ModeDir | 0o755, "sub/deep/only.txt": 0o644,
	} {
		info, err := os.Lstat(filepath.Join(s.checkout, name))
		if err != nil {
			t.Fatal(err)
		}
		if owner := ownerOf(info); info.Mode() != mode || *owner != (fileOwner{1234, 1235}) {
			t.Errorf("%s is %v of %+v, want %v of the session's user", name, info.Mode(), *owner, mode)
		}
	}
}
