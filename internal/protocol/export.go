package protocol

import (
	"time"

	"github.com/3xDevOps/cloudfield/internal/portable"
)

// MethodMemberExport builds the caller's portable export file, and
// MethodMemberImport adds one's preferences and notes as the caller's.
// Only the member in person may call them: no connector, session or
// assistant.
const (
	MethodMemberExport = "member.export"
	MethodMemberImport = "member.import"
)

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

// MemberImportParams carries an export file. Only narrows it to some of
// portable.Sections; Workspaces maps a workspace name in the file to one
// on this server, by name or id. DryRun reports the items and writes
// nothing; a write must carry the Plan its preview returned.
type MemberImportParams struct {
	Content    []byte            `json:"content_base64"`
	Only       []string          `json:"only,omitempty"`
	Workspaces map[string]string `json:"workspaces,omitempty"`
	// LeaveOut names workspaces, as the file names them, whose items are
	// left out whatever they would match.
	LeaveOut []string `json:"leave_out,omitempty"`
	DryRun   bool     `json:"dry_run,omitempty"`
	Plan     string   `json:"plan,omitempty"`
}

// What import does with an item.
const (
	ImportAdd   = "add"
	ImportSkip  = "skip"
	ImportLeave = "leave"
)

// MemberImportItem is one preference or note of the file and its outcome.
// Item names it by its place in the file; when the secret scanner flags
// anything of it, Item, Outcome and Reason are all it holds. Text is a
// preference as it would be saved. Workspace and WorkspaceID are the
// workspace on this server, after any mapping. ID is the preference or
// note added, or the one it duplicates.
type MemberImportItem struct {
	Item        string   `json:"item"`
	Text        string   `json:"text,omitempty"`
	Workspace   string   `json:"workspace,omitempty"`
	WorkspaceID string   `json:"workspace_id,omitempty"`
	Kind        string   `json:"kind,omitempty"`
	Scope       string   `json:"scope,omitempty"`
	Files       []string `json:"files,omitempty"`
	Enabled     bool     `json:"enabled,omitempty"`
	PinnedForMe bool     `json:"pinned_for_me,omitempty"`
	Outcome     string   `json:"outcome"`
	Reason      string   `json:"reason,omitempty"`
	ID          string   `json:"id,omitempty"`
}

// MemberImportResult is every item of the sections read. Plan is the
// digest of the items as planned, before any write. LeftAlone names the
// file's sections this server does not know; LeftAloneFlagged counts those
// whose name the secret scanner flags, which are never named.
type MemberImportResult struct {
	SHA256           string             `json:"sha256"`
	Plan             string             `json:"plan"`
	ExportedAt       time.Time          `json:"exported_at"`
	Version          int                `json:"version"`
	Items            []MemberImportItem `json:"items"`
	LeftAlone        []string           `json:"left_alone"`
	LeftAloneFlagged int                `json:"left_alone_flagged,omitempty"`
}
