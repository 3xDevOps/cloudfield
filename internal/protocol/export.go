package protocol

import "github.com/3xDevOps/cloudfield/internal/portable"

// MethodMemberExport builds the caller's portable export file. Only the
// member in person may call it: no connector, session or assistant.
const MethodMemberExport = "member.export"

// MemberExportParams names the sections to include, among
// portable.Sections, all of them when Only is empty. DryRun returns
// everything but the file and its SHA-256.
type MemberExportParams struct {
	Only   []string `json:"only,omitempty"`
	DryRun bool     `json:"dry_run,omitempty"`
}

// MemberExportResult is the file, its SHA-256 and what it holds. Notes
// counts the notes and NoteWorkspaces the workspaces they are in.
type MemberExportResult struct {
	Content        []byte             `json:"content_base64,omitempty"`
	Size           int                `json:"size"`
	SHA256         string             `json:"sha256,omitempty"`
	Sections       []string           `json:"sections"`
	Preferences    int                `json:"preferences"`
	Notes          int                `json:"notes"`
	NoteWorkspaces int                `json:"note_workspaces"`
	Scan           portable.Scan      `json:"scan"`
	LeftOut        []portable.LeftOut `json:"left_out"`
	NeverIncluded  []string           `json:"never_included"`
}
