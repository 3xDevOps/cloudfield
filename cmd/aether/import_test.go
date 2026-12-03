package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/protocol"
)

// cloudfield import prints the server's preview, imports only once
// confirmed (--yes without a terminal), prints what happened with the
// command that pins a note again, sends --workspace and --only, and
// against a server without the method says it is older.
func TestImportPreviewsThenImports(t *testing.T) {
	file := filepath.Join(t.TempDir(), "cloudfield-export-2026-12-03.json")
	if err := os.WriteFile(file, []byte(`{"format":"cloudfield-export","version":1}`), 0o600); err != nil {
		t.Fatal(err)
	}
	result := func(dry bool) protocol.MemberImportResult {
		add, id := protocol.ImportAdd, "note-7vdys4dfm4"
		if dry {
			id = ""
		}
		return protocol.MemberImportResult{SHA256: "9f2c", Plan: "plan-1", ExportedAt: time.Date(2026, 12, 3, 10, 0, 0, 0, time.UTC), Version: 1, LeftAlone: []string{"recipe"},
			Items: []protocol.MemberImportItem{
				{Item: "preference 1", Text: "Use British spelling in docs", Outcome: add},
				{Item: "preference 2", Text: "Always open pull requests as drafts", Outcome: protocol.ImportSkip, Reason: "already saved"},
				{Item: "preference 3", Outcome: protocol.ImportLeave, Reason: "secret detected at 0:13 (generic-api-key)"},
				{Item: "note 1", Text: "Use bun in web/.\x1b[2J \u202egnp.", Kind: "convention", Workspace: "backend", WorkspaceID: "ws-0123456789",
					Scope: "member", Files: []string{"web/package.json", "web/bun.lock"}, PinnedForMe: true, Outcome: add, ID: id},
			}}
	}
	var calls []bool
	reply := &fakeReply{byParams: func(raw json.RawMessage) any {
		var p protocol.MemberImportParams
		_ = json.Unmarshal(raw, &p)
		calls = append(calls, p.DryRun)
		if !p.DryRun && p.Plan != "plan-1" {
			return &protocol.Error{Code: protocol.CodeInvalidParams, Message: "the write did not carry the preview's plan"}
		}
		if string(p.Content) != `{"format":"cloudfield-export","version":1}` || p.Workspaces["api"] != "backend" || len(p.Only) != 2 || !slices.Equal(p.LeaveOut, []string{"web", "ops"}) {
			return &protocol.Error{Code: protocol.CodeInvalidParams, Message: "unexpected params " + string(raw)}
		}
		return result(p.DryRun)
	}}
	fakeLinkedServer(t, map[string]*fakeReply{protocol.MethodMemberImport: reply})
	args := []string{file, "--workspace", "api=backend", "--only", "preferences, notes", "--leave-out", "web", "--leave-out", "ops"}

	if _, err := captureStdout(t, func() error { return runImport(args) }); err == nil || !strings.HasPrefix(err.Error(), "--yes is required without a terminal") || !strings.Contains(err.Error(), "run the same command again with --yes;") || len(calls) != 1 || !calls[0] {
		t.Fatalf("import without a terminal = %v, calls %v; want a refusal after the preview", err, calls)
	}
	out, err := captureStdout(t, func() error { return runImport(append(args, "--yes")) })
	if err != nil {
		t.Fatal(err)
	}
	preview := "from: exported 2026-12-03, format 1, sha256 9f2c\n" +
		"preference 1   would add, turned off              Use British spelling in docs\n" +
		"preference 2   would skip: already saved          Always open pull requests as drafts\n" +
		"preference 3   would leave out: secret detected at 0:13 (generic-api-key)\n" +
		"note 1         would add to backend               convention (scope member): Use bun in web/. [2J \\u202egnp. [files: web/package.json, web/bun.lock] (was pinned for you)\n" +
		"left alone     recipe: this server does not read this section\n" +
		"Imported notes are yours, unpinned, and readable by everyone in their workspace.\n"
	done := "preference 1   added, turned off                  Use British spelling in docs\n" +
		"preference 2   skipped: already saved             Always open pull requests as drafts\n" +
		"preference 3   left out: secret detected at 0:13 (generic-api-key)\n" +
		"note 1         added to backend                   convention (scope member): Use bun in web/. [2J \\u202egnp. [files: web/package.json, web/bun.lock]; pin it again: cloudfield memory pin --workspace ws-0123456789 --me note-7vdys4dfm4\n" +
		"left alone     recipe: this server does not read this section\n"
	if out != preview+done || len(calls) != 3 || !calls[1] || calls[2] {
		t.Fatalf("output =\n%s\nwant\n%s\ncalls %v", out, preview+done, calls)
	}

	out, err = captureStdout(t, func() error { return runImport(append(args, "--dry-run", "--yes")) })
	if err != nil || out != preview+"nothing was imported\n" || len(calls) != 4 {
		t.Fatalf("dry run = %q, %v, calls %v", out, err, calls)
	}

	// A preview that cannot be printed is not confirmed by --yes.
	closed, err := os.CreateTemp(t.TempDir(), "closed")
	if err != nil {
		t.Fatal(err)
	}
	_ = closed.Close()
	c := fakeControlMethods(t, map[string]*fakeReply{protocol.MethodMemberImport: reply})
	p := protocol.MemberImportParams{Content: []byte(`{"format":"cloudfield-export","version":1}`), Only: []string{"preferences", "notes"}, Workspaces: map[string]string{"api": "backend"}, LeaveOut: []string{"web", "ops"}}
	if err := importFile(c, p, false, true, false, nil, closed); err == nil || !strings.Contains(err.Error(), "print the preview") || len(calls) != 5 || !calls[4] {
		t.Fatalf("import with an unwritable output = %v, calls %v; want a refusal before the write", err, calls)
	}

	if _, err := captureStdout(t, func() error { return runImport([]string{t.TempDir()}) }); err == nil || !strings.HasSuffix(err.Error(), "is not a regular file") {
		t.Fatalf("import of a directory = %v", err)
	}

	fakeLinkedServer(t, map[string]*fakeReply{})
	if _, err := captureStdout(t, func() error { return runImport([]string{file}) }); err == nil ||
		!strings.HasSuffix(err.Error(), "; the server is older than this CLI, and an admin updates it with cloudfield server update") {
		t.Fatalf("import against an older server = %v", err)
	}
}

