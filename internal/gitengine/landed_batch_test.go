package gitengine

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

// refuseBatches has every merge-tree --stdin of e refused as a git without
// the option refuses it, until the test calls what it returns.
func refuseBatches(t *testing.T, e *Engine) (restore func()) {
	t.Helper()
	return withBatchGit(t, e, "exit 129")
}

// withBatchGit has e run script, sh that sees git's arguments, in place of
// git merge-tree --stdin.
func withBatchGit(t *testing.T, e *Engine, script string) (restore func()) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "git")
	body := "#!/bin/sh\nfor a in \"$@\"; do\nif [ \"$a\" = --stdin ]; then\n" + script + "\nfi\ndone\nexec git \"$@\"\n"
	// A process forked while the file is open to write would hold it busy.
	syscall.ForkLock.RLock()
	err := os.WriteFile(path, []byte(body), 0o755)
	syscall.ForkLock.RUnlock()
	if err != nil {
		t.Fatal(err)
	}
	was := e.cfg.GitPath
	e.cfg.GitPath = path
	return func() { e.cfg.GitPath = was }
}

// longMain puts commits on main that each write a.txt, the one numbered hit,
// if any, as the branch work has it, and returns them with work's commit.
func longMain(t *testing.T, r *landedRepo, commits, hit int) (work string, history []string) {
	t.Helper()
	work = r.branch("work", "main", map[string]string{"a.txt": "work\n"})
	r.git("push", "-q", r.repo, "refs/heads/*:refs/heads/*")
	var in strings.Builder
	for i := 1; i <= commits; i++ {
		text := fmt.Sprintf("change %d\n", i)
		if i == hit {
			text = "work\n"
		}
		fmt.Fprintf(&in, "commit refs/heads/main\ncommitter T <t@example.invalid> %d +0000\ndata 2\nm\n", 1700000000+i)
		if i == 1 {
			in.WriteString("from refs/heads/main^0\n")
		}
		fmt.Fprintf(&in, "M 100644 inline a.txt\ndata %d\n%s\n", len(text), text)
	}
	cmd := exec.CommandContext(t.Context(), "git", "-C", r.repo, "fast-import", "--quiet")
	cmd.Stdin, cmd.Env = strings.NewReader(in.String()), r.e.gitEnv()
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git fast-import: %v: %s", err, out)
	}
	out, err := r.e.git(t.Context(), r.repo, "rev-list", "--reverse", work+"^..main")
	if err != nil {
		t.Fatal(err)
	}
	history = strings.Fields(out)
	if len(history) != commits {
		t.Fatalf("main has %d new commits, want %d", len(history), commits)
	}
	return work, history
}

func TestLandedInAnyPartOfABatch(t *testing.T) {
	t.Parallel()
	const commits = 60
	// The first batch is commits 1 to 16, the next 17 to 48.
	for _, hit := range []int{0, 1, 9, 16, 17, 30, 48, 59, 60} {
		t.Run(fmt.Sprint(hit), func(t *testing.T) {
			t.Parallel()
			r := newLandedRepo(t, map[string]string{"a.txt": "one\n"})
			work, _ := longMain(t, r, commits, hit)
			for _, how := range []string{"in batches", "one by one"} {
				r.e.landed.seen = nil
				restore := func() {}
				if how == "one by one" {
					restore = refuseBatches(t, r.e)
				}
				got, err := r.e.Landed(t.Context(), landedWS, "main", work, "")
				restore()
				if err != nil || got != (hit > 0) {
					t.Errorf("%s: landed = %v, %v, want %v", how, got, err, hit > 0)
				}
			}
		})
	}
}

// A walk its caller stops keeps the batches it finished, and the next one
// goes on after them.
func TestLandedKeepsTheBatchesBeforeItsTimeEnds(t *testing.T) {
	t.Parallel()
	r := newLandedRepo(t, map[string]string{"a.txt": "one\n"})
	work, history := longMain(t, r, 60, 55)
	dir := t.TempDir()
	restore := withBatchGit(t, r.e, fmt.Sprintf("if [ -e %[1]q/first ]; then : > %[1]q/second; exec sleep 60; fi\n: > %[1]q/first", dir))
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	go func() {
		for ctx.Err() == nil {
			if _, err := os.Stat(filepath.Join(dir, "second")); err == nil {
				cancel()
				return
			}
			time.Sleep(5 * time.Millisecond)
		}
	}()
	if got, err := r.e.Landed(ctx, landedWS, "main", work, ""); err != nil || got {
		t.Fatalf("a walk cut short = %v, %v, want not landed and no error", got, err)
	}
	if ctx.Err() == nil {
		t.Fatal("the walk ended before its second batch")
	}
	restore()
	var through string
	for _, seen := range r.e.landed.seen {
		through = seen.through
	}
	if through != history[landedBatchFirst-1] {
		t.Errorf("remembered through %q, want the last commit of the first batch, %s", through, history[landedBatchFirst-1])
	}
	if got, err := r.e.Landed(t.Context(), landedWS, "main", work, ""); err != nil || !got {
		t.Fatalf("the next walk = %v, %v, want landed", got, err)
	}
}

// A batch that ends early, however git exits, is an error and is tried again.
func TestLandedFailsOnABatchCutShort(t *testing.T) {
	t.Parallel()
	for name, script := range map[string]string{
		"git fails":        "git \"$@\" | head -c 200; exit 128",
		"answers missing":  "git \"$@\" | head -c 220; exit 0",
		"nothing answered": "exit 0",
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			r := newLandedRepo(t, map[string]string{"a.txt": "one\n"})
			work, _ := longMain(t, r, 20, 0)
			restore := withBatchGit(t, r.e, script)
			got, err := r.e.Landed(t.Context(), landedWS, "main", work, "")
			restore()
			if err == nil || got {
				t.Fatalf("landed = %v, %v, want an error", got, err)
			}
			for key, seen := range r.e.landed.seen {
				if tip := readRefBestEffort(t.Context(), r.e, r.repo, "refs/heads/main"); seen.through == tip {
					t.Errorf("%+v is remembered as looked at to the end", key)
				}
			}
			if got, err = r.e.Landed(t.Context(), landedWS, "main", work, ""); err != nil || got {
				t.Fatalf("the next walk = %v, %v, want not landed and no error", got, err)
			}
		})
	}
}
