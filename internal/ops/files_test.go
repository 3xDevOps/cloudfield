package ops

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/3xDevOps/cloudfield/internal/protocol"
)

// accessSession is the assistant's tool list with assistant-access on.
func accessSession(t *testing.T, call Call) *mcp.ClientSession {
	t.Helper()
	return assistantSessionWith(t, call, true)
}

// TestFileReadPagesAtTheCap: a file longer than a page reads in pages of
// at most the cap, each cut on a character, which join to the whole file;
// tree and find page their lists the same way.
func TestFileReadPagesAtTheCap(t *testing.T) {
	content := strings.Repeat("a", filePage-1) + "é" + strings.Repeat("b", filePage) + "end"
	var paths []string
	var entries []protocol.FilesTreeEntry
	for i := range maxFindPaths + 3 {
		paths = append(paths, fmt.Sprintf("src/f%04d.go", i))
		entries = append(entries, protocol.FilesTreeEntry{Name: fmt.Sprintf("f%04d.go", i), Kind: "file", Size: 1})
	}
	f := newFake(t)
	f.answers[protocol.MethodFilesRead] = returns(protocol.FilesReadResult{Content: content, Size: int64(len(content)), Revision: "r1"})
	f.answers[protocol.MethodFilesFind] = returns(protocol.FilesFindResult{Paths: paths})
	f.answers[protocol.MethodFilesTree] = returns(protocol.FilesTreeResult{Entries: entries[:maxTreeEntries+1]})
	cs := accessSession(t, f.call)

	var got strings.Builder
	args := map[string]any{"action": "read", "workspace_id": "ws-1", "run_id": "run-1", "path": "big.txt"}
	for pages := 0; ; pages++ {
		if pages > 3 {
			t.Fatal("read did not end after 3 pages")
		}
		_, out := run(t, cs, "aether_session_files", args)
		page := out["untrusted"].(map[string]any)["content"].(string)
		if len(page) > filePage {
			t.Fatalf("page of %d bytes, over the %d cap", len(page), filePage)
		}
		got.WriteString(page)
		next, ok := out["next_offset"]
		if !ok {
			break
		}
		args["offset"] = next
	}
	if got.String() != content {
		t.Fatalf("pages joined = %d bytes, want the whole %d-byte file", got.Len(), len(content))
	}

	_, out := run(t, cs, "aether_session_files", map[string]any{"action": "find", "workspace_id": "ws-1"})
	if n := len(out["paths"].([]any)); n != maxFindPaths || out["next_offset"] != float64(maxFindPaths) {
		t.Fatalf("find = %d paths, next_offset %v; want %d and %d", n, out["next_offset"], maxFindPaths, maxFindPaths)
	}
	_, out = run(t, cs, "aether_session_files", map[string]any{"action": "find", "workspace_id": "ws-1", "offset": maxFindPaths})
	if n := len(out["paths"].([]any)); n != 3 || out["next_offset"] != nil {
		t.Fatalf("find's last page = %d paths, next_offset %v; want 3 and none", n, out["next_offset"])
	}
	_, out = run(t, cs, "aether_session_files", map[string]any{"action": "tree", "workspace_id": "ws-1"})
	if n := len(out["entries"].([]any)); n != maxTreeEntries || out["next_offset"] != float64(maxTreeEntries) {
		t.Fatalf("tree = %d entries, next_offset %v; want %d and %d", n, out["next_offset"], maxTreeEntries, maxTreeEntries)
	}
}

