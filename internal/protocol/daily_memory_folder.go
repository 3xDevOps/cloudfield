package protocol

// A member's memory as a folder of Markdown files, while the server's
// assistant-memory and assistant-actions options are both on. Only the
// member in person, on a signed-in device, may call them.
const (
	MethodMemoryExportFolder = "assistant.memory.export"
	MethodMemoryPush         = "assistant.memory.push"
)

// The bounds of one push: files and the bytes of their content together.
const (
	MemoryPushMaxFiles = 1050
	MemoryPushMaxBytes = 4 << 20
)

// The outcome of one pushed file.
const (
	MemoryPushUnchanged = "unchanged"
	MemoryPushEdit      = "edit"
	MemoryPushNew       = "new"
	MemoryPushRefused   = "refused"
)

type MemoryExportParams struct {
	// Private is the "Include private notes" tick.
	Private bool `json:"private,omitempty"`
}

type MemoryFile struct {
	// Path is <folder>/<slug>.md.
	Path    string `json:"path"`
	Content string `json:"content"`
}

// MemoryExportResult holds the active entries of the seven folders, never a
// quarantined, superseded or retired one, and private/ only when ticked.
type MemoryExportResult struct {
	Files   []MemoryFile `json:"files"`
	Private bool         `json:"private"`
	At      string       `json:"at"`
}

// MemoryPushParams with DryRun asks for the preview and writes nothing;
// without it, Plan must be the preview's.
type MemoryPushParams struct {
	Files  []MemoryFile `json:"files"`
	DryRun bool         `json:"dry_run,omitempty"`
	Plan   string       `json:"plan,omitempty"`
	// ExpectedMemberID refuses the push when another member is signed in.
	ExpectedMemberID string `json:"expected_member_id,omitempty"`
}

type MemoryPushItem struct {
	Path string `json:"path"`
	// Outcome is unchanged, edit, new or refused.
	Outcome string `json:"outcome"`
	ID      string `json:"id,omitempty"`
	From    int    `json:"from_version,omitempty"`
	// Patch is the unified diff of an edit.
	Patch  string `json:"patch,omitempty"`
	Reason string `json:"reason,omitempty"`
}

// MemoryPushResult lists every file in path order. Written is false when
// any file is refused: a push writes all or nothing.
type MemoryPushResult struct {
	Items   []MemoryPushItem `json:"items"`
	Plan    string           `json:"plan"`
	Written bool             `json:"written"`
}
