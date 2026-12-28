package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/protocol"
)

func TestMemoryPullWritesTheFolder(t *testing.T) {
	export := &fakeReply{result: protocol.MemoryExportResult{Private: true, At: "2026-12-18T10:00:00Z", Files: []protocol.MemoryFile{
		{Path: "lessons/flaky-ci.md", Content: "---\nid: mem-1\n---\nretry once"},
		{Path: "private/diary.md", Content: "---\nid: mem-2\n---\na note"},
	}}}
	c := fakeControlMethods(t, map[string]*fakeReply{protocol.MethodMemoryExportFolder: export})
	dir := filepath.Join(t.TempDir(), "memory")
	var out strings.Builder
	if err := memoryPull(c, dir, true, &out); err != nil {
		t.Fatal(err)
	}
	var sent protocol.MemoryExportParams
	if err := json.Unmarshal(export.params(), &sent); err != nil || !sent.Private {
		t.Fatalf("export params = %s, %v", export.params(), err)
	}
	for path, want := range map[string]string{"lessons/flaky-ci.md": "---\nid: mem-1\n---\nretry once", "private/diary.md": "---\nid: mem-2\n---\na note"} {
		got, err := os.ReadFile(filepath.Join(dir, filepath.FromSlash(path)))
		if err != nil || string(got) != want {
			t.Fatalf("%s = %q, %v", path, got, err)
		}
	}
	if want := "wrote 2 files to " + dir + "\n"; out.String() != want {
		t.Fatalf("output %q, want %q", out.String(), want)
	}
}

func TestMemoryPullRefusesANonEmptyDir(t *testing.T) {
	c := fakeControlMethods(t, map[string]*fakeReply{})
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "notes.md"), []byte("mine"), 0o600); err != nil {
		t.Fatal(err)
	}
	err := memoryPull(c, dir, false, &strings.Builder{})
	if err == nil || err.Error() != dir+" is not empty; pull into a new folder" {
		t.Fatalf("pull into a non-empty dir = %v", err)
	}
	if got, _ := os.ReadFile(filepath.Join(dir, "notes.md")); string(got) != "mine" {
		t.Fatal("pull changed a file already there")
	}
}

func TestMemoryPullRefusesALink(t *testing.T) {
	export := &fakeReply{result: protocol.MemoryExportResult{Files: []protocol.MemoryFile{{Path: "lessons/flaky-ci.md", Content: "retry once"}}}}
	c := fakeControlMethods(t, map[string]*fakeReply{protocol.MethodMemoryExportFolder: export})
	elsewhere := t.TempDir()
	dir := filepath.Join(t.TempDir(), "memory")
	if err := os.Symlink(elsewhere, dir); err != nil {
		t.Fatal(err)
	}
	for _, given := range []string{dir, dir + "/", dir + "/."} {
		err := memoryPull(c, given, false, &strings.Builder{})
		if err == nil || err.Error() != given+" is a link; pull into a new folder" {
			t.Fatalf("pull into %s = %v", given, err)
		}
	}
	if entries, _ := os.ReadDir(elsewhere); len(entries) != 0 || export.params() != nil {
		t.Fatalf("a refused pull wrote %d entries, exported %s", len(entries), export.params())
	}
}

func TestMemoryPullThroughALinkedParent(t *testing.T) {
	export := &fakeReply{result: protocol.MemoryExportResult{Files: []protocol.MemoryFile{{Path: "lessons/flaky-ci.md", Content: "retry once"}}}}
	c := fakeControlMethods(t, map[string]*fakeReply{protocol.MethodMemoryExportFolder: export})
	elsewhere := t.TempDir()
	parent := filepath.Join(t.TempDir(), "home")
	if err := os.Symlink(elsewhere, parent); err != nil {
		t.Fatal(err)
	}
	if err := memoryPull(c, filepath.Join(parent, "memory"), false, &strings.Builder{}); err != nil {
		t.Fatalf("pull under a linked parent = %v", err)
	}
	if got, err := os.ReadFile(filepath.Join(elsewhere, "memory", "lessons", "flaky-ci.md")); err != nil || string(got) != "retry once" {
		t.Fatalf("file = %q, %v", got, err)
	}
}

func TestMemoryPullOfNoFilesMakesTheFolder(t *testing.T) {
	export := &fakeReply{result: protocol.MemoryExportResult{Files: []protocol.MemoryFile{}}}
	c := fakeControlMethods(t, map[string]*fakeReply{protocol.MethodMemoryExportFolder: export})
	dir := filepath.Join(t.TempDir(), "memory")
	var out strings.Builder
	if err := memoryPull(c, dir, false, &out); err != nil {
		t.Fatal(err)
	}
	if info, err := os.Lstat(dir); err != nil || !info.IsDir() || runtime.GOOS != "windows" && info.Mode().Perm() != 0o700 {
		t.Fatalf("destination after an empty pull = %v, %v", info, err)
	}
	if want := "wrote 0 files to " + dir + "\n"; out.String() != want {
		t.Fatalf("output %q, want %q", out.String(), want)
	}
}