// TestEvidenceNeedsNoWorkspaceFromTheCaller: the evidence tool takes a
// session and reads its workspace from the session.
func TestEvidenceNeedsNoWorkspaceFromTheCaller(t *testing.T) {
	f := newFake(t)
	f.answers[protocol.MethodRunEvidenceList] = returns(protocol.EvidencePacketListResult{Packets: []protocol.EvidencePacket{
		{ID: "pkt-1", RunID: "run-1", Trigger: protocol.EvidenceFinish, Objective: "fix login", Availability: protocol.EvidenceAvailable, CapturedAt: "2026-12-01T10:00:00Z"}}})
	f.answers[protocol.MethodRunEvidenceGet] = returns(protocol.RunEvidenceGetResult{Packet: protocol.EvidencePacket{ID: "pkt-1", RunID: "run-1",
		Trigger: protocol.EvidenceFinish, Objective: "fix login", Availability: protocol.EvidenceAvailable, VerificationNotes: "tests pass",
		ChangedFiles: []protocol.ChangedFileFact{{Path: "a.go", Status: "M"}}}})
	cs := accessSession(t, f.call)
	_, list := run(t, cs, "aether_session_evidence", map[string]any{"action": "list", "run_id": "run-1"})
	_, got := run(t, cs, "aether_session_evidence", map[string]any{"action": "get", "run_id": "run-1", "packet_id": "pkt-1"})
	for _, c := range f.calls {
		if c.method != protocol.MethodRunEvidenceList && c.method != protocol.MethodRunEvidenceGet {
			continue
		}
		var p struct {
			WorkspaceID string `json:"workspace_id"`
		}
		if err := json.Unmarshal([]byte(c.params), &p); err != nil || p.WorkspaceID != testRun.WorkspaceID {
			t.Errorf("%s params = %s, want workspace_id %s from the session", c.method, c.params, testRun.WorkspaceID)
		}
	}
	if packets := list["packets"].([]any); len(packets) != 1 || packets[0].(map[string]any)["id"] != "pkt-1" {
		t.Fatalf("list = %v, want pkt-1", list)
	}
	if got["untrusted"].(map[string]any)["verification_notes"] != "tests pass" {
		t.Fatalf("get = %v, want its notes under untrusted", got)
	}
}

// TestEvidenceGetLeavesOutCredentialFiles: a packet's changed files list
// no credential file, at the root or below.
func TestEvidenceGetLeavesOutCredentialFiles(t *testing.T) {
	f := newFake(t)
	f.answers[protocol.MethodRunEvidenceGet] = returns(protocol.RunEvidenceGetResult{Packet: protocol.EvidencePacket{ID: "pkt-1", RunID: "run-1",
		ChangedFiles: []protocol.ChangedFileFact{{Path: ".env.example"}, {Path: "a.go"}, {Path: "deploy/.npmrc"}, {Path: "x/.ssh/config"}}}})
	cs := accessSession(t, f.call)
	_, got := run(t, cs, "aether_session_evidence", map[string]any{"action": "get", "run_id": "run-1", "packet_id": "pkt-1"})
	files := got["changed_files"].([]any)
	if len(files) != 1 || files[0].(map[string]any)["path"] != "a.go" {
		t.Fatalf("changed_files = %v, want a.go only", files)
	}
}

// TestEvidenceGetListsEveryChangedFile: get lists all of a packet's
// changed files, as many as the server keeps.
func TestEvidenceGetListsEveryChangedFile(t *testing.T) {
	var changed []protocol.ChangedFileFact
	for i := range 512 {
		changed = append(changed, protocol.ChangedFileFact{Path: fmt.Sprintf("src/f%03d.go", i)})
	}
	f := newFake(t)
	f.answers[protocol.MethodRunEvidenceGet] = returns(protocol.RunEvidenceGetResult{Packet: protocol.EvidencePacket{ID: "pkt-1", RunID: "run-1", ChangedFiles: changed}})
	cs := accessSession(t, f.call)
	_, got := run(t, cs, "aether_session_evidence", map[string]any{"action": "get", "run_id": "run-1", "packet_id": "pkt-1"})
	if files := got["changed_files"].([]any); len(files) != len(changed) || files[511].(map[string]any)["path"] != "src/f511.go" {
		t.Fatalf("changed_files = %d files, want all %d", len(files), len(changed))
	}
}

// TestEvidenceGetReadsOnlyTheSessionsPacket: get refuses a packet the
// server answers for another session than run_id.
func TestEvidenceGetReadsOnlyTheSessionsPacket(t *testing.T) {
	f := newFake(t)
	f.answers[protocol.MethodRunEvidenceGet] = returns(protocol.RunEvidenceGetResult{Packet: protocol.EvidencePacket{ID: "pkt-2", RunID: "run-2",
		Objective: "other work", Availability: protocol.EvidenceAvailable}})
	cs := accessSession(t, f.call)
	text, out, failed := try(t, cs, "aether_session_evidence", map[string]any{"action": "get", "run_id": "run-1", "packet_id": "pkt-2"})
	if !failed || strings.Contains(text, "other work") || !strings.Contains(text, "not a packet of session run-1") {
		t.Fatalf("get = %s, %v, failed %v; want it refused", text, out, failed)
	}
}
