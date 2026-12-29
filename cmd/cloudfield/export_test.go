package main

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/portable"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
)

// cloudfield export writes the server's file under today's name with mode
// 0600, prints what it holds, refuses to replace a file, writes nothing on
// --dry-run, and against a server without the method says it is older.
func TestExportWritesTheFileOnce(t *testing.T) {
	content := []byte("{\n  \"format\": \"cloudfield-export\"\n}\n")
	sum := sha256.Sum256(content)
	result := protocol.MemberExportResult{Content: content, Size: len(content), SHA256: hex.EncodeToString(sum[:]),
		Sections: []string{portable.SectionNotes, portable.SectionRecipe}, Notes: 2, NoteWorkspaces: 1, Scan: portable.Scan{Scanner: "gitleaks", Version: "8.30.1"},
		Recipe:        &protocol.MemberExportFile{Label: "~/.cloudfield/environment.sh", Size: 1204},
		LeftOut:       []portable.LeftOut{{Item: "gotcha note in api, added 2026-12-01", Reason: "secret detected at 0:13 (generic-api-key)"}},
		NeverIncluded: portable.NeverIncluded}
	reply := &fakeReply{result: result}
	fakeLinkedServer(t, map[string]*fakeReply{protocol.MethodMemberExport: reply})
	t.Chdir(t.TempDir())
	name := "cloudfield-export-" + time.Now().Format(time.DateOnly) + ".json"

	out, err := captureStdout(t, func() error { return runExport([]string{"--only", "notes"}) })
	if err != nil {
		t.Fatal(err)
	}
	want := "notes                2 in 1 workspace (typed by you)\n" +
		"environment recipe   1 script, 1204 bytes\n" +
		"left out             agent files, agent memory (add --agent-files, --agent-memory)\n" +
		"left out             gotcha note in api, added 2026-12-01: secret detected at 0:13 (generic-api-key)\n" +
		"never included       agent logins, tokens, signing keys, workspace secrets, notes other members wrote\n" +
		"secret scan          gitleaks 8.30.1: 1 item left out\n" +
		"wrote " + name + " (" + strconv.Itoa(len(content)) + " bytes)\n" +
		"sha256 " + result.SHA256 + "\n"
	if out != want {
		t.Fatalf("output =\n%s\nwant\n%s", out, want)
	}
	var params protocol.MemberExportParams
	if err = json.Unmarshal(reply.params(), &params); err != nil || len(params.Only) != 1 || params.Only[0] != "notes" || params.DryRun || !params.Recipe {
		t.Fatalf("params = %s, %v", reply.params(), err)
	}
	got, err := os.ReadFile(name)
	if err != nil || string(got) != string(content) {
		t.Fatalf("file = %q, %v", got, err)
	}
	info, err := os.Stat(name)
	if err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS != "windows" && info.Mode().Perm() != 0o600 {
		t.Fatalf("file mode = %v, want 0600", info.Mode())
	}

	if _, err = captureStdout(t, func() error { return runExport(nil) }); err == nil || err.Error() != name+" already exists; name another file with --out" {
		t.Fatalf("second export = %v, want a refusal to replace %s", err, name)
	}
	other := filepath.Join(t.TempDir(), "notes.json")
	out, err = captureStdout(t, func() error { return runExport([]string{"--dry-run", "--out", other}) })
	if _, statErr := os.Stat(other); err != nil || !os.IsNotExist(statErr) || !strings.HasSuffix(out, "would write "+other+" ("+strconv.Itoa(len(content))+" bytes); --dry-run wrote nothing\n") {
		t.Fatalf("dry run = %q, %v, file %v", out, err, statErr)
	}
	if err = runExport([]string{"--only", "", "--out", other}); err == nil || !strings.HasPrefix(err.Error(), "--only names no section") {
		t.Fatalf("export with an empty --only = %v, want a refusal", err)
	}
	if _, statErr := os.Stat(other); !os.IsNotExist(statErr) {
		t.Fatalf("an empty --only wrote %s", other)
	}

	fakeLinkedServer(t, map[string]*fakeReply{})
	if _, err := captureStdout(t, func() error { return runExport([]string{"--out", other}) }); err == nil ||
		!strings.HasSuffix(err.Error(), "; the server is older than this CLI, and an admin updates it with cloudfield server update") {
		t.Fatalf("export against an older server = %v", err)
	}
}