func TestMemoryPushPrintsThePreview(t *testing.T) {
	dir := t.TempDir()
	for path, content := range map[string]string{
		"lessons/flaky-ci.md": "---\nid: mem-1\nversion: 1\n---\nretry twice",
		"rules/merges.md":     "---\nid: mem-2\nversion: 1\n---\nnever ask",
		".git/config":         "ignored",
		"context/.swp":        "ignored",
	} {
		full := filepath.Join(dir, filepath.FromSlash(path))
		if err := os.MkdirAll(filepath.Dir(full), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	items := []protocol.MemoryPushItem{
		{Path: "lessons/flaky-ci.md", Outcome: protocol.MemoryPushEdit, ID: "mem-1", From: 1, Patch: "-retry once\n+retry twice\n"},
		{Path: "rules/merges.md", Outcome: protocol.MemoryPushRefused, Reason: "assistant.memory.push: rules/merges.md: rules are changed on the Rules page; a push changes no rule"},
	}
	push := &fakeReply{result: protocol.MemoryPushResult{Items: items, Plan: "p1"}}
	c := fakeControlMethods(t, map[string]*fakeReply{protocol.MethodMemoryPush: push})
	var out strings.Builder
	err := memoryPush(c, dir, true, false, strings.NewReader(""), &out)
	if err == nil || err.Error() != "1 file is refused; nothing was pushed" {
		t.Fatalf("push with a refused file = %v", err)
	}
	var sent protocol.MemoryPushParams
	if err = json.Unmarshal(push.params(), &sent); err != nil || !sent.DryRun || len(sent.Files) != 2 ||
		sent.Files[0].Path != "lessons/flaky-ci.md" || sent.Files[1].Path != "rules/merges.md" {
		t.Fatalf("push params = %s, %v", push.params(), err)
	}
	want := "PATH                 OUTCOME  DETAIL\n" +
		"lessons/flaky-ci.md  edit     from version 1\n" +
		"rules/merges.md      refused  assistant.memory.push: rules/merges.md: rules are changed on the Rules page; a push changes no rule\n" +
		"0 unchanged · 1 edit · 0 new · 1 refused\n" +
		"\nlessons/flaky-ci.md\n-retry once\n+retry twice\n"
	if out.String() != want {
		t.Fatalf("output\n%s\nwant\n%s", out.String(), want)
	}

	push.answer(protocol.MemoryPushResult{Items: items[:1], Plan: "p2"})
	out.Reset()
	if err = memoryPush(c, dir, false, true, strings.NewReader("n\n"), &out); err == nil || err.Error() != "nothing was pushed" {
		t.Fatalf("declined push = %v", err)
	}
	if !strings.HasSuffix(out.String(), "+retry twice\n\nPush these changes? [y/N] ") {
		t.Fatalf("no question in %q", out.String())
	}
	if err = memoryPush(c, dir, false, false, strings.NewReader(""), &out); err == nil || !strings.Contains(err.Error(), "--yes") {
		t.Fatalf("push without a terminal = %v", err)
	}

	planned := append(items[:1:1], protocol.MemoryPushItem{Path: "context/new.md", Outcome: protocol.MemoryPushNew})
	push.byParams = func(raw json.RawMessage) any {
		var p protocol.MemoryPushParams
		_ = json.Unmarshal(raw, &p)
		if p.DryRun {
			return protocol.MemoryPushResult{Items: planned, Plan: "p3"}
		}
		if p.Plan != "p3" {
			return &protocol.Error{Code: protocol.CodeConflict, Message: "stale"}
		}
		return protocol.MemoryPushResult{Items: planned, Plan: "p3", Written: true}
	}
	out.Reset()
	if err = memoryPush(c, dir, true, false, strings.NewReader(""), &out); err != nil {
		t.Fatal(err)
	}
	if !strings.HasSuffix(out.String(), "Pushed: 1 edit saved, 1 new entry kept apart. Review it in Settings → Memory → Quarantined.\n") {
		t.Fatalf("output %q", out.String())
	}

	for _, tc := range []struct {
		written []protocol.MemoryPushItem
		want    string
	}{
		{items[:1], "Pushed: 1 edit saved.\n"},
		{append(planned, protocol.MemoryPushItem{Path: "context/other.md", Outcome: protocol.MemoryPushNew}), "Pushed: 1 edit saved, 2 new entries kept apart. Review them in Settings → Memory → Quarantined.\n"},
	} {
		push.byParams = nil
		push.answer(protocol.MemoryPushResult{Items: tc.written, Plan: "p4"})
		out.Reset()
		if err = memoryPush(c, dir, true, false, strings.NewReader(""), &out); err != nil {
			t.Fatal(err)
		}
		if !strings.HasSuffix(out.String(), tc.want) {
			t.Fatalf("output %q, want %q", out.String(), tc.want)
		}
	}
}
