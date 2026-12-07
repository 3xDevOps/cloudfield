package gitengine

import (
	"context"
	"os"
	"path/filepath"
	"testing"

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
	if landed(other) {
		t.Fatal("a branch that conflicts with the base reads as landed")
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
