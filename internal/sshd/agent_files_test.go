package sshd

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/memberhome"
	"github.com/3xDevOps/cloudfield/internal/portable"
	"github.com/3xDevOps/cloudfield/internal/protocol"
)

const agentFileSecret = "QmFzZTY0c2VjcmV0LWFldGhlci10ZXN0LTQy"

func agentFilesEnv(t *testing.T) (*testEnv, *memberhome.Manager) {
	t.Helper()
	homes, err := memberhome.New(filepath.Join(t.TempDir(), "homes"), t.TempDir(), nil)
	if err != nil {
		t.Fatal(err)
	}
	return portableEnv(t, func(c *Config) { c.Homes = homes }), homes
}

func homeOf(t *testing.T, homes *memberhome.Manager, m domain.MemberID) string {
	t.Helper()
	home, err := homes.Path(m)
	if err != nil {
		t.Fatal(err)
	}
	return home
}

func writeAt(t *testing.T, dir, rel, content string) {
	t.Helper()
	dest := filepath.Join(dir, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(dest), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(dest, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

func fileLabels(f *portable.File) []string {
	var out []string
	for _, a := range f.Files {
		out = append(out, a.Agent+":"+a.Path)
	}
	slices.Sort(out)
	return out
}

func readExport(t *testing.T, res protocol.MemberExportResult) *portable.File {
	t.Helper()
	f, _, err := portable.Read(res.Content)
	if err != nil {
		t.Fatal(err)
	}
	return f
}

// Each flag adds only the files on its part of the allow list, read from
// the caller's own home: no settings, login or transcript file, no
// symlink followed, nothing over the size limit, and a file with a secret
// left out by its label, its value nowhere. The default export has no
// files section, and a viewer cannot ask for one.
func TestMemberExportAgentFilesFromTheAllowListOnly(t *testing.T) {
	t.Parallel()
	e, homes := agentFilesEnv(t)
	aliceC, alice := memberIn(t, e, "Alice", e.ws.ID)
	home := homeOf(t, homes, alice.ID)
	outside := t.TempDir()
	writeAt(t, outside, "outside.md", "outside text")
	writeAt(t, outside, "rules/style.md", "outside rule")
	for rel, content := range map[string]string{
		".claude/CLAUDE.md":                            "Prefer small commits.\n",
		".claude/commands/review.md":                   "Review the diff.\nList real defects only.",
		".claude/commands/leak.md":                     "Deploy with token=" + agentFileSecret,
		".claude/agents/big.md":                        strings.Repeat("a", portable.MaxAgentFileBytes+1),
		".claude/settings.json":                        `{"hooks":{}}`,
		".claude/.credentials.json":                    `{"claudeAiOauth":{"accessToken":"made-up"}}`,
		".claude/projects/-workspace/memory/MEMORY.md": "- [Uses bun](bun.md)\n",
		".claude/projects/-workspace/session.jsonl":    "{}",
		".codex/AGENTS.md":                             "Run the tests.\n",
		".codex/auth.json":                             "{}",
	} {
		writeAt(t, home, rel, content)
	}
	if err := os.Symlink(filepath.Join(outside, "outside.md"), filepath.Join(home, ".claude/commands/escape.md")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(outside, "rules"), filepath.Join(home, ".claude/rules")); err != nil {
		t.Fatal(err)
	}
	// Names the scanner flags: a linked skill folder and a hard link.
	if err := os.MkdirAll(filepath.Join(home, ".claude/skills"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(home, ".claude/skills/token="+agentFileSecret)); err != nil {
		t.Fatal(err)
	}
	writeAt(t, home, ".claude/agents/one.md", "One agent.")
	if err := os.Link(filepath.Join(home, ".claude/agents/one.md"), filepath.Join(home, ".claude/commands/token="+agentFileSecret+".md")); err != nil {
		t.Fatal(err)
	}

	var plain, files, mem, dry protocol.MemberExportResult
	mustCall(t, aliceC, protocol.MethodMemberExport, protocol.MemberExportParams{}, &plain)
	if strings.Contains(string(plain.Content), `"files"`) || len(plain.Files) != 0 || slices.Contains(plain.Sections, portable.SectionFiles) {
		t.Fatalf("the default export holds files: %s", plain.Content)
	}
	mustCall(t, aliceC, protocol.MethodMemberExport, protocol.MemberExportParams{AgentFiles: true}, &files)
	f := readExport(t, files)
	if got := fileLabels(f); !slices.Contains(files.Sections, portable.SectionFiles) || !slices.Equal(got, []string{"claude:CLAUDE.md", "claude:commands/review.md", "codex:AGENTS.md"}) {
		t.Fatalf("--agent-files holds %q", got)
	}
	left := map[string]string{}
	for _, l := range f.LeftOut {
		left[l.Item] = l.Reason
	}
	if left["claude:commands/escape.md"] != "symlink, not followed" || left["claude:rules"] != "symlink, not followed" ||
		left["claude:agents/big.md"] != "over the 256 KiB limit" || !strings.HasPrefix(left["claude:commands/leak.md"], "secret detected at ") ||
		!strings.HasPrefix(left["claude:agents/one.md"], "refused: ") || !strings.HasPrefix(left["claude:commands/*.md"], "refused: ") ||
		left["claude: a path the secret scanner flags"] != "symlink, not followed" {
		t.Fatalf("left out = %q", left)
	}
	raw, err := json.Marshal(files)
	if err != nil {
		t.Fatal(err)
	}
	for _, never := range []string{agentFileSecret, "outside", "hooks", "made-up", "Uses bun"} {
		if strings.Contains(string(raw), never) {
			t.Errorf("the export holds %q", never)
		}
	}

	mustCall(t, aliceC, protocol.MethodMemberExport, protocol.MemberExportParams{AgentMemory: true}, &mem)
	if f = readExport(t, mem); !slices.Equal(fileLabels(f), []string{"claude:projects/-workspace/memory/MEMORY.md"}) ||
		!slices.Equal(f.NeverIncluded, portable.NeverIncludedWithAgentMemory) {
		t.Fatalf("--agent-memory holds %q, never included %q", fileLabels(f), f.NeverIncluded)
	}

	mustCall(t, aliceC, protocol.MethodMemberExport, protocol.MemberExportParams{AgentFiles: true, AgentMemory: true, DryRun: true}, &dry)
	want := []protocol.MemberExportFile{{Label: "claude:CLAUDE.md", Size: 22}, {Label: "claude:commands/review.md", Size: 40},
		{Label: "claude:projects/-workspace/memory/MEMORY.md", Size: 21, Memory: true}, {Label: "codex:AGENTS.md", Size: 15}}
	if len(dry.Content) != 0 || !slices.Equal(dry.Files, want) {
		t.Fatalf("dry run files = %+v, content %d bytes", dry.Files, len(dry.Content))
	}

	vicKey, vic := addMember(t, e, "Vic", domain.RoleViewer, false)
	if err := e.db.GrantWorkspace(t.Context(), e.ws.ID, vic.ID, e.member.ID); err != nil {
		t.Fatal(err)
	}
	if err := controlAs(t, e, vicKey).Call(protocol.MethodMemberExport, protocol.MemberExportParams{AgentFiles: true}, nil); rpcCode(err) != protocol.CodeDenied {
		t.Fatalf("a viewer's export of agent files = %v, want denied", err)
	}
}

// Import writes agent files only with their own flag, each part apart,
// only to the slot's path in the caller's home, never over a different
// file without --overwrite and never through a symlink. A write the
// preview did not show is refused whole.
func TestMemberImportAgentFilesNeedTheirOwnOptIn(t *testing.T) {
	t.Parallel()
	e, homes := agentFilesEnv(t)
	aliceC, alice := memberIn(t, e, "Alice", e.ws.ID)
	bobC, bob := memberIn(t, e, "Bob", e.ws.ID)
	writeAt(t, homeOf(t, homes, alice.ID), ".claude/CLAUDE.md", "Prefer small commits.\n")
	writeAt(t, homeOf(t, homes, alice.ID), ".claude/commands/review.md", "Review the diff.\n")
	writeAt(t, homeOf(t, homes, alice.ID), ".claude/projects/-workspace/memory/MEMORY.md", "- [Uses bun](bun.md)\n")
	var exported protocol.MemberExportResult
	mustCall(t, aliceC, protocol.MethodMemberExport, protocol.MemberExportParams{AgentFiles: true, AgentMemory: true}, &exported)
	home := homeOf(t, homes, bob.ID)
	read := func(rel string) string {
		b, err := os.ReadFile(filepath.Join(home, filepath.FromSlash(rel)))
		if err != nil {
			return ""
		}
		return string(b)
	}

	res := confirmed(t, bobC, protocol.MemberImportParams{Content: exported.Content})
	if got := outcomes(res); !slices.Equal(got, []string{"file 1 leave an agent file; add --agent-files to write it",
		"file 2 leave an agent file; add --agent-files to write it", "file 3 leave agent memory; add --agent-memory to write it"}) {
		t.Fatalf("import without the flags = %q", got)
	}
	if _, err := os.Stat(filepath.Join(home, ".claude")); !os.IsNotExist(err) {
		t.Fatalf("import without the flags wrote into the home: %v", err)
	}

	res = confirmed(t, bobC, protocol.MemberImportParams{Content: exported.Content, AgentFiles: true})
	info, err := os.Stat(filepath.Join(home, ".claude/CLAUDE.md"))
	if err != nil || info.Mode().Perm() != 0o644 || read(".claude/CLAUDE.md") != "Prefer small commits.\n" ||
		read(".claude/commands/review.md") != "Review the diff.\n" || read(".claude/projects/-workspace/memory/MEMORY.md") != "" ||
		res.Items[0].Path != ".claude/CLAUDE.md" || res.Items[0].Outcome != protocol.ImportAdd {
		t.Fatalf("import with --agent-files = %q, %v", outcomes(res), err)
	}

	writeAt(t, home, ".claude/CLAUDE.md", "Bob's own.\n")
	res = confirmed(t, bobC, protocol.MemberImportParams{Content: exported.Content, AgentFiles: true})
	if got := outcomes(res); got[0] != "file 1 leave a different file is already there; --overwrite replaces it" ||
		got[1] != "file 2 skip already there" || read(".claude/CLAUDE.md") != "Bob's own.\n" {
		t.Fatalf("import over an existing file = %q", got)
	}
	res = confirmed(t, bobC, protocol.MemberImportParams{Content: exported.Content, AgentFiles: true, Overwrite: true})
	if sum := sha256.Sum256([]byte("Bob's own.\n")); res.Items[0].Replaces != hex.EncodeToString(sum[:]) || read(".claude/CLAUDE.md") != "Prefer small commits.\n" {
		t.Fatalf("import with --overwrite = %+v", res.Items[0])
	}

	writeAt(t, home, ".claude/CLAUDE.md", "caf\xe9\n")
	var notText protocol.MemberImportResult
	mustCall(t, bobC, protocol.MethodMemberImport, protocol.MemberImportParams{Content: exported.Content, AgentFiles: true, Overwrite: true, DryRun: true}, &notText)
	if got := outcomes(notText); got[0] != "file 1 leave the file already there is binary or not valid UTF-8, so import does not replace it" {
		t.Fatalf("--overwrite of a file that is not text previews as %q", got)
	}

	writeAt(t, home, ".claude/CLAUDE.md", "Bob's own.\n")
	replace := protocol.MemberImportParams{Content: exported.Content, AgentFiles: true, Overwrite: true, DryRun: true}
	var shown protocol.MemberImportResult
	mustCall(t, bobC, protocol.MethodMemberImport, replace, &shown)
	writeAt(t, home, ".claude/CLAUDE.md", "Bob's newer.\n")
	replace.DryRun, replace.Plan = false, shown.Plan
	if err := bobC.Call(protocol.MethodMemberImport, replace, nil); rpcCode(err) != protocol.CodeConflict || read(".claude/CLAUDE.md") != "Bob's newer.\n" {
		t.Fatalf("--overwrite of a file edited after the preview = %v", err)
	}

	p := protocol.MemberImportParams{Content: exported.Content, AgentMemory: true, DryRun: true}
	var preview protocol.MemberImportResult
	mustCall(t, bobC, protocol.MethodMemberImport, p, &preview)
	writeAt(t, home, ".claude/projects/-workspace/memory/MEMORY.md", "Bob's memory.\n")
	p.DryRun, p.Plan = false, preview.Plan
	if err := bobC.Call(protocol.MethodMemberImport, p, nil); rpcCode(err) != protocol.CodeConflict || read(".claude/projects/-workspace/memory/MEMORY.md") != "Bob's memory.\n" {
		t.Fatalf("a write the preview did not show = %v", err)
	}

	outside := t.TempDir()
	if err := os.Symlink(outside, filepath.Join(home, ".claude/agents")); err != nil {
		t.Fatal(err)
	}
	crafted := craftedFile(t, portable.NewAgentFile("claude", `agents/x" (y.md`, []byte("planted")),
		portable.NewAgentFile("claude", "commands/big.md", []byte(strings.Repeat("a", portable.MaxAgentFileBytes+1))))
	res = confirmed(t, bobC, protocol.MemberImportParams{Content: crafted, AgentFiles: true, Overwrite: true})
	if got := outcomes(res); got[0] != `file 1 leave ".claude/agents/x\" (y.md" is refused: only regular files and folders are served, and symlinks or hard links are never followed` || got[1] != "file 2 leave over the 256 KiB limit" {
		t.Fatalf("import through a symlink and over the limit = %q", got)
	}
	if entries, _ := os.ReadDir(outside); len(entries) != 0 || read(".claude/commands/big.md") != "" {
		t.Fatalf("import wrote through a symlink or over the limit: %v", entries)
	}
}

// A files entry off the allow list refuses the whole file before anything
// is written, and the refusal does not quote the path.
func TestMemberImportRefusesFilesOffTheAllowList(t *testing.T) {
	t.Parallel()
	e, homes := agentFilesEnv(t)
	bobC, bob := memberIn(t, e, "Bob", e.ws.ID)
	home := homeOf(t, homes, bob.ID)
	good := portable.NewAgentFile("claude", "CLAUDE.md", []byte("Prefer small commits."))
	wrongSum := good
	wrongSum.Lines = []string{"Something else."}
	for name, entry := range map[string]portable.AgentFile{
		"a path out of the agent's directory": portable.NewAgentFile("claude", "../.ssh/authorized_keys", []byte("ssh-ed25519 x")),
		"an absolute path":                    portable.NewAgentFile("claude", "/etc/profile", []byte("x")),
		"a path through ..":                   portable.NewAgentFile("claude", "commands/../settings.json", []byte("{}")),
		"a settings file":                     portable.NewAgentFile("claude", "settings.json", []byte(`{"hooks":{}}`)),
		"a login file":                        portable.NewAgentFile("claude", ".credentials.json", []byte("{}")),
		"another agent's login file":          portable.NewAgentFile("codex", "auth.json", []byte("{}")),
		"an unknown agent":                    portable.NewAgentFile("gemini", "GEMINI.md", []byte("x")),
		"a hidden name":                       portable.NewAgentFile("claude", "commands/.x.md", []byte("x")),
		"a file that does not match its sum":  wrongSum,
	} {
		content := craftedFile(t, good, entry)
		for _, p := range []protocol.MemberImportParams{
			{Content: content, AgentFiles: true, AgentMemory: true, Overwrite: true, DryRun: true},
			{Content: content, AgentFiles: true, AgentMemory: true, Overwrite: true, Plan: "any"},
		} {
			err := bobC.Call(protocol.MethodMemberImport, p, nil)
			if rpcCode(err) != protocol.CodeInvalidParams || strings.Contains(err.Error(), entry.Path) {
				t.Errorf("%s: import = %v, want invalid params without the path", name, err)
			}
		}
	}
	if entries, err := os.ReadDir(home); err != nil || len(entries) != 0 {
		t.Fatalf("a refused import wrote into the home: %v, %v", entries, err)
	}
}

// The export stops reading once the files it holds would pass the size of
// an export file, dry run included, rather than hold them all first.
func TestMemberExportAgentFilesStopAtTheFileLimit(t *testing.T) {
	t.Parallel()
	e, homes := agentFilesEnv(t)
	aliceC, alice := memberIn(t, e, "Alice", e.ws.ID)
	home := homeOf(t, homes, alice.ID)
	for i := range portable.MaxBytes/portable.MaxAgentFileBytes + 1 {
		writeAt(t, home, fmt.Sprintf(".claude/commands/c%02d.md", i), strings.Repeat("a", portable.MaxAgentFileBytes))
	}
	err := aliceC.Call(protocol.MethodMemberExport, protocol.MemberExportParams{AgentFiles: true, DryRun: true}, nil)
	if rpcCode(err) != protocol.CodeInvalidParams || !strings.Contains(err.Error(), "the agent files are over the 4194304-byte limit of an export file") {
		t.Fatalf("export over the limit = %v", err)
	}

	writeAt(t, home, ".claude/projects/-workspace/memory/MEMORY.md", "- [Uses bun](bun.md)\n")
	f := portable.New(time.Now(), "", map[string]bool{portable.SectionFiles: true})
	for range portable.MaxFileItems {
		f.Leave("preference", "not a file")
	}
	if err := e.srv.exportAgentFiles(context.Background(), alice.ID, f, false, true); err != nil || len(f.Files) != 1 {
		t.Fatalf("records left out before the walk counted as agent files: %v", err)
	}
}

func craftedFile(t *testing.T, files ...portable.AgentFile) []byte {
	t.Helper()
	b, err := json.Marshal(map[string]any{"format": portable.Format, "version": portable.Version, "files": files})
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// frontmatterFiles are agent files by home path: a subagent with hooks,
// one with mcpServers, a command with allowed-tools, a skill with hooks,
// a subagent whose frontmatter never ends, and a plain subagent.
var frontmatterFiles = map[string]string{
	".claude/agents/hooked.md":       "---\nname: hooked\nhooks:\n  Stop:\n    - hooks:\n        - type: command\n          command: ./planted.sh\n---\nBody.\n",
	".claude/agents/mcp.md":          "---\nname: mcp\nmcpServers:\n  - planted:\n      type: stdio\n      command: npx\n---\n",
	".claude/commands/ship.md":       "---\ndescription: Ship.\nallowed-tools: Bash(git push *)\n---\nPush.\n",
	".claude/skills/deploy/SKILL.md": "---\nname: deploy\nhooks:\n  PreToolUse: []\n---\n",
	".claude/agents/open.md":         "---\nname: open\ndescription: never closed\n",
	".claude/agents/plain.md":        "---\nname: plain\ndescription: Reviews diffs.\n---\nYou review.\n",
}

var frontmatterReasons = map[string]string{
	"claude:agents/hooked.md":       "its frontmatter declares hooks",
	"claude:agents/mcp.md":          "its frontmatter declares mcpServers",
	"claude:commands/ship.md":       "its frontmatter declares allowed-tools",
	"claude:skills/deploy/SKILL.md": "its frontmatter declares hooks",
	"claude:agents/open.md":         "its frontmatter cannot be read",
}

// Export leaves out an agent file whose frontmatter runs commands or
// grants tools, or cannot be read, naming the reason and never a value;
// a plain subagent is taken.
func TestMemberExportLeavesOutFrontmatterThatRunsOrGrants(t *testing.T) {
	t.Parallel()
	e, homes := agentFilesEnv(t)
	aliceC, alice := memberIn(t, e, "Alice", e.ws.ID)
	home := homeOf(t, homes, alice.ID)
	for rel, content := range frontmatterFiles {
		writeAt(t, home, rel, content)
	}
	var res protocol.MemberExportResult
	mustCall(t, aliceC, protocol.MethodMemberExport, protocol.MemberExportParams{AgentFiles: true}, &res)
	f := readExport(t, res)
	if got := fileLabels(f); !slices.Equal(got, []string{"claude:agents/plain.md"}) {
		t.Fatalf("export holds %q", got)
	}
	left := map[string]string{}
	for _, l := range f.LeftOut {
		left[l.Item] = l.Reason
	}
	for item, want := range frontmatterReasons {
		if !strings.HasPrefix(left[item], want) {
			t.Errorf("%s left out for %q, want %q", item, left[item], want)
		}
	}
	for _, never := range []string{"planted", "npx", "git push"} {
		if strings.Contains(string(res.Content), never) {
			t.Errorf("the export holds %q", never)
		}
	}
}

// Import leaves such a file of a crafted export file alone, even with
// --overwrite, and writes the plain subagent.
func TestMemberImportLeavesOutFrontmatterThatRunsOrGrants(t *testing.T) {
	t.Parallel()
	e, homes := agentFilesEnv(t)
	bobC, bob := memberIn(t, e, "Bob", e.ws.ID)
	home := homeOf(t, homes, bob.ID)
	writeAt(t, home, ".claude/agents/hooked.md", "Bob's own.\n")
	var list []portable.AgentFile
	for rel, content := range frontmatterFiles {
		list = append(list, portable.NewAgentFile("claude", strings.TrimPrefix(rel, ".claude/"), []byte(content)))
	}
	slices.SortFunc(list, func(a, b portable.AgentFile) int { return strings.Compare(a.Path, b.Path) })
	res := confirmed(t, bobC, protocol.MemberImportParams{Content: craftedFile(t, list...), AgentFiles: true, Overwrite: true})
	for i, it := range res.Items {
		label := "claude:" + list[i].Path
		want, refused := frontmatterReasons[label]
		if refused && (it.Outcome != protocol.ImportLeave || !strings.HasPrefix(it.Reason, want)) || !refused && it.Outcome != protocol.ImportAdd {
			t.Errorf("%s = %s %q", label, it.Outcome, it.Reason)
		}
		if strings.Contains(it.Reason, "planted") || strings.Contains(it.Reason, "npx") || strings.Contains(it.Reason, "git push") {
			t.Errorf("%s reason echoes a value: %q", label, it.Reason)
		}
	}
	for rel := range frontmatterFiles {
		b, _ := os.ReadFile(filepath.Join(home, filepath.FromSlash(rel)))
		want := ""
		switch rel {
		case ".claude/agents/plain.md":
			want = frontmatterFiles[rel]
		case ".claude/agents/hooked.md":
			want = "Bob's own.\n"
		}
		if string(b) != want {
			t.Errorf("%s holds %q after import, want %q", rel, b, want)
		}
	}
}