// Against a server that does not read agent files, an import that asks for
// them stops after the preview and writes nothing, even with --yes.
func TestImportAgentFilesRefusedByAnOlderServer(t *testing.T) {
	file := filepath.Join(t.TempDir(), "x.json")
	if err := os.WriteFile(file, []byte(`{"format":"cloudfield-export","version":1}`), 0o600); err != nil {
		t.Fatal(err)
	}
	var calls []bool
	reply := &fakeReply{byParams: func(raw json.RawMessage) any {
		var p protocol.MemberImportParams
		_ = json.Unmarshal(raw, &p)
		calls = append(calls, p.DryRun)
		return protocol.MemberImportResult{Plan: "plan-1", Version: 1, LeftAlone: []string{"files"},
			Items: []protocol.MemberImportItem{{Item: "preference 1", Text: "Use British spelling in docs", Enabled: true, Outcome: protocol.ImportAdd}}}
	}}
	fakeLinkedServer(t, map[string]*fakeReply{protocol.MethodMemberImport: reply})
	if _, err := captureStdout(t, func() error { return runImport([]string{file, "--agent-files", "--yes"}) }); err == nil ||
		!strings.Contains(err.Error(), "the server is older than this CLI") || len(calls) != 1 || !calls[0] {
		t.Fatalf("import against an older server = %v, calls %v", err, calls)
	}
}

// The preview names each agent file by where it would be written and its
// size, says which would replace a file, and says what an agent does with
// agent files and agent memory.
func TestImportPreviewShowsAgentFiles(t *testing.T) {
	res := protocol.MemberImportResult{Items: []protocol.MemberImportItem{
		{Item: "file 1", Path: ".claude/CLAUDE.md", Size: 22, Outcome: protocol.ImportAdd, Replaces: "ab12"},
		{Item: "file 2", Path: ".claude/commands/re\u202eview.md", Size: 40, Outcome: protocol.ImportAdd},
		{Item: "file 3", Path: ".claude/projects/-workspace/memory/MEMORY.md", Size: 21, Memory: true, Outcome: protocol.ImportAdd},
		{Item: "file 4", Path: ".codex/AGENTS.md", Size: 15, Outcome: protocol.ImportSkip, Reason: "already there"},
	}}
	out, adds := renderImport(res, true)
	want := "file 1         would replace                      ~/.claude/CLAUDE.md (22 bytes)\n" +
		"file 2         would write                        ~/.claude/commands/re\\u202eview.md (40 bytes)\n" +
		"file 3         would write                        ~/.claude/projects/-workspace/memory/MEMORY.md (21 bytes), agent memory\n" +
		"file 4         would skip: already there          ~/.codex/AGENTS.md (15 bytes)\n" +
		"CLAUDE.md, rules without paths frontmatter, and the first non-empty of AGENTS.override.md and AGENTS.md load into every later session as your own instructions; MEMORY.md, up to its first 200 lines or 25KB, loads into every later session for its project while auto memory is on; the other files load when they apply, and a skill or command can run shell commands then. Read them in the export file first.\n" +
		"Agent memory is notes an agent wrote, perhaps another person's agent; yours reads MEMORY.md at the start of later sessions for that project while auto memory is on, and the other notes when it needs them.\n"
	if out != want || adds != 3 {
		t.Fatalf("preview =\n%s\nwant\n%s", out, want)
	}
	if out, _ = renderImport(res, false); !strings.HasPrefix(out, "file 1         replaced ") || strings.Contains(out, "Agent memory is") {
		t.Fatalf("result =\n%s", out)
	}
}

// The preview shows every code point a terminal draws as nothing as an
// escape, so a note cannot carry text the person confirming it never saw.
func TestImportPreviewShowsInvisibleCharacters(t *testing.T) {
	for _, c := range []struct{ in, want string }{
		{"Use tabs.", "Use tabs."},
		{"café naïve", "café naïve"},
		{"e\u0301 and \U0001F600", "e\u0301 and \U0001F600"},
		{"Use tabs.\U0001F600\ufe00\U000E0100\U000E01EF", "Use tabs.\U0001F600\\ufe00\\U000e0100\\U000e01ef"},
		{"\u2764\ufe0f", "\u2764\\ufe0f"},
		{"a\u202eb\u200bc\U000E0041", "a\\u202eb\\u200bc\\U000e0041"},
		{"line\u2028para\u2029end", "line\\u2028para\\u2029end"},
		{"a\u034fb\u115f\u1160\u3164\uffa0\u17b4", "a\\u034fb\\u115f\\u1160\\u3164\\uffa0\\u17b4"},
		{"blank\u2800here", "blank\\u2800here"},
		{"bell\x07", "bell "},
	} {
		if got := visible(c.in); got != c.want {
			t.Errorf("visible(%+q) = %+q, want %+q", c.in, got, c.want)
		}
	}
}
