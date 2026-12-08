package protocol

const (
	// MethodFilesTree lists the immediate children of a workspace or run path.
	MethodFilesTree = "files.tree"
	// MethodFilesRead reads one file from a workspace or run checkout.
	MethodFilesRead = "files.read"
	// MethodFilesDiff renders one run file against its recorded base.
	MethodFilesDiff = "files.diff"
	// MethodFilesWrite writes one file to a run checkout or workspace base.
	MethodFilesWrite = "files.write"
	// MethodFilesUpload adds or replaces one file of any bytes in a run
	// checkout.
	MethodFilesUpload = "files.upload"
	// MethodFilesDownload returns one file's bytes from a workspace or
	// run checkout.
	MethodFilesDownload = "files.download"
	// MethodFilesRename moves a file, directory or symlink within a run
	// checkout.
	MethodFilesRename = "files.rename"
	// MethodFilesRemove deletes a file, symlink or directory from a run
	// checkout.
	MethodFilesRemove = "files.remove"
	// MethodFilesFind lists every file path of a workspace base or run
	// checkout.
	MethodFilesFind = "files.find"
	// MethodFilesSearch searches the contents of the files files.find lists.
	MethodFilesSearch = "files.search"
)

// FilesTreeParams addresses a workspace tree, or a run checkout when RunID is
// set. Path is relative to the repository root and may be empty for root.
type FilesTreeParams struct {
	Repo        string `json:"repo,omitempty"`
	WorkspaceID string `json:"workspace_id"`
	RunID       string `json:"run_id,omitempty"`
	Path        string `json:"path"`
}

// FilesTreeEntry is one immediate file or directory child.
type FilesTreeEntry struct {
	Name string `json:"name"`
	Kind string `json:"kind"`
	Size int64  `json:"size"`
}

// FilesTreeResult is the reply to files.tree.
type FilesTreeResult struct {
	Entries []FilesTreeEntry `json:"entries"`
}

// FilesReadParams addresses one file in a workspace or run checkout.
type FilesReadParams struct {
	Repo        string `json:"repo,omitempty"`
	WorkspaceID string `json:"workspace_id"`
	RunID       string `json:"run_id,omitempty"`
	Path        string `json:"path"`
}

// FilesReadResult is the reply to files.read. Content is complete text when
// Binary is false; clients use Binary to display a notice instead of rendering
// it. Truncated remains for compatibility with bounded internal callers.
type FilesReadResult struct {
	Content   string `json:"content"`
	Truncated bool   `json:"truncated"`
	Binary    bool   `json:"binary"`
	Size      int64  `json:"size"`
	// Revision is the SHA-256 of the exact whole file when it is a complete,
	// valid text read. It is empty for truncated and binary files.
	Revision string `json:"revision"`
	// Writable reports whether the authenticated member may save this file.
	Writable bool `json:"writable"`
}

// FilesWriteParams addresses one file in a workspace base or run checkout.
// An empty Revision creates a new file; existing files require the revision
// returned by files.read.
type FilesWriteParams struct {
	Repo        string `json:"repo,omitempty"`
	WorkspaceID string `json:"workspace_id"`
	RunID       string `json:"run_id,omitempty"`
	Path        string `json:"path"`
	Content     string `json:"content"`
	Revision    string `json:"revision"`
}

// FilesUploadParams writes one file of arbitrary bytes into a run checkout.
// An existing file is a conflict unless Overwrite replaces it.
type FilesUploadParams struct {
	Repo        string `json:"repo,omitempty"`
	WorkspaceID string `json:"workspace_id"`
	RunID       string `json:"run_id"`
	Path        string `json:"path"`
	Content     []byte `json:"content_base64"`
	Overwrite   bool   `json:"overwrite,omitempty"`
}

// FilesDownloadResult is the reply to files.download, which takes
// FilesReadParams: the file's bytes.
type FilesDownloadResult struct {
	Content []byte `json:"content_base64"`
	Size    int64  `json:"size"`
}

// FilesRenameParams moves From to To in a run checkout. To must not exist.
type FilesRenameParams struct {
	Repo        string `json:"repo,omitempty"`
	WorkspaceID string `json:"workspace_id"`
	RunID       string `json:"run_id"`
	From        string `json:"from"`
	To          string `json:"to"`
}

// FilesRemoveParams deletes Path, with everything in it, from a run checkout.
type FilesRemoveParams struct {
	Repo        string `json:"repo,omitempty"`
	WorkspaceID string `json:"workspace_id"`
	RunID       string `json:"run_id"`
	Path        string `json:"path"`
}

// FilesFindParams addresses a workspace base branch, or a run checkout when
// RunID is set.
type FilesFindParams struct {
	Repo        string `json:"repo,omitempty"`
	WorkspaceID string `json:"workspace_id"`
	RunID       string `json:"run_id,omitempty"`
}

// FilesFindResult is the reply to files.find: sorted slash-separated paths,
// Truncated when there were more than the reply holds.
type FilesFindResult struct {
	Paths     []string `json:"paths"`
	Truncated bool     `json:"truncated"`
}

// FilesSearchParams searches the files files.find lists for Query, a fixed
// string unless Regex makes it an RE2 regular expression.
type FilesSearchParams struct {
	Repo          string `json:"repo,omitempty"`
	WorkspaceID   string `json:"workspace_id"`
	RunID         string `json:"run_id,omitempty"`
	Query         string `json:"query"`
	Regex         bool   `json:"regex,omitempty"`
	CaseSensitive bool   `json:"case_sensitive,omitempty"`
}

// FilesSearchMatch is one matching line; Line counts from 1, and
// Text[MatchStart:MatchEnd], in bytes, is the line's first match.
type FilesSearchMatch struct {
	Path       string `json:"path"`
	Line       int    `json:"line"`
	Text       string `json:"text"`
	MatchStart int    `json:"match_start"`
	MatchEnd   int    `json:"match_end"`
}

// FilesSearchResult is the reply to files.search, Truncated when there
// were more matches than the reply holds.
type FilesSearchResult struct {
	Matches   []FilesSearchMatch `json:"matches"`
	Truncated bool               `json:"truncated"`
}

// FilesDiffParams addresses one file in a run checkout.
type FilesDiffParams struct {
	Repo  string `json:"repo,omitempty"`
	RunID string `json:"run_id"`
	Path  string `json:"path"`
}

// FilesDiffResult is the reply to files.diff.
type FilesDiffResult struct {
	Patch     string `json:"patch"`
	Truncated bool   `json:"truncated"`
}