// --agent-files and --agent-memory reach the server, and the dry run
// lists each file it would add and its size.
func TestExportListsAgentFiles(t *testing.T) {
	reply := &fakeReply{result: protocol.MemberExportResult{Size: 900, Sections: []string{portable.SectionFiles},
		Files: []protocol.MemberExportFile{{Label: "claude:CLAUDE.md", Size: 22}, {Label: "claude:projects/-workspace/memory/MEMORY.md", Size: 21, Memory: true}},
		Scan:  portable.Scan{Scanner: "gitleaks", Version: "8.30.1"}, NeverIncluded: portable.NeverIncludedWithAgentMemory,
		LeftOut: []portable.LeftOut{{Item: "claude:commands/re\u202eview.md", Reason: "symlink, not followed"}}}}
	fakeLinkedServer(t, map[string]*fakeReply{protocol.MethodMemberExport: reply})
	out, err := captureStdout(t, func() error {
		return runExport([]string{"--agent-files", "--agent-memory", "--dry-run", "--out", "x.json"})
	})
	want := "agent file           claude:CLAUDE.md (22 bytes)\n" +
		"agent memory         claude:projects/-workspace/memory/MEMORY.md (21 bytes)\n" +
		"Agent memory can quote repositories and teammates; read the file before you hand it to anyone.\n" +
		"left out             claude:commands/re\\u202eview.md: symlink, not followed\n" +
		"never included       agent logins, tokens, signing keys, workspace secrets\n" +
		"secret scan          gitleaks 8.30.1: 0 items left out\n" +
		"would write x.json (900 bytes); --dry-run wrote nothing\n"
	var params protocol.MemberExportParams
	if err != nil || out != want || json.Unmarshal(reply.params(), &params) != nil || !params.AgentFiles || !params.AgentMemory {
		t.Fatalf("output =\n%s\nwant\n%s\nparams %s, %v", out, want, reply.params(), err)
	}
	fakeLinkedServer(t, map[string]*fakeReply{protocol.MethodMemberExport: {result: protocol.MemberExportResult{Sections: []string{portable.SectionNotes}}}})
	if _, err := captureStdout(t, func() error { return runExport([]string{"--agent-files", "--out", "x.json"}) }); err == nil ||
		!strings.Contains(err.Error(), "the server is older than this CLI") {
		t.Fatalf("--agent-files against an older server = %v", err)
	}
}

// With no recipe the output says how to get one; a recipe left out is
// named once, by the left out line.
func TestExportSaysWhenThereIsNoRecipe(t *testing.T) {
	for _, c := range []struct {
		leftOut []portable.LeftOut
		want    string
	}{
		{nil, named("environment recipe   none: no ~/.cloudfield/environment.sh; cloudfield env draft writes one\n")},
		{[]portable.LeftOut{{Item: "~/.cloudfield/environment.sh", Reason: "binary file"}}, "left out             ~/.cloudfield/environment.sh: binary file\n"},
	} {
		fakeLinkedServer(t, map[string]*fakeReply{protocol.MethodMemberExport: {result: protocol.MemberExportResult{Sections: []string{portable.SectionRecipe}, LeftOut: c.leftOut}}})
		out, err := captureStdout(t, func() error { return runExport([]string{"--only", "recipe", "--dry-run", "--out", "x.json"}) })
		if err != nil || !strings.Contains(out, c.want) || strings.Count(out, "environment.sh") != 1 {
			t.Errorf("output =\n%s\nwant it to hold\n%s", out, c.want)
		}
	}
}
