package main

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/protocol"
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
		if string(p.Content) != `{"format":"cloudfield-export","version":1}` || p.Workspaces["api"] != "backend" || len(p.Only) != 2 || !slices.Equal(p.LeaveOut, []string{"web", "ops"}) || !p.Recipe {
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
		"preference 1   would add, turned off              \"Use British spelling in docs\"\n" +
		"preference 2   would skip: already saved          \"Always open pull requests as drafts\"\n" +
		"preference 3   would leave out: secret detected at 0:13 (generic-api-key)\n" +
		"note 1         would add to \"backend\"             convention (scope member): \"Use bun in web/.\\u001b[2J \\u202egnp.\" files \"web/package.json\" \"web/bun.lock\" (was pinned for you)\n" +
		"left alone     \"recipe\": this server does not read this section\n" +
		"Imported notes are yours, unpinned, and readable by everyone in their workspace.\n"
	done := "preference 1   added, turned off                  \"Use British spelling in docs\"\n" +
		"preference 2   skipped: already saved             \"Always open pull requests as drafts\"\n" +
		"preference 3   left out: secret detected at 0:13 (generic-api-key)\n" +
		named("note 1         added to \"backend\"                 convention (scope member): \"Use bun in web/.\\u001b[2J \\u202egnp.\" files \"web/package.json\" \"web/bun.lock\"; pin it again: cloudfield memory pin --workspace ws-0123456789 --me note-7vdys4dfm4\n") +
		"left alone     \"recipe\": this server does not read this section\n"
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
	p := protocol.MemberImportParams{Content: []byte(`{"format":"cloudfield-export","version":1}`), Only: []string{"preferences", "notes"}, Workspaces: map[string]string{"api": "backend"}, LeaveOut: []string{"web", "ops"}, Recipe: true}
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
	out, adds := renderImport(res, true, nil)
	want := "file 1         would replace                      \"~/.claude/CLAUDE.md\" (22 bytes)\n" +
		"file 2         would write                        \"~/.claude/commands/re\\u202eview.md\" (40 bytes)\n" +
		"file 3         would write                        \"~/.claude/projects/-workspace/memory/MEMORY.md\" (21 bytes), agent memory\n" +
		"file 4         would skip: already there          \"~/.codex/AGENTS.md\" (15 bytes)\n" +
		"Agent files are instructions your agents read in later sessions, some in every session, and an agent can act on them without you asking, including running the shell commands a skill or command contains. Read them in the export file before you import. A subagent, skill or command whose frontmatter declares hooks, mcpServers, permissionMode, allowed-tools or initialPrompt is left out.\n" +
		"Agent memory is notes an agent wrote, perhaps another person's agent; yours can read them and act on them in later sessions.\n"
	if out != want || adds != 3 {
		t.Fatalf("preview =\n%s\nwant\n%s", out, want)
	}
	if out, _ = renderImport(res, false, nil); !strings.HasPrefix(out, "file 1         replaced ") || strings.Contains(out, "Agent memory is") {
		t.Fatalf("result =\n%s", out)
	}
}

// The write acknowledges the recipe the preview showed by its SHA-256,
// which the server needs before it writes one.
func TestImportAcknowledgesTheRecipeItShowed(t *testing.T) {
	var sent []string
	reply := &fakeReply{byParams: func(raw json.RawMessage) any {
		var p protocol.MemberImportParams
		_ = json.Unmarshal(raw, &p)
		sent = append(sent, p.RecipeSHA256)
		return protocol.MemberImportResult{Plan: "plan-1", Version: 1,
			Items: []protocol.MemberImportItem{{Item: "recipe", Path: ".cloudfield/environment.sh", Size: 12, SHA256: "ab12", Outcome: protocol.ImportAdd}}}
	}}
	c := fakeControlMethods(t, map[string]*fakeReply{protocol.MethodMemberImport: reply})
	if err := importFile(c, protocol.MemberImportParams{Content: []byte("{}")}, false, true, false, nil, io.Discard); err != nil || !slices.Equal(sent, []string{"", "ab12"}) {
		t.Fatalf("import = %v, recipe_sha256 sent %q; want none on the preview and ab12 on the write", err, sent)
	}
}

