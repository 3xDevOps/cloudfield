package gitengine

import (
	"context"
	"errors"
	"maps"
	"strings"
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
)

func TestCompareSnapshots(t *testing.T) {
	t.Parallel()
	e := newUnitEngine(t)
	ctx := t.Context()
	git := func(store, input string, args ...string) string {
		t.Helper()
		out, err := e.gitInput(ctx, store, e.gitEnv("user.name=T", "user.email=t@example.invalid"), []byte(input), args...)
		if err != nil {
			t.Fatal(err)
		}
		return out
	}
	store := func(run domain.RunID) string {
		t.Helper()
		dir, err := e.snapshotStorePath(run)
		if err != nil {
			t.Fatal(err)
		}
		git("", "", "init", "--bare", "-q", dir)
		return dir
	}
	tree := func(store string, files map[string]string) string {
		t.Helper()
		var entries strings.Builder
		for name, body := range files {
			blob := git(store, body, "hash-object", "-w", "--stdin")
			entries.WriteString("100644 blob " + blob + "\t" + name + "\x00")
		}
		return git(store, entries.String(), "mktree", "-z")
	}
	left, right := store("one"), store("two")
	const clean = ":(glob)* a\tfile\n"
	base := tree(left, map[string]string{clean: "a\nb\nc\nd\n", "edit": "base\n", "remove": "delete?\n", "shared": "before\n", "unchanged": "same\n"})
	commit := git(left, "", "commit-tree", base, "-m", "base")
	l := tree(left, map[string]string{clean: "first\nb\nc\nd\n", "edit": "left\n", "add": "one\n", "shared": "after\n", "unchanged": "same\n"})
	r := tree(right, map[string]string{clean: "a\nb\nc\nlast\n", "edit": "right\n", "add": "two\n", "remove": "keep\n", "shared": "after\n", "unchanged": "same\n"})
	git(left, "", "update-ref", snapshotPublishedRef, l)
	git(right, "", "update-ref", snapshotPublishedRef, r)
	paths := []string{clean, "edit", "add", "remove", "shared", "unchanged", "missing"}
	want := map[string]string{clean: "info", "edit": "conflict", "add": "conflict", "remove": "conflict", "shared": "info"}
	beforeLeft, beforeRight := git(left, "", "count-objects", "-v"), git(right, "", "count-objects", "-v")
	for _, from := range []string{commit, base} {
		got, err := e.CompareSnapshots(ctx, "one", "two", from, l, r, paths)
		if err != nil || !maps.Equal(got, want) {
			t.Errorf("comparison from %s: %v, %v; want %v", from, got, err, want)
		}
	}
	if _, err := e.CompareSnapshots(ctx, "one", "two", base, base, r, paths); !errors.Is(err, ErrSnapshotTreeMissing) {
		t.Errorf("accepted an unrecorded tree: %v", err)
	}
	if _, err := e.CompareSnapshots(ctx, "one", "two", "HEAD", l, r, paths); !errors.Is(err, ErrInvalidObjectID) {
		t.Errorf("invalid base: %v", err)
	}
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := e.CompareSnapshots(cancelled, "one", "two", base, l, r, paths); !errors.Is(err, context.Canceled) {
		t.Errorf("cancelled comparison: %v", err)
	}
	if git(left, "", "count-objects", "-v") != beforeLeft || git(right, "", "count-objects", "-v") != beforeRight {
		t.Error("comparison wrote objects to a session's store")
	}
	base = tree(left, map[string]string{"binary": "\x00old", "text": "head\ntail\n"})
	var tip string
	for _, dir := range []string{left, right} {
		tip = tree(dir, map[string]string{"new": "same", "binary": "\x00new", "text": "head\ninsert\ntail\n"})
		git(dir, "", "update-ref", snapshotPublishedRef, tip)
	}
	got, err := e.CompareSnapshots(ctx, "one", "two", base, tip, tip, []string{"new", "absent", "binary", "text"})
	if err != nil || !maps.Equal(got, map[string]string{"new": "info", "text": "info", "binary": "info"}) {
		t.Fatalf("identical additions: %v, %v", got, err)
	}
}
