package protocol

// The home.* methods address the authenticated member's own persistent home.
// Paths are slash-separated and relative to it; "" or "." is the home itself
// where a directory is expected.
const (
	MethodHomeTree     = "home.tree"
	MethodHomeRead     = "home.read"
	MethodHomeWrite    = "home.write"
	MethodHomeMkdir    = "home.mkdir"
	MethodHomeRename   = "home.rename"
	MethodHomeRemove   = "home.remove"
	MethodHomeUpload   = "home.upload"
	MethodHomeDownload = "home.download"
	MethodHomeLocks    = "home.locks"
)

// HomePathParams names one path for home.tree, home.read, home.mkdir,
// home.remove, home.download and home.locks.
type HomePathParams struct {
	Path string `json:"path"`
}

// HomeTreeEntry is one immediate child. Kind is "dir", "file" or "link", a
// symlink that is never followed. Locked marks a credential file, which is
// listed but cannot be read, written or downloaded.
type HomeTreeEntry struct {
	Name   string `json:"name"`
	Kind   string `json:"kind"`
	Size   int64  `json:"size"`
	Locked bool   `json:"locked"`
}

type HomeTreeResult struct {
	Entries []HomeTreeEntry `json:"entries"`
}

// HomeWriteParams saves complete UTF-8 text. An empty Revision creates the
// file and refuses an existing one.
type HomeWriteParams struct {
	Path     string `json:"path"`
	Content  string `json:"content"`
	Revision string `json:"revision"`
}

type HomeRenameParams struct {
	From string `json:"from"`
	To   string `json:"to"`
}

// HomeUploadParams writes one file of arbitrary bytes, creating missing
// parent directories. An existing destination needs Overwrite.
type HomeUploadParams struct {
	Path      string `json:"path"`
	Content   []byte `json:"content_base64"`
	Overwrite bool   `json:"overwrite"`
}

type HomeDownloadResult struct {
	Content []byte `json:"content_base64"`
	Size    int64  `json:"size"`
}

// HomeLockRange is one lock: Kind is "flock" or "fcntl", Mode "read" or
// "write", and End -1 for a range to the end of the file, which a flock
// always covers.
type HomeLockRange struct {
	Kind  string `json:"kind"`
	Mode  string `json:"mode"`
	Start int64  `json:"start"`
	End   int64  `json:"end"`
}

// HomeLock is one lock on a file in the caller's home and its holder.
// Holder is "session", with RunID, or "terminal", the caller's
// environment terminal. A session the caller does not own has its owner's
// MemberName instead of a Title. State is the session's status, or
// "paused", "asleep", "frozen" (by the memory brake) or "saving" (to
// disk, frozen); the terminal's is "running".
type HomeLock struct {
	HomeLockRange
	Holder     string `json:"holder"`
	RunID      string `json:"run_id,omitempty"`
	Title      string `json:"title,omitempty"`
	MemberName string `json:"member_name,omitempty"`
	State      string `json:"state"`
}

// HomeLocksResult lists in Unknown the locks whose holder the server could
// not name, so an answer with no Locks is an all-clear only when Unknown
// is empty too.
type HomeLocksResult struct {
	Locks   []HomeLock      `json:"locks"`
	Unknown []HomeLockRange `json:"unknown"`
}