// The recipe's line says it is written and not run, and once written says
// how to run it; it adds no agent-file warning.
func TestImportPreviewShowsTheRecipe(t *testing.T) {
	res := protocol.MemberImportResult{Items: []protocol.MemberImportItem{{Item: "recipe", Path: ".cloudfield/environment.sh", Size: 1204, Outcome: protocol.ImportAdd}}}
	out, adds := renderImport(res, true, nil)
	if want := "recipe         would write                        ~/.cloudfield/environment.sh (1204 bytes); not run\n"; out != want || adds != 1 {
		t.Fatalf("preview =\n%s\nwant\n%s", out, want)
	}
	if out, _ = renderImport(res, false, nil); out != named("recipe         wrote                              ~/.cloudfield/environment.sh; read it, then run it in cloudfield terminal and cloudfield env save\n") {
		t.Fatalf("result =\n%s", out)
	}
	res.Items[0].Replaces = "ab12"
	if out, _ = renderImport(res, true, nil); !strings.HasPrefix(out, "recipe         would replace ") {
		t.Fatalf("preview of a replace =\n%s", out)
	}
	res.Items[0] = protocol.MemberImportItem{Item: "recipe", Path: ".cloudfield/environment.sh", Size: 1204, Outcome: protocol.ImportLeave, Reason: "a different file is already there; --overwrite replaces it"}
	if out, _ = renderImport(res, true, nil); out != "recipe         would leave out: a different file is already there; --overwrite replaces it ~/.cloudfield/environment.sh (1204 bytes)\n" {
		t.Fatalf("preview of a refusal =\n%s", out)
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
		{"bell\x07", `bell\u0007`},
	} {
		if got := visible(c.in); got != c.want {
			t.Errorf("visible(%+q) = %+q, want %+q", c.in, got, c.want)
		}
	}
}

// Two different texts never preview the same, so the person approving an
// import sees exactly what will be stored.
func TestImportPreviewIsOneToOne(t *testing.T) {
	for _, pair := range [][2]struct{ in, want string }{
		{{`\u202e`, `\\u202e`}, {"\u202e", `\u202e`}},
		{{"a b", "a b"}, {"a\u00a0b", `a\u00a0b`}},
		{{"a b", "a b"}, {"a\nb", `a\u000ab`}},
		{{"a b", "a b"}, {"a\tb", `a\u0009b`}},
	} {
		for _, c := range pair {
			if got := visible(c.in); got != c.want {
				t.Errorf("visible(%+q) = %+q, want %+q", c.in, got, c.want)
			}
		}
		if visible(pair[0].in) == visible(pair[1].in) {
			t.Errorf("%+q and %+q preview the same", pair[0].in, pair[1].in)
		}
	}
	for _, s := range []string{"Use tabs: go fmt ./...", "café naïve", "東京の設定", "\U0001F600"} {
		if got := visible(s); got != s {
			t.Errorf("visible(%+q) = %+q, want it unchanged", s, got)
		}
	}
}

// The refusal without a terminal says to run the same command again with
// --yes, which holds only if the file may stand anywhere among the flags.
func TestImportTakesTheFileAnywhere(t *testing.T) {
	file := filepath.Join(t.TempDir(), "x.json")
	if err := os.WriteFile(file, []byte(`{"format":"cloudfield-export","version":1}`), 0o600); err != nil {
		t.Fatal(err)
	}
	var writes int
	reply := &fakeReply{byParams: func(raw json.RawMessage) any {
		var p protocol.MemberImportParams
		_ = json.Unmarshal(raw, &p)
		if !slices.Equal(p.Only, []string{"notes"}) || !slices.Equal(p.LeaveOut, []string{"web"}) {
			return &protocol.Error{Code: protocol.CodeInvalidParams, Message: "unexpected params " + string(raw)}
		}
		if !p.DryRun {
			writes++
		}
		return protocol.MemberImportResult{Plan: "plan-1", Version: 1, Items: []protocol.MemberImportItem{{Item: "note 1", Text: "x", Outcome: protocol.ImportAdd}}}
	}}
	fakeLinkedServer(t, map[string]*fakeReply{protocol.MethodMemberImport: reply})
	for _, args := range [][]string{
		{file, "--only", "notes", "--leave-out", "web", "--yes"},
		{"--only", "notes", file, "--leave-out", "web", "--yes"},
		{"--only", "notes", "--leave-out", "web", file, "--yes"},
		{"--yes", "--only", "notes", file, "--leave-out", "web"},
	} {
		before := writes
		if _, err := captureStdout(t, func() error { return runImport(args) }); err != nil || writes != before+1 {
			t.Errorf("import %q = %v, %d writes; want one write", args, err, writes-before)
		}
	}
	if err := runImport([]string{"--only", "notes", file, file, "--yes"}); err == nil || err.Error() != named("usage: "+importUsage) {
		t.Errorf("import with two files = %v, want the usage line", err)
	}
}

