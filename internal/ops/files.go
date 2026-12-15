package ops

import (
	"context"
	"slices"
	"unicode/utf8"

	"github.com/3xDevOps/cloudfield/internal/protocol"
	"github.com/3xDevOps/cloudfield/internal/secretscreen"
)

const (
	filePage       = 24 << 10
	maxTreeEntries = 200
	maxFindPaths   = 500
)

type sessionFilesInput struct {
	Action      string `json:"action"`
	WorkspaceID string `json:"workspace_id,omitempty" jsonschema:"for tree, read and find"`
	RunID       string `json:"run_id,omitempty" jsonschema:"the session's checkout, which status needs; without it tree, read and find use the workspace base branch"`
	Repo        string `json:"repo,omitempty" jsonschema:"a repos[].workspace_id"`
	Path        string `json:"path,omitempty" jsonschema:"the file to read, or the directory to list; empty is the root"`
	Offset      int    `json:"offset,omitempty" jsonschema:"next_offset"`
}

type sessionEvidenceInput struct {
	Action   string `json:"action"`
	RunID    string `json:"run_id"`
	PacketID string `json:"packet_id,omitempty" jsonschema:"for get"`
	Before   string `json:"before,omitempty" jsonschema:"next_before"`
}

var filesOps = []Op{
	opOf("aether_session_files", "Read session files", "", true, nextRuns,
		"Use this when the user asks about the files of a session or a workspace: tree lists a directory, read opens a file, "+
			"find lists every path, status gives a session's branch and changed files. Credential files are left out."+untrustedRule, sessionFiles).
		enum("action", "tree", "read", "find", "status").
		offer(TierRead).behindAccess().calling(protocol.MethodFilesTree, protocol.MethodFilesRead, protocol.MethodFilesFind, protocol.MethodRunGitStatus),
	opOf("aether_session_evidence", "Read session evidence", "", true, nextRuns,
		"Use this when the user asks what a session's evidence packets record: list them, then get one."+untrustedRule, sessionEvidence).
		enum("action", "list", "get").
		offer(TierRead).behindAccess().calling(protocol.MethodRunGet, protocol.MethodRunEvidenceList, protocol.MethodRunEvidenceGet),
}

func sessionFiles(ctx context.Context, c calls, in sessionFilesInput) (string, any, error) {
	if in.Offset < 0 {
		return "", nil, &protocol.Error{Code: protocol.CodeInvalidParams, Message: "offset must not be negative"}
	}
	var out map[string]any
	next := 0
	switch in.Action {
	case "tree":
		var res protocol.FilesTreeResult
		if err := c.read(ctx, protocol.MethodFilesTree, protocol.FilesTreeParams{Repo: in.Repo, WorkspaceID: in.WorkspaceID, RunID: in.RunID, Path: in.Path}, &res); err != nil {
			return "", nil, err
		}
		var entries []protocol.FilesTreeEntry
		entries, next = pageOf(res.Entries, in.Offset, maxTreeEntries)
		out = map[string]any{"entries": entries}
	case "read":
		var res protocol.FilesReadResult
		if err := c.read(ctx, protocol.MethodFilesRead, protocol.FilesReadParams{Repo: in.Repo, WorkspaceID: in.WorkspaceID, RunID: in.RunID, Path: in.Path}, &res); err != nil {
			return "", nil, err
		}
		out = map[string]any{"path": in.Path, "size": res.Size, "binary": res.Binary, "revision": res.Revision}
		if !res.Binary {
			var content string
			content, next = textPage(res.Content, in.Offset)
			out["untrusted"] = map[string]any{"content": content}
		}
	case "find":
		var res protocol.FilesFindResult
		if err := c.read(ctx, protocol.MethodFilesFind, protocol.FilesFindParams{Repo: in.Repo, WorkspaceID: in.WorkspaceID, RunID: in.RunID}, &res); err != nil {
			return "", nil, err
		}
		var paths []string
		paths, next = pageOf(res.Paths, in.Offset, maxFindPaths)
		out = map[string]any{"paths": paths, "truncated": res.Truncated}
	case "status":
		var res protocol.RunGitStatusResult
		if err := c.read(ctx, protocol.MethodRunGitStatus, protocol.RunGitStatusParams{Repo: in.Repo, RunID: in.RunID}, &res); err != nil {
			return "", nil, err
		}
		var files []protocol.RunGitChange
		files, next = pageOf(res.Changes, in.Offset, maxTreeEntries)
		out = map[string]any{"branch": res.Branch, "head": res.Head, "detached": res.Detached, "unborn": res.Unborn, "files": files, "truncated": res.Truncated}
		if res.Upstream != nil {
			out["upstream"] = res.Upstream
		}
		if res.Error != "" {
			out["error"] = res.Error
		}
	default:
		return "", nil, &protocol.Error{Code: protocol.CodeInvalidParams, Message: "action must be tree, read, find or status"}
	}
	if next > 0 {
		out["next_offset"] = next
	}
	return "", out, nil
}

