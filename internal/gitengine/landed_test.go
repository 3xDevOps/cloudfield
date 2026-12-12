package gitengine

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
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
		got, err := e.Landed(ctx, ws, "main", tip)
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

	git("switch", "-q", "-c", "noop", fork)
	noop := commit("changes nothing")
	git("switch", "-q", "main")
	push()
	if !landed(noop) {
		t.Fatal("a branch with no changes reads as not landed")
	}

	if got, err := e.Landed(ctx, "ws-none", "main", feature); err != nil || got {
		t.Fatalf("Landed in a workspace with no repository = %v, %v", got, err)
	}
	if got, err := e.Landed(ctx, ws, "main", "0123456789012345678901234567890123456789"); err != nil || got {
		t.Fatalf("Landed of a commit the server does not have = %v, %v", got, err)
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
	if got, err := e.Landed(short, ws, "main", tip); err != nil || got {
		t.Fatalf("Landed past its time = %v, %v, want not landed and no error", got, err)
	}
	if got, err := e.Landed(ctx, ws, "main", tip); err != nil || !got {
		t.Fatalf("Landed with time = %v, %v, want an empty branch landed", got, err)
	}
}

func TestLandedNamedBySquash(t *testing.T) {
	t.Parallel()
	e := newUnitEngine(t)
	ctx := context.Background()
	ws := domain.WorkspaceID("ws-named")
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
	landed := func(tip string) bool {
		t.Helper()
		git("push", "-q", "--force", repo, "refs/heads/*:refs/heads/*")
		got, err := e.Landed(ctx, ws, "main", tip)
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
	commit("base")

	// The session stops; its pull request takes more commits elsewhere
	// that rewrite some of its lines, and is squashed.
	git("switch", "-q", "-c", "session")
	write("a.txt", "keep\ndraft\nlist\n")
	commit("feat: keep a draft")
	write("b.txt", "drop\nlaunched\n")
	session := commit("fix: drop a launched draft")
	git("switch", "-q", "-c", "pr")
	write("a.txt", "keep\ndraft\nlist, reviewed\n")
	write("c.txt", "images\n")
	commit("fix: collapse a form with images")

	git("switch", "-q", "main")
	write("a.txt", "reused\n")
	commit("feat: keep a draft")
	if landed(session) {
		t.Fatal("an unrelated commit reusing one subject reads as the session's work landed")
	}
	write("a.txt", "other\n")
	write("b.txt", "other\n")
	commit("chore: tidy\n\n* feat: keep a draft\n\n* fix: drop a launched draft")
	if landed(session) {
		t.Fatal("a commit naming every subject over other lines reads as landed")
	}
	write("a.txt", "one\n")
	write("b.txt", "one\n")
	commit("revert tidy")
	git("merge", "-q", "--squash", "-X", "theirs", "pr")
	commit("feat: keep a draft (#7)\n\n* feat: keep a draft\n\nbody\n\n* fix: drop a launched draft\n\n* fix: collapse a form with images")
	if !landed(session) {
		t.Fatal("a squash naming every session commit reads as not landed")
	}

	// The session goes on after the squash, for another pull request.
	git("switch", "-q", "session")
	write("a.txt", "keep\ndraft\nlist\nmore\n")
	if landed(commit("feat: a second pull request")) {
		t.Fatal("work committed after the squash reads as landed")
	}
	git("reset", "-q", "--hard", session)
	write("b.txt", "drop\nlaunched\nagain\n")
	git("add", "-A")
	later := exec.Command("git", "-C", work, "commit", "-q", "-m", "fix: drop a launched draft")
	later.Env = append(os.Environ(), "GIT_COMMITTER_DATE="+time.Now().Add(time.Hour).Format(time.RFC3339))
	if out, err := later.CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	if landed(git("rev-parse", "HEAD")) {
		t.Fatal("work committed after the squash under a subject it lists reads as landed")
	}

	// Short or binary changes under a common subject.
	git("switch", "-q", "main")
	write("README.md", "# x\n")
	readme := commit("add readme")
	git("switch", "-q", "-c", "docs", readme)
	write("README.md", "# x\n```sh\nmake test\n```\n```go\n}\n```\n")
	docs := commit("Update README.md")
	git("switch", "-q", "-c", "logo", readme)
	write("logo.png", "\x00\x01session")
	logo := commit("Update logo.png")
	git("switch", "-q", "main")
	write("README.md", "# x\n```sh\ngo install ./cmd/x\n```\n```go\n}\n```\n")
	commit("Update README.md")
	write("logo.png", "\x00\x02other")
	commit("Update logo.png")
	if landed(docs) {
		t.Fatal("an unrelated commit with the same subject and fences reads as the session's work landed")
	}
	if landed(logo) {
		t.Fatal("an unrelated binary change with the same subject reads as the session's work landed")
	}
}