// Every value from the file is a quoted field, so no text, cited file,
// workspace name or agent file path can pass for another field and two
// different items never print the same line.
func TestImportPreviewLinesAreOneToOne(t *testing.T) {
	add := protocol.ImportAdd
	pref := func(text, workspace string) protocol.MemberImportItem {
		return protocol.MemberImportItem{Item: "preference 1", Text: text, Workspace: workspace, Enabled: true, Outcome: add}
	}
	note := func(text, workspace string, files ...string) protocol.MemberImportItem {
		return protocol.MemberImportItem{Item: "note 1", Text: text, Kind: protocol.MemoryKindConvention, Workspace: workspace, Files: files, Outcome: add}
	}
	file := func(path string, size int, memory bool) protocol.MemberImportItem {
		return protocol.MemberImportItem{Item: "file 1", Path: path, Size: size, Memory: memory, Outcome: add}
	}
	line := func(it protocol.MemberImportItem) string {
		out, _ := renderImport(protocol.MemberImportResult{Items: []protocol.MemberImportItem{it}}, true, nil)
		return strings.SplitN(out, "\n", 2)[0]
	}
	refused := fmt.Sprintf("%q is refused: only regular files and folders are served, and symlinks or hard links are never followed", `.claude/agents/x" (y.md`)
	for _, pair := range [][2]protocol.MemberImportItem{
		{pref("Use British spelling in docs", "backend"), pref("Use British spelling in docs (in backend)", "")},
		{note("Use bun", "web", "web/package.json", "web/bun.lock"), note("Use bun [files: web/package.json, web/bun.lock]", "web")},
		{note("Use bun", "web", "web/package.json", "web/bun.lock"), note("Use bun", "web", "web/package.json, web/bun.lock")},
		{note("Use bun [files: web/package.json, web/bun.lock]", "web"), note("Use bun", "web", "web/package.json, web/bun.lock")},
		{note("t convention: X", "b"), note("X", "b"+strings.Repeat(" ", 21)+"convention: t")},
		{file(`.claude/commands/a" (1 bytes).md`, 2, false), file(`.claude/commands/a\" (1 bytes).md`, 2, false)},
		{file(".claude/rules/a\nb.md", 3, false), file(`.claude/rules/a\u000ab.md`, 3, false)},
		{file(".claude/rules/re\u202edm.md", 3, false), file(`.claude/rules/re\u202edm.md`, 3, false)},
		{file(".claude/rules/a.md (1 bytes), agent memory", 2, false), file(".claude/rules/a.md (1 bytes)", 2, true)},
	} {
		if a, b := line(pair[0]), line(pair[1]); a == b {
			t.Errorf("two different items print the same line %q", a)
		}
	}
	for _, c := range []struct {
		it   protocol.MemberImportItem
		want string
	}{
		{pref("Use tabs", "api"), `preference 1   would add                          "Use tabs" in "api"`},
		{note("Use bun", "backend", "web/package.json", "web/bun.lock"), `note 1         would add to "backend"             convention: "Use bun" files "web/package.json" "web/bun.lock"`},
		{note(`say "hi" \o/`, `a"b`), `note 1         would add to "a\"b"                convention: "say \"hi\" \\o/"`},
		{file(`.claude/commands/a" (1 bytes).md`, 2, false), `file 1         would write                        "~/.claude/commands/a\" (1 bytes).md" (2 bytes)`},
		{file(".claude/rules/a\nnote 1.md", 3, false), `file 1         would write                        "~/.claude/rules/a\u000anote 1.md" (3 bytes)`},
		{file(".claude/projects/p/memory/re\u202edm.md", 4, true), `file 1         would write                        "~/.claude/projects/p/memory/re\u202edm.md" (4 bytes), agent memory`},
		{protocol.MemberImportItem{Item: "file 1", Path: `.claude/agents/x" (y.md`, Size: 7, Outcome: protocol.ImportLeave, Reason: refused},
			`file 1         would leave out: ` + refused + ` "~/.claude/agents/x\" (y.md" (7 bytes)`},
	} {
		if got := line(c.it); got != c.want {
			t.Errorf("line =\n%s\nwant\n%s", got, c.want)
		}
	}
}