// pageOf is the page of items from offset, at most n long, and the offset
// of the next page, or 0 at the end.
func pageOf[T any](items []T, offset, n int) ([]T, int) {
	if offset >= len(items) {
		return []T{}, 0
	}
	end := min(len(items), offset+n)
	if end == len(items) {
		return items[offset:], 0
	}
	return items[offset:end], end
}

// textPage is the page of text from byte offset, at most filePage bytes
// and ending on a character, and the offset of the next page, or 0 at the
// end.
func textPage(text string, offset int) (string, int) {
	if offset >= len(text) {
		return "", 0
	}
	end := offset + filePage
	if end >= len(text) {
		return text[offset:], 0
	}
	for end > offset+1 && !utf8.RuneStart(text[end]) {
		end--
	}
	return text[offset:end], end
}

func sessionEvidence(ctx context.Context, c calls, in sessionEvidenceInput) (string, any, error) {
	var got protocol.RunResult
	if err := c.read(ctx, protocol.MethodRunGet, protocol.RunIDParams{RunID: in.RunID}, &got); err != nil {
		return "", nil, err
	}
	ws := got.Run.WorkspaceID
	switch in.Action {
	case "list":
		var res protocol.EvidencePacketListResult
		if err := c.read(ctx, protocol.MethodRunEvidenceList, protocol.RunEvidenceListParams{WorkspaceID: ws, RunID: in.RunID, Before: in.Before, Limit: defaultRows}, &res); err != nil {
			return "", nil, err
		}
		packets := make([]map[string]any, 0, len(res.Packets))
		for _, p := range res.Packets {
			packets = append(packets, map[string]any{"id": p.ID, "trigger": p.Trigger, "captured_at": p.CapturedAt, "availability": p.Availability, "expires_at": p.ExpiresAt})
		}
		out := map[string]any{"packets": packets}
		if res.NextBefore != "" {
			out["next_before"] = res.NextBefore
		}
		return "", out, nil
	case "get":
		if in.PacketID == "" {
			return "", nil, &protocol.Error{Code: protocol.CodeInvalidParams, Message: "get needs packet_id; call list for ids"}
		}
		var res protocol.RunEvidenceGetResult
		if err := c.read(ctx, protocol.MethodRunEvidenceGet, protocol.RunEvidenceGetParams{WorkspaceID: ws, PacketID: in.PacketID}, &res); err != nil {
			return "", nil, err
		}
		if res.Packet.RunID != in.RunID {
			return "", nil, &protocol.Error{Code: protocol.CodeInvalidParams, Message: in.PacketID + " is not a packet of session " + in.RunID + "; call list for its packets"}
		}
		return "", evidencePacket(res.Packet), nil
	}
	return "", nil, &protocol.Error{Code: protocol.CodeInvalidParams, Message: "action must be list or get"}
}

func evidencePacket(p protocol.EvidencePacket) map[string]any {
	p.ChangedFiles = slices.DeleteFunc(p.ChangedFiles, func(f protocol.ChangedFileFact) bool { return secretscreen.CredentialFile(f.Path) })
	files, _ := pageOf(p.ChangedFiles, 0, maxTreeEntries)
	captures := make([]map[string]any, 0, len(p.Captures))
	for _, a := range p.Captures {
		captures = append(captures, map[string]any{"id": a.ID, "source": a.Source, "captured_at": a.CapturedAt, "content_type": a.ContentType,
			"bytes": a.Bytes, "width": a.Width, "height": a.Height, "truncated": a.Truncated})
	}
	facts := make([]string, 0, len(p.UnresolvedFacts))
	for _, f := range p.UnresolvedFacts {
		facts = append(facts, clip(f, maxText))
	}
	return map[string]any{"id": p.ID, "run_id": p.RunID, "trigger": p.Trigger, "captured_at": p.CapturedAt, "availability": p.Availability,
		"expires_at": p.ExpiresAt, "expired_at": p.ExpiredAt, "changed_files": files, "changed_files_total": len(p.ChangedFiles),
		"sources": p.Sources, "captures": captures,
		"untrusted": map[string]any{"objective": clip(p.Objective, maxText), "verification_notes": clip(p.VerificationNotes, maxText),
			"unresolved_facts": facts, "next_action": clip(p.NextAction, maxText)}}
}
