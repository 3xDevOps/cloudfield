package gitengine

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/domain"
)

func TestLanded(t *testing.T) {
	t.Parallel()
	e := newUnitEngine(t)
	ctx := context.Background()
	ws := domain.WorkspaceID("ws-landed")
	repo, err := e.InitWorkspaceRepo(ctx, ws)
	if err != nil {
		t.Fatal(err)
	}
	work := t.TempDir()
	git := func(args ...string) string {
		t.Helper()
		out, err := e.git(ctx, work, args...)
		if err != nil {
			t.Fatal(err)
		}
		return out
	}
	write := func(name, body string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(work, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	commit := func(message string) string {
		t.Helper()
		git("add", "-A")
		git("commit", "-q", "--allow-empty", "-m", message)
		return git("rev-parse", "HEAD")
	}
	push := func() {
		t.Helper()
		git("push", "-q", "--force", repo, "refs/heads/*:refs/heads/*")
	}
	landed := func(tip string) bool {
		t.Helper()
		got, err := e.Landed(ctx, ws, "main", tip, "")
		if err != nil {
			t.Fatal(err)
		}
		return got
	}

	git("init", "-q", "-b", "main")
	git("config", "user.name", "T")
	git("config", "user.email", "t@example.invalid")
	write("a.txt", "one\n")
	write("b.txt", "one\n")
	fork := commit("base")

	git("switch", "-q", "-c", "feature")
	write("a.txt", "one\ntwo\n")
	commit("first half")
	write("c.txt", "new\n")
	feature := commit("second half")

	git("switch", "-q", "-c", "other", fork)
	write("b.txt", "other\n")
	other := commit("unrelated work")

	git("switch", "-q", "main")
	write("b.txt", "one\nmain moved\n")
	commit("main moves on")
	push()
	if landed(feature) {
		t.Fatal("a branch nothing merged reads as landed")
	}
	if !landed(fork) {
		t.Fatal("a commit in the base branch's history reads as not landed")
	}
	objects := func() string {
		t.Helper()
		out, err := e.git(ctx, repo, "count-objects", "-v")
		if err != nil {
			t.Fatal(err)
		}
		return out
	}
	before := objects()
	if landed(other) {
		t.Fatal("a branch that conflicts with the base reads as landed")
	}
	if after := objects(); after != before {
		t.Fatalf("the walk left objects in the repository:\n%s\nbefore:\n%s", after, before)
	}

	git("merge", "-q", "--squash", "feature")
	commit("squash feature (#1)")
	// A later commit rewrites what the squash brought, so only the squash
	// commit itself still shows the work.
	write("a.txt", "rewritten\n")
	commit("rewrite a")
	push()
	if !landed(feature) {
		t.Fatal("a squash-merged branch reads as not landed")
	}

	write("old.txt", strings.Repeat("context\n", 20)+"old\n")
	commit("before the rename")
	git("switch", "-q", "-c", "patch")
	write("old.txt", strings.Repeat("context\n", 20)+"patch\n")
	patch := commit("change the old file")
	git("switch", "-q", "main")
	git("mv", "old.txt", "new.txt")
	commit("rename upstream")
	git("merge", "-q", "--squash", "patch")
	commit("squash after the rename")
	write("new.txt", strings.Repeat("context\n", 20)+"later\n")
	commit("rewrite the patched line")
	push()
	if !landed(patch) {
		t.Fatal("a squash under the new name reads as not landed")
	}

	git("switch", "-q", "-c", "noop", fork)
	noop := commit("changes nothing")
	git("switch", "-q", "main")
	push()
	if !landed(noop) {
		t.Fatal("a branch with no changes reads as not landed")
	}

	if got, err := e.Landed(ctx, "ws-none", "main", feature, ""); err != nil || got {
		t.Fatalf("Landed in a workspace with no repository = %v, %v", got, err)
	}
	if got, err := e.Landed(ctx, ws, "main", "0123456789012345678901234567890123456789", ""); err != nil || got {
		t.Fatalf("Landed of a commit the server does not have = %v, %v", got, err)
	}
}

// A subsession forks from its parent's branch, so asked of main its commit
// also carries the parent's work. What it undid of that work is nothing new
// to main, and only since tells that main never took the undo.
func TestLandedSinceNeedsTheWorksOwnChange(t *testing.T) {
	t.Parallel()
	e := newUnitEngine(t)
	ctx := context.Background()
	ws := domain.WorkspaceID("ws-since")
	repo, err := e.InitWorkspaceRepo(ctx, ws)
	if err != nil {
		t.Fatal(err)
	}
	work := t.TempDir()
	git := func(args ...string) string {
		t.Helper()
		out, gitErr := e.git(ctx, work, args...)
		if gitErr != nil {
			t.Fatal(gitErr)
		}
		return out
	}
	commit := func(message string, files map[string]string) string {
		t.Helper()
		for name, body := range files {
			if writeErr := os.WriteFile(filepath.Join(work, name), []byte(body), 0o644); writeErr != nil {
				t.Fatal(writeErr)
			}
		}
		git("add", "-A")
		git("commit", "-q", "-m", message)
		return git("rev-parse", "HEAD")
	}
	git("init", "-q", "-b", "main")
	git("config", "user.name", "T")
	git("config", "user.email", "t@example.invalid")
	commit("base", map[string]string{"a.txt": "one\n", "b.txt": "one\n"})
	git("switch", "-q", "-c", "parent")
	parent := commit("parent", map[string]string{"a.txt": "two\n", "b.txt": "two\n"})
	git("switch", "-q", "-c", "undo-all")
	undoAll := commit("undo both", map[string]string{"a.txt": "one\n", "b.txt": "one\n"})
	git("switch", "-q", "-c", "undo-one", parent)
	undoOne := commit("undo a", map[string]string{"a.txt": "one\n"})
	git("switch", "-q", "-c", "adds", parent)
	adds := commit("add c", map[string]string{"c.txt": "new\n"})
	landed := func(tip string) bool {
		t.Helper()
		git("push", "-q", "--force", repo, "refs/heads/*:refs/heads/*")
		got, landedErr := e.Landed(ctx, ws, "main", tip, parent)
		if landedErr != nil {
			t.Fatal(landedErr)
		}
		return got
	}
	if landed(undoAll) {
		t.Fatal("undoing work main never had reads as landed")
	}
	git("switch", "-q", "main")
	git("merge", "-q", "--squash", "parent")
	commit("squash parent", nil)
	if landed(undoOne) || landed(undoAll) {
		t.Fatal("main took the parent's change and not its undo, which reads as landed")
	}
	if landed(adds) {
		t.Fatal("a file main does not have reads as landed")
	}
	git("merge", "-q", "--squash", "adds")
	commit("squash adds", nil)
	commit("main moves on", map[string]string{"a.txt": "three\n", "c.txt": "newer\n"})
	if !landed(adds) {
		t.Fatal("squash-merged work over a squash-merged parent reads as not landed")
	}
	git("merge", "-q", "-s", "ours", "-m", "take the history", "undo-one")
	if !landed(undoOne) {
		t.Fatal("a commit in the base branch's history reads as not landed")
	}
}

func TestLandedAnswersNotLandedWhenItsTimeEnds(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	// A git that takes a second to list what a branch changed.
	slow := filepath.Join(dir, "git")
	script := "#!/bin/sh\nfor a in \"$@\"; do [ \"$a\" = --name-only ] && sleep 1; done\nexec git \"$@\"\n"
	if err := os.WriteFile(slow, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	e, err := newConfiguredEngine(Config{ReposDir: filepath.Join(dir, "repos"), CheckoutsDir: filepath.Join(dir, "checkouts"), GitPath: slow})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = e.Close() })
	ctx := context.Background()
	ws := domain.WorkspaceID("ws-slow")
	repo, err := e.InitWorkspaceRepo(ctx, ws)
	if err != nil {
		t.Fatal(err)
	}
	work := t.TempDir()
	for _, args := range [][]string{
		{"init", "-q", "-b", "main"}, {"config", "user.name", "T"}, {"config", "user.email", "t@example.invalid"},
		{"commit", "-q", "--allow-empty", "-m", "base"}, {"switch", "-q", "-c", "feature"}, {"commit", "-q", "--allow-empty", "-m", "work"},
		{"switch", "-q", "main"}, {"commit", "-q", "--allow-empty", "-m", "main moves on"}, {"push", "-q", repo, "refs/heads/*:refs/heads/*"},
	} {
		if _, err = e.git(ctx, work, args...); err != nil {
			t.Fatal(err)
		}
	}
	tip, err := e.git(ctx, work, "rev-parse", "feature")
	if err != nil {
		t.Fatal(err)
	}
	short, cancel := context.WithTimeout(ctx, 200*time.Millisecond)
	defer cancel()
	if got, err := e.Landed(short, ws, "main", tip, ""); err != nil || got {
		t.Fatalf("Landed past its time = %v, %v, want not landed and no error", got, err)
	}
	if got, err := e.Landed(ctx, ws, "main", tip, ""); err != nil || !got {
		t.Fatalf("Landed with time = %v, %v, want an empty branch landed", got, err)
	}
}