// A reason longer than the status column widens it for every line, so
// each note's text starts in the same column.
func TestImportPreviewLinesUpLongReasons(t *testing.T) {
	res := protocol.MemberImportResult{Items: []protocol.MemberImportItem{
		{Item: "note 1", Text: "Run make check before every push.", Kind: protocol.MemoryKindConvention, Outcome: protocol.ImportSkip, Reason: "invalidated on 2026-12-05 (outdated)"},
		{Item: "note 2", Text: "Use SQLite in WAL mode.", Kind: protocol.MemoryKindDecision, Outcome: protocol.ImportSkip, Reason: "already a note"},
	}}
	want := "note 1         would skip: invalidated on 2026-12-05 (outdated) convention: \"Run make check before every push.\"\n" +
		"note 2         would skip: already a note                       decision: \"Use SQLite in WAL mode.\"\n"
	if got, _ := renderImport(res, true, nil); got != want {
		t.Errorf("preview =\n%s\nwant\n%s", got, want)
	}
}

// A reason is server text whose file values the server already quoted,
// so it is shown with its invisible runes escaped and its backslashes as
// they are: each file value reads as Go wrote it, escaped once.
func TestImportPreviewShowsReasonsVisibly(t *testing.T) {
	for _, c := range []struct{ reason, want string }{
		{fmt.Sprintf("no workspace named %q that you reach", `a\b`), `no workspace named "a\\b" that you reach`},
		{fmt.Sprintf("no workspace named %q that you reach", `my "api"`), `no workspace named "my \"api\"" that you reach`},
		{fmt.Sprintf("no workspace named %q that you reach", "a\u3164b"), `no workspace named "a\u3164b" that you reach`},
	} {
		res := protocol.MemberImportResult{Items: []protocol.MemberImportItem{
			{Item: "note 1", Text: "Use bun", Kind: protocol.MemoryKindConvention, Outcome: protocol.ImportLeave, Reason: c.reason},
		}}
		want := "note 1         would leave out: " + c.want + ` convention: "Use bun"` + "\n"
		if got, _ := renderImport(res, true, nil); got != want {
			t.Errorf("preview =\n%s\nwant\n%s", got, want)
		}
	}
}

// A section whose name the scanner flags is counted, not named, and prints
// as an unquoted marker, so a file's section with that sentence as its
// name still prints quoted as the file's own.
func TestImportPreviewMarksAFlaggedSection(t *testing.T) {
	const sentence = "a section whose name the secret scanner flags"
	res := protocol.MemberImportResult{LeftAlone: []string{sentence}, LeftAloneFlagged: 1}
	want := "left alone     \"" + sentence + "\": this server does not read this section\n" +
		"left alone     " + sentence + ": this server does not read this section\n"
	if got, _ := renderImport(res, true, nil); got != want {
		t.Errorf("preview =\n%s\nwant\n%s", got, want)
	}
}

// Two workspaces may share a name, so an item whose workspace the person
// picked by id with --workspace also shows that id, and the previews of
// two such imports differ; a workspace matched by name prints as before.
func TestImportPreviewShowsAMappedWorkspaceID(t *testing.T) {
	add := protocol.ImportAdd
	items := func(id string) []protocol.MemberImportItem {
		return []protocol.MemberImportItem{
			{Item: "preference 1", Text: "Use tabs", Workspace: "dup", WorkspaceID: id, Enabled: true, Outcome: add},
			{Item: "note 1", Text: "Use bun", Kind: protocol.MemoryKindConvention, Workspace: "dup", WorkspaceID: id, Outcome: add},
			{Item: "note 2", Text: "Use make", Kind: protocol.MemoryKindGotcha, Workspace: "web", WorkspaceID: "ws-web", Outcome: add},
		}
	}
	preview := func(to string) string {
		reply := &fakeReply{result: protocol.MemberImportResult{Version: 1, Items: items(to)}}
		c := fakeControlMethods(t, map[string]*fakeReply{protocol.MethodMemberImport: reply})
		var out strings.Builder
		p := protocol.MemberImportParams{Workspaces: map[string]string{"dup": to, "web": "web"}}
		if err := importFile(c, p, true, false, false, nil, &out); err != nil {
			t.Fatal(err)
		}
		return out.String()
	}
	want := "from: exported 0001-01-01, format 1, sha256 \n" +
		`preference 1   would add                          "Use tabs" in "dup" (ws-first)` + "\n" +
		`note 1         would add to "dup" (ws-first)      convention: "Use bun"` + "\n" +
		`note 2         would add to "web"                 gotcha: "Use make"` + "\n" +
		"Imported notes are yours, unpinned, and readable by everyone in their workspace.\nnothing was imported\n"
	if got := preview("ws-first"); got != want {
		t.Errorf("preview =\n%s\nwant\n%s", got, want)
	}
	if first, second := preview("ws-first"), preview("ws-second"); first == second {
		t.Errorf("imports into two workspaces named alike preview the same:\n%s", first)
	}
}
