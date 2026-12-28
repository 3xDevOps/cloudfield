package protocol

import (
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/portable"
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
// portable.Sections, all of them when Only is empty. AgentFiles and
// AgentMemory add the caller's files on the portable.Slots that are not
// and are Memory. DryRun returns everything but the file and its SHA-256.
type MemberExportParams struct {
	Only        []string `json:"only,omitempty"`
	AgentFiles  bool     `json:"agent_files,omitempty"`
	AgentMemory bool     `json:"agent_memory,omitempty"`
	DryRun      bool     `json:"dry_run,omitempty"`
	// Recipe says the client shows the recipe: a default export holds it
	// only then, while Only can name it either way.
	Recipe bool `json:"recipe,omitempty"`
}

// MemberExportFile is a file of the files section: its label, as
// portable.Label gives it, its size and whether it is agent memory.
type MemberExportFile struct {
	Label  string `json:"label"`
	Size   int    `json:"size"`
	Memory bool   `json:"memory,omitempty"`
}

// MemberExportResult is the file, its SHA-256 and what it holds. Notes
// counts the notes and NoteWorkspaces the workspaces they are in. Recipe
// is the environment recipe, absent when the file holds none.
type MemberExportResult struct {
	Content        []byte             `json:"content_base64,omitempty"`
	Size           int                `json:"size"`
	SHA256         string             `json:"sha256,omitempty"`
	Sections       []string           `json:"sections"`
	Preferences    int                `json:"preferences"`
	Notes          int                `json:"notes"`
	NoteWorkspaces int                `json:"note_workspaces"`
	Files          []MemberExportFile `json:"files,omitempty"`
	Recipe         *MemberExportFile  `json:"recipe,omitempty"`
	Scan           portable.Scan      `json:"scan"`
	LeftOut        []portable.LeftOut `json:"left_out"`
	NeverIncluded  []string           `json:"never_included"`
}

// MemberImportParams carries an export file. Only narrows it to some of
// portable.Sections; Workspaces maps a workspace name in the file to one
// on this server, by name or id. AgentFiles and AgentMemory write the
// file's agent files and agent memory, left out without them; Overwrite
// replaces a different file or recipe already there. DryRun reports the items and
// writes nothing; a write must carry the Plan its preview returned.
type MemberImportParams struct {
	Content    []byte            `json:"content_base64"`
	Only       []string          `json:"only,omitempty"`
	Workspaces map[string]string `json:"workspaces,omitempty"`
	// LeaveOut names workspaces, as the file names them, whose items are
	// left out whatever they would match.
	LeaveOut    []string `json:"leave_out,omitempty"`
	AgentFiles  bool     `json:"agent_files,omitempty"`
	AgentMemory bool     `json:"agent_memory,omitempty"`
	Overwrite   bool     `json:"overwrite,omitempty"`
	DryRun      bool     `json:"dry_run,omitempty"`
	Plan        string   `json:"plan,omitempty"`
	// Recipe says the client shows the file's recipe. Without it the
	// recipe is listed in LeftAlone, as a server that does not read it
	// lists it, and has no item.
	Recipe bool `json:"recipe,omitempty"`
	// RecipeSHA256 is the SHA-256 of the recipe the client's preview
	// showed. A write leaves the recipe out unless it matches, so a client
	// that shows no recipe never installs one.
	RecipeSHA256 string `json:"recipe_sha256,omitempty"`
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
// note added, or the one it duplicates. For an agent file, and for the
// environment recipe, whose Item is "recipe", Path is where in the home it
// is written, Size and SHA256 are its content's, Memory marks agent memory
// and Replaces is the SHA-256 of a different file it replaces, which must
// still be there when it is written.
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
	Path        string   `json:"path,omitempty"`
	Size        int      `json:"size,omitempty"`
	SHA256      string   `json:"sha256,omitempty"`
	Memory      bool     `json:"memory,omitempty"`
	Replaces    string   `json:"replaces_sha256,omitempty"`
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
